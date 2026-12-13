//go:build oracle_integration

package oraclelayer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/bus"
	"github.com/jasperan/picooraclaw/pkg/config"
	"github.com/jasperan/picooraclaw/pkg/providers"
)

// scriptedProvider calls the Oracle-backed remember tool once, then answers.
type scriptedProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *scriptedProvider) Chat(
	_ context.Context, _ []providers.Message, _ []providers.ToolDefinition, _ string, _ map[string]any,
) (*providers.LLMResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls == 1 {
		args := map[string]any{"text": "the upstream sync integration test passed", "importance": 0.8, "category": "fact"}
		raw, _ := json.Marshal(args)
		return &providers.LLMResponse{
			ToolCalls: []providers.ToolCall{{
				ID: "call_1", Type: "function", Name: "remember", Arguments: args,
				Function: &providers.FunctionCall{Name: "remember", Arguments: string(raw)},
			}},
			FinishReason: "tool_calls",
		}, nil
	}
	return &providers.LLMResponse{Content: "Stored in Oracle AI Database.", FinishReason: "stop"}, nil
}

func (p *scriptedProvider) GetDefaultModel() string { return "scripted" }

// fakeEmbeddings is an OpenAI-compatible /embeddings endpoint returning a
// deterministic 8-dim vector, so the test needs no ONNX model in the DB.
func fakeEmbeddings(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input any `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		inputs := []string{}
		switch v := req.Input.(type) {
		case string:
			inputs = append(inputs, v)
		case []any:
			for _, s := range v {
				inputs = append(inputs, fmt.Sprint(s))
			}
		}
		type item struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		}
		out := struct {
			Data []item `json:"data"`
		}{}
		for i, s := range inputs {
			h := fnv.New64a()
			_, _ = h.Write([]byte(s))
			seed := h.Sum64()
			vec := make([]float32, 8)
			for j := range vec {
				vec[j] = float32((seed>>(j*8))&0xff)/255 + 0.01
			}
			out.Data = append(out.Data, item{Embedding: vec, Index: i})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func countRows(t *testing.T, db *sql.DB, table, agentID string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE agent_id = :1", agentID).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestOracleLayerIntegration_AgentTurn runs a real agent turn with the Oracle
// layer installed and checks that every Oracle-backed surface was written:
// the remember tool (PICO_MEMORIES), the session store (PICO_SESSIONS), the
// transcript audit log (PICO_TRANSCRIPTS) and the episode recorder fed by the
// upstream runtime event bus (PICO_EPISODES).
func TestOracleLayerIntegration_AgentTurn(t *testing.T) {
	emb := fakeEmbeddings(t)
	defer emb.Close()

	port, _ := strconv.Atoi(envOr("PICO_ORACLE_PORT", "1521"))
	agentID := fmt.Sprintf("it_layer_%d", time.Now().UnixNano()%1_000_000_000)
	ora := config.DefaultOracleConfig()
	ora.Enabled = true
	ora.Host = envOr("PICO_ORACLE_HOST", "127.0.0.1")
	ora.Port = port
	ora.Service = envOr("PICO_ORACLE_SERVICE", "FREEPDB1")
	ora.User = envOr("PICO_ORACLE_USER", "picooraclaw")
	ora.Password = envOr("PICO_ORACLE_PASSWORD", "OraclePass123")
	ora.AgentID = agentID
	ora.EmbeddingProvider = "api"
	ora.EmbeddingAPIBase = emb.URL
	ora.EmbeddingAPIKey = "test"

	cfg := &config.Config{
		Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
			Workspace: t.TempDir(), ModelName: "scripted", MaxTokens: 4096, MaxToolIterations: 5,
		}},
		Oracle: ora,
	}

	layer, err := Install(cfg)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	defer layer.Close()
	db := layer.DB
	t.Cleanup(func() {
		for _, table := range []string{
			"PICO_MEMORIES", "PICO_SESSIONS", "PICO_SESSION_META", "PICO_TRANSCRIPTS", "PICO_EPISODES", "PICO_STATE",
		} {
			_, _ = db.Exec("DELETE FROM "+table+" WHERE agent_id = :1", agentID)
		}
	})

	msgBus := bus.NewMessageBus()
	defer msgBus.Close()
	al := agent.NewAgentLoop(cfg, msgBus, &scriptedProvider{})
	defer al.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	layer.AttachLoop(ctx, al)

	reply, err := al.ProcessDirect(ctx, "Please remember that the sync test passed.", "oracle-it")
	if err != nil {
		t.Fatalf("ProcessDirect: %v", err)
	}
	if reply != "Stored in Oracle AI Database." {
		t.Fatalf("reply = %q", reply)
	}

	var content string
	if err := db.QueryRow(
		"SELECT content FROM PICO_MEMORIES WHERE agent_id = :1 AND embedding IS NOT NULL", agentID,
	).Scan(&content); err != nil {
		t.Fatalf("memory row with embedding: %v", err)
	}
	if content != "the upstream sync integration test passed" {
		t.Fatalf("memory content = %q", content)
	}
	if n := countRows(t, db, "PICO_SESSIONS", agentID); n < 1 {
		t.Fatalf("PICO_SESSIONS rows = %d, want >= 1", n)
	}
	if n := countRows(t, db, "PICO_TRANSCRIPTS", agentID); n < 2 {
		t.Fatalf("PICO_TRANSCRIPTS rows = %d, want >= 2 (user + assistant)", n)
	}

	deadline := time.Now().Add(10 * time.Second)
	for countRows(t, db, "PICO_EPISODES", agentID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no episode recorded in PICO_EPISODES")
		}
		time.Sleep(200 * time.Millisecond)
	}
	var status, trajectory string
	if err := db.QueryRow(
		"SELECT status, trajectory FROM PICO_EPISODES WHERE agent_id = :1", agentID,
	).Scan(&status, &trajectory); err != nil {
		t.Fatalf("read episode: %v", err)
	}
	if status != "success" {
		t.Fatalf("episode status = %q, trajectory=%s", status, trajectory)
	}

	// Recall goes back through Oracle vector search.
	recs, err := layer.Memory.Recall("sync integration test", 5)
	if err != nil || len(recs) == 0 {
		t.Fatalf("Recall: %v (results %d)", err, len(recs))
	}
}
