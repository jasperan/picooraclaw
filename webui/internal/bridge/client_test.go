package bridge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// mustClient builds a Client for tests, failing fast on an invalid base URL.
func mustClient(t *testing.T, baseURL, token string) *Client {
	t.Helper()
	c, err := NewClientChecked(baseURL, token)
	if err != nil {
		t.Fatalf("NewClientChecked(%q): %v", baseURL, err)
	}
	return c
}

func TestClient_PostChat(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat" || r.Method != "POST" {
			t.Errorf("unexpected: %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"message_id":"m_42"}`))
	}))
	defer srv.Close()

	c := mustClient(t, srv.URL, "")
	mid, err := c.PostChat(context.Background(), "s1", "hi", "")
	if err != nil {
		t.Fatal(err)
	}
	if mid != "m_42" {
		t.Fatalf("got message_id %q", mid)
	}
	if !strings.Contains(gotBody, `"text":"hi"`) {
		t.Fatalf("body: %s", gotBody)
	}
}

func TestClient_UpstreamTokenHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("missing auth header")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "m"})
	}))
	defer srv.Close()

	c := mustClient(t, srv.URL, "secret")
	_, _ = c.PostChat(context.Background(), "s", "t", "")
}

func TestClient_ListSessions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions" {
			t.Errorf("path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[{"id":"s1","title":"one","last_at":10}]`))
	}))
	defer srv.Close()
	c := mustClient(t, srv.URL, "")
	s, err := c.ListSessions(context.Background())
	if err != nil || len(s) != 1 || s[0].ID != "s1" {
		t.Fatalf("got %+v err=%v", s, err)
	}
}

func TestClient_SearchMemory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "go" {
			t.Errorf("q: %q", r.URL.Query().Get("q"))
		}
		if r.URL.Query().Get("limit") != "5" {
			t.Errorf("limit: %q", r.URL.Query().Get("limit"))
		}
		_, _ = w.Write([]byte(`[{"id":"m1","text":"likes go","score":0.9,"date":1}]`))
	}))
	defer srv.Close()
	c := mustClient(t, srv.URL, "")
	r, err := c.SearchMemory(context.Background(), "go", 5)
	if err != nil || len(r) != 1 || r[0].ID != "m1" {
		t.Fatalf("got %+v err=%v", r, err)
	}
}

func TestClient_ListSessions_ErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("internal server error"))
	}))
	defer srv.Close()
	c := mustClient(t, srv.URL, "")
	_, err := c.ListSessions(context.Background())
	if err == nil || !strings.Contains(err.Error(), "upstream 500") {
		t.Fatalf("expected upstream 500 error, got %v", err)
	}
}

func TestClient_SearchMemory_ErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("internal server error"))
	}))
	defer srv.Close()
	c := mustClient(t, srv.URL, "")
	_, err := c.SearchMemory(context.Background(), "go", 5)
	if err == nil || !strings.Contains(err.Error(), "upstream 500") {
		t.Fatalf("expected upstream 500 error, got %v", err)
	}
}

func TestNewClientCheckedRejectsInvalidBaseURL(t *testing.T) {
	_, err := NewClientChecked("://bad", "")
	if err == nil {
		t.Fatal("expected invalid URL error")
	}
}

// authHeaders drives every upstream call the client can make against a recording server and
// returns the Authorization header values each path received.
func authHeaders(t *testing.T, token string) map[string][]string {
	t.Helper()
	var mu sync.Mutex
	seen := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Values("Authorization")
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/chat":
			_, _ = w.Write([]byte(`{"message_id":"m"}`))
		case "/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()

	c := mustClient(t, srv.URL, token)
	ctx := context.Background()
	if _, err := c.PostChat(ctx, "s", "hi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SearchMemory(ctx, "go", 5); err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 1)
	_ = c.Stream(ctx, "s", "", events) // the empty stream ends with io.EOF
	mu.Lock()
	defer mu.Unlock()
	return seen
}

func TestClient_BearerTokenOnEveryUpstreamCall(t *testing.T) {
	seen := authHeaders(t, "tok")
	for _, path := range []string{"/v1/chat", "/v1/sessions", "/v1/memory", "/v1/events"} {
		if got := seen[path]; len(got) != 1 || got[0] != "Bearer tok" {
			t.Errorf("%s sent Authorization %q, want [Bearer tok]", path, got)
		}
	}
}

func TestClient_NoAuthorizationHeaderWithoutToken(t *testing.T) {
	seen := authHeaders(t, "")
	if len(seen) != 4 {
		t.Fatalf("expected 4 upstream paths, saw %v", seen)
	}
	for path, got := range seen {
		if len(got) != 0 {
			t.Errorf("%s sent Authorization %q with no token configured", path, got)
		}
	}
}
