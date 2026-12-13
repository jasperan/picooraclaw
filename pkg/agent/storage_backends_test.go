package agent

import (
	"strings"
	"sync/atomic"
	"testing"
)

type fakeOracleMemory struct {
	content string
	rev     atomic.Uint64
}

func (m *fakeOracleMemory) ReadLongTerm() string                { return m.content }
func (m *fakeOracleMemory) WriteLongTerm(c string) error        { m.content = c; m.rev.Add(1); return nil }
func (m *fakeOracleMemory) ReadToday() string                   { return "" }
func (m *fakeOracleMemory) AppendToday(string) error            { return nil }
func (m *fakeOracleMemory) GetRecentDailyNotes(days int) string { return "" }
func (m *fakeOracleMemory) GetMemoryContext() string            { return m.content }
func (m *fakeOracleMemory) Revision() uint64                    { return m.rev.Load() }

type fakePromptStore map[string]string

func (p fakePromptStore) LoadBootstrapFiles() map[string]string { return p }

func TestStorageBackends_MemoryAndPromptsFeedSystemPrompt(t *testing.T) {
	mem := &fakeOracleMemory{content: "User likes Oracle AI Database."}
	SetStorageBackends(&StorageBackends{
		Memory:  mem,
		Prompts: fakePromptStore{"SOUL": "Be kind.", "IDENTITY": "I am PicoOraClaw."},
	})
	t.Cleanup(func() { SetStorageBackends(nil) })

	cb := NewContextBuilder(t.TempDir())
	prompt := cb.BuildSystemPromptWithCache()
	if !strings.Contains(prompt, "User likes Oracle AI Database.") {
		t.Fatalf("system prompt missing Oracle memory:\n%s", prompt)
	}
	idx, soul := strings.Index(prompt, "## IDENTITY"), strings.Index(prompt, "## SOUL")
	if idx < 0 || soul < 0 || soul > idx {
		t.Fatalf("bootstrap prompts missing or out of order (SOUL before IDENTITY):\n%s", prompt)
	}

	// An Oracle write must invalidate the cached prompt even though no
	// workspace file changed.
	_ = mem.WriteLongTerm("User now prefers vector search.")
	prompt = cb.BuildSystemPromptWithCache()
	if !strings.Contains(prompt, "User now prefers vector search.") {
		t.Fatalf("cached prompt not refreshed after Oracle write:\n%s", prompt)
	}
}

func TestStorageBackends_DefaultsToFileStores(t *testing.T) {
	SetStorageBackends(nil)
	cb := NewContextBuilder(t.TempDir())
	if _, ok := cb.GetMemoryStore().(*MemoryStore); !ok {
		t.Fatalf("memory store = %T, want *MemoryStore", cb.GetMemoryStore())
	}
	if resolvePromptStore() != nil {
		t.Fatal("prompt store should be nil without backends")
	}
}

type orderedPromptStore map[string]string

func (m orderedPromptStore) LoadBootstrapFiles() map[string]string { return m }

func TestLoadBootstrapFilesFromPromptStoreIsStable(t *testing.T) {
	cb := NewContextBuilder(t.TempDir())
	cb.SetPromptStore(orderedPromptStore{
		"IDENTITY": "i", "USER": "u", "SOUL": "s", "AGENT": "a", "ZETA": "z", "ALPHA": "x",
	})

	first := cb.LoadBootstrapFiles()
	for i := 0; i < 50; i++ {
		if got := cb.LoadBootstrapFiles(); got != first {
			t.Fatalf("bootstrap prompt changed between calls:\n%q\n%q", first, got)
		}
	}

	var order []string
	for _, line := range strings.Split(first, "\n") {
		if strings.HasPrefix(line, "## ") {
			order = append(order, strings.TrimPrefix(line, "## "))
		}
	}
	want := []string{"AGENT", "SOUL", "USER", "IDENTITY", "ALPHA", "ZETA"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", order, want)
	}
}
