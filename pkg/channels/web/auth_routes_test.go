package web

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"strconv"
	"testing"

	"github.com/jasperan/picooraclaw/pkg/bus"
	"github.com/jasperan/picooraclaw/pkg/config"
)

// registeredRoutes lists the path literals passed to mux.HandleFunc/Handle in server.go.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
			return true
		}
		if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if path, err := strconv.Unquote(lit.Value); err == nil {
				routes = append(routes, path)
			}
		}
		return true
	})
	if len(routes) == 0 {
		t.Fatal("found no registered routes in server.go; the scan is stale")
	}
	return routes
}

// With a token configured, the bearer check sits in front of every route the server registers.
func TestEveryRouteRequiresTheToken(t *testing.T) {
	const secret = "route-test-token"
	msgBus := bus.NewMessageBus()
	defer msgBus.Close()
	ch, err := NewChannel(config.WebSettings{Host: "127.0.0.1", Port: 0, Token: *config.NewSecureString(secret)}, msgBus)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ch.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer ch.Stop(ctx)

	for _, route := range registeredRoutes(t) {
		get := func(auth string) int {
			req, err := http.NewRequest(http.MethodGet, "http://"+ch.Addr()+route, nil)
			if err != nil {
				t.Fatal(err)
			}
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("GET %s: %v", route, err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		if got := get(""); got != http.StatusUnauthorized {
			t.Errorf("GET %s without a token: status %d, want 401", route, got)
		}
		if got := get("Bearer " + secret); got == http.StatusUnauthorized {
			t.Errorf("GET %s with the token: still 401", route)
		}
	}
}
