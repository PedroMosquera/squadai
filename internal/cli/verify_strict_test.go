package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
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
