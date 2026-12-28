package cli

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func toolServer(t *testing.T, project, file, section, name string) map[string]any {
	t.Helper()
	servers, _ := parseJSON(t, readFile(t, filepath.Join(project, file)))[section].(map[string]any)
	server, _ := servers[name].(map[string]any)
	return server
}

func TestPolicy_AC_4_TheExampleInTheReadmeWorksWithANewSetup(t *testing.T) {
	example := regexp.MustCompile("(?s)`.squadai/policy.json`:\n\n```json\n(.*?)```").FindStringSubmatch(readFile(t, "../../README.md"))
	if example == nil {
		t.Fatal("no example in README.md")
	}
	for _, method := range []string{"tdd", "sdd", "conventional"} {
		t.Run(method, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology="+method, everyTool)
			before := projectFiles(t, project)
			writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), example[1])

			if out := output(t, RunValidatePolicy); !strings.Contains(out, "Policy is valid") {
				t.Errorf("validate-policy:\n%s", out)
			}
			applyOutput(t)
			passesVerify(t)
			if command := toolServer(t, project, ".mcp.json", "mcpServers", "context7")["command"]; command != "npx" {
				t.Errorf("context7 has the command %v", command)
			}
			after := projectFiles(t, project)
			for _, file := range []string{".mcp.json", "opencode.json", ".cursor/mcp.json", ".pi/mcp.json"} {
				if after[file] != before[file] {
					t.Errorf("%s changed:\n%s", file, after[file])
				}
			}
		})
	}
}

func TestApply_AC_5_LeavesOutAServerWithNothingToStart(t *testing.T) {
	project := smallProject(t, t.TempDir())
	editProject(t, project, func(cfg map[string]any) {
		object(cfg, "components", "mcp")["enabled"] = true
		object(cfg, "mcp", "good")["command"], object(cfg, "mcp", "good")["enabled"] = []string{"true"}, true
		object(cfg, "mcp", "ours")["enabled"] = true
		object(cfg, "mcp", "off")["enabled"] = false
	})
	const says = `MCP server "ours" has no command and no url`
	for _, out := range []string{output(t, RunPlan), applyOutput(t)} {
		if !strings.Contains(out, says) || strings.Contains(out, `"off"`) {
			t.Errorf("want only %q, got:\n%s", says, out)
		}
	}
	for file, section := range map[string]string{".mcp.json": "mcpServers", "opencode.json": "mcp"} {
		if strings.Contains(readFile(t, filepath.Join(project, file)), "ours") {
			t.Errorf("%s has the server", file)
		}
		if toolServer(t, project, file, section, "good")["command"] == nil {
			t.Errorf("%s lacks the good server", file)
		}
	}
	if kind := toolServer(t, project, "opencode.json", "mcp", "good")["type"]; kind != "local" {
		t.Errorf("OpenCode needs a type, got %v", kind)
	}
	failsVerify(t, says)

	editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "mcp"), "ours") })
	applyOutput(t)
	passesVerify(t)
}

func TestValidatePolicy_AC_6_AcceptsAShortItemThatSquadAIKnows(t *testing.T) {
	project := smallProject(t, t.TempDir())
	required := domain.RequiredBlock{
		MCP:     map[string]domain.MCPServerDef{"context7": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{"code-review": {Enabled: true}},
	}
	writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Locked: []string{"mcp.context7", "plugins.code-review"}, Required: required})
	output(t, RunValidatePolicy)

	required.MCP["ours"] = domain.MCPServerDef{Enabled: true}
	writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Required: required})
	var out strings.Builder
	if err := RunValidatePolicy(nil, &out); err == nil || !strings.Contains(out.String(), `"ours"`) {
		t.Errorf("%v:\n%s", err, out.String())
	}
}
