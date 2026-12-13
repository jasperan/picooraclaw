package tools

import (
	"context"
	"strings"
	"testing"
)

// TestShellTool_RestrictBlocksCdChain: shell-level directory walks with
// slash-free paths must be blocked under restrict_to_workspace (PicoOraClaw
// hardening on top of upstream's "../" check).
func TestShellTool_RestrictBlocksCdChain(t *testing.T) {
	tool, err := NewExecTool(t.TempDir(), true)
	if err != nil {
		t.Fatalf("NewExecTool: %v", err)
	}
	for _, cmd := range []string{
		"cd .. && cd .. && cat passwd",
		"cd ..",
		"cd; cat config.json",
		"cd ~ && cat .picooraclaw",
		"cd $HOME && ls",
		"ls ..",
	} {
		res := tool.Execute(context.Background(), map[string]any{"action": "run", "command": cmd})
		if !res.IsError || !strings.Contains(res.ForLLM, "blocked") {
			t.Errorf("command %q should be blocked, got %q", cmd, res.ForLLM)
		}
	}
	res := tool.Execute(context.Background(), map[string]any{"action": "run", "command": "echo a..b && mkdir -p sub && cd sub"})
	if strings.Contains(res.ForLLM, "blocked") {
		t.Errorf("benign command blocked: %q", res.ForLLM)
	}
}

// TestCronTool_ExecInheritsRestrict: the cron exec tool must honour
// restrict_to_workspace.
func TestCronTool_ExecInheritsRestrict(t *testing.T) {
	ct, err := NewCronTool(nil, nil, nil, t.TempDir(), true, 0, nil)
	if err != nil {
		t.Fatalf("NewCronTool: %v", err)
	}
	if ct.execTool == nil || !ct.execTool.restrictToWorkspace {
		t.Fatal("cron exec tool ignored restrict_to_workspace=true")
	}
}
