package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/managed"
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
	var failure *exitcode.AppError
	if err := RunVerify(nil, io.Discard); !errors.As(err, &failure) || !strings.Contains(failure.Hint, "project.json") {
		t.Errorf("verify does not say where to look: %+v", failure)
	}
	if out := applyOutput(t); strings.Contains(out, "stay") {
		t.Errorf("a server does not stay in the files:\n%s", out)
	}

	editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "mcp"), "ours") })
	applyOutput(t)
	passesVerify(t)
}

// emptyServers leaves context7 in the tools' files as earlier versions did for a
// short entry. The ones before 0.11 recorded only its name.
func emptyServers(t *testing.T, project string, recorded bool) (files map[string]string) {
	t.Helper()
	files = map[string]string{".mcp.json": "mcpServers", "opencode.json": "mcp", ".cursor/mcp.json": "mcpServers", ".pi/mcp.json": "mcpServers"}
	for file, section := range files {
		doc := parseJSON(t, readFile(t, filepath.Join(project, file)))
		doc[section].(map[string]any)["context7"] = map[string]any{}
		data, _ := json.Marshal(doc)
		writeUserFile(t, filepath.Join(project, file), string(data))
		names, _, err := managed.ReadManagedEntries(project, file, section)
		if err != nil || !slices.Contains(names, "context7") {
			t.Fatalf("precondition: %s has context7 on record, got %v, %v", file, names, err)
		}
		if err := errors.Join(managed.ForgetKeys(project, filepath.Join(project, file), section), managed.WriteManagedEntries(project, file, section, names)); err != nil {
			t.Fatal(err)
		}
		if recorded {
			entries := map[string]managed.EntryFields{}
			for _, name := range names {
				entries[name] = managed.EntryFields(nil).With(toolServer(t, project, file, section, name), nil)
			}
			if err := managed.WriteEntryFields(project, file, section, entries); err != nil {
				t.Fatal(err)
			}
		}
	}
	return files
}

func TestApply_AC_8_FillsInTheEmptyServersOfEarlierVersions(t *testing.T) {
	for name, recorded := range map[string]bool{"0.11": true, "0.10": false} {
		t.Run(name, func(t *testing.T) {
			home := newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, everyTool, "--mcp=context7")
			writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Required: domain.RequiredBlock{MCP: map[string]domain.MCPServerDef{"context7": {Enabled: true}}}})
			files := emptyServers(t, project, recorded)
			codexFile := filepath.Join(home, ".codex", "config.toml")
			if !recorded {
				writeUserFile(t, codexFile, "model = \"m\"\n\n# squadai:mcp:start\n[mcp_servers.context7]\n\n[mcp_servers.squadai]\ncommand = \"squadai\"\nargs = [\"mcp-server\"]\n# squadai:mcp:end\n")
				if err := os.RemoveAll(filepath.Join(home, ".squadai", "codex-servers.json")); err != nil {
					t.Fatal(err)
				}
			}

			out := applyOutput(t)
			for file, section := range files {
				if server := toolServer(t, project, file, section, "context7"); server["command"] == nil {
					t.Errorf("%s has context7 = %v", file, server)
				}
			}
			if command := codexServers(t, codexFile)["context7"]["command"]; command != "npx" {
				t.Errorf("Codex has the command %v:\n%s", command, readFile(t, codexFile))
			}
			if strings.Contains(out, "keeps yours") || strings.Contains(out, "started something else") || strings.Contains(out, "were not changed") {
				t.Errorf("nothing here was the user's:\n%s", out)
			}
			passesVerify(t)
		})
	}
}

func TestApply_AC_8_FillsInAnEmptyServerWithoutARecord(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, everyTool, "--mcp=context7")
	files := emptyServers(t, project, true)
	if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	for file, section := range files {
		if server := toolServer(t, project, file, section, "context7"); server["command"] == nil {
			t.Errorf("%s has context7 = %v", file, server)
		}
	}
}

