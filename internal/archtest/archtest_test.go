// Package archtest holds the repo-wide architecture checks. It has no non-test code.
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	modulePath = "github.com/jasperan/picooraclaw-webui"
	websocket  = "nhooyr.io/websocket"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected the module root at %s: %v", root, err)
	}
	return root
}

// goFiles lists the module's Go sources, tests included. The frontend tree is not Go.
func goFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".audit", "web", "bin":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("found no Go files; is the walk looking in the right place?")
	}
	return files
}

// The bridge owns no domain data and stays dependency-light: the standard library, this module
// and nhooyr.io/websocket, with no SQL anywhere. Sessions and memory live in picooraclaw.
func TestImportsStayWithinStdlibModuleAndWebsocket(t *testing.T) {
	root := repoRoot(t)
	banned := map[string]string{
		"database/sql":        "the bridge persists nothing; sessions and memory belong to picooraclaw",
		"database/sql/driver": "the bridge persists nothing; sessions and memory belong to picooraclaw",
	}
	fset := token.NewFileSet()
	for _, file := range goFiles(t, root) {
		parsed, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		rel, _ := filepath.Rel(root, file)
		for _, imp := range parsed.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import %s", rel, imp.Path.Value)
			}
			if why, bad := banned[path]; bad {
				t.Errorf("%s imports %s: %s", rel, path, why)
				continue
			}
			stdlib := !strings.Contains(strings.SplitN(path, "/", 2)[0], ".")
			own := path == modulePath || strings.HasPrefix(path, modulePath+"/")
			ws := path == websocket || strings.HasPrefix(path, websocket+"/")
			if !stdlib && !own && !ws {
				t.Errorf("%s imports %s: only the standard library and %s are allowed", rel, path, websocket)
			}
		}
	}
}

func TestGoModRequiresOnlyWebsocket(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var required []string
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "//")
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
		case inBlock && fields[0] == ")":
			inBlock = false
		case inBlock:
			required = append(required, fields[0])
		case fields[0] == "require" && len(fields) >= 2 && fields[1] == "(":
			inBlock = true
		case fields[0] == "require" && len(fields) >= 2:
			required = append(required, fields[1])
		}
	}
	sort.Strings(required)
	if len(required) != 1 || required[0] != websocket {
		t.Fatalf("go.mod requires %v, want only %s", required, websocket)
	}
}
