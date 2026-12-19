// Package archtest holds repository-wide architecture rules as tests, so a violation fails
// `make test` instead of living in prose. It has no non-test code.
package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/jasperan/picooraclaw"

// moduleRoot walks up from the test's working directory (its package dir) to go.mod.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the test directory")
		}
		dir = parent
	}
}

// libraryFiles returns the slash-separated, module-relative paths of every non-test Go file under
// pkg/ and internal/. cmd/ is the application entrypoint, not library code.
func libraryFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	for _, top := range []string{"pkg", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				files = append(files, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) == 0 {
		t.Fatal("found no library Go files; the walk is broken")
	}
	return files
}

func parseFile(t *testing.T, root, rel string, mode parser.Mode) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(rel)), nil, mode)
	if err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	return f
}

// Oracle stays behind pkg/oracle: the go-ora driver and Oracle store implementation may only
// live there. pkg/oraclelayer and cmd/picooraclaw wire it into the app, and the gateway's web
// adapters may read Oracle stores. Other library packages may use database/sql only for local
// SQLite stores (they must import the SQLite driver in their package).
func TestOracleStaysInsidePkgOracle(t *testing.T) {
	root := moduleRoot(t)
	files := libraryFiles(t, root)
	imports := make(map[string][]string, len(files))
	sqlitePackages := make(map[string]bool)
	for _, rel := range files {
		f := parseFile(t, root, rel, parser.ImportsOnly)
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import literal %s", rel, imp.Path.Value)
			}
			imports[rel] = append(imports[rel], path)
			if path == "modernc.org/sqlite" {
				sqlitePackages[filepath.ToSlash(filepath.Dir(rel))] = true
			}
		}
	}
	for _, rel := range files {
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if strings.HasPrefix(rel, "pkg/oracle/") || strings.HasPrefix(rel, "pkg/oraclelayer/") {
			continue
		}
		for _, path := range imports[rel] {
			switch {
			case strings.HasPrefix(path, "github.com/sijms/go-ora"):
				t.Errorf("%s imports %q: Oracle driver access belongs in pkg/oracle", rel, path)
			case path == modulePath+"/pkg/oracle" && rel != "pkg/gateway/channel_web.go":
				t.Errorf("%s imports %q: Oracle access belongs in pkg/oracle / pkg/oraclelayer, wired up from cmd/picooraclaw", rel, path)
			case path == "database/sql" && !sqlitePackages[pkg]:
				t.Errorf("%s imports %q outside pkg/oracle: only local SQLite stores may use database/sql", rel, path)
			}
		}
	}
}

// Startup bootstrap files where a fatal panic is the documented process behavior: duplicate
// init-time registration and the panic-log stderr redirect. All other library code returns errors.
var panicExemptFiles = map[string]bool{
	"pkg/agent/context_seahorse.go":             true,
	"pkg/agent/context_seahorse_unsupported.go": true,
	"pkg/logger/panic_unix.go":                  true,
	"pkg/logger/panic_win.go":                   true,
}

// Library code reports failures as errors; it never calls panic.
func TestLibraryCodeNeverPanics(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	for _, rel := range libraryFiles(t, root) {
		if panicExemptFiles[rel] {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(rel)), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "panic" {
					t.Errorf("%s: panic call; library code must return an error instead", fset.Position(call.Pos()))
				}
			}
			return true
		})
	}
}
