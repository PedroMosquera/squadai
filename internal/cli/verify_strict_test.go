package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
)

func isDrift(err error) bool {
	var app *exitcode.AppError
	return errors.As(err, &app) && app.Code == exitcode.Drift
}

func TestVerifyStrict_EntryKeptInTheReviewIsNoDrift(t *testing.T) {
	home, project := initProjectForSelection(t, "claude-code")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := RunInit([]string{"--methodology=tdd", "--force"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, ".mcp.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"context7":{"command":"mine"}}}`), 0644); err != nil {
		t.Fatal(err)
	}
	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	IsTTYHook = func() bool { return true }
	conflicts := 0
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			conflicts += len(e.Conflicts)
		}
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	if err := RunApply(nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if conflicts == 0 {
		t.Fatal("the review showed no conflict, so this test proves nothing")
	}
	if err := RunVerify([]string{"--strict"}, io.Discard); isDrift(err) {
		t.Errorf("the kept entry counts as drift: %v", err)
	}
}

func TestVerifyStrict_PassesOnceTheLastEntryOfAKeyLeftTheSetup(t *testing.T) {
	for name, drop := range map[string]func(cfg map[string]any){
		"plugins":  func(cfg map[string]any) { cfg["plugins"] = map[string]any{} },
		"servers":  func(cfg map[string]any) { cfg["mcp"] = map[string]any{} },
		"settings": func(cfg map[string]any) { object(cfg, "adapters", "claude-code")["settings"] = map[string]any{} },
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=context7", "--plugins=code-review")
			setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "1"}})
			mustRun(t, runApply, "--no-review")
			mustRun(t, runVerify, "--strict")
			before := treeOf(t, project)

			editProjectConfig(t, project, drop)
			mustRun(t, runApply, "--no-review")

			if after := treeOf(t, project); after[".claude/settings.json"] == before[".claude/settings.json"] && after[".mcp.json"] == before[".mcp.json"] {
				t.Fatal("apply took nothing out, so this test proves nothing")
			}
			mustRun(t, runVerify, "--strict")
			mustRun(t, runVerify, "--ci")
			var out bytes.Buffer
			if err := RunDoctor([]string{}, &out); strings.Contains(out.String(), "missing: ") {
				t.Errorf("doctor (%v) misses a key:\n%s", err, out.String())
			}
		})
	}
}
