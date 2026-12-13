package oracle

import (
	"testing"

	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/session"
	"github.com/jasperan/picooraclaw/pkg/state"
)

// These tests verify at compile time that Oracle stores implement the
// upstream storage interfaces they replace. If any method signature drifts
// after an upstream sync, the build fails here.

func TestSessionStore_ImplementsInterface(t *testing.T) {
	db, mock, _ := newMockDB(t)
	mock.ExpectQuery("SELECT session_key").
		WillReturnRows(mockEmptySessionRows())

	store := NewSessionStore(db, "test")
	var _ session.SessionStore = store
	var _ session.MetadataAwareSessionStore = store
}

func TestStateStore_ImplementsInterface(t *testing.T) {
	db, mock, _ := newMockDB(t)
	mock.ExpectQuery("SELECT state_key").
		WillReturnRows(mockEmptyStateRows())

	var _ state.Backend = NewStateStore(db, "test")
}

func TestMemoryStore_ImplementsInterface(t *testing.T) {
	db, _, _ := newMockDB(t)
	var _ agent.MemoryStoreInterface = NewMemoryStore(db, "test", nil)
}

func TestPromptStore_ImplementsPromptStoreInterface(t *testing.T) {
	db, _, _ := newMockDB(t)
	var _ agent.PromptStoreInterface = NewPromptStore(db, "test")
}
