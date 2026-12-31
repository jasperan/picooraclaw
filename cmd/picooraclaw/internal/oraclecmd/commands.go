package oraclecmd

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jasperan/picooraclaw/pkg/oraclelayer"

	oracledb "github.com/jasperan/picooraclaw/pkg/oracle"

	"github.com/google/uuid"

	"github.com/jasperan/picooraclaw/cmd/picooraclaw/internal"
	"github.com/jasperan/picooraclaw/pkg/agent"
	"github.com/jasperan/picooraclaw/pkg/config"
	"github.com/jasperan/picooraclaw/pkg/logger"
	"github.com/jasperan/picooraclaw/pkg/providers"
	"github.com/jasperan/picooraclaw/pkg/tools"
)

func setupOracleCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}

	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	fmt.Println("🔧 Setting up Oracle Database for picooraclaw...")

	// Connect
	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("✗ Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	fmt.Println("✓ Connected to Oracle Database")

	// Init schema
	if err := oracledb.InitSchema(conn.DB()); err != nil {
		fmt.Printf("✗ Schema initialization failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("✓ Schema initialized (8 base tables + migrations: episodes, code graph, skills)")

	// Set up embedding service
	var embSvc *oracledb.EmbeddingService
	if cfg.Oracle.EmbeddingProvider == "api" && cfg.Oracle.EmbeddingAPIKey != "" {
		embSvc = oracledb.NewAPIEmbeddingService(conn.DB(), cfg.Oracle.EmbeddingAPIBase, cfg.Oracle.EmbeddingAPIKey, cfg.Oracle.EmbeddingModel)
		fmt.Printf("✓ Using API embedding provider (model: %s)\n", cfg.Oracle.EmbeddingModel)
	} else {
		var embErr error
		embSvc, embErr = oracledb.NewEmbeddingService(conn.DB(), cfg.Oracle.ONNXModel)
		if embErr != nil {
			fmt.Printf("✗ Failed to create embedding service: %v\n", embErr)
			os.Exit(1)
		}
		loaded, err := embSvc.CheckONNXLoaded()
		if err != nil {
			fmt.Printf("⚠ Could not check ONNX model status: %v\n", err)
		}

		if loaded {
			fmt.Printf("✓ ONNX model '%s' already loaded\n", cfg.Oracle.ONNXModel)
		} else {
			fmt.Printf("Loading ONNX model '%s'...\n", cfg.Oracle.ONNXModel)

			onnxDir := "PICO_ONNX_DIR"
			onnxFile := "all_MiniLM_L12_v2.onnx"

			// Parse optional args
			args := cliArgs[2:]
			for i := 0; i < len(args); i++ {
				switch args[i] {
				case "--onnx-dir":
					if i+1 < len(args) {
						onnxDir = args[i+1]
						i++
					}
				case "--onnx-file":
					if i+1 < len(args) {
						onnxFile = args[i+1]
						i++
					}
				}
			}

			if err := embSvc.LoadONNXModel(onnxDir, onnxFile); err != nil {
				fmt.Printf("✗ ONNX model load failed: %v\n", err)
				fmt.Println("  You may need to manually load the ONNX model.")
				fmt.Println("  See: https://docs.oracle.com/en/database/oracle/oracle-database/23/vecse/")
			} else {
				fmt.Printf("✓ ONNX model '%s' loaded\n", cfg.Oracle.ONNXModel)
			}
		}
	}

	// Test embedding
	if embSvc.TestEmbedding() {
		fmt.Printf("✓ Embedding test passed (mode: %s)\n", embSvc.Mode())
	} else {
		fmt.Printf("⚠ Embedding test failed (mode: %s)\n", embSvc.Mode())
	}

	// Seed prompts from workspace
	promptStore := oracledb.NewPromptStore(conn.DB(), cfg.Oracle.AgentID)
	workspace := cfg.WorkspacePath()
	if err := promptStore.SeedFromWorkspace(workspace); err != nil {
		fmt.Printf("⚠ Prompt seeding warning: %v\n", err)
	} else {
		fmt.Println("✓ Prompts seeded from workspace")
	}

	// Optional JSON-Relational Duality views (Oracle 23ai+ showcase, Spec 09).
	if hasFlag(cliArgs[2:], "--duality") {
		if err := oracledb.CreateDualityViews(conn.DB()); err != nil {
			fmt.Printf("⚠ Duality views skipped (requires Oracle 23ai+): %v\n", err)
		} else {
			fmt.Println("✓ JSON-Relational Duality views created (PICO_MEMORIES_DOC, PICO_SESSIONS_DOC)")
		}
	}

	fmt.Println("\n🎉 Oracle setup complete! picooraclaw is ready to use Oracle AI Database.")
}

// hasFlag reports whether any argument in args equals flag (or --flag).
func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || a == "--"+flag {
			return true
		}
	}
	return false
}

// oracleStores bundles Oracle-backed stores exposed to gatewayCmd so downstream
// wiring (web channel adapters, etc.) can reach the memory store directly.
func oracleInspectCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}

	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	// Parse subcommand and flags
	filter := ""
	subFilter := "" // secondary positional arg (e.g. prompt name)
	searchQuery := ""
	limit := 20
	if len(cliArgs) > 2 {
		for i := 2; i < len(cliArgs); i++ {
			switch cliArgs[i] {
			case "--help", "-h":
				oracleInspectHelp()
				return
			case "--limit", "-n":
				if i+1 < len(cliArgs) {
					fmt.Sscanf(cliArgs[i+1], "%d", &limit)
					i++
				}
			case "--search", "-s":
				if i+1 < len(cliArgs) {
					searchQuery = cliArgs[i+1]
					i++
				}
			default:
				if !strings.HasPrefix(cliArgs[i], "-") {
					if filter == "" {
						filter = cliArgs[i]
					} else if subFilter == "" {
						subFilter = cliArgs[i]
					}
				}
			}
		}
	}

	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	db := conn.DB()

	switch filter {
	case "":
		inspectOverview(db, cfg.Oracle.AgentID)
	case "memories":
		inspectMemories(db, cfg.Oracle.AgentID, limit, searchQuery, &cfg.Oracle)
	case "analytics":
		inspectAnalytics(db, cfg.Oracle.AgentID, subFilter)
	case "sessions":
		inspectSessions(db, cfg.Oracle.AgentID, limit)
	case "transcripts":
		inspectTranscripts(db, cfg.Oracle.AgentID, limit)
	case "state":
		inspectState(db, cfg.Oracle.AgentID)
	case "notes":
		inspectDailyNotes(db, cfg.Oracle.AgentID, limit)
	case "prompts":
		inspectPrompts(db, cfg.Oracle.AgentID, subFilter)
	case "config":
		inspectConfig(db, cfg.Oracle.AgentID)
	case "meta":
		inspectMeta(db)
	default:
		fmt.Printf("Unknown table: %s\n", filter)
		oracleInspectHelp()
	}
}

