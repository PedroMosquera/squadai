package cli

import (
	"io"
	"maps"
	"os"
	"os/exec"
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

// An unset variable in a script leaves an empty argument behind.
func TestEmptyArgument_StopsOnlyACommandThatDeletes(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	project := setupHooksProject(t, nil)
	if err := os.Symlink(git, filepath.Join(os.Getenv("PATH"), "git")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	initGitRepo(t, project)
	writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), `{"version":1,"mode":"team"}`)
	for name, run := range map[string]func() error{
		"apply":           func() error { return RunApply([]string{"--no-review", ""}, io.Discard) },
		"plan":            func() error { return RunPlan([]string{""}, io.Discard) },
		"verify":          func() error { return RunVerify([]string{"--ci", ""}, io.Discard) },
		"install-hooks":   func() error { return RunInstallHooks([]string{""}, io.Discard) },
		"backup create":   func() error { return RunBackupCreate([]string{""}, io.Discard) },
		"validate-policy": func() error { return RunValidatePolicy([]string{""}, io.Discard) },
	} {
		if name != "apply" {
			mustRun(t, runApply, "--no-review")
		}
		if err := run(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	before := treeOf(t, project)
	for name, run := range map[string]func() error{
		"remove --force":         func() error { return RunRemove([]string{"--force", ""}, io.Discard) },
		"remove --force --agent": func() error { return RunRemove([]string{"--force", "--agent", ""}, io.Discard) },
		"remove --agent=":        func() error { return RunRemove([]string{"--force", "--agent="}, io.Discard) },
		"memory gc":              func() error { return RunMemoryGC([]string{""}) },
		"backup prune":           func() error { return RunBackupPrune([]string{""}, io.Discard) },
	} {
		if err := run(); err == nil {
			t.Errorf("%s: want the empty argument refused", name)
		}
		if !maps.Equal(treeOf(t, project), before) {
			t.Fatalf("%s changed the project", name)
		}
	}
}

func TestMemoryGC_RefusesANegativeAge(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := RunMemoryGC([]string{"--older-than=-1d", "--dry-run"}); err == nil || !strings.Contains(err.Error(), "-1d") {
		t.Errorf("want a refusal that names the value, got %v", err)
	}
}
