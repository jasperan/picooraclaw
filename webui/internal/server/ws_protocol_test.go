package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/jasperan/picooraclaw-webui/internal/auth"
	"github.com/jasperan/picooraclaw-webui/internal/bridge"
	"github.com/jasperan/picooraclaw-webui/internal/server"
	"github.com/jasperan/picooraclaw-webui/internal/ws"
)

// syncNote marks the hub pings the rig uses to learn that a client is registered.
const syncNote = "rig-sync"

// pumpModel stands in for SessionPumps (cmd/picooraclaw-webui): one reference per live
// subscription, blank ids ignored, never below zero.
type pumpModel struct {
	mu        sync.Mutex
	refs      map[string]int
	underflow int
}

func newPumpModel() *pumpModel { return &pumpModel{refs: map[string]int{}} }

func (p *pumpModel) Ensure(id string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refs[id]++
}

func (p *pumpModel) Release(id string) {
	if id == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refs[id] == 0 {
		p.underflow++
		return
	}
	p.refs[id]--
}

func (p *pumpModel) count(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refs[id]
}

func (p *pumpModel) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.refs {
		n += v
	}
	return n
}

func (p *pumpModel) underflows() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.underflow
}

type chatCall struct{ SessionID, Text string }

// fakeUpstream is the picooraclaw gateway: it records POST /v1/chat and answers with a
// configurable status.
type fakeUpstream struct {
	srv    *httptest.Server
	mu     sync.Mutex
	chats  []chatCall
	status int
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	u := &fakeUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		u.chats = append(u.chats, chatCall{body.SessionID, body.Text})
		status := u.status
		u.mu.Unlock()
		if status != 0 {
			http.Error(w, "agent offline", status)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"message_id":"m1"}`))
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *fakeUpstream) failWith(status int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.status = status
}

func (u *fakeUpstream) calls() []chatCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]chatCall(nil), u.chats...)
}

type rig struct {
	t     *testing.T
	wsURL string
	hub   *ws.Hub
	pumps *pumpModel
	up    *fakeUpstream
}

func newRig(t *testing.T) *rig {
	t.Helper()
	up := newFakeUpstream(t)
	client, err := bridge.NewClientChecked(up.srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	gate := auth.NewGate("", "secretXXXXXXXXXXXXXXXXXXXXXXXXXX")
	t.Cleanup(gate.Stop)
	hub := ws.NewHub()
	pumps := newPumpModel()
	srv := httptest.NewServer(server.NewMux(server.Deps{
		Gate: gate, Client: client, Hub: hub, Subscriber: pumps, Static: http.NotFoundHandler(),
	}))
	t.Cleanup(srv.Close)
	return &rig{t: t, wsURL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws", hub: hub, pumps: pumps, up: up}
}

// rigClient is a browser: a reader goroutine turns event frames into payload maps so that a
// quiet period never tears the connection down.
type rigClient struct {
	t      *testing.T
	c      *websocket.Conn
	events chan map[string]any
	pings  chan string
}

func (r *rig) dial() *rigClient {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, r.wsURL, nil)
	if err != nil {
		r.t.Fatalf("dial: %v", err)
	}
	cl := &rigClient{t: r.t, c: c, events: make(chan map[string]any, 64), pings: make(chan string, 256)}
	readCtx, stop := context.WithCancel(context.Background())
	go func() {
		defer close(cl.events)
		for {
			_, buf, err := c.Read(readCtx)
			if err != nil {
				return
			}
			var frame struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			}
			if json.Unmarshal(buf, &frame) != nil || frame.Type != "event" {
				continue
			}
			if frame.Payload["note"] == syncNote {
				select {
				case cl.pings <- frame.Payload["session_id"].(string):
				default:
				}
				continue
			}
			select {
			case cl.events <- frame.Payload:
			case <-readCtx.Done():
				return
			}
		}
	}()
	r.t.Cleanup(func() {
		_ = c.Close(websocket.StatusNormalClosure, "")
		stop()
	})
	return cl
}

func (cl *rigClient) send(frame map[string]any) {
	cl.t.Helper()
	buf, err := json.Marshal(frame)
	if err != nil {
		cl.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := cl.c.Write(ctx, websocket.MessageText, buf); err != nil {
		cl.t.Fatalf("write %s: %v", buf, err)
	}
}

func (cl *rigClient) subscribe(session string) {
	cl.t.Helper()
	cl.send(map[string]any{"type": "subscribe", "session_id": session})
}

// next returns the payload of the next event frame, or nil when none arrives within d.
func (cl *rigClient) next(d time.Duration) map[string]any {
	cl.t.Helper()
	select {
	case ev := <-cl.events:
		return ev
	case <-time.After(d):
		return nil
	}
}

func (cl *rigClient) mustNext(what string) map[string]any {
	cl.t.Helper()
	ev := cl.next(2 * time.Second)
	if ev == nil {
		cl.t.Fatalf("no event frame arrived: %s", what)
	}
	return ev
}

// hears reports whether a hub broadcast for session reaches this client.
func (r *rig) hears(cl *rigClient, session string, wait time.Duration) bool {
	r.t.Helper()
	for len(cl.pings) > 0 {
		<-cl.pings
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		r.hub.Broadcast(session, ws.Frame{
			Type:    "event",
			Payload: json.RawMessage(`{"type":"agent_tick","session_id":"` + session + `","note":"` + syncNote + `"}`),
		})
		select {
		case got := <-cl.pings:
			if got == session {
				return true
			}
		case <-time.After(15 * time.Millisecond):
		}
	}
	return false
}

func (r *rig) awaitSubscribed(cl *rigClient, session string) {
	r.t.Helper()
	if !r.hears(cl, session, 3*time.Second) {
		r.t.Fatalf("client never became a hub member of %q", session)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// wantError checks an in-band error event: the shape the UI renders next to the failed message.
func wantError(t *testing.T, ev map[string]any, session, clientID string) {
	t.Helper()
	if ev["type"] != "error" {
		t.Fatalf("event type = %v, want error: %v", ev["type"], ev)
	}
	if msg, _ := ev["error"].(string); msg == "" {
		t.Fatalf("error event has no message: %v", ev)
	}
	if ev["client_id"] != clientID {
		t.Fatalf("client_id = %v, want %q: %v", ev["client_id"], clientID, ev)
	}
	if session != "" && ev["session_id"] != session {
		t.Fatalf("session_id = %v, want %q: %v", ev["session_id"], session, ev)
	}
}

func TestWS_SendBeforeSubscribeReportsError(t *testing.T) {
	r := newRig(t)
	cl := r.dial()
	cl.send(map[string]any{"type": "send", "session_id": "s1", "text": "hi", "client_id": "c-1"})
	wantError(t, cl.mustNext("error for a send before subscribe"), "s1", "c-1")
	if n := len(r.up.calls()); n != 0 {
		t.Fatalf("upstream received %d chat calls, want 0", n)
	}
}

func TestWS_SendWithoutTextReportsError(t *testing.T) {
	r := newRig(t)
	cl := r.dial()
	cl.subscribe("s1")
	cl.send(map[string]any{"type": "send", "session_id": "s1", "text": "", "client_id": "c-2"})
	wantError(t, cl.mustNext("error for an empty message"), "s1", "c-2")
	if n := len(r.up.calls()); n != 0 {
		t.Fatalf("upstream received %d chat calls, want 0", n)
	}
}

func TestWS_UpstreamRejectionReportsError(t *testing.T) {
	r := newRig(t)
	r.up.failWith(http.StatusServiceUnavailable)
	cl := r.dial()
	cl.subscribe("s1")
	cl.send(map[string]any{"type": "send", "session_id": "s1", "text": "hi", "client_id": "c-3"})
	wantError(t, cl.mustNext("error for a rejected send"), "s1", "c-3")
	if n := len(r.up.calls()); n != 1 {
		t.Fatalf("upstream received %d chat calls, want 1", n)
	}
}

func TestWS_SubscribeWithoutSessionReportsError(t *testing.T) {
	r := newRig(t)
	cl := r.dial()
	cl.send(map[string]any{"type": "subscribe", "session_id": "", "client_id": "c-4"})
	wantError(t, cl.mustNext("error for a blank subscribe"), "", "c-4")
}

// Whatever session id a send frame carries, the chat goes to the session this connection
// subscribed to.
func TestWS_SendIsPinnedToSubscribedSession(t *testing.T) {
	r := newRig(t)
	cl := r.dial()
	cl.subscribe("mine")
	r.awaitSubscribed(cl, "mine")
	cl.send(map[string]any{"type": "send", "session_id": "someone-elses", "text": "hello", "client_id": "c-5"})
	waitFor(t, "the chat call", func() bool { return len(r.up.calls()) == 1 })
	if got := r.up.calls()[0]; got != (chatCall{"mine", "hello"}) {
		t.Fatalf("upstream chat = %+v, want session mine", got)
	}
	if ev := cl.next(200 * time.Millisecond); ev != nil {
		t.Fatalf("a delivered send produced an event: %v", ev)
	}
}

// Every subscribe takes one pump reference and every switch or disconnect gives it back.
func TestWS_SwitchingAndLeavingReleasesSessions(t *testing.T) {
	r := newRig(t)
	cl := r.dial()
	cl.subscribe("s1")
	waitFor(t, "s1 pump", func() bool { return r.pumps.count("s1") == 1 })
	cl.subscribe("s2")
	waitFor(t, "switch to s2", func() bool { return r.pumps.count("s1") == 0 && r.pumps.count("s2") == 1 })
	if !r.hears(cl, "s2", time.Second) || r.hears(cl, "s1", 150*time.Millisecond) {
		t.Fatal("after the switch the client must be registered for s2 only")
	}
	_ = cl.c.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "release on disconnect", func() bool { return r.pumps.total() == 0 })
	if n := r.pumps.underflows(); n != 0 {
		t.Fatalf("%d releases without a matching ensure", n)
	}
}