func oracleInspectHelp() {
	fmt.Println("\nInspect data stored in Oracle Database")
	fmt.Println()
	fmt.Println("Usage: picooraclaw oracle-inspect [table] [options]")
	fmt.Println()
	fmt.Println("Tables:")
	fmt.Println("  (none)        Show overview with row counts for all tables")
	fmt.Println("  memories      Show stored memories with embeddings")
	fmt.Println("  analytics     Analytics over transcripts: activity, topics, tools, channels, sessions, week, digest")
	fmt.Println("  sessions      Show chat sessions")
	fmt.Println("  transcripts   Show conversation transcripts")
	fmt.Println("  state         Show key-value state entries")
	fmt.Println("  notes         Show daily notes")
	fmt.Println("  prompts [name]  Show system prompts (add name to view full content: IDENTITY, SOUL, AGENT, USER, TOOLS)")
	fmt.Println("  config        Show stored config entries")
	fmt.Println("  meta          Show schema metadata")
	fmt.Println()
	fmt.Println("Options:")
	fmt.Println("  -n, --limit <N>      Max rows to display (default: 20)")
	fmt.Println("  -s, --search <text>  Semantic search (memories only)")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  picooraclaw oracle-inspect                         # Overview dashboard")
	fmt.Println("  picooraclaw oracle-inspect memories                # List all memories")
	fmt.Println("  picooraclaw oracle-inspect memories -s \"Go lang\"   # Semantic search")
	fmt.Println("  picooraclaw oracle-inspect transcripts -n 50       # Last 50 transcript lines")
}

// inspectOverview shows row counts and a summary for all PICO_ tables.
// inspectAnalytics renders a named analytics report over transcripts/state.
func inspectAnalytics(db *sql.DB, agentID, topic string) {
	if topic == "" {
		topic = "week"
	}
	var report *oracledb.AnalyticsReport
	var err error
	switch topic {
	case "activity":
		report, err = oracledb.ActivityReport(db, agentID, 30)
	case "topics":
		report, err = oracledb.TopicReport(db, agentID, 30, 20)
	case "tools":
		report, err = oracledb.ToolReport(db, agentID)
	case "channels":
		report, err = oracledb.ChannelReport(db, agentID, 30)
	case "sessions":
		report, err = oracledb.SessionReport(db, agentID, 20)
	case "digest":
		report, err = oracledb.Digest(db, agentID, 7)
	case "week":
		report, err = oracledb.Digest(db, agentID, 7)
	default:
		fmt.Printf("Unknown analytics topic: %s\n", topic)
		fmt.Println("Topics: activity, topics, tools, channels, sessions, week, digest")
		return
	}
	if err != nil {
		fmt.Printf("Analytics failed: %v\n", err)
		return
	}
	fmt.Println()
	fmt.Println(report.Render())
}

// digestCmd generates a retrospective from transcripts, memories, and sessions.
func digestCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}

	days := 7
	noLLM := false
	for i := 2; i < len(cliArgs); i++ {
		switch cliArgs[i] {
		case "--day", "-d":
			days = 1
		case "--week", "-w":
			days = 7
		case "--no-llm":
			noLLM = true
		case "--since":
			if i+1 < len(cliArgs) {
				if n, err := strconv.Atoi(cliArgs[i+1]); err == nil && n > 0 {
					days = n
				}
				i++
			}
		}
	}

	var raw string
	if cfg.Oracle.Enabled {
		conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
		if err != nil {
			fmt.Printf("Connection failed: %v\n", err)
			os.Exit(1)
		}
		defer conn.Close()
		report, err := oracledb.Digest(conn.DB(), cfg.Oracle.AgentID, days)
		if err != nil {
			fmt.Printf("Digest failed: %v\n", err)
			os.Exit(1)
		}
		raw = report.Render()
	} else {
		raw = fileDigest(cfg.WorkspacePath())
	}

	fmt.Println(raw)
	if noLLM {
		return
	}

	// Optional LLM tightening pass (best-effort; never fails the command).
	provider, modelID, err := providers.CreateProvider(cfg)
	if err != nil {
		return
	}
	if modelID == "" {
		modelID = provider.GetDefaultModel()
	}
	resp, err := provider.Chat(context.Background(), []providers.Message{
		{Role: "system", Content: "You produce a tight 5-8 line retrospective. Write in markdown bullets."},
		{Role: "user", Content: "Raw data:\n" + raw},
	}, nil, modelID, nil)
	if err != nil {
		return
	}
	fmt.Println()
	fmt.Println("== LLM Tightened ==")
	fmt.Println(resp.Content)
}

// fileDigest is the Oracle-off fallback: reads memory dir + daily notes.
func fileDigest(workspace string) string {
	var sb strings.Builder
	ms := agent.NewMemoryStore(workspace)
	if lt := ms.ReadLongTerm(); lt != "" {
		sb.WriteString("== Long-term memory ==\n")
		sb.WriteString(lt + "\n")
	}
	if notes := ms.GetRecentDailyNotes(7); notes != "" {
		sb.WriteString("== Recent daily notes ==\n")
		sb.WriteString(notes + "\n")
	}
	if sb.Len() == 0 {
		return "(no data yet — chat with the agent first)"
	}
	return sb.String()
}

