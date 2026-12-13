package web

import (
	"context"
	"sync"
	"time"

	"github.com/jasperan/picooraclaw/pkg/agent"
	runtimeevents "github.com/jasperan/picooraclaw/pkg/events"
)

var (
	eventSourceMu sync.RWMutex
	eventSource   runtimeevents.EventChannel
)

// SetEventSource registers the agent loop's runtime event channel. Web
// channels started afterwards (including ones recreated on config reload)
// stream turn and tool activity from it to the browser.
func SetEventSource(ch runtimeevents.EventChannel) {
	eventSourceMu.Lock()
	eventSource = ch
	eventSourceMu.Unlock()
}

func currentEventSource() runtimeevents.EventChannel {
	eventSourceMu.RLock()
	defer eventSourceMu.RUnlock()
	return eventSource
}

type pendingTool struct {
	tool string
	args map[string]any
}

// eventBridge maps upstream runtime events for web chats onto the UI's
// event vocabulary (message_start, tool_call_start, tool_call_end,
// turn_end, error). The reply itself arrives through Channel.Send.
type eventBridge struct {
	broker  *EventBroker
	channel string // channel name whose chats this bridge streams

	mu      sync.Mutex
	pending map[string][]pendingTool // turn ID -> started tools awaiting their end event
}

func newEventBridge(b *EventBroker, channel string) *eventBridge {
	return &eventBridge{broker: b, channel: channel, pending: map[string][]pendingTool{}}
}

func (b *eventBridge) subscribe(ctx context.Context, ch runtimeevents.EventChannel) (runtimeevents.Subscription, error) {
	return ch.Source("agent").OfKind(
		runtimeevents.KindAgentTurnStart,
		runtimeevents.KindAgentToolExecStart,
		runtimeevents.KindAgentToolExecEnd,
		runtimeevents.KindAgentTurnEnd,
		runtimeevents.KindAgentError,
	).Subscribe(ctx, runtimeevents.SubscribeOptions{
		Name:         "web-channel-bridge",
		Buffer:       256,
		Backpressure: runtimeevents.DropNewest,
		Concurrency:  runtimeevents.Locked,
	}, func(_ context.Context, evt runtimeevents.Event) error {
		b.handle(evt)
		return nil
	})
}

func (b *eventBridge) handle(evt runtimeevents.Event) {
	if evt.Scope.Channel != b.channel || evt.Scope.ChatID == "" || evt.Correlation.ParentTurnID != "" {
		return
	}
	session := evt.Scope.ChatID
	turn := evt.Scope.TurnID
	ts := evt.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	out := Event{SessionID: session, MessageID: turn, Timestamp: ts}

	switch evt.Kind {
	case runtimeevents.KindAgentTurnStart:
		out.Type = "message_start"
	case runtimeevents.KindAgentToolExecStart:
		p, ok := evt.Payload.(agent.ToolExecStartPayload)
		if !ok {
			return
		}
		b.mu.Lock()
		b.pending[turn] = append(b.pending[turn], pendingTool{tool: p.Tool, args: p.Arguments})
		b.mu.Unlock()
		out.Type, out.Tool, out.Args = "tool_call_start", p.Tool, p.Arguments
	case runtimeevents.KindAgentToolExecEnd:
		p, ok := evt.Payload.(agent.ToolExecEndPayload)
		if !ok {
			return
		}
		okv := !p.IsError
		out.Type, out.Tool, out.OK = "tool_call_end", p.Tool, &okv
		b.mu.Lock()
		for i, pt := range b.pending[turn] {
			if pt.tool == p.Tool {
				out.Args = pt.args
				b.pending[turn] = append(b.pending[turn][:i], b.pending[turn][i+1:]...)
				break
			}
		}
		b.mu.Unlock()
	case runtimeevents.KindAgentTurnEnd:
		b.mu.Lock()
		delete(b.pending, turn)
		b.mu.Unlock()
		out.Type = "turn_end"
	case runtimeevents.KindAgentError:
		p, ok := evt.Payload.(agent.ErrorPayload)
		if !ok {
			return
		}
		out.Type, out.Error = "error", p.Message
	default:
		return
	}
	b.broker.Emit(out)
}

var (
	backendsMu    sync.RWMutex
	defaultMemory MemorySearcher
	defaultStatus StatusProvider
)

// SetBackends registers the memory-search and dashboard providers (Oracle
// AI Database in the gateway) for web channels created afterwards. Nil
// values clear them.
func SetBackends(memory MemorySearcher, status StatusProvider) {
	backendsMu.Lock()
	defaultMemory, defaultStatus = memory, status
	backendsMu.Unlock()
}

func (c *Channel) applyBackends() {
	backendsMu.RLock()
	m, s := defaultMemory, defaultStatus
	backendsMu.RUnlock()
	if m != nil {
		c.SetMemory(m)
	}
	if s != nil {
		c.SetStatus(s)
	}
}
