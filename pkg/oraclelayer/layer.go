// PicoOraClaw - Oracle AI Database layer.
//
// Package oraclelayer wires Oracle AI Database into the upstream runtime:
// it opens the connection pool, applies the idempotent schema/migrations,
// and installs Oracle-backed session, state, memory and prompt stores plus
// the Oracle-only tools (remember, recall, write_daily_note, brain,
// code_search) before the agent loop is built. Callers (gateway, CLI agent)
// only need Install -> NewAgentLoop -> AttachLoop -> Close.

package oraclelayer

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/config"
	"github.com/jasperan/picooraclaw/pkg/cron"
	"github.com/jasperan/picooraclaw/pkg/logger"
	oracledb "github.com/jasperan/picooraclaw/pkg/oracle"
	"github.com/jasperan/picooraclaw/pkg/state"
	"github.com/jasperan/picooraclaw/pkg/tools"
)

// Layer holds the live Oracle stores for one process.
type Layer struct {
	Conn        *oracledb.ConnectionManager
	DB          *sql.DB
	AgentID     string
	Embeddings  *oracledb.EmbeddingService
	Sessions    *oracledb.SessionStore
	State       *oracledb.StateStore
	Memory      *oracledb.MemoryStore
	Transcripts *oracledb.TranscriptStore
	Episodes    *oracledb.EpisodeStore
	Prompts     *oracledb.PromptStore

	recorder *agent.EpisodeRecorder
}

// NewEmbeddingService picks API embeddings when configured with a key and
// falls back to the in-database ONNX model otherwise.
func NewEmbeddingService(db *sql.DB, cfg *config.OracleDBConfig) (*oracledb.EmbeddingService, error) {
	if cfg.EmbeddingProvider == "api" && cfg.EmbeddingAPIKey != "" {
		logger.InfoC("oracle", "Using API-based embedding service")
		return oracledb.NewAPIEmbeddingService(db, cfg.EmbeddingAPIBase, cfg.EmbeddingAPIKey, cfg.EmbeddingModel), nil
	}
	svc, err := oracledb.NewEmbeddingService(db, cfg.ONNXModel)
	if err != nil {
		return nil, fmt.Errorf("failed to create embedding service: %w", err)
	}
	logger.InfoC("oracle", "Using in-database ONNX embedding service")
	return svc, nil
}

// Install connects to Oracle and installs the Oracle backends. It returns
// (nil, nil) when Oracle is disabled in config.
func Install(cfg *config.Config) (*Layer, error) {
	if cfg == nil || !cfg.Oracle.Enabled {
		return nil, nil
	}
	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		return nil, fmt.Errorf("Oracle connection failed: %w", err)
	}
	db := conn.DB()

	// Idempotent: creates missing tables and applies pending migrations so
	// upgrades (e.g. PICO_SESSION_META) need no manual setup-oracle run.
	if err := oracledb.InitSchema(db); err != nil {
		conn.Close()
		return nil, fmt.Errorf("Oracle schema init failed: %w", err)
	}

	embSvc, err := NewEmbeddingService(db, &cfg.Oracle)
	if err != nil {
		conn.Close()
		return nil, err
	}

	agentID := cfg.Oracle.AgentID
	l := &Layer{
		Conn:        conn,
		DB:          db,
		AgentID:     agentID,
		Embeddings:  embSvc,
		Sessions:    oracledb.NewSessionStore(db, agentID),
		State:       oracledb.NewStateStore(db, agentID),
		Memory:      oracledb.NewMemoryStore(db, agentID, embSvc),
		Transcripts: oracledb.NewTranscriptStore(db, agentID, embSvc),
		Episodes:    oracledb.NewEpisodeStore(db, agentID, embSvc),
		Prompts:     oracledb.NewPromptStore(db, agentID),
	}
	if cfg.Oracle.LexicalMode != "" {
		l.Memory.SetLexicalMode(cfg.Oracle.LexicalMode)
	}
	// Live transcript audit log (Spec 01): every session message is appended
	// to PICO_TRANSCRIPTS with an in-database embedding.
	l.Sessions.SetTranscriptRecorder(l.Transcripts)
	l.recorder = agent.NewEpisodeRecorder(&episodeSink{store: l.Episodes})

	oracleTools := []tools.Tool{
		tools.NewRememberTool(l.Memory),
		tools.NewWriteDailyNoteTool(l.Memory),
		tools.NewRecallTool(&recallAdapter{store: l.Memory, transcripts: l.Transcripts, episodes: l.Episodes}),
		tools.NewBrainTool(&brainAdapter{db: db, agentID: agentID}),
	}
	if cfg.Oracle.CodeIndexRepo != "" {
		codeGraph := oracledb.NewCodeGraphStore(db, agentID, embSvc)
		oracleTools = append(oracleTools,
			tools.NewCodeSearchTool(&codeGraphAdapter{store: codeGraph}, cfg.Oracle.CodeIndexRepo))
	}

	agent.SetStorageBackends(&agent.StorageBackends{
		Sessions: l.Sessions,
		Memory:   l.Memory,
		Prompts:  l.Prompts,
		Tools:    oracleTools,
	})
	stateStore := l.State
	state.SetBackendFactory(func(string) state.Backend { return stateStore })

	logger.InfoC("oracle", "Oracle AI Database stores installed (sessions, state, memory, prompts, transcripts, episodes)")
	return l, nil
}

// AttachLoop subscribes Oracle consumers (episodic memory) to the agent
// loop's runtime events. Safe on a nil Layer.
func (l *Layer) AttachLoop(ctx context.Context, al *agent.AgentLoop) {
	if l == nil || al == nil {
		return
	}
	if err := l.recorder.Subscribe(ctx, al.RuntimeEvents()); err != nil {
		logger.WarnCF("oracle", "Episode recorder not attached", map[string]any{"error": err.Error()})
	}
}

// Close uninstalls the backends and closes the pool. Safe on a nil Layer.
func (l *Layer) Close() error {
	if l == nil {
		return nil
	}
	_ = l.recorder.Close()
	agent.SetStorageBackends(nil)
	state.SetBackendFactory(nil)
	return l.Conn.Close()
}

// RegisterProactiveJobs adds the built-in morning brief and end-of-day
// summary cron jobs (Spec 06). Idempotent: existing jobs with the same name
// are left untouched. Works with or without Oracle.
func RegisterProactiveJobs(cronService *cron.CronService, cfg *config.Config, l *Layer) {
	if cronService == nil || cfg == nil || !cfg.Proactive.Enabled {
		return
	}
	existing := map[string]bool{}
	for _, j := range cronService.ListJobs(true) {
		existing[j.Name] = true
	}

	channel, chatID := cfg.Proactive.BriefChannel, ""
	if channel == "" && l != nil {
		channel = l.State.GetLastChannel()
		chatID = l.State.GetLastChatID()
	}

	jobs := []struct{ name, expr, prompt string }{
		{"morning_brief", cfg.Proactive.BriefCron, agent.MorningBriefPrompt},
		{"eod_summary", cfg.Proactive.EODCron, agent.EODSummaryPrompt},
	}
	for _, j := range jobs {
		if existing[j.name] || j.expr == "" {
			continue
		}
		if _, err := cronService.AddJob(j.name, cron.CronSchedule{Kind: "cron", Expr: j.expr},
			j.prompt, channel, chatID); err != nil {
			logger.WarnCF("proactive", "failed to register "+j.name, map[string]any{"error": err.Error()})
		}
	}
}