// reindexCmd recomputes embeddings for a table scope in batches.
func reindexCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}
	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	scope := "all"
	batch := 50
	force := false
	for i := 2; i < len(cliArgs); i++ {
		switch cliArgs[i] {
		case "--scope":
			if i+1 < len(cliArgs) {
				scope = cliArgs[i+1]
				i++
			}
		case "--batch":
			if i+1 < len(cliArgs) {
				if n, err := strconv.Atoi(cliArgs[i+1]); err == nil && n > 0 {
					batch = n
				}
				i++
			}
		case "--force":
			force = true
		}
	}

	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	db := conn.DB()

	var embSvc *oracledb.EmbeddingService
	if cfg.Oracle.EmbeddingProvider == "api" && cfg.Oracle.EmbeddingAPIKey != "" {
		embSvc = oracledb.NewAPIEmbeddingService(db, cfg.Oracle.EmbeddingAPIBase, cfg.Oracle.EmbeddingAPIKey, cfg.Oracle.EmbeddingModel)
	} else {
		embSvc, err = oracledb.NewEmbeddingService(db, cfg.Oracle.ONNXModel)
		if err != nil {
			fmt.Printf("Embedding service failed: %v\n", err)
			os.Exit(1)
		}
	}

	scopes := []string{scope}
	if scope == "all" {
		scopes = []string{"transcripts", "episodes", "code"}
	}
	for _, sc := range scopes {
		n, err := reindexScope(db, cfg.Oracle.AgentID, embSvc, sc, batch, force)
		if err != nil {
			fmt.Printf("reindex %s: %v\n", sc, err)
			continue
		}
		fmt.Printf("✓ reindexed %s: %d rows\n", sc, n)
	}
}

// reindexScope backfills embedding columns for one table scope.
func reindexScope(db *sql.DB, agentID string, embSvc *oracledb.EmbeddingService, scope string, batch int, force bool) (int, error) {
	var table, idCol, textCol, modelName string
	tsCol := "embedding_ts"
	hasTS := false
	switch scope {
	case "transcripts":
		table, idCol, textCol = "PICO_TRANSCRIPTS", "id", "content"
		hasTS = true
	case "episodes":
		table, idCol, textCol = "PICO_EPISODES", "episode_id", "goal"
	case "code":
		table, idCol, textCol = "PICO_CODE_NODES", "node_id", "summary"
	case "skills":
		// Skill embeddings are maintained by `skills find` (UpsertSkill); the
		// table has no description column to re-embed from.
		return 0, fmt.Errorf("scope 'skills' is maintained automatically; use `skills find` to refresh embeddings")
	default:
		return 0, fmt.Errorf("unknown scope %q", scope)
	}
	_ = table

	modelName = embSvc.ModelName()
	if modelName == "" {
		return 0, fmt.Errorf("ONNX model name unavailable")
	}

	cond := "embedding IS NULL"
	if force {
		cond = "1=1"
	}
	// Transcripts use a numeric identity id; others use VARCHAR2 keys.
	query := fmt.Sprintf(
		"SELECT %s, %s FROM %s WHERE %s AND %s IS NOT NULL FETCH FIRST 100000 ROWS ONLY",
		idCol, textCol, table, cond, textCol)
	rows, err := db.Query(query)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var ids []interface{}
	var texts []string
	for rows.Next() {
		var id interface{}
		var text sql.NullString
		if err := rows.Scan(&id, &text); err != nil || !text.Valid {
			continue
		}
		ids = append(ids, id)
		texts = append(texts, text.String)
	}

	updTS := ""
	if hasTS {
		updTS = ", " + tsCol + " = CURRENT_TIMESTAMP"
	}
	total := 0
	for i := 0; i < len(ids); i += batch {
		end := i + batch
		if end > len(ids) {
			end = len(ids)
		}
		for j := i; j < end; j++ {
			upd := fmt.Sprintf(
				"UPDATE %s SET embedding = VECTOR_EMBEDDING(%s USING :1 AS DATA)%s WHERE %s = :2",
				table, modelName, updTS, idCol)
			if _, err := db.Exec(upd, texts[j], ids[j]); err != nil {
				logger.WarnCF("reindex", "row update failed", map[string]interface{}{"error": err.Error()})
				continue
			}
			total++
		}
		fmt.Printf("  [%5d/%5d]\n", end, len(ids))
	}
	return total, nil
}

