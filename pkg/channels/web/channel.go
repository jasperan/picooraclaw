// Package web is PicoOraClaw's built-in browser chat UI: a single-page app
// plus a small JSON/SSE API (chat, live tool events, sessions, Oracle memory
// search and an Oracle dashboard).
package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jasperan/picooraclaw/pkg/bus"
	"github.com/jasperan/picooraclaw/pkg/channels"
	"github.com/jasperan/picooraclaw/pkg/config"
	runtimeevents "github.com/jasperan/picooraclaw/pkg/events"
	"github.com/jasperan/picooraclaw/pkg/logger"
)

type SessionLister interface {
	ListSessions() []SessionInfo
	CreateSession(title string) (SessionInfo, error)
	DeleteSession(id string) error
}

type SessionInfo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	LastAt int64  `json:"last_at"`
}

type MemorySearcher interface {
	Search(query string, limit int) []MemoryResult
}

type MemoryResult struct {
	ID    string  `json:"id"`
	Text  string  `json:"text"`
	Score float64 `json:"score"`
	Date  int64   `json:"date"`
}

type Channel struct {
	*channels.BaseChannel

	host  string
	port  int
	token string

	broker *EventBroker
	bridge *eventBridge

	mu       sync.RWMutex
	server   *http.Server
	addr     string
	sessions SessionLister
	memory   MemorySearcher
	status   StatusProvider
	eventSub runtimeevents.Subscription
}

// NewChannel creates the web channel. Host/port are used as given (port 0
// picks a free port); defaults are applied by the channel factory.
func NewChannel(cfg config.WebSettings, msgBus *bus.MessageBus) (*Channel, error) {
	c := &Channel{
		BaseChannel: channels.NewBaseChannel(config.ChannelWeb, cfg, msgBus, []string{"*"}),
		host:        cfg.Host,
		port:        cfg.Port,
		token:       cfg.Token.String(),
		broker:      NewEventBroker(),
		sessions:    newMemorySessions(),
	}
	c.bridge = newEventBridge(c.broker, config.ChannelWeb)
	return c, nil
}

// isLoopbackHost reports whether a configured bind host only exposes the local machine.
// An empty host means "all interfaces" for net.Listen, so it is not loopback.
func isLoopbackHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "::1", "[::1]":
		return true
	}
	if host == "" {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func (c *Channel) Broker() *EventBroker { return c.broker }

func (c *Channel) Start(ctx context.Context) error {
	if c.IsRunning() {
		return errors.New("web channel already running")
	}

	// Fail closed on the dangerous combination: authMiddleware skips authentication entirely when
	// no token is set, so binding a non-loopback host without a token would publish the agent UI
	// to the whole network with no access control.
	if c.token == "" && !isLoopbackHost(c.host) {
		return fmt.Errorf(
			"web channel refuses to listen on %q without a token: set channel_list.web.settings.token "+
				"(PICOCLAW_CHANNELS_WEB_TOKEN) or bind 127.0.0.1 - the web UI has no other access control",
			c.host,
		)
	}

	mux := http.NewServeMux()
	c.registerRoutes(mux)

	addr := net.JoinHostPort(c.host, fmt.Sprint(c.port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web channel listen %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           c.authMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	c.mu.Lock()
	c.addr = ln.Addr().String()
	c.server = srv
	c.mu.Unlock()
	c.SetRunning(true)

	c.bridge.channel = c.Name()
	if src := currentEventSource(); src != nil {
		sub, err := c.bridge.subscribe(context.Background(), src)
		if err != nil {
			logger.WarnCF("web", "runtime event subscription failed", map[string]any{"error": err.Error()})
		} else {
			c.mu.Lock()
			c.eventSub = sub
			c.mu.Unlock()
		}
	}

	logger.InfoCF("web", "web channel listening", map[string]any{"addr": c.addr})

	go func() {
		defer c.SetRunning(false)
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.ErrorCF("web", "server error", map[string]any{"error": err.Error()})
		}
	}()
	return nil
}

func (c *Channel) Stop(ctx context.Context) error {
	c.SetRunning(false)
	c.mu.Lock()
	srv := c.server
	sub := c.eventSub
	c.eventSub = nil
	c.mu.Unlock()
	if sub != nil {
		_ = sub.Close()
	}
	if srv == nil {
		return nil
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// Send delivers an agent reply to the browser as the end of the turn.
func (c *Channel) Send(ctx context.Context, msg bus.OutboundMessage) ([]string, error) {
	c.broker.Emit(Event{Type: "message_end", SessionID: msg.ChatID, Text: msg.Content, Timestamp: time.Now()})
	return nil, nil
}

func (c *Channel) Addr() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.addr
}

// SetSessions attaches a session catalog. Safe to call before Start().
func (c *Channel) SetSessions(s SessionLister) { c.mu.Lock(); c.sessions = s; c.mu.Unlock() }

// SetMemory attaches a memory-search backend. Safe to call before Start().
// When unset, /v1/memory returns an empty JSON array.
func (c *Channel) SetMemory(m MemorySearcher) { c.mu.Lock(); c.memory = m; c.mu.Unlock() }

// SetStatus attaches a dashboard provider. Safe to call before Start().
func (c *Channel) SetStatus(sp StatusProvider) { c.mu.Lock(); c.status = sp; c.mu.Unlock() }

func (c *Channel) backends() (SessionLister, MemorySearcher, StatusProvider) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sessions, c.memory, c.status
}

// muxForTest exposes the internal mux for tests only.
func (c *Channel) muxForTest() *http.ServeMux {
	m := http.NewServeMux()
	c.registerRoutes(m)
	return m
}

// memorySessions is the default session catalog: web conversations live in
// the agent's session store (Oracle when enabled); this only remembers the
// titles of conversations opened in the UI during the process lifetime.
type memorySessions struct {
	mu    sync.Mutex
	items []SessionInfo
}

func newMemorySessions() *memorySessions { return &memorySessions{} }

func (m *memorySessions) ListSessions() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]SessionInfo(nil), m.items...)
}

func (m *memorySessions) CreateSession(title string) (SessionInfo, error) {
	s := SessionInfo{ID: fmt.Sprintf("s_%d", time.Now().UnixNano()), Title: title, LastAt: time.Now().Unix()}
	m.mu.Lock()
	m.items = append([]SessionInfo{s}, m.items...)
	m.mu.Unlock()
	return s, nil
}

func (m *memorySessions) DeleteSession(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, s := range m.items {
		if s.ID == id {
			m.items = append(m.items[:i], m.items[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("session %q not found", id)
}
