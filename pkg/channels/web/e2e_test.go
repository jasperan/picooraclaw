package web

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/bus"
	"github.com/jasperan/picooraclaw/pkg/config"
	runtimeevents "github.com/jasperan/picooraclaw/pkg/events"
)

// TestE2E_ChatThenEventStream drives the full path: POST /v1/chat publishes
// to the bus, a fake agent answers with upstream runtime events (bridged to
// the UI vocabulary) and an outbound reply (Channel.Send), and the browser's
// SSE stream sees the whole turn.
func TestE2E_ChatThenEventStream(t *testing.T) {
	msgBus := bus.NewMessageBus()
	defer msgBus.Close()

	ch, err := NewChannel(config.WebSettings{Host: "127.0.0.1"}, msgBus)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ch.authMiddleware(ch.muxForTest()))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		var msg bus.InboundMessage
		select {
		case msg = <-msgBus.InboundChan():
		case <-ctx.Done():
			return
		}
		scope := runtimeevents.Scope{Channel: "web", ChatID: msg.ChatID, TurnID: "t1"}
		emit := func(kind runtimeevents.Kind, payload any) {
			ch.bridge.handle(runtimeevents.Event{Kind: kind, Scope: scope, Payload: payload, Time: time.Now()})
		}
		emit(runtimeevents.KindAgentTurnStart, agent.TurnStartPayload{UserMessage: msg.Content})
		emit(runtimeevents.KindAgentToolExecStart, agent.ToolExecStartPayload{
			Tool: "remember", Arguments: map[string]any{"text": "hi"},
		})
		emit(runtimeevents.KindAgentToolExecEnd, agent.ToolExecEndPayload{Tool: "remember"})
		// Events for other channels must not leak into the web stream.
		ch.bridge.handle(runtimeevents.Event{
			Kind:  runtimeevents.KindAgentTurnStart,
			Scope: runtimeevents.Scope{Channel: "telegram", ChatID: msg.ChatID},
		})
		_, _ = ch.Send(ctx, bus.OutboundMessage{Channel: "web", ChatID: msg.ChatID, Content: "done"})
		emit(runtimeevents.KindAgentTurnEnd, agent.TurnEndPayload{FinalContent: "done"})
	}()

	resp, err := http.Get(srv.URL + "/v1/events?session_id=s_e2e")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	go func() {
		_, _ = http.Post(srv.URL+"/v1/chat", "application/json", strings.NewReader(`{"session_id":"s_e2e","text":"hi"}`))
	}()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	deadline := time.Now().Add(3 * time.Second)
	var events []Event
	for len(events) < 5 && scanner.Scan() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout; events=%+v", events)
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("unmarshal: %v; line=%q", err, line)
		}
		events = append(events, ev)
	}
	types := make([]string, 0, len(events))
	for _, ev := range events {
		types = append(types, ev.Type)
	}
	want := []string{"message_start", "tool_call_start", "tool_call_end", "message_end", "turn_end"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("want %v, got %v", want, types)
	}
	end := events[2]
	if end.Tool != "remember" || end.OK == nil || !*end.OK || end.Args["text"] != "hi" {
		t.Fatalf("tool_call_end = %+v, want remember ok with args", end)
	}
	if events[3].Text != "done" {
		t.Fatalf("message_end text = %q, want done", events[3].Text)
	}
}

func TestStart_RefusesNonLoopbackWithoutToken(t *testing.T) {
	msgBus := bus.NewMessageBus()
	defer msgBus.Close()
	ch, err := NewChannel(config.WebSettings{Host: "0.0.0.0"}, msgBus)
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Start(context.Background()); err == nil {
		_ = ch.Stop(context.Background())
		t.Fatal("Start on 0.0.0.0 without a token must fail closed")
	}
}

func TestFactory_AppliesLoopbackDefaults(t *testing.T) {
	cfg := config.DefaultConfig()
	web := cfg.Channels.Get(config.ChannelWeb)
	if web == nil {
		t.Fatal("default config should declare a web channel")
	}
	if web.Enabled {
		t.Fatal("web channel must be disabled by default")
	}
	decoded, err := web.GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := decoded.(*config.WebSettings)
	if !ok || s.Host != "127.0.0.1" || s.Port != defaultPort {
		t.Fatalf("default web settings = %+v", decoded)
	}
}