// consolidateCmd promotes successful episodes (older than a day, younger than
// 30 days) into long-term pattern memories and prunes noise. Deterministic and
// idempotent (promoted episodes are tracked in PICO_CONSOLIDATION).
func consolidateCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}
	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	db := conn.DB()
	agentID := cfg.Oracle.AgentID

	var embSvc *oracledb.EmbeddingService
	if cfg.Oracle.EmbeddingProvider == "api" && cfg.Oracle.EmbeddingAPIKey != "" {
		embSvc = oracledb.NewAPIEmbeddingService(db, cfg.Oracle.EmbeddingAPIBase, cfg.Oracle.EmbeddingAPIKey, cfg.Oracle.EmbeddingModel)
	} else if svc, err := oracledb.NewEmbeddingService(db, cfg.Oracle.ONNXModel); err == nil {
		embSvc = svc
	}

	episodes := oracledb.NewEpisodeStore(db, agentID, embSvc)
	memories := oracledb.NewMemoryStore(db, agentID, embSvc)

	candidates, err := episodes.ConsolidateCandidates(1, 30)
	if err != nil {
		fmt.Printf("Consolidate failed: %v\n", err)
		os.Exit(1)
	}
	already := episodes.AlreadyConsolidated()

	promoted := 0
	var promotedIDs []string
	for _, ep := range candidates {
		if already[ep.ID] {
			continue
		}
		steps := oraclelayer.SplitTrajectory(ep.Trajectory)
		pattern := fmt.Sprintf("Pattern: %s\nWhat worked: %s\nOutcome: %s",
			oraclelayer.TruncateStr(ep.Goal, 200), strings.Join(steps, "; "), oraclelayer.TruncateStr(ep.Outcome, 200))
		importance := 0.4 + 0.1*minFloat(5, float64(len(steps)))
		if _, err := memories.Remember(pattern, importance, "pattern"); err == nil {
			promotedIDs = append(promotedIDs, ep.ID)
			promoted++
		}
	}

	pruned, _ := episodes.Prune(90)
	if len(promotedIDs) > 0 || pruned > 0 {
		_ = episodes.MarkConsolidated(uuid.NewString()[:8], promotedIDs, promoted, pruned)
	}

	fmt.Printf("✓ Consolidation: %d episodes examined, %d promoted to memory, %d pruned\n",
		len(candidates), promoted, pruned)
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// indexCmd parses a repo into the code knowledge graph (Spec 03).
func indexCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}
	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	repo := ""
	for i := 2; i < len(cliArgs); i++ {
		switch cliArgs[i] {
		case "--repo":
			if i+1 < len(cliArgs) {
				repo = cliArgs[i+1]
				i++
			}
		default:
			if repo == "" && !strings.HasPrefix(cliArgs[i], "-") {
				repo = cliArgs[i]
			}
		}
	}

	// `picooraclaw index status` lists indexed repos.
	if repo == "status" {
		conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
		if err != nil {
			fmt.Printf("Connection failed: %v\n", err)
			os.Exit(1)
		}
		defer conn.Close()
		gs := oracledb.NewCodeGraphStore(conn.DB(), cfg.Oracle.AgentID, nil)
		repos, _ := gs.RepoList()
		fmt.Println("\nIndexed repos:")
		if len(repos) == 0 {
			fmt.Println("  (none — run `picooraclaw index <path>`)")
			return
		}
		for _, r := range repos {
			n, e, _ := gs.Stats(r)
			fmt.Printf("  ✓ %s  (%d nodes, %d edges)\n", r, n, e)
		}
		return
	}

	if repo == "" {
		repo = cfg.Oracle.CodeIndexRepo
	}
	if repo == "" {
		fmt.Println("Usage: picooraclaw index <path> [--force]")
		os.Exit(1)
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		fmt.Printf("Bad path: %v\n", err)
		os.Exit(1)
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		fmt.Printf("Not a directory: %s\n", abs)
		os.Exit(1)
	}

	fmt.Printf("🔎 Parsing %s...\n", abs)
	res, err := oracledb.ParseRepo(abs, oracledb.DefaultRepoIndexOptions())
	if err != nil {
		fmt.Printf("Parse failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  parsed %d nodes, %d edges\n", len(res.Nodes), len(res.Edges))
	if len(res.Nodes) == 0 {
		fmt.Println("  (no source files found — nothing to index)")
		return
	}

	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	var embSvc *oracledb.EmbeddingService
	if cfg.Oracle.EmbeddingProvider == "api" && cfg.Oracle.EmbeddingAPIKey != "" {
		embSvc = oracledb.NewAPIEmbeddingService(conn.DB(), cfg.Oracle.EmbeddingAPIBase, cfg.Oracle.EmbeddingAPIKey, cfg.Oracle.EmbeddingModel)
	} else if svc, err := oracledb.NewEmbeddingService(conn.DB(), cfg.Oracle.ONNXModel); err == nil {
		embSvc = svc
	}
	gs := oracledb.NewCodeGraphStore(conn.DB(), cfg.Oracle.AgentID, embSvc)

	n, err := gs.UpsertNodes(abs, res.Nodes)
	if err != nil {
		fmt.Printf("Node upsert failed: %v\n", err)
		os.Exit(1)
	}
	if len(res.Edges) > 0 {
		// Fill repo on edges before upsert.
		for i := range res.Edges {
			res.Edges[i].Repo = abs
		}
	}
	e, err := gs.UpsertEdges(abs, res.Edges)
	if err != nil {
		fmt.Printf("Edge upsert failed: %v\n", err)
		os.Exit(1)
	}

	if cfg.Oracle.CodeIndexRepo == "" {
		fmt.Println("\n💡 Set PICO_ORACLE_CODE_INDEX_REPO (or oracle.code_index_repo) to this path")
		fmt.Println("   so the agent can use code_search in conversations.")
	}
	fmt.Printf("✓ Indexed %s: %d nodes, %d edges\n", abs, n, e)
}