func TestApply_AC_8_AKeyInAnEmptyServerStays(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, everyTool, "--mcp=context7")
	emptyServers(t, project, true)
	doc := parseJSON(t, readFile(t, filepath.Join(project, ".mcp.json")))
	doc["mcpServers"].(map[string]any)["context7"] = map[string]any{"env": map[string]any{"CONTEXT7_API_KEY": "mine"}}
	data, _ := json.Marshal(doc)
	writeUserFile(t, filepath.Join(project, ".mcp.json"), string(data))

	applyOutput(t)
	server := toolServer(t, project, ".mcp.json", "mcpServers", "context7")
	if env, _ := server["env"].(map[string]any); server["command"] == nil || env["CONTEXT7_API_KEY"] != "mine" {
		t.Errorf("want a command and the key, got %v", server)
	}
}

func TestApply_AC_8_AnEmptyServerGoesWithItsEntry(t *testing.T) {
	for name, recorded := range map[string]bool{"0.11": true, "0.10": false} {
		for _, removes := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " remove ", removes), func(t *testing.T) {
				newMachineWithEveryTool(t)
				project := t.TempDir()
				t.Chdir(project)
				initAndApply(t, everyTool, "--mcp=context7")
				files := emptyServers(t, project, recorded)
				if removes {
					removeOutput(t, "--force")
				} else {
					editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "mcp"), "context7") })
					applyOutput(t)
				}
				for file := range files {
					if data, err := os.ReadFile(filepath.Join(project, file)); err == nil && strings.Contains(string(data), "context7") {
						t.Errorf("%s still has it:\n%s", file, data)
					}
				}
			})
		}
	}
}

func TestRemove_AC_3_TakesOutAPluginThatIsOnlySwitchedOn(t *testing.T) {
	project := smallProject(t, t.TempDir())
	editProject(t, project, func(cfg map[string]any) { object(cfg, "plugins")["code-review"] = map[string]any{"enabled": true} })
	applyOutput(t)
	settings := filepath.Join(project, ".claude", "settings.json")
	if !strings.Contains(readFile(t, settings), "code-review@claude-plugins-official") {
		t.Fatal("precondition: the plugin is on")
	}
	if out := removeOutput(t, "--force"); strings.Contains(out, "nothing on record proves") {
		t.Errorf("remove:\n%s", out)
	}
	if data, err := os.ReadFile(settings); err == nil {
		t.Errorf("%s stays:\n%s", settings, data)
	}
}

func TestValidatePolicy_AC_6_AcceptsAShortItemThatSquadAIKnows(t *testing.T) {
	project := smallProject(t, t.TempDir())
	required := domain.RequiredBlock{
		MCP:     map[string]domain.MCPServerDef{"context7": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{"code-review": {Enabled: true}},
	}
	writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Locked: []string{"mcp.context7", "plugins.code-review"}, Required: required})
	output(t, RunValidatePolicy)

	editProject(t, project, func(cfg map[string]any) {
		object(cfg, "mcp")["theirs"] = map[string]any{"enabled": true, "command": []string{"true"}}
		object(cfg, "plugins")["added"] = map[string]any{"enabled": true, "install_method": "claude_plugin", "plugin_id": "added@claude-plugins-official"}
	})
	required.MCP["theirs"], required.Plugins["added"] = domain.MCPServerDef{Enabled: true}, domain.PluginDef{Enabled: true}
	writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Required: required})
	output(t, RunValidatePolicy)

	required.MCP["ours"] = domain.MCPServerDef{Enabled: true}
	writePolicyFile(t, project, &domain.PolicyConfig{Version: 1, Mode: domain.ModeTeam, Required: required})
	var out strings.Builder
	if err := RunValidatePolicy(nil, &out); err == nil || !strings.Contains(out.String(), `"ours"`) {
		t.Errorf("%v:\n%s", err, out.String())
	}
}
