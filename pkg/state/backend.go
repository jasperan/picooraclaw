// PicoOraClaw - Oracle AI Database layer.
//
// Pluggable state backend. cmd/picooraclaw registers an Oracle-backed factory
// (PICO_STATE table) before the gateway/agent start; every Manager created
// afterwards delegates to it instead of workspace/state/state.json.

package state

import (
	"sync"
	"time"
)

// Backend persists the last-active channel/chat state.
type Backend interface {
	SetLastChannel(channel string) error
	GetLastChannel() string
	SetLastChatID(chatID string) error
	GetLastChatID() string
	GetTimestamp() time.Time
}

// BackendFactory builds a Backend for a workspace.
type BackendFactory func(workspace string) Backend

var (
	backendFactoryMu sync.RWMutex
	backendFactory   BackendFactory
)

// SetBackendFactory installs (or, with nil, removes) the factory used by
// NewManager.
func SetBackendFactory(f BackendFactory) {
	backendFactoryMu.Lock()
	defer backendFactoryMu.Unlock()
	backendFactory = f
}

func currentBackend(workspace string) Backend {
	backendFactoryMu.RLock()
	f := backendFactory
	backendFactoryMu.RUnlock()
	if f == nil {
		return nil
	}
	return f(workspace)
}
