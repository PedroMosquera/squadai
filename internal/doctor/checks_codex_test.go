package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/codex"
)

func TestCheckCodexConfig_AC_6_SaysWhyCodexDoesNotStart(t *testing.T) {
	const twice = "[mcp_servers.a]\ncommand = \"x\"\n\n[mcp_servers.a]\ncommand = \"x\"\n"
	other := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(other, ".codex", "config.toml"), "[mcp_servers.a]\nurl = \"https://a.b\"\n")

	for name, c := range map[string]struct {
		config string
		status CheckStatus
		says   string
	}{
		"fine":                      {"[mcp_servers.a]\ncommand = \"x\"\n", CheckPass, "config.toml"},
		"a table twice":             {twice, CheckFail, "line 4"},
		"a syntax error":            {"model = \n", CheckFail, "line 1"},
		"a server without a start":  {"[mcp_servers.a]\nenabled = true\n", CheckFail, "a server"},
		"a clash in another folder": {fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n%s", other, "[mcp_servers.a]\ncommand = \"x\"\n"), CheckFail, other},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			write(filepath.Join(home, ".codex", "config.toml"), c.config)
			got := (&Doctor{homeDir: home, projectDir: t.TempDir()}).checkCodexConfig(codex.New())
			if len(got) != 1 || got[0].Status != c.status || !strings.Contains(got[0].Message, c.says) {
				t.Errorf("got %+v, want status %v that says %q", got, c.status, c.says)
			}
		})
	}

	if got := (&Doctor{homeDir: t.TempDir(), projectDir: t.TempDir()}).checkCodexConfig(codex.New()); len(got) != 0 {
		t.Errorf("without a file: %+v", got)
	}
}
