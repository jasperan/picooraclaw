// PicoOraClaw - Oracle AI Database layer.
//
// Pluggable storage backends for the agent loop. cmd/picooraclaw installs
// Oracle-backed implementations here before the agent loop is built, so every
// AgentInstance (including ones rebuilt on config hot reload) persists its
// sessions, long-term memory and bootstrap prompts in Oracle AI Database
// instead of workspace files. When nothing is installed the upstream
// file/JSONL stores are used unchanged.

package agent

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/jasperan/picooraclaw/pkg/session"
	"github.com/jasperan/picooraclaw/pkg/tools"
)

// MemoryStoreInterface is the contract shared by the workspace MemoryStore
// and the Oracle-backed memory store.
type MemoryStoreInterface interface {
	ReadLongTerm() string
	WriteLongTerm(content string) error
	ReadToday() string
	AppendToday(content string) error
	GetRecentDailyNotes(days int) string
	GetMemoryContext() string
}

// PromptStoreInterface is an optional Oracle-backed source for bootstrap
// prompts (AGENT.md, SOUL.md, USER.md, IDENTITY.md, ...), keyed by file name.
type PromptStoreInterface interface {
	LoadBootstrapFiles() map[string]string
}

// revisioned is implemented by database-backed stores so the system prompt
// cache can notice writes that do not touch any workspace file.
type revisioned interface {
	Revision() uint64
}

// StorageBackends replaces the default file-based stores.
type StorageBackends struct {
	// Sessions is shared by every agent instance; session keys are already
	// agent-scoped. Its Close must not release shared resources.
	Sessions session.SessionStore
	// Memory feeds the "# Memory" section of the system prompt.
	Memory MemoryStoreInterface
	// Prompts overrides workspace bootstrap files when it returns any entry.
	Prompts PromptStoreInterface
	// Tools are registered on every agent instance at startup and after each
	// config reload (remember, recall, write_daily_note, brain, code_search).
	Tools []tools.Tool
}

var (
	storageBackendsMu sync.RWMutex
	storageBackends   *StorageBackends
)

// SetStorageBackends installs (or, with nil, removes) the storage backends
// used by agent instances created afterwards.
func SetStorageBackends(b *StorageBackends) {
	storageBackendsMu.Lock()
	defer storageBackendsMu.Unlock()
	storageBackends = b
}

func currentStorageBackends() *StorageBackends {
	storageBackendsMu.RLock()
	defer storageBackendsMu.RUnlock()
	return storageBackends
}

// resolveSessionStore returns the installed session backend, or the upstream
// JSONL store rooted at dir.
func resolveSessionStore(dir string) session.SessionStore {
	if b := currentStorageBackends(); b != nil && b.Sessions != nil {
		return b.Sessions
	}
	return initSessionStore(dir)
}

func resolveMemoryStore(workspace string) MemoryStoreInterface {
	if b := currentStorageBackends(); b != nil && b.Memory != nil {
		return b.Memory
	}
	return NewMemoryStore(workspace)
}

func resolvePromptStore() PromptStoreInterface {
	if b := currentStorageBackends(); b != nil {
		return b.Prompts
	}
	return nil
}

// registerStorageBackendTools registers backend-provided tools on every agent
// in the registry.
func registerStorageBackendTools(registry *AgentRegistry) {
	b := currentStorageBackends()
	if b == nil || len(b.Tools) == 0 || registry == nil {
		return
	}
	for _, agentID := range registry.ListAgentIDs() {
		agent, ok := registry.GetAgent(agentID)
		if !ok {
			continue
		}
		for _, tool := range b.Tools {
			if tool != nil {
				agent.Tools.Register(tool)
			}
		}
	}
}

// storeRevision sums the revisions of database-backed stores used by the
// context builder. Zero when only file stores are in use.
func (cb *ContextBuilder) storeRevision() uint64 {
	var rev uint64
	if r, ok := cb.memory.(revisioned); ok {
		rev += r.Revision()
	}
	if r, ok := cb.promptStore.(revisioned); ok {
		rev += r.Revision()
	}
	return rev
}

// SetMemoryStore replaces the memory store backing the system prompt.
func (cb *ContextBuilder) SetMemoryStore(store MemoryStoreInterface) {
	if store == nil {
		return
	}
	cb.memory = store
	cb.InvalidateCache()
}

// SetPromptStore installs an Oracle-backed bootstrap prompt source.
func (cb *ContextBuilder) SetPromptStore(store PromptStoreInterface) {
	cb.promptStore = store
	cb.InvalidateCache()
}

// GetMemoryStore returns the active memory store (file-based or Oracle-backed).
func (cb *ContextBuilder) GetMemoryStore() MemoryStoreInterface {
	return cb.memory
}

// loadStoredBootstrapFiles renders bootstrap prompts from the prompt store in
// a stable order so the cached system prompt is deterministic.
func (cb *ContextBuilder) loadStoredBootstrapFiles() string {
	if cb.promptStore == nil {
		return ""
	}
	prompts := cb.promptStore.LoadBootstrapFiles()
	if len(prompts) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, name := range bootstrapPromptOrder(prompts) {
		fmt.Fprintf(&sb, "## %s\n\n%s\n\n", name, prompts[name])
	}
	return sb.String()
}

// bootstrapPromptOrder returns prompt names in the same order as the
// workspace-file path of LoadBootstrapFiles (AGENT(S), SOUL, USER, IDENTITY),
// then any others alphabetically.
func bootstrapPromptOrder(prompts map[string]string) []string {
	rank := map[string]int{"AGENTS": 0, "AGENT": 1, "SOUL": 2, "USER": 3, "IDENTITY": 4}
	names := make([]string, 0, len(prompts))
	for name := range prompts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		ri, iok := rank[names[i]]
		rj, jok := rank[names[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		default:
			return names[i] < names[j]
		}
	})
	return names
}