// codeSearchCmd is the CLI front-end for code graph queries.
func codeSearchCmd() {
	cfg, err := internal.LoadConfig()
	if err != nil {
		fmt.Printf("Error loading config: %v\n", err)
		os.Exit(1)
	}
	if !cfg.Oracle.Enabled {
		fmt.Println("Oracle is not enabled in config. Set oracle.enabled = true first.")
		os.Exit(1)
	}

	repo := cfg.Oracle.CodeIndexRepo
	var query, symbol, callersOf, whatCalls string
	limit := 8
	depth := 2
	for i := 2; i < len(cliArgs); i++ {
		switch cliArgs[i] {
		case "--repo":
			if i+1 < len(cliArgs) {
				repo = cliArgs[i+1]
				i++
			}
		case "--symbol":
			if i+1 < len(cliArgs) {
				symbol = cliArgs[i+1]
				i++
			}
		case "--callers-of":
			if i+1 < len(cliArgs) {
				callersOf = cliArgs[i+1]
				i++
			}
		case "--what-calls":
			if i+1 < len(cliArgs) {
				whatCalls = cliArgs[i+1]
				i++
			}
		case "--depth":
			if i+1 < len(cliArgs) {
				if n, err := strconv.Atoi(cliArgs[i+1]); err == nil {
					depth = n
				}
				i++
			}
		case "--limit":
			if i+1 < len(cliArgs) {
				if n, err := strconv.Atoi(cliArgs[i+1]); err == nil && n > 0 {
					limit = n
				}
				i++
			}
		default:
			if query == "" && !strings.HasPrefix(cliArgs[i], "-") {
				query = cliArgs[i]
			}
		}
	}
	if repo == "" {
		fmt.Println("No indexed repo configured. Run `picooraclaw index <path>` and set oracle.code_index_repo.")
		os.Exit(1)
	}

	conn, err := oracledb.NewConnectionManager(&cfg.Oracle)
	if err != nil {
		fmt.Printf("Connection failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	var embSvc *oracledb.EmbeddingService
	if cfg.Oracle.EmbeddingProvider == "api" && cfg.Oracle.EmbeddingAPIKey != "" {
		embSvc = oracledb.NewAPIEmbeddingService(conn.DB(), cfg.Oracle.EmbeddingAPIBase, cfg.Oracle.EmbeddingAPIKey, cfg.Oracle.EmbeddingModel)
	} else if svc, err := oracledb.NewEmbeddingService(conn.DB(), cfg.Oracle.ONNXModel); err == nil {
		embSvc = svc
	}
	gs := oracledb.NewCodeGraphStore(conn.DB(), cfg.Oracle.AgentID, embSvc)
	adapter := oraclelayer.NewCodeGraphAdapter(gs)
	tool := tools.NewCodeSearchTool(adapter, repo)

	toolResult := tool.Execute(context.Background(), map[string]interface{}{
		"query":       query,
		"symbol":      symbol,
		"callers_of":  callersOf,
		"what_calls":  whatCalls,
		"depth":       float64(depth),
		"max_results": float64(limit),
	})
	fmt.Println(toolResult.ForLLM)
}

func inspectOverview(db *sql.DB, agentID string) {
	fmt.Println()
	fmt.Println("=============================================================")
	fmt.Println("  PicoOraClaw Oracle AI Database Inspector")
	fmt.Println("=============================================================")
	fmt.Println()

	tables := []struct {
		name  string
		label string
	}{
		{"PICO_MEMORIES", "Memories"},
		{"PICO_SESSIONS", "Sessions"},
		{"PICO_TRANSCRIPTS", "Transcripts"},
		{"PICO_STATE", "State"},
		{"PICO_DAILY_NOTES", "Daily Notes"},
		{"PICO_PROMPTS", "Prompts"},
		{"PICO_CONFIG", "Config"},
		{"PICO_META", "Meta"},
	}

	fmt.Println("  Table                  Rows")
	fmt.Println("  ─────────────────────  ────")

	totalRows := 0
	for _, t := range tables {
		var count int
		err := db.QueryRow(fmt.Sprintf("SELECT COUNT(*) FROM %s", t.name)).Scan(&count)
		if err != nil {
			fmt.Printf("  %-23s  error: %v\n", t.label, err)
			continue
		}
		totalRows += count
		bar := strings.Repeat("█", min(count, 40))
		if count > 0 {
			fmt.Printf("  %-23s %4d  %s\n", t.label, count, bar)
		} else {
			fmt.Printf("  %-23s %4d  (empty)\n", t.label, count)
		}
	}

	fmt.Println("  ─────────────────────  ────")
	fmt.Printf("  %-23s %4d\n", "Total", totalRows)

	// Show latest memories
	fmt.Println()
	fmt.Println("  Recent Memories (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows, err := db.Query(`
		SELECT memory_id, content, importance, category,
		       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created
		FROM PICO_MEMORIES
		WHERE agent_id = :1
		ORDER BY created_at DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows.Close()
		hasRows := false
		for rows.Next() {
			hasRows = true
			var memID, created string
			var content, category sql.NullString
			var importance float64
			if err := rows.Scan(&memID, &content, &importance, &category, &created); err != nil {
				continue
			}
			text := "(empty)"
			if content.Valid {
				text = content.String
			}
			cat := ""
			if category.Valid && category.String != "" {
				cat = fmt.Sprintf(" [%s]", category.String)
			}
			fmt.Printf("  %s  %.1f%s  %s\n", created, importance, cat, text)
		}
		if !hasRows {
			fmt.Println("  (no memories stored yet)")
		}
	}

	// Show latest transcript entries
	fmt.Println()
	fmt.Println("  Recent Transcripts (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows2, err := db.Query(`
		SELECT role, content,
		       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created
		FROM PICO_TRANSCRIPTS
		WHERE agent_id = :1
		ORDER BY id DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows2.Close()
		hasRows := false
		for rows2.Next() {
			hasRows = true
			var role, created string
			var content sql.NullString
			if err := rows2.Scan(&role, &content, &created); err != nil {
				continue
			}
			text := "(empty)"
			if content.Valid {
				text = content.String
			}
			fmt.Printf("  %s  %-10s  %s\n", created, role, text)
		}
		if !hasRows {
			fmt.Println("  (no transcripts yet)")
		}
	}

	// Show latest sessions
	fmt.Println()
	fmt.Println("  Recent Sessions (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows3, err := db.Query(`
		SELECT session_key, summary,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_SESSIONS
		WHERE agent_id = :1
		ORDER BY updated_at DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows3.Close()
		hasRows := false
		for rows3.Next() {
			hasRows = true
			var sessionKey, updated string
			var summary sql.NullString
			if err := rows3.Scan(&sessionKey, &summary, &updated); err != nil {
				continue
			}
			sumText := "(no summary)"
			if summary.Valid && summary.String != "" {
				sumText = summary.String
			}
			fmt.Printf("  %s  %-30s  %s\n", updated, sessionKey, sumText)
		}
		if !hasRows {
			fmt.Println("  (no sessions yet)")
		}
	}

	// Show state entries (last 5 by updated_at)
	fmt.Println()
	fmt.Println("  Recent State Entries (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows4, err := db.Query(`
		SELECT state_key, state_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_STATE
		WHERE agent_id = :1
		ORDER BY updated_at DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows4.Close()
		hasRows := false
		for rows4.Next() {
			hasRows = true
			var key, updated string
			var value sql.NullString
			if err := rows4.Scan(&key, &value, &updated); err != nil {
				continue
			}
			val := "(null)"
			if value.Valid {
				val = value.String
			}
			fmt.Printf("  %s  %-25s = %s\n", updated, key, val)
		}
		if !hasRows {
			fmt.Println("  (no state entries yet)")
		}
	}

	// Show latest daily notes
	fmt.Println()
	fmt.Println("  Recent Daily Notes (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows5, err := db.Query(`
		SELECT TO_CHAR(note_date, 'YYYY-MM-DD') AS note_day, content,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_DAILY_NOTES
		WHERE agent_id = :1
		ORDER BY note_date DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows5.Close()
		hasRows := false
		for rows5.Next() {
			hasRows = true
			var noteDay, updated string
			var content sql.NullString
			if err := rows5.Scan(&noteDay, &content, &updated); err != nil {
				continue
			}
			text := "(empty)"
			if content.Valid {
				text = content.String
			}
			fmt.Printf("  %s  (updated %s)  %s\n", noteDay, updated, text)
		}
		if !hasRows {
			fmt.Println("  (no daily notes yet)")
		}
	}

	// Show prompts
	fmt.Println()
	fmt.Println("  System Prompts (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows6, err := db.Query(`
		SELECT prompt_name, DBMS_LOB.GETLENGTH(content) AS content_len,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_PROMPTS
		WHERE agent_id = :1
		ORDER BY updated_at DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows6.Close()
		hasRows := false
		for rows6.Next() {
			hasRows = true
			var name, updated string
			var contentLen sql.NullInt64
			if err := rows6.Scan(&name, &contentLen, &updated); err != nil {
				continue
			}
			size := int64(0)
			if contentLen.Valid {
				size = contentLen.Int64
			}
			fmt.Printf("  %s  %-25s  %d chars\n", updated, name, size)
		}
		if !hasRows {
			fmt.Println("  (no prompts stored yet)")
		}
	}

	// Show config entries
	fmt.Println()
	fmt.Println("  Config Entries (last 5):")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows7, err := db.Query(`
		SELECT config_key, config_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_CONFIG
		WHERE agent_id = :1
		ORDER BY updated_at DESC
		FETCH FIRST 5 ROWS ONLY`, agentID)
	if err == nil {
		defer rows7.Close()
		hasRows := false
		for rows7.Next() {
			hasRows = true
			var key, updated string
			var value sql.NullString
			if err := rows7.Scan(&key, &value, &updated); err != nil {
				continue
			}
			val := "(null)"
			if value.Valid {
				val = value.String
			}
			fmt.Printf("  %s  %-25s = %s\n", updated, key, val)
		}
		if !hasRows {
			fmt.Println("  (no config entries stored yet)")
		}
	}

	// Show meta
	fmt.Println()
	fmt.Println("  Schema Metadata:")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows8, err := db.Query(`
		SELECT meta_key, meta_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_META
		ORDER BY meta_key
		FETCH FIRST 5 ROWS ONLY`)
	if err == nil {
		defer rows8.Close()
		hasRows := false
		for rows8.Next() {
			hasRows = true
			var key, updated string
			var value sql.NullString
			if err := rows8.Scan(&key, &value, &updated); err != nil {
				continue
			}
			val := "(null)"
			if value.Valid {
				val = value.String
			}
			fmt.Printf("  %s  %-30s = %s\n", updated, key, val)
		}
		if !hasRows {
			fmt.Println("  (no metadata yet)")
		}
	}

	fmt.Println()
	fmt.Println("  Tip: Run 'picooraclaw oracle-inspect <table>' for details")
	fmt.Println("       Run 'picooraclaw oracle-inspect memories -s \"query\"' for semantic search")
	fmt.Println()
}

// inspectMemories shows detailed memory entries.
func inspectMemories(db *sql.DB, agentID string, limit int, searchQuery string, oracleCfg *config.OracleDBConfig) {
	fmt.Println()
	if searchQuery != "" {
		sqlQuery := fmt.Sprintf(`
			SELECT memory_id, content, importance, category,
			       ROUND(1 - VECTOR_DISTANCE(embedding,
			         VECTOR_EMBEDDING(%s USING :1 AS DATA), COSINE), 3) AS similarity,
			       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created,
			       access_count
			FROM PICO_MEMORIES
			WHERE agent_id = :2 AND embedding IS NOT NULL
			ORDER BY VECTOR_DISTANCE(embedding,
			  VECTOR_EMBEDDING(%s USING :3 AS DATA), COSINE) ASC
			FETCH FIRST :4 ROWS ONLY`,
			oracleCfg.ONNXModel, oracleCfg.ONNXModel)

		rows, err := db.Query(sqlQuery, searchQuery, agentID, searchQuery, limit)
		if err != nil {
			if oracledb.IsMissingModelError(err, oracleCfg.ONNXModel) {
				inspectMemoriesLexical(db, agentID, limit, searchQuery)
				return
			}
			fmt.Printf("  Semantic Search: \"%s\"\n", searchQuery)
			fmt.Println("  ─────────────────────────────────────────────────────────")
			fmt.Printf("  Search error: %v\n", err)
			return
		}
		defer rows.Close()
		fmt.Printf("  Semantic Search: \"%s\"\n", searchQuery)
		fmt.Println("  ─────────────────────────────────────────────────────────")

		hasRows := false
		for rows.Next() {
			hasRows = true
			var memID, created string
			var content, category sql.NullString
			var importance, similarity float64
			var accessCount int
			if err := rows.Scan(&memID, &content, &importance, &category, &similarity, &created, &accessCount); err != nil {
				continue
			}
			text := "(empty)"
			if content.Valid {
				text = content.String
			}
			cat := ""
			if category.Valid && category.String != "" {
				cat = category.String
			}
			pct := similarity * 100
			fmt.Printf("\n  [%5.1f%% match]  ID: %s\n", pct, memID)
			fmt.Printf("  Created: %s  Importance: %.1f  Category: %s  Accessed: %dx\n",
				created, importance, cat, accessCount)
			fmt.Printf("  Content: %s\n", text)
		}
		if !hasRows {
			fmt.Println("  No matching memories found.")
		}
	} else {
		fmt.Println("  All Memories")
		fmt.Println("  ─────────────────────────────────────────────────────────")

		rows, err := db.Query(`
			SELECT memory_id, content, importance, category,
			       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created,
			       access_count,
			       CASE WHEN embedding IS NOT NULL THEN 'yes' ELSE 'no' END AS has_vec
			FROM PICO_MEMORIES
			WHERE agent_id = :1
			ORDER BY created_at DESC
			FETCH FIRST :2 ROWS ONLY`, agentID, limit)
		if err != nil {
			fmt.Printf("  Query error: %v\n", err)
			return
		}
		defer rows.Close()

		hasRows := false
		for rows.Next() {
			hasRows = true
			var memID, created, hasVec string
			var content, category sql.NullString
			var importance float64
			var accessCount int
			if err := rows.Scan(&memID, &content, &importance, &category, &created, &accessCount, &hasVec); err != nil {
				continue
			}
			text := "(empty)"
			if content.Valid {
				text = content.String
			}
			cat := ""
			if category.Valid && category.String != "" {
				cat = category.String
			}
			fmt.Printf("\n  ID: %s  Vector: %s\n", memID, hasVec)
			fmt.Printf("  Created: %s  Importance: %.1f  Category: %s  Accessed: %dx\n",
				created, importance, cat, accessCount)
			fmt.Printf("  Content: %s\n", text)
		}
		if !hasRows {
			fmt.Println("  No memories stored yet.")
		}
	}
	fmt.Println()
}

// inspectMemoriesLexical lists memories matching query tokens when the ONNX
// embedding model is unavailable, so text-only databases can still search.
func inspectMemoriesLexical(db *sql.DB, agentID string, limit int, searchQuery string) {
	tokens := oracledb.LexicalTokens(searchQuery)
	if len(tokens) > 6 {
		tokens = tokens[:6]
	}
	fmt.Printf("  Keyword Search (embedding model unavailable): %q\n", searchQuery)
	fmt.Println("  ─────────────────────────────────────────────────────────")
	if len(tokens) == 0 {
		fmt.Println("  No matching memories found.")
		return
	}
	args := []interface{}{agentID}
	scores := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		b := len(args) + 1
		scores = append(scores, fmt.Sprintf("INSTR(LOWER(content), LOWER(:%d))", b))
		args = append(args, tok)
	}
	limitBind := len(args) + 1
	args = append(args, limit)
	sqlQuery := fmt.Sprintf(`
		WITH candidates AS (
			SELECT memory_id, content, importance, category, created_at, access_count
			FROM PICO_MEMORIES WHERE agent_id = :1
		)
		SELECT memory_id, content, importance, category,
		       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created,
		       access_count, score
		FROM (
			SELECT memory_id, content, importance, category, created_at, access_count,
			       (%s) AS score
			FROM candidates
		)
		WHERE score > 0 ORDER BY score DESC
		FETCH FIRST :%d ROWS ONLY`, strings.Join(scores, " + "), limitBind)
	rows, err := db.Query(sqlQuery, args...)
	if err != nil {
		fmt.Printf("  Search error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var memID, created string
		var content, category sql.NullString
		var importance float64
		var accessCount, score int
		if err := rows.Scan(&memID, &content, &importance, &category, &created, &accessCount, &score); err != nil {
			continue
		}
		text := "(empty)"
		if content.Valid {
			text = content.String
		}
		cat := ""
		if category.Valid && category.String != "" {
			cat = category.String
		}
		fmt.Printf("\n  [score %d]  ID: %s\n", score, memID)
		fmt.Printf("  Created: %s  Importance: %.1f  Category: %s  Accessed: %dx\n",
			created, importance, cat, accessCount)
		fmt.Printf("  Content: %s\n", text)
	}
	if !hasRows {
		fmt.Println("  No matching memories found.")
	}
}

// inspectSessions shows stored chat sessions.
func inspectSessions(db *sql.DB, agentID string, limit int) {
	fmt.Println()
	fmt.Println("  Chat Sessions")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT session_key, summary,
		       DBMS_LOB.GETLENGTH(messages) AS msg_len,
		       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI') AS created,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_SESSIONS
		WHERE agent_id = :1
		ORDER BY updated_at DESC
		FETCH FIRST :2 ROWS ONLY`, agentID, limit)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var sessionKey, created, updated string
		var summary sql.NullString
		var msgLen sql.NullInt64
		if err := rows.Scan(&sessionKey, &summary, &msgLen, &created, &updated); err != nil {
			continue
		}
		size := int64(0)
		if msgLen.Valid {
			size = msgLen.Int64
		}
		fmt.Printf("\n  Session: %s\n", sessionKey)
		fmt.Printf("  Created: %s  Updated: %s  Messages size: %d bytes\n", created, updated, size)
		if summary.Valid && summary.String != "" {
			fmt.Printf("  Summary: %s\n", summary.String)
		}
	}
	if !hasRows {
		fmt.Println("  No sessions stored yet.")
	}
	fmt.Println()
}

// inspectTranscripts shows conversation transcript entries.
func inspectTranscripts(db *sql.DB, agentID string, limit int) {
	fmt.Println()
	fmt.Println("  Conversation Transcripts")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT session_key, sequence_num, role, content,
		       TO_CHAR(created_at, 'YYYY-MM-DD HH24:MI:SS') AS created
		FROM PICO_TRANSCRIPTS
		WHERE agent_id = :1
		ORDER BY id DESC
		FETCH FIRST :2 ROWS ONLY`, agentID, limit)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var role, created string
		var sessionKey sql.NullString
		var seqNum sql.NullInt64
		var content sql.NullString
		if err := rows.Scan(&sessionKey, &seqNum, &role, &content, &created); err != nil {
			continue
		}
		sess := ""
		if sessionKey.Valid {
			sess = sessionKey.String
		}
		text := "(empty)"
		if content.Valid {
			text = content.String
		}
		seq := int64(0)
		if seqNum.Valid {
			seq = seqNum.Int64
		}
		fmt.Printf("  %s  #%d  %-10s  [%s]  %s\n", created, seq, role, sess, text)
	}
	if !hasRows {
		fmt.Println("  No transcripts yet.")
	}
	fmt.Println()
}

