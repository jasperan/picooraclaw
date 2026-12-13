//go:build oracle_integration

package oracle

import (
	"testing"

	"github.com/jasperan/picooraclaw/pkg/session"
)

// TestOracleContainerIntegration_SessionMetadata covers the upstream
// MetadataAwareSessionStore contract on real Oracle: scope + aliases persist
// in PICO_SESSION_META, alias history is promoted into the canonical key, and
// a fresh store (process restart) resolves aliases from the database.
func TestOracleContainerIntegration_SessionMetadata(t *testing.T) {
	db := realOracleDB(t)
	ensureRealOracleSchema(t, db)
	agentID := uniqueIntegrationAgentID(t)
	cleanupIntegrationAgent(t, db, agentID)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM PICO_SESSION_META WHERE agent_id = :1", agentID) })

	ss := NewSessionStore(db, agentID)
	ss.AddMessage("telegram:42", "user", "hello from the legacy key")
	if err := ss.Save("telegram:42"); err != nil {
		t.Fatalf("save legacy session: %v", err)
	}

	canonical := "sk_v1_integration_" + agentID
	scope := &session.SessionScope{
		Version: 1, AgentID: "main", Channel: "telegram",
		Dimensions: []string{"chat"}, Values: map[string]string{"chat": "direct:42"},
	}
	ss.EnsureSessionMetadata(canonical, scope, []string{"telegram:42"})

	if got := ss.ResolveSessionKey("telegram:42"); got != canonical {
		t.Fatalf("ResolveSessionKey = %q, want %q", got, canonical)
	}
	if h := ss.GetHistory(canonical); len(h) != 1 || h[0].Content != "hello from the legacy key" {
		t.Fatalf("alias history not promoted: %+v", h)
	}

	reloaded := NewSessionStore(db, agentID)
	if got := reloaded.ResolveSessionKey("telegram:42"); got != canonical {
		t.Fatalf("after reload ResolveSessionKey = %q, want %q", got, canonical)
	}
	gotScope := reloaded.GetSessionScope(canonical)
	if gotScope == nil || gotScope.Channel != "telegram" || gotScope.Values["chat"] != "direct:42" {
		t.Fatalf("after reload scope = %+v", gotScope)
	}
	if h := reloaded.GetHistory("telegram:42"); len(h) != 1 {
		t.Fatalf("alias lookup after reload: %+v", h)
	}
}
