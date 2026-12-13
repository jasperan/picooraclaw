package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSE_StreamsParsedEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("session_id") != "s1" {
			t.Errorf("missing session_id")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprintf(w, "data: {\"type\":\"message_start\",\"session_id\":\"s1\",\"message_id\":\"m1\",\"ts\":\"2026-04-23T10:00:00Z\"}\r\n\r\n")
		fl.Flush()
		fmt.Fprintf(w, "data: {\"type\":\"message_end\",\"session_id\":\"s1\",\"message_id\":\"m1\",\"ts\":\"2026-04-23T10:00:01Z\"}\n\n")
		fl.Flush()
		// Hold the connection so the client has time to read both events.
		time.Sleep(100 * time.Millisecond)
	}))
	defer srv.Close()

	c := mustClient(t, srv.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	events := make(chan Event, 16)
	done := make(chan error, 1)
	go func() {
		done <- c.Stream(ctx, "s1", "", events)
	}()

	// Collect events until Stream returns.
	var collected []Event
	deadline := time.After(1500 * time.Millisecond)
loop:
	for {
		select {
		case ev := <-events:
			collected = append(collected, ev)
			if len(collected) >= 2 {
				break loop
			}
		case err := <-done:
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				t.Fatalf("stream err: %v", err)
			}
			break loop
		case <-deadline:
			t.Fatalf("timeout; got events=%v", collected)
		}
	}

	if len(collected) < 2 || collected[0].Type != "message_start" || collected[1].Type != "message_end" {
		t.Fatalf("event types: %v", collected)
	}
	for i, ev := range collected {
		if ev.Timestamp.IsZero() {
			t.Errorf("event[%d] Timestamp is zero", i)
		}
	}
}

// Comment lines, other fields, blank data and undecodable data are skipped; the stream goes on.
func TestSSE_SkipsUnusableLinesAndKeepsStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keepalive\n\n")
		fmt.Fprint(w, "event: ping\n")
		fmt.Fprint(w, "data: {this is not json}\n\n")
		fmt.Fprint(w, "data:\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_start\",\"session_id\":\"s1\",\"message_id\":\"m1\"}\n\n")
		fmt.Fprint(w, "data: [1,2,3]\n\n")
		fmt.Fprint(w, "data: {\"type\":\"message_end\",\"session_id\":\"s1\",\"message_id\":\"m1\"}\n\n")
	}))
	defer srv.Close()

	events := make(chan Event, 8)
	err := mustClient(t, srv.URL, "").Stream(context.Background(), "s1", "", events)
	close(events)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("Stream = %v, want io.EOF once the upstream closes", err)
	}
	var types []string
	for ev := range events {
		types = append(types, ev.Type)
	}
	if got := strings.Join(types, ","); got != "message_start,message_end" {
		t.Fatalf("delivered %q, want message_start,message_end", got)
	}
}

func TestSSE_NonOKStatusIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "data: {\"type\":\"message_start\"}\n\n")
	}))
	defer srv.Close()

	events := make(chan Event, 1)
	err := mustClient(t, srv.URL, "").Stream(context.Background(), "s1", "", events)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("Stream = %v, want an error naming the 401", err)
	}
	if len(events) != 0 {
		t.Fatal("an error response body must not be parsed as events")
	}
}
