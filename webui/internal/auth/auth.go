package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Gate struct {
	password string
	secret   []byte

	mu       sync.Mutex
	attempts map[string][]time.Time
	done     chan struct{}
	once     sync.Once
}

func NewGate(password, secret string) *Gate {
	g := &Gate{
		password: password,
		secret:   []byte(secret),
		attempts: make(map[string][]time.Time),
		done:     make(chan struct{}),
	}
	go g.sweepLoop()
	return g
}

// Stop halts the background cooldown sweeper. Idempotent.
func (g *Gate) Stop() {
	g.once.Do(func() { close(g.done) })
}

func (g *Gate) sweepLoop() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-g.done:
			return
		case <-ticker.C:
			g.sweep()
		}
	}
}

// sweep prunes every IP's stale attempts and GCs IPs that have gone idle.
func (g *Gate) sweep() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for ip := range g.attempts {
		if len(g.pruneLocked(ip)) == 0 {
			delete(g.attempts, ip)
		}
	}
}

// pruneLocked drops attempts older than the 30s window for ip and stores the
// survivors back. Callers must hold g.mu.
func (g *Gate) pruneLocked(ip string) []time.Time {
	cutoff := time.Now().Add(-30 * time.Second)
	ts := g.attempts[ip]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	g.attempts[ip] = kept
	return kept
}

// Authorized returns true iff the request is permitted.
// Open access when no password is set.
func (g *Gate) Authorized(r *http.Request) bool {
	if g.password == "" {
		return true
	}
	c, err := r.Cookie("pwac_session")
	if err != nil {
		return false
	}
	return g.verify(c.Value)
}

// HandleLogin processes POST /api/login, setting the session cookie on success.
// On cooldown it returns 429 with a Retry-After header; on a bad password, 401.
func (g *Gate) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if g.password == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ip := clientIP(r)
	if g.cooldown(ip) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "too many attempts, try again later", http.StatusTooManyRequests)
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	// A login body is a few dozen bytes; cap it so an unauthenticated client cannot make
	// the decoder buffer an arbitrarily large password string. Oversized input decodes to
	// an error, leaves the password empty and is counted as a failed attempt.
	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Password != g.password {
		g.recordAttempt(ip)
		http.Error(w, "invalid password", http.StatusUnauthorized)
		return
	}
	g.clearAttempts(ip)

	expires := time.Now().Add(30 * 24 * time.Hour)
	val := g.sign(strconv.FormatInt(expires.Unix(), 10))
	http.SetCookie(w, &http.Cookie{
		Name: "pwac_session", Value: val, Path: "/",
		Expires: expires, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gate) sign(payload string) string {
	mac := hmac.New(sha256.New, g.secret)
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (g *Gate) verify(v string) bool {
	parts := strings.SplitN(v, ".", 2)
	if len(parts) != 2 {
		return false
	}
	mac := hmac.New(sha256.New, g.secret)
	mac.Write([]byte(parts[0]))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false
	}
	return time.Now().Unix() < exp
}

func (g *Gate) cooldown(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pruneLocked(ip)) >= 3
}

func (g *Gate) recordAttempt(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.attempts[ip] = append(g.attempts[ip], time.Now())
}

func (g *Gate) clearAttempts(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.attempts, ip)
}

// maxLoginBody bounds the unauthenticated POST /api/login request body.
const maxLoginBody = 1 << 10

// clientIP is the throttle identity: the TCP peer. X-Forwarded-For is client-controlled
// on a directly published listener, so honouring it lets a caller rotate or pick its own
// cooldown bucket.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
