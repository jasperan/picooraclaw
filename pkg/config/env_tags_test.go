package config

import (
	"encoding"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// jsonOnlyConfigBlocks are blocks that are configured in config.json only.
var jsonOnlyConfigBlocks = map[string]bool{
	"Config.Agents.Defaults.Routing": true,
	// Build metadata is injected at link time, not configured.
	"Config.Version":   true,
	"Config.BuildInfo": true,
}

var envNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*(\{\{\.Name\}\}[A-Z0-9_]*)?$`)

// isEnvLeaf reports whether a field is a value the environment loader (caarlos0/env) can set.
// Maps, structs, and slices of structs are JSON/YAML-only blocks; structs are walked instead.
func isEnvLeaf(t reflect.Type) bool {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Implements(reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()) {
		return true
	}
	switch t.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	case reflect.Slice:
		elem := t.Elem()
		for elem.Kind() == reflect.Ptr {
			elem = elem.Elem()
		}
		return elem.Kind() != reflect.Struct
	}
	return false
}

// Every setting is reachable from config.json; env-capable leaves carry an env tag whose effective
// name (including any parent envPrefix) uses PICO_ORACLE_* for the oracle section and PICOCLAW_*
// everywhere else.
func TestEveryConfigLeafIsEnvDriven(t *testing.T) {
	var walk func(path string, rt reflect.Type, prefix string)
	walk = func(path string, rt reflect.Type, prefix string) {
		for i := range rt.NumField() {
			f := rt.Field(i)
			if !f.IsExported() {
				continue
			}
			p := path + "." + f.Name
			if jsonOnlyConfigBlocks[p] {
				continue
			}
			ft := f.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && !isEnvLeaf(ft) {
				walk(p, ft, prefix+f.Tag.Get("envPrefix"))
				continue
			}
			if f.Tag.Get("json") == "" {
				t.Errorf("%s has no json tag", p)
			}
			if !isEnvLeaf(f.Type) {
				continue
			}
			env := f.Tag.Get("env")
			full := prefix + env
			wanted := "PICOCLAW_"
			if strings.HasPrefix(p, "Config.Oracle.") {
				wanted = "PICO_ORACLE_"
			}
			switch {
			case env == "":
				t.Errorf("%s has no env tag; settings must be overridable from the environment", p)
			case !envNamePattern.MatchString(full):
				t.Errorf("%s: env name %q must be UPPER_SNAKE_CASE", p, full)
			case !strings.HasPrefix(full, wanted):
				t.Errorf("%s: env name %q must start with %s", p, full, wanted)
			}
		}
	}
	walk("Config", reflect.TypeOf(Config{}), "")
}
