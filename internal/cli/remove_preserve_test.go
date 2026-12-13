package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const userHookCommand = "/opt/user/bin/my-own-hook"

func TestApplyTwiceThenRemove_C_2_AC_4_UserContentAndHooksSurvive(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Chdir(project)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}

	agentsUser := "# My project\n\nHand-written rule: never touch prod.\n"
	claudeUser := "# Notes\n\nMy own Claude guidance, keep it.\n"
	hooksJSON := `{
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "` + userHookCommand + `"}]}
    ]
  }
}
`
	writeUserFile(t, filepath.Join(project, "AGENTS.md"), agentsUser)
	writeUserFile(t, filepath.Join(project, "CLAUDE.md"), claudeUser)
	writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), hooksJSON)

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	for i := 1; i <= 2; i++ {
		out.Reset()
		if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
			t.Fatalf("RunApply #%d: %v\n%s", i, err, out.String())
		}
		settings, err := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
		if err != nil || !strings.Contains(string(settings), userHookCommand) {
			t.Fatalf("after apply #%d the unrelated user hook must remain in settings.json (err=%v):\n%s", i, err, settings)
		}
		for _, f := range []struct{ name, user string }{{"AGENTS.md", agentsUser}, {"CLAUDE.md", claudeUser}} {
			body, err := os.ReadFile(filepath.Join(project, f.name))
			if err != nil || !strings.Contains(string(body), f.user) {
				t.Fatalf("after apply #%d %s lost user text (err=%v):\n%s", i, f.name, err, body)
			}
		}
	}

	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}

	for _, f := range []struct{ name, user string }{{"AGENTS.md", agentsUser}, {"CLAUDE.md", claudeUser}} {
		body, err := os.ReadFile(filepath.Join(project, f.name))
		if err != nil {
			t.Fatalf("%s must survive remove: %v", f.name, err)
		}
		if string(body) != f.user {
			t.Errorf("%s must be byte-identical to the user's original after remove.\nwant %q\ngot  %q", f.name, f.user, body)
		}
	}
	settings, err := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
	if err != nil {
		t.Errorf("settings.json with a user hook must survive remove: %v", err)
		return
	}
	if !strings.Contains(string(settings), userHookCommand) {
		t.Errorf("unrelated user hook missing after remove:\n%s", settings)
	}
	if strings.Contains(string(settings), "squadai") {
		t.Errorf("managed entries still in settings.json after remove:\n%s", settings)
	}
}
