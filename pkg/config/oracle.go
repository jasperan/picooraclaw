// PicoOraClaw - Oracle AI Database layer.
//
// Oracle-specific configuration lives in its own file so upstream syncs only
// need to re-add the two Config fields (Oracle, Proactive) and their defaults.

package config

// OracleDBConfig configures Oracle AI Database as the storage and memory
// backend (sessions, state, long-term memory, transcripts, episodes, prompts,
// skills, code graph).
type OracleDBConfig struct {
	Enabled           bool   `json:"enabled"            env:"PICO_ORACLE_ENABLED"`
	Mode              string `json:"mode"               env:"PICO_ORACLE_MODE"` // "freepdb" or "adb"
	Host              string `json:"host"               env:"PICO_ORACLE_HOST"`
	Port              int    `json:"port"               env:"PICO_ORACLE_PORT"`
	Service           string `json:"service"            env:"PICO_ORACLE_SERVICE"`
	User              string `json:"user"               env:"PICO_ORACLE_USER"`
	Password          string `json:"password"           env:"PICO_ORACLE_PASSWORD"`
	DSN               string `json:"dsn"                env:"PICO_ORACLE_DSN"`         // ADB wallet-less TLS
	WalletPath        string `json:"wallet_path"        env:"PICO_ORACLE_WALLET_PATH"` // ADB mTLS
	PoolMaxOpen       int    `json:"pool_max_open"      env:"PICO_ORACLE_POOL_MAX_OPEN"`
	PoolMaxIdle       int    `json:"pool_max_idle"      env:"PICO_ORACLE_POOL_MAX_IDLE"`
	ONNXModel         string `json:"onnx_model"         env:"PICO_ORACLE_ONNX_MODEL"`
	AgentID           string `json:"agent_id"           env:"PICO_ORACLE_AGENT_ID"`
	EmbeddingProvider string `json:"embedding_provider" env:"PICO_ORACLE_EMBEDDING_PROVIDER"` // "onnx" (in-database) or "api" (external REST)
	EmbeddingAPIBase  string `json:"embedding_api_base" env:"PICO_ORACLE_EMBEDDING_API_BASE"`
	EmbeddingAPIKey   string `json:"embedding_api_key"  env:"PICO_ORACLE_EMBEDDING_API_KEY"`
	EmbeddingModel    string `json:"embedding_model"    env:"PICO_ORACLE_EMBEDDING_MODEL"`
	// CodeIndexRepo is the repository root indexed for code_search (Spec 03).
	// Empty disables the code graph tool.
	CodeIndexRepo string `json:"code_index_repo" env:"PICO_ORACLE_CODE_INDEX_REPO"`
	// LexicalMode overrides recall's lexical channel: "auto" (probe), "text",
	// "instr" (INSTR fallback), or "off".
	LexicalMode string `json:"lexical_mode" env:"PICO_ORACLE_LEXICAL_MODE"`
}

func (o *OracleDBConfig) IsADB() bool {
	return o.Mode == "adb"
}

func (o *OracleDBConfig) UsesWallet() bool {
	return o.IsADB() && o.WalletPath != ""
}

func (o *OracleDBConfig) UsesTLS() bool {
	return o.IsADB() && o.DSN != "" && !o.UsesWallet()
}

// ProactiveConfig controls built-in scheduled agent jobs (morning brief,
// end-of-day summary). Both are plain cron jobs, user-disablable and visible
// via `picooraclaw cron list`.
type ProactiveConfig struct {
	Enabled      bool   `json:"enabled"       env:"PICOCLAW_PROACTIVE_ENABLED"`
	BriefCron    string `json:"brief_cron"    env:"PICOCLAW_PROACTIVE_BRIEF_CRON"`    // default "0 8 * * *"
	EODCron      string `json:"eod_cron"      env:"PICOCLAW_PROACTIVE_EOD_CRON"`      // default "0 18 * * *"
	BriefChannel string `json:"brief_channel" env:"PICOCLAW_PROACTIVE_BRIEF_CHANNEL"` // "" = last used channel
}

// DefaultOracleConfig returns the Oracle defaults: a local Oracle AI Database
// 26ai Free container (FREEPDB1) with in-database ONNX embeddings.
func DefaultOracleConfig() OracleDBConfig {
	return OracleDBConfig{
		Enabled:           false,
		Mode:              "freepdb",
		Host:              "localhost",
		Port:              1521,
		Service:           "FREEPDB1",
		User:              "picooraclaw",
		PoolMaxOpen:       10,
		PoolMaxIdle:       2,
		ONNXModel:         "ALL_MINILM_L12_V2",
		AgentID:           "default",
		EmbeddingProvider: "api", // API mode only when an API key is set; otherwise in-database ONNX
		EmbeddingModel:    "embedding-3",
	}
}

// DefaultProactiveConfig returns the default proactive job schedule.
func DefaultProactiveConfig() ProactiveConfig {
	return ProactiveConfig{
		Enabled:   true,
		BriefCron: "0 8 * * *",
		EODCron:   "0 18 * * *",
	}
}
