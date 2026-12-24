package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestCodexBudgetHooks_OnFailureMatchesClaude_AC_1(t *testing.T) {
	for _, enforcement := range []string{"warn", "ask", "block"} {
		t.Run(enforcement, func(t *testing.T) {
			claude := BudgetHooks(budgetUsage(enforcement))
			codex := CodexBudgetHooks(budgetUsage(enforcement))
			if len(codex) == 0 {
				t.Fatal("expected codex budget hooks")
			}
			for ev := range codex {
				want := budgetEntry(claude, ev).OnFailure
				if got := budgetEntry(codex, ev).OnFailure; got != want {
					t.Errorf("%s OnFailure = %q, want %q as on Claude Code", ev, got, want)
				}
				if enforcement != "block" && want != "" {
					t.Errorf("%s OnFailure = %q under %s, want none", ev, want, enforcement)
				}
			}
		})
	}
}

func TestApply_CodexBudgetHooksGainOnFailureOnUpgrade_AC_1(t *testing.T) {
	dir := t.TempDir()
	inst := New(nil).WithUsage(budgetUsage("block"))
	old := CodexBudgetHooks(budgetUsage("block"))
	for _, ms := range old {
		ms[0].Hooks[0].OnFailure = ""
	}
	data, err := json.Marshal(map[string]domain.HooksConfig{"hooks": old})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(CodexHooksPath(dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(CodexHooksPath(dir), data, 0o644); err != nil {
		t.Fatal(err)
	}

	applyCodex(t, dir, inst)

	_, got := readCodexHooks(t, dir)
	for ev, want := range map[string]string{"PreToolUse": "block", "UserPromptSubmit": "block", "Stop": ""} {
		if e := budgetEntry(got, ev); e == nil || e.OnFailure != want {
			t.Errorf("%s entry = %+v, want OnFailure %q", ev, e, want)
		}
	}
}
