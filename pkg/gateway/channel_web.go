// PicoOraClaw - wiring for the built-in web chat UI channel.

package gateway

import (
	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/channels/web"
	"github.com/jasperan/picooraclaw/pkg/logger"
	oracledb "github.com/jasperan/picooraclaw/pkg/oracle"
	"github.com/jasperan/picooraclaw/pkg/oraclelayer"
)

// wireWebChannel streams agent activity to web channels and, when the Oracle
// layer is active, backs the UI's memory search and dashboard with Oracle AI
// Database. Must run before channels start.
func wireWebChannel(al *agent.AgentLoop, layer *oraclelayer.Layer) {
	web.SetEventSource(al.RuntimeEvents())
	if layer == nil {
		web.SetBackends(nil, nil)
		return
	}
	web.SetBackends(
		&webMemoryAdapter{m: layer.Memory},
		&webStatusAdapter{layer: layer},
	)
}

// webMemoryAdapter serves /v1/memory from Oracle vector recall. Query errors
// yield an empty list rather than a 5xx.
type webMemoryAdapter struct {
	m *oracledb.MemoryStore
}

func (a *webMemoryAdapter) Search(q string, n int) []web.MemoryResult {
	if a == nil || a.m == nil {
		return nil
	}
	recs, err := a.m.Recall(q, n)
	if err != nil {
		logger.WarnCF("web", "memory search failed", map[string]any{"error": err.Error()})
		return nil
	}
	out := make([]web.MemoryResult, 0, len(recs))
	for _, r := range recs {
		out = append(out, web.MemoryResult{ID: r.MemoryID, Text: r.Text, Score: r.Score, Date: r.CreatedAt.Unix()})
	}
	return out
}

// webStatusAdapter serves /v1/status (row counts, schema version) from Oracle.
type webStatusAdapter struct {
	layer *oraclelayer.Layer
}

func (a *webStatusAdapter) Status() map[string]any {
	if a == nil || a.layer == nil || a.layer.DB == nil {
		return map[string]any{}
	}
	return oracledb.TableCounts(a.layer.DB, a.layer.AgentID)
}
