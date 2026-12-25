package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestApply_DeclinedReview_ReportsWhatHappened(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	ReviewPromptHook = func([]domain.PreviewEntry, []AdapterSelection) (domain.ReviewDecision, error) {
		return domain.ReviewDecision{Confirmed: false}, nil
	}
	IsTTYHook = func() bool { return true }

	var out bytes.Buffer
	if err := RunApplyWithProgress(nil, &out, nil); !errors.Is(err, ErrApplyCanceled) {
		t.Errorf("RunApplyWithProgress returned %v; the TUI needs ErrApplyCanceled to tell a cancel from a success", err)
	}
	if err := RunApply(nil, &out); err != nil {
		t.Errorf("RunApply returned %v; declining the review is not a failure of the command", err)
	}
	if _, err := os.Stat(filepath.Join(project, "opencode.json")); !os.IsNotExist(err) {
		t.Errorf("a declined review wrote opencode.json (stat: %v)", err)
	}
}

func TestRunRemove_BackupHoldsTheSetupItDeletes(t *testing.T) {
	home, project := initProjectForSelection(t, "opencode")
	setup := filepath.Join(project, ".squadai", "project.json")
	want, err := os.ReadFile(setup)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("remove: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(setup); !os.IsNotExist(err) {
		t.Fatalf("precondition: remove must delete %s (stat: %v)", setup, err)
	}

	store := backup.NewStore(filepath.Join(home, ".squadai", "backups"))
	backups, err := store.List()
	if err != nil || len(backups) == 0 {
		t.Fatalf("no backup after remove: %v", err)
	}
	if err := store.Restore(backups[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(setup)
	if err != nil {
		t.Fatalf("restoring the backup did not bring the setup back: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Error("the restored setup differs from the deleted one")
	}
}
