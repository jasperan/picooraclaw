package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGate_NoPassword_OpenAccess(t *testing.T) {
	g := NewGate("", "secret")
	defer g.Stop()
	req, _ := http.NewRequest("GET", "/", nil)
	if !g.Authorized(req) {
		t.Fatal("no-password mode should always authorize")
	}
}

func TestGate_LoginAndCookieRoundTrip(t *testing.T) {
	g := NewGate("pw", "secret")
	defer g.Stop()

	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/login", strings.NewReader(`{"password":"pw"}`))
	g.HandleLogin(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("login should succeed, got %d", rr.Code)
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "pwac_session" {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}

	req2, _ := http.NewRequest("GET", "/", nil)
	for _, c := range cookies {
		req2.AddCookie(c)
	}
	if !g.Authorized(req2) {
		t.Fatal("cookie should authorize subsequent requests")
	}
}

func TestGate_WrongPasswordCooldown(t *testing.T) {
	g := NewGate("pw", "secret")
	defer g.Stop()
	for i := 0; i < 3; i++ {
		rr := httptest.NewRecorder()
		req, _ := http.NewRequest("POST", "/login", strings.NewReader(`{"password":"nope"}`))
		req.RemoteAddr = "1.2.3.4:1"
		g.HandleLogin(rr, req)
	}
	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/login", strings.NewReader(`{"password":"pw"}`))
	req.RemoteAddr = "1.2.3.4:1"
	g.HandleLogin(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected cooldown to block even correct password, got %d", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got != "30" {
		t.Fatalf("cooldown should set Retry-After: 30, got %q", got)
	}
}

func TestGate_ForgedCookieRejected(t *testing.T) {
	g := NewGate("pw", "secret")
	defer g.Stop()
	req, _ := http.NewRequest("GET", "/", nil)
	// Forge a cookie with a plausible expiry but wrong HMAC.
	req.AddCookie(&http.Cookie{Name: "pwac_session", Value: "9999999999.deadbeef"})
	if g.Authorized(req) {
		t.Fatal("forged cookie must not authorize")
	}
}

func TestGate_DifferentSecretsRejected(t *testing.T) {
	g1 := NewGate("pw", "secret1")
	defer g1.Stop()
	g2 := NewGate("pw", "secret2")
	defer g2.Stop()
	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("POST", "/login", strings.NewReader(`{"password":"pw"}`))
	g1.HandleLogin(rr, req)
	cookies := rr.Result().Cookies()

	req2, _ := http.NewRequest("GET", "/", nil)
	for _, c := range cookies {
		req2.AddCookie(c)
	}
	if g2.Authorized(req2) {
		t.Fatal("cookie signed by g1 must not validate with g2's secret")
	}
}

func TestClientIP_IgnoresXForwardedFor(t *testing.T) {
	req, _ := http.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:55555"
	req.Header.Set("X-Forwarded-For", "5.6.7.8, 10.0.0.1")
	if got := clientIP(req); got != "10.0.0.1" {
		t.Fatalf("client IP = %q, want the TCP peer 10.0.0.1", got)
	}
}

func TestHandleLogin_RotatingXFFDoesNotBypassCooldown(t *testing.T) {
	g := NewGate("pw", "secret")
	post := func(pw, xff string) int {
		r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"password":"`+pw+`"}`))
		r.RemoteAddr = "10.0.0.9:1234"
		r.Header.Set("X-Forwarded-For", xff)
		w := httptest.NewRecorder()
		g.HandleLogin(w, r)
		return w.Code
	}
	for i := 0; i < 3; i++ {
		if c := post("bad", fmt.Sprintf("198.51.100.%d", i)); c != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, c)
		}
	}
	if c := post("pw", "198.51.100.99"); c != http.StatusTooManyRequests {
		t.Fatalf("4th attempt with a fresh XFF = %d, want 429", c)
	}
}

func TestHandleLogin_OversizedBodyRejectedAndCounted(t *testing.T) {
	g := NewGate("pw", "secret")
	big := `{"password":"` + strings.Repeat("A", 1<<20) + `"}`
	r := httptest.NewRequest("POST", "/api/login", strings.NewReader(big))
	r.RemoteAddr = "10.0.0.9:1234"
	w := httptest.NewRecorder()
	g.HandleLogin(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("oversized body = %d, want 401", w.Code)
	}
	if n := len(g.attempts["10.0.0.9"]); n != 1 {
		t.Fatalf("recorded attempts = %d, want 1", n)
	}
}

func TestGate_SweepPrunesStaleEntries(t *testing.T) {
	g := NewGate("pw", "secret")
	defer g.Stop()

	g.mu.Lock()
	g.attempts["1.2.3.4"] = []time.Time{time.Now().Add(-2 * time.Minute)}
	g.mu.Unlock()

	g.sweep()

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, still := g.attempts["1.2.3.4"]; still {
		t.Fatal("expected stale entry to be swept")
	}
}
