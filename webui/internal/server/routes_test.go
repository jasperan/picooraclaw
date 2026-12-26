package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/jasperan/picooraclaw-webui/internal/auth"
	"github.com/jasperan/picooraclaw-webui/internal/ws"
)

// The SPA fallback owns "/" and every unregistered path, but never an API or WebSocket route.
func TestMux_StaticNeverShadowsAPIOrWS(t *testing.T) {
	gate := auth.NewGate("pw", "secretXXXXXXXXXXXXXXXXXXXXXXXXXX")
	defer gate.Stop()
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	m := NewMux(Deps{Gate: gate, Client: mustClient(t, "http://upstream.invalid"), Hub: ws.NewHub(), Static: static})

	serve := func(method, path string) int {
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code
	}
	for _, route := range []struct{ method, path string }{
		{"POST", "/api/login"}, {"GET", "/api/sessions"}, {"GET", "/api/memory?q=go"}, {"GET", "/ws"},
	} {
		if got := serve(route.method, route.path); got == http.StatusTeapot {
			t.Errorf("%s %s fell through to the static handler", route.method, route.path)
		}
	}
	for _, path := range []string{"/", "/index.html", "/_app/immutable/entry.js", "/robots.txt"} {
		if got := serve("GET", path); got != http.StatusTeapot {
			t.Errorf("GET %s = %d, want the static handler (418)", path, got)
		}
	}
}

// Upstream failures reach the browser as 502 with the upstream's own body, not as a 500 or an
// empty reply.
func TestMux_UpstreamFailureIs502WithUpstreamBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "oracle pool exhausted", http.StatusInternalServerError)
	}))
	defer upstream.Close()
	gate := auth.NewGate("", "secretXXXXXXXXXXXXXXXXXXXXXXXXXX")
	defer gate.Stop()
	m := NewMux(Deps{Gate: gate, Client: mustClient(t, upstream.URL), Hub: ws.NewHub(), Static: http.NotFoundHandler()})

	for _, path := range []string{"/api/sessions", "/api/memory?q=go"} {
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != http.StatusBadGateway {
			t.Errorf("GET %s = %d, want 502", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "oracle pool exhausted") {
			t.Errorf("GET %s body %q does not carry the upstream body", path, rec.Body.String())
		}
	}
}

// With a password configured, the WebSocket upgrade needs a valid session cookie.
func TestWS_UpgradeRequiresSessionCookieWhenPasswordSet(t *testing.T) {
	gate := auth.NewGate("pw", "secretXXXXXXXXXXXXXXXXXXXXXXXXXX")
	defer gate.Stop()
	srv := httptest.NewServer(NewMux(Deps{
		Gate: gate, Client: mustClient(t, "http://upstream.invalid"), Hub: ws.NewHub(), Static: http.NotFoundHandler(),
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if _, resp, err := websocket.Dial(ctx, wsURL, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("dial without a cookie: err=%v resp=%v, want a 401 refusal", err, resp)
	}

	login, err := http.Post(srv.URL+"/api/login", "application/json", strings.NewReader(`{"password":"pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	hdr := http.Header{}
	for _, c := range login.Cookies() {
		hdr.Add("Cookie", (&http.Cookie{Name: c.Name, Value: c.Value}).String())
	}
	c, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("dial with the session cookie: %v", err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
}

// A page on another site must not be able to open the socket with the visitor's cookie.
func TestWS_RejectsCrossSiteOrigin(t *testing.T) {
	gate := auth.NewGate("", "secretXXXXXXXXXXXXXXXXXXXXXXXXXX")
	defer gate.Stop()
	srv := httptest.NewServer(NewMux(Deps{
		Gate: gate, Client: mustClient(t, "http://upstream.invalid"), Hub: ws.NewHub(), Static: http.NotFoundHandler(),
	}))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	}
	if _, resp, err := dial("https://evil.example"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site origin: err=%v resp=%v, want a 403 refusal", err, resp)
	}
	c, _, err := dial(srv.URL)
	if err != nil {
		t.Fatalf("same-origin dial refused: %v", err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "")
}
