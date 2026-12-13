package config

import (
	"os"
	"path/filepath"
	"testing"
)

// Pre-sync PicoOraClaw configs are version-0 files with top-level "oracle"
// and "proactive" blocks and a legacy "channels.web" entry. They must keep
// loading after the upstream schema migrations.
func TestLoadConfig_MigratesLegacyForkConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := []byte(`{
  "agents": {"defaults": {"workspace": "/tmp/ws", "model": "gpt-4o", "restrict_to_workspace": true}},
  "providers": {"openai": {"api_key": "oci-genai", "api_base": "http://localhost:9999/v1"}},
  "channels": {
    "web": {"enabled": true, "host": "127.0.0.1", "port": 8091, "token": "tok"},
    "telegram": {"enabled": false}
  },
  "oracle": {"enabled": true, "host": "db.internal", "port": 1522, "agent_id": "a1"},
  "proactive": {"enabled": false, "brief_cron": "0 7 * * *"}
}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.Oracle.Enabled || cfg.Oracle.Host != "db.internal" || cfg.Oracle.Port != 1522 || cfg.Oracle.AgentID != "a1" {
		t.Fatalf("oracle block not preserved: %+v", cfg.Oracle)
	}
	if cfg.Oracle.Service != "FREEPDB1" {
		t.Fatalf("oracle defaults lost: service=%q", cfg.Oracle.Service)
	}
	if cfg.Proactive.Enabled || cfg.Proactive.BriefCron != "0 7 * * *" {
		t.Fatalf("proactive block not preserved: %+v", cfg.Proactive)
	}
	web := cfg.Channels.Get(ChannelWeb)
	if web == nil || !web.Enabled {
		t.Fatalf("web channel not migrated: %+v", web)
	}
	decoded, err := web.GetDecoded()
	if err != nil {
		t.Fatal(err)
	}
	s, ok := decoded.(*WebSettings)
	if !ok || s.Host != "127.0.0.1" || s.Port != 8091 || s.Token.String() != "tok" {
		t.Fatalf("web settings = %+v", decoded)
	}
}
