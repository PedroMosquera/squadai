package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	// Of a start without a program or an address: everybody can write it down.
	const ofNothing = "e9e3b3477f078a9773173318be2850d3"
	startsNothing := func(key string, names ...string) map[string]any {
		record := noValues(key, names...)
		for _, fields := range record["entry_fields"].(map[string]any)[key].(map[string]any) {
			fields.(map[string]any)["start"] = []any{ofNothing}
		}
		return record
	}
	const (
		byAddress = `{"mcpServers": {"mine": {"serverUrl": "https://m.example/", "headers": {"KEY": "user"}}}}` + "\n"
		colors    = `{"workbench.colorCustomizations": {"a": {"b": "#fff"}}}` + "\n"
		secrets   = `{"envs": {"prod": {"K": "user"}, "dev": {"K": "user"}}}` + "\n"
	)
	byNoPath := func(path any, keys ...any) map[string]any {
		paths := map[string]any{}
		for _, key := range keys {
			paths[key.(string)] = []any{path}
		}
		return map[string]any{"managed_keys": keys, "managed_paths": paths}
	}
	inTools := map[string]any{"managed_keys": []any{"tools"}, "managed_entries": map[string]any{"tools": []any{"mine"}}}
	for name, c := range map[string]struct {
		file, content string
		record        map[string]any
		off           []string
		named         string
	}{
		"server by path, no value on record":       {".cursor/mcp.json", userServer, byEmptyPath, []string{"adapters", "cursor"}, "keep"},
		"server by address, digest of nothing":     {".devin/mcp_config.json", byAddress, startsNothing("mcpServers", "mine"), nil, ""},
		"the same of a tool that is off":           {".devin/mcp_config.json", byAddress, startsNothing("mcpServers", "mine"), []string{"adapters", "windsurf"}, ""},
		"colors, digest of nothing":                {".vscode/settings.json", colors, startsNothing("workbench.colorCustomizations", "a"), []string{"adapters", "vscode-copilot"}, ""},
		"secrets, digest of nothing":               {"config/secrets.json", secrets, startsNothing("envs", "prod", "dev"), nil, ""},
		"servers by an empty path":                 {".cursor/mcp.json", userServer, byNoPath([]any{}, "mcpServers"), []string{"adapters", "cursor"}, ""},
		"servers by a path that is null":           {".cursor/mcp.json", userServer, byNoPath(nil, "mcpServers"), []string{"adapters", "cursor"}, ""},
		"settings by an empty path":                {".vscode/settings.json", userSettings, byNoPath([]any{}, "editor.tabSize", "files.exclude"), []string{"adapters", "vscode-copilot"}, ""},
		"rules by an empty path":                   {".claude/settings.local.json", allowed, byNoPath([]any{}, "permissions"), nil, ""},
		"secrets by an empty path":                 {"config/secrets.json", secrets, byNoPath([]any{}, "envs"), nil, ""},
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
		"word for every tool":           {"config/opencode.json", `{"permission": "deny"}` + "\n", byNoPath([]any{"deny"}, "permission"), nil, ""},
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
				if c.named != "" && len(linesWith(out, c.named, c.file, "may be yours")) == 0 {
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

func TestRulesOnRecord_ThatSquadAINeverWritesStayAndAreNamed(t *testing.T) {
	const (
		openCode = `{"permission": {"bash": {"terraform apply*": "ask"}, "edit": "deny", "read": {"customers/**": "deny"}}}` + "\n"
		shell    = `{"permission": {"read": {"customers/**": "deny"}, "shell": {"terraform apply*": "ask"}}}` + "\n"
		claude   = `{"permissions": {"allow": ["Bash(git rebase*)"], "ask": ["Bash(terraform apply*)"], "defaultMode": "plan", "deny": ["Read(customers/**)"]}}` + "\n"
	)
	for _, c := range []struct {
		tool, file, content, key string
		paths                    []any
	}{
		{"opencode", "opencode.json", openCode, "permission", []any{[]any{"bash", "terraform apply*"}, []any{"edit", "deny"}, []any{"read", "customers/**"}, []any{"read", "gone/**"}}},
		{"opencode", "opencode.json", shell, "permission", []any{[]any{"shell", "terraform apply*"}, []any{"read", "customers/**"}}},
		{"claude-code", ".claude/settings.json", claude, "permissions", []any{[]any{"ask", "Bash(terraform apply*)"}, []any{"deny", "Read(customers/**)"}, []any{"allow", "Bash(git rebase*)"}, []any{"defaultMode", "plan"}, []any{"deny", "Read(gone/**)"}}},
	} {
		for _, claimed := range []bool{false, true} {
			for _, way := range []string{"off", "remove"} {
				t.Run(fmt.Sprintf("%s %v, claimed %v, %s", c.file, c.paths[0], claimed, way), func(t *testing.T) {
					newMachineWithEveryTool(t)
					t.Chdir(t.TempDir())
					writeUserFile(t, c.file, c.content)
					initAndApply(t, "--methodology=tdd", "--agents=claude-code,opencode", "--mcp=none")
					if text := readFile(t, c.file); !strings.Contains(text, "sudo rm*") || !strings.Contains(text, "**/secrets/**") {
						t.Fatalf("precondition: SquadAI's own rules are there too\n%s", text)
					}
					if claimed {
						editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
							paths := object(doc, "managed_files", c.file, "managed_paths")
							paths[c.key] = append(paths[c.key].([]any), c.paths...)
						})
					}
					var out string
					if way == "remove" {
						out = removeOutput(t, "--force")
					} else {
						turnOff(t, "adapters", c.tool)
						out = applyOutput(t)
					}
					if got, want := jsonObject(t, c.file), parseJSON(t, c.content); !reflect.DeepEqual(got, want) {
						t.Errorf("%s = %v, want only the user's rules: %v\n%s", c.file, got, want, out)
					}
					if named := len(linesWith(out, c.file, "terraform apply*", "customers/**", "may be yours")) != 0; named != claimed {
						t.Errorf("the output names the rules: %v, want %v\n%s", named, claimed, out)
					}
					if strings.Contains(out, "gone/**") || strings.Contains(out, "sudo rm*") {
						t.Errorf("the output names a rule that does not stay:\n%s", out)
					}
				})
			}
		}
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
		if len(linesWith(out, string(filepath.Separator)+file+":", "local", "may be yours")) != 1 {
			t.Errorf("nobody hears that the server stays:\n%s", out)
		}
		if out := runApplyOutput(t); serverOf(t, file, "local") == nil || strings.Contains(out, "may be yours") {
			t.Errorf("the second apply must leave the server and say nothing more:\n%s", out)
		}
		passesEveryVerify(t)
	})
}

