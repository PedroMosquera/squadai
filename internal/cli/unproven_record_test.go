package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	userServer   = `{"mcpServers": {"mine": {"command": "m", "env": {"TOKEN": "user"}}}}` + "\n"
	userSettings = `{"editor.tabSize": 3, "files.exclude": {"x": true}}` + "\n"
)

// claimJSON puts the file on record as one that SquadAI created and wrote these
// parts of, without their values, as versions up to 0.11.0 did.
func claimJSON(t *testing.T, file string, record map[string]any) {
	t.Helper()
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		object(doc, "managed_files")[file] = record
		created, _ := doc["created_files"].([]any)
		doc["created_files"] = append(created, file)
	})
}

func turnOff(t *testing.T, section, name string) {
	t.Helper()
	changeProjectSetup(t, func(setup map[string]any) { object(setup, section, name)["enabled"] = false })
}

func TestRecordWithoutValues_LeavesWhatNothingProvesToBeSquadAIs(t *testing.T) {
	keys := func(names ...any) map[string]any { return map[string]any{"managed_keys": names} }
	servers := func(more map[string]any) map[string]any {
		more["managed_keys"] = []any{"mcpServers"}
		return more
	}
	byName := servers(map[string]any{"managed_entries": map[string]any{"mcpServers": []any{"mine"}}})
	byPath := servers(map[string]any{"managed_paths": map[string]any{"mcpServers": []any{[]any{"mine"}}}})
	noValues := func(key string, names ...string) map[string]any {
		var entries []any
		fields := map[string]any{}
		for _, name := range names {
			entries, fields[name] = append(entries, name), map[string]any{}
		}
		return map[string]any{"managed_keys": []any{key}, "managed_entries": map[string]any{key: entries}, "entry_fields": map[string]any{key: fields}}
	}
	byEmptyPath := servers(map[string]any{"managed_paths": byPath["managed_paths"], "entry_fields": noValues("mcpServers", "mine")["entry_fields"]})
	const allowed, sandbox = `{"permissions": {"deny": ["Bash(rm *)"]}}` + "\n", `{"sandbox": {"enabled": true}, "enabledPlugins": {"guard@corp": true}}` + "\n"
	inTools := map[string]any{"managed_keys": []any{"tools"}, "managed_entries": map[string]any{"tools": []any{"mine"}}}
	for name, c := range map[string]struct {
		file, content string
		record        map[string]any
		off           []string
		named         string
	}{
		"server by path, no value on record":       {".cursor/mcp.json", userServer, byEmptyPath, []string{"adapters", "cursor"}, "keep"},
		"list by its name, no value on record":     {".claude/settings.local.json", allowed, noValues("permissions", "deny"), nil, ""},
		"entry in such a file, no value":           {"config/tools.json", `{"tools": {"mine": "a", "other": 2}}` + "\n", noValues("tools", "mine", "other"), nil, ""},
		"switches by their names":                  {".claude/settings.local.json", sandbox, map[string]any{"managed_keys": []any{"sandbox", "enabledPlugins"}, "managed_entries": map[string]any{"sandbox": []any{"enabled"}, "enabledPlugins": []any{"guard@corp"}}}, nil, ""},
		"switches of a tool that is off":           {".vscode/settings.json", `{"files.exclude": {"x": true, "y": false}}` + "\n", noValues("files.exclude", "x", "y"), []string{"adapters", "vscode-copilot"}, "keep"},
		"own read-only file of a tool that is off": {".vscode/settings.json", `{"files.readonlyInclude": {"mine/**": true}}` + "\n", map[string]any{"managed_keys": []any{"files.readonlyInclude"}, "managed_entries": map[string]any{"files.readonlyInclude": []any{"mine/**"}}}, []string{"adapters", "vscode-copilot"}, "keep"},
		"settings of a tool that is off":           {".vscode/settings.json", userSettings, keys("editor.tabSize", "files.exclude"), []string{"adapters", "vscode-copilot"}, "keep"},
		"servers of a tool that is off":            {".cursor/mcp.json", userServer, keys("mcpServers"), []string{"adapters", "cursor"}, "keep"},
		"named server of a tool that is off":       {".cursor/mcp.json", userServer, byName, []string{"adapters", "cursor"}, "keep"},
		"server by path":                           {".cursor/mcp.json", userServer, byPath, []string{"adapters", "cursor"}, "keep"},
		"named server without the component":       {".cursor/mcp.json", userServer, byName, []string{"components", "mcp"}, "keep"},
		"file that SquadAI never writes":           {"config/secrets.json", `{"key": "user"}` + "\n", keys("key"), nil, ""},
		"entry in such a file":                     {"config/tools.json", `{"tools": {"mine": {"a": 1}}}` + "\n", inTools, nil, ""},
		"variable by its name": {".claude/settings.local.json", `{"env": {"K": "user"}}` + "\n",
			map[string]any{"managed_keys": []any{"env"}, "managed_entries": map[string]any{"env": []any{"K"}}}, nil, ""},
		"rule for a whole tool": {"config/opencode.json", `{"permission": {"edit": "deny"}}` + "\n",
			map[string]any{"managed_keys": []any{"permission"}, "managed_entries": map[string]any{"permission": []any{"edit"}}}, nil, ""},
		"local settings of Claude Code": {".claude/settings.local.json", `{"env": {"K": "user"}, "model": "x"}` + "\n", keys("env", "model"), nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			newMachineWithEveryTool(t)
			t.Chdir(project)
			initAndApply(t, "--methodology=tdd", "--agents=claude-code,cursor,vscode-copilot", "--mcp=context7")
			writeUserFile(t, filepath.Join(project, c.file), c.content)
			claimJSON(t, c.file, c.record)
			if c.off != nil {
				turnOff(t, c.off[0], c.off[1])
			}
			for range 2 {
				out := applyOutput(t)
				if got := readFile(t, c.file); got != c.content {
					t.Fatalf("apply changed the user's file:\n%s\n%s", got, out)
				}
				if c.named != "" && len(linesWith(out, c.named, c.file, "may hold changes of yours")) == 0 {
					t.Errorf("nobody hears that the file stays:\n%s", out)
				}
			}
			out := removeOutput(t, "--force")
			if got := readFile(t, c.file); got != c.content {
				t.Fatalf("remove changed the user's file:\n%s\n%s", got, out)
			}
			if len(linesWith(out, "kept:", c.file)) != 1 {
				t.Errorf("remove does not name the file that stays:\n%s", out)
			}
		})
	}
}

