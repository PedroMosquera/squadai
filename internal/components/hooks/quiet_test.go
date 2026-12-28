package hooks

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runHook runs a hook command the way Claude Code does, with only dir in PATH.
func runHook(t *testing.T, dir, command string) (stdout string, code int) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("needs sh")
	}
	cmd := exec.Command(sh, "-c", command)
	cmd.Env = []string{"PATH=" + dir}
	cmd.Stdin = strings.NewReader(`{"session_id":"s1"}`)
	out, err := cmd.Output()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestHooks_AC_6_OnlyWarningsStayQuietWithoutSquadai(t *testing.T) {
	with := t.TempDir()
	stub := "#!/bin/sh\nread -r line\necho \"$2 $3 $line\"\nexit 3\n"
	if err := os.WriteFile(filepath.Join(with, "squadai"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, enforcement := range []string{"warn", "ask", "block"} {
		quiet := enforcement == "warn"
		for event, matchers := range BudgetHooks(budgetUsage(enforcement)) {
			command := matchers[0].Hooks[0].Command
			out, code := runHook(t, t.TempDir(), command)
			if out != "" || (code == 0) != quiet {
				t.Errorf("%s %s without squadai: code %d, stdout %q", enforcement, event, code, out)
			}
			out, code = runHook(t, with, command)
			if want := "--event " + event + ` {"session_id":"s1"}` + "\n"; out != want || (code == 0) != quiet {
				t.Errorf("%s %s with squadai: code %d, stdout %q, want %q", enforcement, event, code, out, want)
			}
		}
	}
	memory := MemoryHooks(true)["Stop"][0].Hooks[0].Command
	if out, code := runHook(t, t.TempDir(), memory); out != "" || code != 0 {
		t.Errorf("memory hook without squadai: code %d, stdout %q", code, out)
	}
}

func TestApply_C_3_ReplacesItsOwnCommandInEveryFormAndKeepsTheRest(t *testing.T) {
	for _, old := range []string{"squadai budget-hook --event Stop", "squadai budget-hook --event Stop || true"} {
		dir := t.TempDir()
		mine := map[string]any{"type": "command", "command": "./log.sh squadai budget-hook", "timeout": 7}
		writeSettings(t, dir, map[string]any{
			"model": "opus",
			"hooks": map[string]any{"Stop": []any{
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": old}}},
				map[string]any{"hooks": []any{mine}},
			}},
		})
		applyDesired(t, dir, WithBudgetHooks(nil, budgetUsage("warn")))
		doc, got := readHooks(t, dir)
		commands := stopCommands(got)
		if len(commands) != 2 || !hasCommand(commands, "./log.sh squadai budget-hook") || !hasCommand(commands, "squadai budget-hook --event Stop; exit 0") {
			t.Errorf("after %q the Stop hooks are %q", old, commands)
		}
		if doc["model"] != "opus" {
			t.Errorf("model = %v, want the user's", doc["model"])
		}
	}
}