func TestRecordWithoutValues_NoNoteAboutAServerThatIsGoneAlready(t *testing.T) {
	newMachineWithEveryTool(t)
	t.Chdir(t.TempDir())
	initAndApply(t, "--methodology=tdd", "--agents=claude-code,cursor", "--mcp=context7")
	setServer(t, "local", localServer(nil, "x"))
	applyOutput(t)
	forgetFields(t)
	changeProjectSetup(t, func(setup map[string]any) { delete(object(setup, "mcp"), "local") })
	editJSON(t, ".cursor/mcp.json", func(doc map[string]any) { delete(object(doc, "mcpServers"), "local") })
	out := applyOutput(t)
	if len(linesWith(out, ".mcp.json", "local", "may be yours")) != 1 || len(linesWith(out, ".cursor/mcp.json", "local")) != 0 {
		t.Errorf("only the file that still has the server is worth a note:\n%s", out)
	}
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
		object(doc, "enabledPlugins")["off@corp"] = false
		object(doc, "extraKnownMarketplaces")["corp"] = map[string]any{"source": map[string]any{"source": "github", "repo": "corp/guard"}}
	})
	editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
		entries := object(doc, "managed_files", file, "managed_entries")
		entries["enabledPlugins"] = append(entries["enabledPlugins"].([]any), "guard@corp", "off@corp")
		entries["extraKnownMarketplaces"] = []any{"corp"}
	})
	for _, flags := range [][]string{{"--dry-run"}, nil} {
		out := applyOutput(t, flags...)
		if lines := linesWith(out, "Note:", file, "guard@corp", "corp marketplace", "backup"); len(lines) != 1 || strings.Contains(out, "off@corp") {
			t.Errorf("apply %v has to name the plugin and the marketplace that go, and no other:\n%s", flags, out)
		}
	}
	if is, there := object(jsonObject(t, file), "enabledPlugins")["off@corp"]; !there || is != false {
		t.Error("SquadAI never writes false, so the plugin that is switched off is the user's")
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

func TestRecordWithoutValues_ServerInAnOldFileStaysAndIsNamed(t *testing.T) {
	for file, key := range map[string]string{".windsurf/mcp_config.json": "mcpServers", ".vscode/mcp.json": "servers"} {
		t.Run(file, func(t *testing.T) {
			newMachineWithEveryTool(t)
			t.Chdir(t.TempDir())
			initAndApply(t, "--methodology=tdd", "--agents=vscode-copilot,windsurf", "--mcp=context7")
			content := `{"` + key + `": {"mine": {"command": "my-private", "args": ["--x"]}}}` + "\n"
			writeUserFile(t, file, content)
			claimJSON(t, file, map[string]any{"managed_keys": []any{key}, "managed_entries": map[string]any{key: []any{"mine"}}})
			if out := applyOutput(t, "--dry-run"); len(linesWith(out, string(filepath.Separator)+file+":", "mine", "may be yours")) != 1 {
				t.Errorf("the preview does not name the server that stays:\n%s", out)
			}
			out := applyOutput(t)
			if serverIn(t, file, key, "mine") == nil {
				t.Fatalf("apply took out a server that nothing proves to be SquadAI's:\n%s", out)
			}
			if len(linesWith(out, string(filepath.Separator)+file+":", "mine", "may be yours")) != 1 {
				t.Errorf("nobody hears that the server stays:\n%s", out)
			}
			if again := applyOutput(t); serverIn(t, file, key, "mine") == nil || strings.Contains(again, "may be yours") {
				t.Errorf("the second apply must leave the server and say nothing more:\n%s", again)
			}
			passesEveryVerify(t)
			if out := removeOutput(t, "--force"); serverIn(t, file, key, "mine") == nil {
				t.Errorf("remove took it out:\n%s", out)
			}
		})
	}
}

func serverIn(t *testing.T, file, key, name string) map[string]any {
	t.Helper()
	if _, err := os.Stat(file); err != nil {
		return nil
	}
	server, _ := object(jsonObject(t, file), key)[name].(map[string]any)
	return server
}

func TestRecordWithoutValues_VariablesOfAServerThatGoesAreNamedForEveryKindOfRecord(t *testing.T) {
	const file = ".cursor/mcp.json"
	for name, record := range map[string]map[string]any{
		"by name":                             {"managed_keys": []any{"mcpServers"}, "managed_entries": map[string]any{"mcpServers": []any{"context7", "other"}}},
		"by path":                             {"managed_keys": []any{"mcpServers"}, "managed_paths": map[string]any{"mcpServers": []any{[]any{"context7"}, []any{"other"}}}},
		"by its file":                         {"managed_keys": []any{"mcpServers"}},
		"by its file, and with another start": {"managed_keys": []any{"mcpServers"}, "entry_fields": map[string]any{"mcpServers": map[string]any{"context7": map[string]any{"start": []any{"00"}}}}},
		"by path, and without a start": {"managed_keys": []any{"mcpServers"}, "managed_paths": map[string]any{"mcpServers": []any{[]any{"context7"}}},
			"entry_fields": map[string]any{"mcpServers": map[string]any{"context7": map[string]any{}}}},
	} {
		for act, does := range map[string]func(t *testing.T) string{
			"tool off": func(t *testing.T) string { turnOff(t, "adapters", "cursor"); return applyOutput(t) },
			"remove":   func(t *testing.T) string { return removeOutput(t, "--force") },
		} {
			t.Run(name+", "+act, func(t *testing.T) {
				newMachineWithEveryTool(t)
				t.Chdir(t.TempDir())
				initAndApply(t, "--methodology=tdd", "--agents=claude-code,cursor", "--mcp=context7")
				editJSON(t, file, func(doc map[string]any) {
					object(doc, "mcpServers", "context7", "env")["MY_KEY"] = "SECRET"
					object(doc, "mcpServers")["other"] = map[string]any{"command": "x", "env": map[string]any{"STAYS": "SECRET"}}
				})
				editJSON(t, ".squadai/managed.json", func(doc map[string]any) { object(doc, "managed_files")[file] = record })
				out := does(t)
				if serverIn(t, file, "mcpServers", "context7") != nil || serverIn(t, file, "mcpServers", "other") == nil {
					t.Fatalf("precondition: only SquadAI's own server goes:\n%s\n%s", readFile(t, file), out)
				}
				if len(linesWith(out, "context7 (env.MY_KEY, nothing on record says who set this)")) != 1 || strings.Contains(out, "SECRET") || strings.Contains(out, "STAYS") {
					t.Errorf("only the variable that goes has to be named, without its value:\n%s", out)
				}
			})
		}
	}
}

func TestPluginThatTheSetupDroppedStaysWithATrueReason(t *testing.T) {
	const file = ".claude/settings.json"
	for name, does := range map[string]func(t *testing.T) string{
		"tool off": func(t *testing.T) string { turnOff(t, "adapters", "claude-code"); return applyOutput(t) },
		"remove":   func(t *testing.T) string { return removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			t.Chdir(t.TempDir())
			initAndApply(t, "--methodology=sdd", "--agents=claude-code,cursor", "--mcp=context7", "--plugins=superpowers")
			if jsonObject(t, file)["enabledPlugins"] == nil {
				t.Fatal("precondition: apply writes the plugin")
			}
			changeProjectSetup(t, func(setup map[string]any) { delete(setup, "plugins") })
			out := does(t)
			if jsonObject(t, file)["enabledPlugins"] == nil {
				t.Fatalf("the plugin went:\n%s", out)
			}
			if lines := linesWith(out, "enabledPlugins.superpowers", "nothing on record proves"); len(lines) != 1 || strings.Contains(out, "older version") {
				t.Errorf("this version wrote it, so the reason has to fit that too:\n%s", out)
			}
		})
	}
}