func TestRecordWithoutValues_ServerThatTheSetupDroppedStaysAndIsNamed(t *testing.T) {
	inEveryServerFile(t, func(t *testing.T, file, envKey string) {
		setServer(t, "local", localServer(nil, "x"))
		runApplyOutput(t)
		forgetFields(t)
		changeProjectSetup(t, func(setup map[string]any) { delete(object(setup, "mcp"), "local") })
		out := runApplyOutput(t)
		if serverOf(t, file, "local") == nil {
			t.Fatalf("apply took out a server that nothing proves to be SquadAI's:\n%s", out)
		}
		if len(linesWith(out, file, "local", "may be yours")) != 1 {
			t.Errorf("nobody hears that the server stays:\n%s", out)
		}
		if out := runApplyOutput(t); serverOf(t, file, "local") == nil || strings.Contains(out, "may be yours") {
			t.Errorf("the second apply must leave the server and say nothing more:\n%s", out)
		}
		passesEveryVerify(t)
	})
}

func TestRecordWithoutValues_WhatThePolicyRequiresGoes(t *testing.T) {
	project := t.TempDir()
	newMachineWithEveryTool(t)
	t.Chdir(project)
	initAndApply(t, "--preset=team-standard", "--agents=claude-code,cursor,vscode-copilot", "--mcp=context7")
	editJSON(t, ".squadai/policy.json", func(policy map[string]any) {
		object(policy, "required", "mcp")["corp"] = localServer(nil, "x")
		object(policy, "required", "components")["settings"] = map[string]any{"enabled": true}
		object(policy, "required", "adapters")["vscode-copilot"] = map[string]any{"enabled": true, "settings": map[string]any{"corp.a": 1}}
	})
	applyOutput(t)
	if serverOf(t, ".cursor/mcp.json", "corp") == nil || jsonObject(t, ".vscode/settings.json")["corp.a"] == nil {
		t.Fatal("precondition: apply writes what the policy requires")
	}
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		for _, entry := range object(doc, "managed_files") {
			delete(entry.(map[string]any), "entry_fields")
			delete(entry.(map[string]any), "settings")
		}
	})
	out := removeOutput(t, "--force")
	for _, file := range []string{".mcp.json", ".cursor/mcp.json", ".vscode/settings.json"} {
		if _, err := os.Stat(file); err == nil {
			t.Errorf("%s is left behind:\n%s\n%s", file, readFile(t, file), out)
		}
	}
}

func TestRemove_JSONNamesTheFilesThatKeepSomething(t *testing.T) {
	project := t.TempDir()
	newMachineWithEveryTool(t)
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=cursor", "--mcp=context7")
	setServer(t, "local", localServer(nil, "x"))
	applyOutput(t)
	forgetFields(t)
	changeProjectSetup(t, func(setup map[string]any) { delete(object(setup, "mcp"), "local") })
	var result struct{ Kept []string }
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &result); err != nil {
		t.Fatal(err)
	}
	if serverOf(t, ".cursor/mcp.json", "local") == nil || !slices.ContainsFunc(result.Kept, func(path string) bool { return strings.HasSuffix(path, ".cursor/mcp.json") }) {
		t.Errorf("kept = %v, want the file with the server that stays", result.Kept)
	}
}

