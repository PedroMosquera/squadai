package cli

import (
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnknownFlags_StopTheCommandBeforeItDoesAnything(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := RunInit([]string{"--methodology=tdd", everyTool}, io.Discard); err != nil {
		t.Fatal(err)
	}
	before := treeOf(t, project)

	commands := map[string]func([]string, io.Writer) error{
		"plan": RunPlan, "apply": RunApply, "verify": RunVerify, "init": RunInit, "install-hooks": RunInstallHooks,
		"backup create": RunBackupCreate, "validate-policy": RunValidatePolicy, "doctor": RunDoctor,
		"update":    func(args []string, w io.Writer) error { return RunUpdate(args, w, w) },
		"memory gc": func(args []string, _ io.Writer) error { return RunMemoryGC(args) },
	}
	for name, run := range commands {
		for _, flag := range []string{"--dryrun", "--dry_run", "--json=true", "codex"} {
			err := run([]string{flag}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), `unknown flag "`+flag+`" for `+name) {
				t.Errorf("%s %s: want it refused, got %v", name, flag, err)
			}
		}
	}
	if err := RunApply([]string{"--max-tokens=many"}, io.Discard); err == nil {
		t.Error("a token limit that is no number must not mean no limit")
	}
	if after := treeOf(t, project); !maps.Equal(before, after) {
		t.Errorf("a refused command changed the project: %d files before, %d after", len(before), len(after))
	}
}

func TestFlags_TakeTheirValueAlsoAfterASpace(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := RunInit([]string{"--methodology", "sdd", "--agents", "codex,opencode", ""}, io.Discard); err != nil {
		t.Fatal(err)
	}
	setup := parseJSON(t, readFile(t, filepath.Join(project, ".squadai", "project.json")))
	if setup["methodology"] != "sdd" || len(object(setup, "adapters")) != 2 {
		t.Errorf("setup has methodology %v and adapters %v, want sdd, and codex and opencode", setup["methodology"], object(setup, "adapters"))
	}

	for name, run := range map[string]func() error{
		"apply --model":            func() error { return RunApply([]string{"--dry-run", "--model", "orchestrator=premium"}, io.Discard) },
		"apply --agent":            func() error { return RunApply([]string{"--dry-run", "-a", "codex"}, io.Discard) },
		"remove --agent":           func() error { return RunRemove([]string{"--dry-run", "--agent", "codex"}, io.Discard) },
		"memory gc --older-than":   func() error { return RunMemoryGC([]string{"--dry-run", "--older-than", "90d"}) },
		"doctor --category filled": func() error { return RunDoctor([]string{"--category", "filesystem"}, io.Discard) },
	} {
		if err := run(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, args := range [][]string{{"--methodology"}, {"--methodology", "--json"}} {
		if err := RunInit(args, io.Discard); err == nil || !strings.Contains(err.Error(), `unknown flag "--methodology"`) {
			t.Errorf("init %q: want the flag without a value refused, got %v", args, err)
		}
	}
}
