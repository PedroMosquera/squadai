package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestSaveSwitches_TurnsPartsOffAndOn(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	var out bytes.Buffer
	if err := RunInit([]string{"--force", "--mcp=context7,sentry", "--plugins=code-review"}, &out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MCP["my-own"] = domain.MCPServerDef{Type: "local", Command: []string{"mine"}, Enabled: true}
	if err := config.SaveProject(project, cfg); err != nil {
		t.Fatal(err)
	}

	err = SaveSwitches(project, SetupSwitches{
		Tools:   map[string]bool{"opencode": false, "pi": true, "cursor": false},
		Servers: map[string]bool{"sentry": false, "context7": true},
		Plugins: map[string]bool{"code-review": false},
		Memory:  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]struct{ got, want bool }{
		"opencode was switched off":              {got.Adapters["opencode"].Enabled, false},
		"pi was switched on without being found": {got.Adapters["pi"].Enabled, true},
		"sentry was switched off":                {got.MCP["sentry"].Enabled, false},
		"context7 stays on":                      {got.MCP["context7"].Enabled, true},
		"a server not named keeps its state":     {got.MCP["my-own"].Enabled, true},
		"code-review was switched off":           {got.Plugins["code-review"].Enabled, false},
		"memory was switched off":                {got.Components["memory"].Enabled, false},
	} {
		if check.got != check.want {
			t.Errorf("%s: enabled = %v", name, check.got)
		}
	}
	if _, added := got.Adapters["cursor"]; added {
		t.Error("a tool that is off and was never in the setup must not be added")
	}
	if len(got.MCP["sentry"].Command) == 0 {
		t.Error("a server that is off must keep its definition, so it can be switched on again")
	}

	out.Reset()
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "memory section") {
		t.Errorf("memory is off, but apply still wrote it:\n%s", out.String())
	}
}