func TestRecordWithoutValues_AnEmptyPathClaimsNoSettingOfTheUser(t *testing.T) {
	const file = ".vscode/settings.json"
	for name, path := range map[string]any{"none on record": "", "empty": []any{}, "null": nil} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			t.Chdir(t.TempDir())
			initAndApply(t, "--methodology=tdd", "--agents=vscode-copilot", "--mcp=context7")
			editJSON(t, file, func(doc map[string]any) { doc["my.map"] = map[string]any{"a": "user"} })
			if path != "" {
				editJSON(t, ".squadai/managed.json", func(doc map[string]any) {
					entry := object(doc, "managed_files", file)
					entry["managed_keys"] = append(entry["managed_keys"].([]any), "my.map")
					object(entry, "managed_paths")["my.map"] = []any{path}
				})
			}
			changeProjectSetup(t, func(setup map[string]any) {
				object(setup, "components")["settings"] = map[string]any{"enabled": true}
				object(setup, "adapters", "vscode-copilot")["settings"] = map[string]any{"my.map": map[string]any{"a": "setup"}}
			})
			var out bytes.Buffer
			err := RunApply([]string{"--no-review"}, &out)
			if got := object(jsonObject(t, file), "my.map")["a"]; got != "user" {
				t.Errorf("my.map.a = %v (%v), want the user's value\n%s", got, err, out.String())
			}
		})
	}
}
