package cli

import (
	"os"
	"path/filepath"
	"reflect"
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
	inTools := map[string]any{"managed_keys": []any{"tools"}, "managed_entries": map[string]any{"tools": []any{"mine"}}}
	for name, c := range map[string]struct {
		file, content string
		record        map[string]any
		off           []string
		named         string
	}{
		"settings of a tool that is off":     {".vscode/settings.json", userSettings, keys("editor.tabSize", "files.exclude"), []string{"adapters", "vscode-copilot"}, "keep"},
		"servers of a tool that is off":      {".cursor/mcp.json", userServer, keys("mcpServers"), []string{"adapters", "cursor"}, "keep"},
		"named server of a tool that is off": {".cursor/mcp.json", userServer, byName, []string{"adapters", "cursor"}, "keep"},
		"server by path":                     {".cursor/mcp.json", userServer, byPath, []string{"adapters", "cursor"}, "keep"},
		"named server without the component": {".cursor/mcp.json", userServer, byName, []string{"components", "mcp"}, "keep"},
		"file that SquadAI never writes":     {"config/secrets.json", `{"key": "user"}` + "\n", keys("key"), nil, ""},
		"entry in such a file":               {"config/tools.json", `{"tools": {"mine": {"a": 1}}}` + "\n", inTools, nil, ""},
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
