package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/components/copilot"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// cancelAfter is a sink that cancels once the given number of steps is done.
type cancelAfter struct {
	steps  int
	cancel context.CancelFunc
}

func (c *cancelAfter) Send(ev Event) {
	if ev.Type == EventStepDone {
		if c.steps--; c.steps == 0 {
			c.cancel()
		}
	}
}

func TestExecute_Interrupted_UndoesTheStepsThatRan(t *testing.T) {
	for name, tt := range map[string]struct {
		cancelAfter int
		success     bool
	}{
		"after the first of three steps": {1, false},
		"after the last step":            {3, true},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			var plan []domain.PlannedAction
			for _, file := range []string{"a", "b", "c"} {
				path := filepath.Join(project, file)
				if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, domain.PlannedAction{ID: file, Component: domain.ComponentMemory, Action: domain.ActionDelete, TargetPath: path})
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			exec := New(nil, copilot.New(), project, domain.CopilotConfig{}, backup.NewStore(t.TempDir())).
				WithSink(&cancelAfter{tt.cancelAfter, cancel}).WithContext(ctx)

			report, err := exec.Execute(plan)
			if err != nil {
				t.Fatal(err)
			}
			if report.Success != tt.success || len(report.Steps) != len(plan) {
				t.Errorf("success = %v with %d steps, want %v with %d", report.Success, len(report.Steps), tt.success, len(plan))
			}
			for _, a := range plan {
				if _, err := os.Stat(a.TargetPath); os.IsNotExist(err) != tt.success {
					t.Errorf("%s: %v", a.ID, err)
				}
			}
		})
	}
}

// folderMaker writes the target of each action and fails for the one named bad.
type folderMaker struct{ domain.ComponentInstaller }

func (folderMaker) Apply(a domain.PlannedAction) error {
	if filepath.Base(a.TargetPath) == "bad" {
		return os.ErrPermission
	}
	if err := os.MkdirAll(filepath.Dir(a.TargetPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(a.TargetPath, []byte("new"), 0o644)
}

func TestExecute_Undone_RemovesOnlyTheFoldersItMade(t *testing.T) {
	project := t.TempDir()
	theirs := filepath.Join(project, "theirs", "empty")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	var plan []domain.PlannedAction
	for _, file := range []string{"made/deep/a", "made/b", "theirs/empty/c", "theirs/new/d", "bad"} {
		plan = append(plan, domain.PlannedAction{ID: file, Component: domain.ComponentMemory, Action: domain.ActionCreate, TargetPath: filepath.Join(project, filepath.FromSlash(file))})
	}
	installers := map[domain.ComponentID]domain.ComponentInstaller{domain.ComponentMemory: folderMaker{}}
	report, err := New(installers, copilot.New(), project, domain.CopilotConfig{}, backup.NewStore(t.TempDir())).Execute(plan)
	if err != nil || report.Success {
		t.Fatalf("success = %v (%v)", report.Success, err)
	}
	for _, made := range []string{"made", "theirs/new"} {
		if _, err := os.Stat(filepath.Join(project, filepath.FromSlash(made))); !os.IsNotExist(err) {
			t.Errorf("%s is still there (%v)", made, err)
		}
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Errorf("the user's empty folder is gone: %v", err)
	}
}

// homeWriter writes a file of the user's home and records it.
type homeWriter struct {
	domain.ComponentInstaller
	project string
}

func (h homeWriter) Apply(a domain.PlannedAction) error {
	if filepath.Base(a.TargetPath) == "bad" {
		return os.ErrPermission
	}
	if err := os.WriteFile(a.TargetPath, []byte("{}"), 0o644); err != nil {
		return err
	}
	return managed.WriteManagedKeys(h.project, a.TargetPath, []string{"mcp"})
}

func TestExecute_Undone_TakesBackTheRecordOfHomeFiles(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	target := filepath.Join(home, "settings.json")
	plan := []domain.PlannedAction{
		{ID: "a", Component: domain.ComponentMCP, Action: domain.ActionCreate, TargetPath: target},
		{ID: "b", Component: domain.ComponentMCP, Action: domain.ActionCreate, TargetPath: filepath.Join(project, "bad")},
	}
	installers := map[domain.ComponentID]domain.ComponentInstaller{domain.ComponentMCP: homeWriter{project: project}}
	report, err := New(installers, copilot.New(), project, domain.CopilotConfig{}, backup.NewStore(t.TempDir())).Execute(plan)
	if err != nil || report.Success {
		t.Fatalf("success = %v (%v)", report.Success, err)
	}
	if keys, err := managed.ReadManagedKeys(project, target); err != nil || len(keys) > 0 {
		t.Errorf("the record still says that SquadAI wrote %v (%v)", keys, err)
	}
}
