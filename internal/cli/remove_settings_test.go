package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/vscode"
)

func TestApplyThenRemove_C_2_AC_4_VSCodeSettingsAndCodexHooksKeepUserContent(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	for _, dir := range []string{filepath.Join(home, ".codex"), vscode.ConfigDir(home)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const userSetting = `"editor.fontSize": 17`
	const userCodexHook = "/opt/user/bin/codex-hook"
	writeUserFile(t, filepath.Join(project, ".vscode", "settings.json"), "{\n  "+userSetting+"\n}\n")
	writeUserFile(t, filepath.Join(project, ".codex", "hooks.json"), `{
  "hooks": {
    "Stop": [
      {"hooks": [{"type": "command", "command": "`+userCodexHook+`"}]}
    ]
  }
}
`)

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,vscode-copilot,codex", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	for i := 1; i <= 2; i++ {
		out.Reset()
		if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
			t.Fatalf("RunApply #%d: %v\n%s", i, err, out.String())
		}
	}
	codexHooks, err := os.ReadFile(filepath.Join(project, ".codex", "hooks.json"))
	if err != nil || !strings.Contains(string(codexHooks), "squadai budget-hook") {
		t.Fatalf("precondition: apply must add SquadAI hooks to .codex/hooks.json (err=%v):\n%s", err, codexHooks)
	}

	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}

	for _, f := range []struct{ rel, user string }{
		{filepath.Join(".vscode", "settings.json"), userSetting},
		{filepath.Join(".codex", "hooks.json"), userCodexHook},
	} {
		body, err := os.ReadFile(filepath.Join(project, f.rel))
		if err != nil {
			t.Errorf("%s holds user content and must survive remove: %v", f.rel, err)
			continue
		}
		if !strings.Contains(string(body), f.user) {
			t.Errorf("%s lost user content %q after remove:\n%s", f.rel, f.user, body)
		}
		if strings.Contains(string(body), "squadai") {
			t.Errorf("%s still holds SquadAI entries after remove:\n%s", f.rel, body)
		}
	}
}