// inspectState shows key-value state entries.
func inspectState(db *sql.DB, agentID string) {
	fmt.Println()
	fmt.Println("  Agent State (Key-Value)")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT state_key, state_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_STATE
		WHERE agent_id = :1
		ORDER BY state_key`, agentID)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var key, updated string
		var value sql.NullString
		if err := rows.Scan(&key, &value, &updated); err != nil {
			continue
		}
		val := "(null)"
		if value.Valid {
			val = value.String
		}
		fmt.Printf("  %-30s = %-40s  (%s)\n", key, val, updated)
	}
	if !hasRows {
		fmt.Println("  No state entries yet.")
	}
	fmt.Println()
}

// inspectDailyNotes shows daily note entries.
func inspectDailyNotes(db *sql.DB, agentID string, limit int) {
	fmt.Println()
	fmt.Println("  Daily Notes")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT note_id, TO_CHAR(note_date, 'YYYY-MM-DD') AS note_day, content,
		       CASE WHEN embedding IS NOT NULL THEN 'yes' ELSE 'no' END AS has_vec,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_DAILY_NOTES
		WHERE agent_id = :1
		ORDER BY note_date DESC
		FETCH FIRST :2 ROWS ONLY`, agentID, limit)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var noteID, noteDay, hasVec, updated string
		var content sql.NullString
		if err := rows.Scan(&noteID, &noteDay, &content, &hasVec, &updated); err != nil {
			continue
		}
		text := "(empty)"
		if content.Valid {
			text = content.String
		}
		fmt.Printf("\n  Date: %s  ID: %s  Vector: %s  Updated: %s\n", noteDay, noteID, hasVec, updated)
		fmt.Printf("  Content: %s\n", text)
	}
	if !hasRows {
		fmt.Println("  No daily notes yet.")
	}
	fmt.Println()
}

