package oracle

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jasperan/picooraclaw/pkg/logger"
	"github.com/jasperan/picooraclaw/pkg/providers"
	"github.com/jasperan/picooraclaw/pkg/session"
)

// sessionMeta is the structured scope + alias metadata upstream attaches to
// sessions (agent/channel/account partition), persisted in PICO_SESSION_META.
type sessionMeta struct {
	Scope   *session.SessionScope
	Aliases []string
}

// ensureSessionLocked returns the cached session for key, creating it.
// Caller must hold ss.mu for writing.
func (ss *SessionStore) ensureSessionLocked(key string) *OracleSession {
	s, ok := ss.sessions[key]
	if !ok {
		now := time.Now()
		s = &OracleSession{Key: key, Messages: []providers.Message{}, Created: now, Updated: now}
		ss.sessions[key] = s
	}
	return s
}

// ListSessions returns every known session key, sorted.
func (ss *SessionStore) ListSessions() []string {
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	keys := make([]string, 0, len(ss.sessions))
	for k := range ss.sessions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Close is a no-op: the store is shared by every agent instance and the
// underlying *sql.DB is owned by the ConnectionManager.
func (ss *SessionStore) Close() error { return nil }

// ResolveSessionKey maps an alias onto its canonical session key. Unknown
// keys are returned unchanged. Like the upstream JSONL store, an existing
// opaque key (no colon, slash or backslash) short-circuits, while legacy keys such as
// "telegram:42" resolve through recorded aliases even when a session row
// still exists under the old key.
func (ss *SessionStore) ResolveSessionKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return key
	}
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	if _, direct := ss.sessions[trimmed]; direct && !strings.ContainsAny(trimmed, ":/\\") {
		return trimmed
	}
	if canonical, ok := ss.aliases[trimmed]; ok && canonical != "" {
		return canonical
	}
	return key
}

// GetSessionScope returns the structured scope recorded for a session key or
// alias, or nil when none is recorded.
func (ss *SessionStore) GetSessionScope(key string) *session.SessionScope {
	key = ss.ResolveSessionKey(key)
	ss.mu.RLock()
	defer ss.mu.RUnlock()
	if m, ok := ss.meta[key]; ok {
		return session.CloneScope(m.Scope)
	}
	return nil
}

// EnsureSessionMetadata records scope and aliases for a canonical session and,
// when the canonical session is still empty, promotes the history of the
// first non-main alias that has content (mirrors upstream JSONL semantics).
func (ss *SessionStore) EnsureSessionMetadata(key string, scope *session.SessionScope, aliases []string) {
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	aliases = normalizeSessionAliases(key, aliases)

	ss.mu.Lock()
	m := &sessionMeta{Scope: session.CloneScope(scope), Aliases: aliases}
	ss.meta[key] = m
	for _, a := range aliases {
		ss.aliases[a] = key
	}
	promoted := ss.promoteAliasHistoryLocked(key, aliases)
	ss.mu.Unlock()

	if err := ss.saveMeta(key, m); err != nil {
		logger.WarnCF("oracle", "Failed to persist session metadata", map[string]any{"session": key, "error": err.Error()})
	}
	if promoted {
		if err := ss.Save(key); err != nil {
			logger.WarnCF("oracle", "Failed to persist promoted session history", map[string]any{"session": key, "error": err.Error()})
		}
	}
}

// promoteAliasHistoryLocked copies alias history into an empty canonical
// session. Caller must hold ss.mu for writing.
func (ss *SessionStore) promoteAliasHistoryLocked(key string, aliases []string) bool {
	if c, ok := ss.sessions[key]; ok && (len(c.Messages) > 0 || strings.TrimSpace(c.Summary) != "") {
		return false
	}
	for _, alias := range aliases {
		if isMainSessionAlias(alias) {
			continue
		}
		src, ok := ss.sessions[alias]
		if !ok || (len(src.Messages) == 0 && strings.TrimSpace(src.Summary) == "") {
			continue
		}
		dst := ss.ensureSessionLocked(key)
		dst.Messages = append([]providers.Message(nil), src.Messages...)
		if strings.TrimSpace(src.Summary) != "" {
			dst.Summary = src.Summary
		}
		dst.Updated = time.Now()
		return true
	}
	return false
}

func (ss *SessionStore) saveMeta(key string, m *sessionMeta) error {
	scopeJSON := ""
	if m.Scope != nil {
		data, err := json.Marshal(m.Scope)
		if err != nil {
			return fmt.Errorf("encode scope: %w", err)
		}
		scopeJSON = string(data)
	}
	aliasesJSON, err := json.Marshal(m.Aliases)
	if err != nil {
		return fmt.Errorf("encode aliases: %w", err)
	}
	_, err = ss.db.Exec(`
		MERGE INTO PICO_SESSION_META m
		USING (SELECT :1 AS session_key FROM DUAL) src
		ON (m.session_key = src.session_key)
		WHEN MATCHED THEN
			UPDATE SET scope = :2, aliases = :3, updated_at = CURRENT_TIMESTAMP
		WHEN NOT MATCHED THEN
			INSERT (session_key, agent_id, scope, aliases)
			VALUES (:4, :5, :6, :7)
	`, key, scopeJSON, string(aliasesJSON), key, ss.agentID, scopeJSON, string(aliasesJSON))
	return err
}

// loadMeta loads scope/alias metadata into the cache. Missing table (schema
// not yet migrated) is tolerated.
func (ss *SessionStore) loadMeta() {
	rows, err := ss.db.Query(
		"SELECT session_key, scope, aliases FROM PICO_SESSION_META WHERE agent_id = :1",
		ss.agentID,
	)
	if err != nil {
		logger.DebugCF("oracle", "Session metadata not loaded", map[string]any{"error": err.Error()})
		return
	}
	defer rows.Close()

	ss.mu.Lock()
	defer ss.mu.Unlock()
	for rows.Next() {
		var key string
		var scopeStr, aliasesStr sql.NullString
		if err := rows.Scan(&key, &scopeStr, &aliasesStr); err != nil {
			continue
		}
		m := &sessionMeta{}
		if scopeStr.Valid && scopeStr.String != "" {
			var sc session.SessionScope
			if json.Unmarshal([]byte(scopeStr.String), &sc) == nil {
				m.Scope = &sc
			}
		}
		if aliasesStr.Valid && aliasesStr.String != "" {
			_ = json.Unmarshal([]byte(aliasesStr.String), &m.Aliases)
		}
		ss.meta[key] = m
		for _, a := range m.Aliases {
			ss.aliases[a] = key
		}
	}
}

func normalizeSessionAliases(canonical string, aliases []string) []string {
	if len(aliases) == 0 {
		return nil
	}
	out := make([]string, 0, len(aliases))
	seen := make(map[string]struct{}, len(aliases))
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a == "" || a == canonical {
			continue
		}
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isMainSessionAlias reports whether alias is the shared main session
// ("agent:<id>:main" or its opaque sk_v1_ hash), whose history must never be
// promoted into a per-channel session.
func isMainSessionAlias(alias string) bool {
	if strings.HasPrefix(alias, "agent:") && strings.HasSuffix(alias, ":main") {
		if len(strings.SplitN(alias, ":", 4)) == 3 {
			return true
		}
	}
	if strings.HasPrefix(alias, "sk_v1_") {
		for _, agentID := range []string{"main", "Main", "MAIN"} {
			hash := sha256.Sum256([]byte("agent:" + agentID + ":main"))
			if "sk_v1_"+hex.EncodeToString(hash[:]) == alias {
				return true
			}
		}
	}
	return false
}
