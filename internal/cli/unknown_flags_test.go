package cli

import (
	"io"
	"maps"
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
		"update": func(args []string, w io.Writer) error { return RunUpdate(args, w, w) },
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