// inspectPrompts shows system prompts stored in Oracle.
// If nameFilter is non-empty, prints full content of that prompt only.
// If nameFilter is empty, lists all prompts with their sizes.
func inspectPrompts(db *sql.DB, agentID string, nameFilter ...string) {
	fmt.Println()

	// Single prompt: show full content.
	if len(nameFilter) > 0 && nameFilter[0] != "" {
		name := nameFilter[0]
		fmt.Printf("  Prompt: %s\n", name)
		fmt.Println("  ─────────────────────────────────────────────────────────")
		var content sql.NullString
		var updated string
		err := db.QueryRow(`
			SELECT content, TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
			FROM PICO_PROMPTS
			WHERE agent_id = :1 AND UPPER(prompt_name) = UPPER(:2)`,
			agentID, name).Scan(&content, &updated)
		if err != nil {
			fmt.Printf("  Not found: %v\n", err)
			fmt.Println()
			return
		}
		fmt.Printf("  Updated: %s\n\n", updated)
		if content.Valid {
			fmt.Println(content.String)
		} else {
			fmt.Println("  (empty)")
		}
		fmt.Println()
		return
	}

	// List view: show all prompts with size.
	fmt.Println("  System Prompts")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	fmt.Println("  (use: oracle-inspect prompts <name>  to view full content)")
	fmt.Println()

	rows, err := db.Query(`
		SELECT prompt_name, DBMS_LOB.GETLENGTH(content) AS content_len,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_PROMPTS
		WHERE agent_id = :1
		ORDER BY prompt_name`, agentID)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var name, updated string
		var contentLen sql.NullInt64
		if err := rows.Scan(&name, &contentLen, &updated); err != nil {
			continue
		}
		size := int64(0)
		if contentLen.Valid {
			size = contentLen.Int64
		}
		fmt.Printf("  %-25s  %5d chars  (%s)\n", name, size, updated)
	}
	if !hasRows {
		fmt.Println("  No prompts stored yet.")
	}
	fmt.Println()
}