func TestApply_NamesThePluginsThatItTakesOut(t *testing.T) {
	project := t.TempDir()
	newMachineWithEveryTool(t)
	t.Chdir(project)
	initAndApply(t, "--methodology=sdd", "--agents=claude-code", "--mcp=context7", "--plugins=superpowers")
	const file = ".claude/settings.json"
	editJSON(t, file, func(doc map[string]any) {
		object(doc, "enabledPlugins")["guard@corp"] = true
		object(doc, "extraKnownMarketplaces")["corp"] = map[string]any{"source": map[string]any{"source": "github", "repo": "corp/guard"}}
	})
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		entries := object(doc, "managed_files", file, "managed_entries")
		entries["enabledPlugins"] = append(entries["enabledPlugins"].([]any), "guard@corp")
		entries["extraKnownMarketplaces"] = []any{"corp"}
	})
	out := applyOutput(t)
	if lines := linesWith(out, "Note:", file, "guard@corp", "corp marketplace", "backup"); len(lines) != 1 {
		t.Errorf("nobody hears that the plugin and its marketplace went:\n%s", out)
	}
	if again := applyOutput(t); len(linesWith(again, "guard@corp")) != 0 {
		t.Errorf("the second apply says it again:\n%s", again)
	}
}

func TestRecordWithoutValues_PluginsOfTheSetupGoAndAnotherMarketplaceStays(t *testing.T) {
	const file = ".claude/settings.json"
	for name, repo := range map[string]string{"as in the setup": "corp/guard", "changed": "me/fork"} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			newMachineWithEveryTool(t)
			t.Chdir(project)
			initAndApply(t, "--methodology=tdd", "--agents=claude-code", "--mcp=context7")
			changeProjectSetup(t, func(setup map[string]any) {
				object(setup, "components")["plugins"] = map[string]any{"enabled": true}
				object(setup, "plugins")["guard"] = map[string]any{
					"enabled": true, "supported_agents": []string{"claude-code"}, "install_method": "claude_plugin", "plugin_id": "guard@corp",
					"marketplace": map[string]any{"source": "github", "repo": "corp/guard"},
				}
			})
			applyOutput(t)
			if jsonObject(t, file)["extraKnownMarketplaces"] == nil {
				t.Fatal("precondition: apply writes the marketplace")
			}
			editJSON(t, file, func(doc map[string]any) {
				object(doc, "extraKnownMarketplaces", "corp", "source")["repo"] = repo
			})
			turnOff(t, "components", "plugins")
			out := applyOutput(t)
			doc := jsonObject(t, file)
			if doc["enabledPlugins"] != nil {
				t.Errorf("the plugin of the setup is left behind: %v\n%s", doc["enabledPlugins"], out)
			}
			stays, named := doc["extraKnownMarketplaces"] != nil, len(linesWith(out, "extraKnownMarketplaces.corp")) != 0
			if want := repo == "me/fork"; stays != want || named != want {
				t.Errorf("the marketplace stays: %v, and is named: %v, want %v\n%s", stays, named, want, out)
			}
		})
	}
}

func TestRecordWithoutValues_WhatTheSetupStillNamesGoes(t *testing.T) {
	project := t.TempDir()
	newMachineWithEveryTool(t)
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=claude-code,cursor,vscode-copilot", "--mcp=context7")
	changeProjectSetup(t, func(setup map[string]any) {
		object(setup, "components")["settings"] = map[string]any{"enabled": true}
		object(setup, "mcp")["own"] = localServer(nil, "x")
		object(setup, "adapters", "vscode-copilot")["settings"] = map[string]any{"editor.tabSize": 3, "my.map": map[string]any{"a": 1}}
	})
	applyOutput(t)
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		for _, entry := range object(doc, "managed_files") {
			delete(entry.(map[string]any), "entry_fields")
			delete(entry.(map[string]any), "settings")
		}
	})
	editJSON(t, ".vscode/settings.json", func(doc map[string]any) { object(doc, "my.map")["b"] = "user" })
	turnOff(t, "adapters", "cursor")
	turnOff(t, "adapters", "vscode-copilot")
	out := applyOutput(t)
	if _, err := os.Stat(filepath.Join(project, ".cursor/mcp.json")); err == nil {
		t.Errorf("the servers of the setup and of SquadAI's list are left behind:\n%s\n%s", readFile(t, ".cursor/mcp.json"), out)
	}
	if got, want := parseJSON(t, readFile(t, ".vscode/settings.json")), any(map[string]any{"my.map": map[string]any{"b": "user"}}); !reflect.DeepEqual(any(got), want) {
		t.Errorf("settings = %v, want %v\n%s", got, want, out)
	}
}
