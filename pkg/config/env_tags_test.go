package config

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// jsonOnlyConfigBlocks are optional pointer blocks that are configured in config.json only.
var jsonOnlyConfigBlocks = map[string]bool{
	"Config.Agents.Defaults.Routing": true,
}

var envNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*(\{\{\.Name\}\}[A-Z0-9_]*)?$`)

// Every setting is reachable from config.json and from the environment: each leaf field carries a
// json and an env tag, with PICO_ORACLE_* for the oracle section and PICOCLAW_* everywhere else.
func TestEveryConfigLeafIsEnvDriven(t *testing.T) {
	var walk func(path string, rt reflect.Type)
	walk = func(path string, rt reflect.Type) {
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if !f.IsExported() {
				continue
			}
			p := path + "." + f.Name
			if jsonOnlyConfigBlocks[p] {
				continue
			}
			if f.Type.Kind() == reflect.Struct {
				walk(p, f.Type)
				continue
			}
			if f.Tag.Get("json") == "" {
				t.Errorf("%s has no json tag", p)
			}
			env := f.Tag.Get("env")
			prefix := "PICOCLAW_"
			if strings.HasPrefix(p, "Config.Oracle.") {
				prefix = "PICO_ORACLE_"
			}
			switch {
			case env == "":
				t.Errorf("%s has no env tag; settings must be overridable from the environment", p)
			case !envNamePattern.MatchString(env):
				t.Errorf("%s: env name %q must be UPPER_SNAKE_CASE", p, env)
			case !strings.HasPrefix(env, prefix):
				t.Errorf("%s: env name %q must start with %s", p, env, prefix)
			}
		}
	}
	walk("Config", reflect.TypeOf(Config{}))
}