// inspectConfig shows runtime config stored in Oracle.
func inspectConfig(db *sql.DB, agentID string) {
	fmt.Println()
	fmt.Println("  Stored Config")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT config_key, config_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_CONFIG
		WHERE agent_id = :1
		ORDER BY config_key`, agentID)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var key, updated string
		var value sql.NullString
		if err := rows.Scan(&key, &value, &updated); err != nil {
			continue
		}
		val := "(null)"
		if value.Valid {
			val = value.String
		}
		fmt.Printf("  %-30s = %-40s  (%s)\n", key, val, updated)
	}
	if !hasRows {
		fmt.Println("  No config entries stored yet.")
	}
	fmt.Println()
}

// inspectMeta shows schema metadata.
func inspectMeta(db *sql.DB) {
	fmt.Println()
	fmt.Println("  Schema Metadata")
	fmt.Println("  ─────────────────────────────────────────────────────────")

	rows, err := db.Query(`
		SELECT meta_key, meta_value,
		       TO_CHAR(updated_at, 'YYYY-MM-DD HH24:MI') AS updated
		FROM PICO_META
		ORDER BY meta_key`)
	if err != nil {
		fmt.Printf("  Query error: %v\n", err)
		return
	}
	defer rows.Close()

	hasRows := false
	for rows.Next() {
		hasRows = true
		var key, updated string
		var value sql.NullString
		if err := rows.Scan(&key, &value, &updated); err != nil {
			continue
		}
		val := "(null)"
		if value.Valid {
			val = value.String
		}
		fmt.Printf("  %-30s = %-30s  (%s)\n", key, val, updated)
	}
	if !hasRows {
		fmt.Println("  No metadata entries yet.")
	}

	// Also show ONNX model info
	fmt.Println()
	fmt.Println("  ONNX Models")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows2, err := db.Query(`SELECT model_name, mining_function, algorithm FROM user_mining_models ORDER BY model_name`)
	if err == nil {
		defer rows2.Close()
		hasModels := false
		for rows2.Next() {
			hasModels = true
			var modelName, miningFunc, algo string
			if err := rows2.Scan(&modelName, &miningFunc, &algo); err != nil {
				continue
			}
			fmt.Printf("  %-25s  %-15s  %s\n", modelName, miningFunc, algo)
		}
		if !hasModels {
			fmt.Println("  No ONNX models loaded.")
		}
	}

	// Show vector indexes
	fmt.Println()
	fmt.Println("  Vector Indexes")
	fmt.Println("  ─────────────────────────────────────────────────────────")
	rows3, err := db.Query(`SELECT index_name, table_name FROM user_indexes WHERE index_name LIKE 'IDX_PICO_%VEC' ORDER BY index_name`)
	if err == nil {
		defer rows3.Close()
		hasIdx := false
		for rows3.Next() {
			hasIdx = true
			var idxName, tableName string
			if err := rows3.Scan(&idxName, &tableName); err != nil {
				continue
			}
			fmt.Printf("  %-30s  on %s\n", idxName, tableName)
		}
		if !hasIdx {
			fmt.Println("  No vector indexes found.")
		}
	}
	fmt.Println()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
