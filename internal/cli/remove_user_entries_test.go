package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	userOpenCodeJSON = `{
  "$schema": "https://opencode.ai/config.json",
  "autoupdate": false,
  "mcp": {
    "docs": {"command": ["npx", "docs-server@1.0.0"], "type": "local"},
    "notes": {"command": ["npx", "notes-server@1.0.0"], "type": "local"}
  },
  "plugin": ["@example-org/tools@1.2.3"],
  "theme": "mine"
}
`
	userMCPJSON = `{
  "mcpServers": {
    "docs": {"args": ["docs-server@1.0.0"], "command": "npx"},
    "notes": {"args": ["notes-server@1.0.0"], "command": "npx"}
  }
}
`
	userClaudeSettingsJSON = `{
  "enabledPlugins": {"formatter@team-tools": true},
  "extraKnownMarketplaces": {
    "team-tools": {"source": {"repo": "example-org/claude-plugins", "source": "github"}}
  }
}
`
)

// setUpUserEntries creates a project whose user files already hold entries
// that its SquadAI config declares with the same values, beside others that
// only SquadAI declares.
func setUpUserEntries(t *testing.T) (project string) {
	t.Helper()
	home := t.TempDir()
	project = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Chdir(project)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(project, "opencode.json"), userOpenCodeJSON)
	writeUserFile(t, filepath.Join(project, ".mcp.json"), userMCPJSON)
	writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), userClaudeSettingsJSON)

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-minimal", "--agents=opencode,claude-code", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	editProject(t, project, func(cfg map[string]any) {
		components := cfg["components"].(map[string]any)
		for _, c := range []string{"settings", "mcp", "plugins"} {
			components[c] = map[string]any{"enabled": true}
		}
		cfg["adapters"].(map[string]any)["opencode"] = map[string]any{
			"enabled":  true,
			"settings": map[string]any{"autoupdate": false, "share": "disabled"},
		}
		cfg["mcp"] = map[string]any{
			"docs":   testServer("docs-server@1.0.0"),
			"notes":  testServer("notes-server@1.0.0"),
			"search": testServer("search-server@1.0.0"),
		}
		market := map[string]any{"source": "github", "repo": "example-org/claude-plugins"}
		claudePlugin := func(id string) map[string]any {
			return map[string]any{"enabled": true, "supported_agents": []string{"claude-code"}, "install_method": "claude_plugin", "plugin_id": id, "marketplace": market}
		}
		pkg := func(spec string) map[string]any {
			return map[string]any{"enabled": true, "supported_agents": []string{"opencode"}, "install_method": "package", "package": spec}
		}
		cfg["plugins"] = map[string]any{
			"formatter": claudePlugin("formatter@team-tools"),
			"linter":    claudePlugin("linter@team-tools"),
			"tools":     pkg("npm:@example-org/tools@1.2.3"),
			"extra":     pkg("npm:@example-org/extra@2.0.0"),
		}
	})
	applyProject(t)

	for file, added := range map[string]string{
		"opencode.json":         "@example-org/extra@2.0.0",
		".mcp.json":             "search-server@1.0.0",
		".claude/settings.json": "linter@team-tools",
	} {
		body, err := os.ReadFile(filepath.Join(project, file))
		if err != nil || !bytes.Contains(body, []byte(added)) {
			t.Fatalf("apply should add %s to %s (err=%v):\n%s", added, file, err, body)
		}
	}
	return project
}

func testServer(pkg string) map[string]any {
	return map[string]any{"type": "local", "command": []string{"npx", pkg}, "enabled": true}
}

func editProject(t *testing.T, project string, edit func(cfg map[string]any)) {
	t.Helper()
	path := filepath.Join(project, ".squadai", "project.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	edit(cfg)
	if data, err = json.Marshal(cfg); err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
}

func applyProject(t *testing.T, flags ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunApply(append([]string{"--no-review", "--json"}, flags...), &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
}

func removeProject(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
}

func readProjectJSON(t *testing.T, project, file string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(project, file))
	if err != nil {
		t.Fatalf("%s must survive: %v", file, err)
	}
	return parseJSON(t, string(body))
}

func parseJSON(t *testing.T, body string) (doc map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("parse JSON: %v\n%s", err, body)
	}
	return doc
}

func TestApplyThenRemove_LeavesTheUsersFilesAsTheyWere(t *testing.T) {
	project := setUpUserEntries(t)

	removeProject(t)

	for file, original := range map[string]string{
		"opencode.json":         userOpenCodeJSON,
		".mcp.json":             userMCPJSON,
		".claude/settings.json": userClaudeSettingsJSON,
	} {
		if got, want := readProjectJSON(t, project, file), parseJSON(t, original); !reflect.DeepEqual(got, want) {
			t.Errorf("%s after remove = %v\nwant the user's %v", file, got, want)
		}
	}
}

func TestApplyAfterDroppingDeclarations_KeepsEntriesTheUserAlreadyHad(t *testing.T) {
	project := setUpUserEntries(t)

	editProject(t, project, func(cfg map[string]any) {
		delete(cfg["mcp"].(map[string]any), "notes")
		cfg["plugins"] = map[string]any{}
	})
	applyProject(t)

	claude, userClaude := readProjectJSON(t, project, ".claude/settings.json"), parseJSON(t, userClaudeSettingsJSON)
	for key, want := range userClaude {
		if !reflect.DeepEqual(claude[key], want) {
			t.Errorf(".claude/settings.json %s = %v, want the user's %v", key, claude[key], want)
		}
	}
	opencode, userOpenCode := readProjectJSON(t, project, "opencode.json"), parseJSON(t, userOpenCodeJSON)
	if !reflect.DeepEqual(opencode["plugin"], userOpenCode["plugin"]) {
		t.Errorf("opencode.json plugin = %v, want only the user's %v", opencode["plugin"], userOpenCode["plugin"])
	}
	if opencode["mcp"].(map[string]any)["notes"] == nil {
		t.Errorf("opencode.json lost the user's notes server: %v", opencode["mcp"])
	}
	if servers := readProjectJSON(t, project, ".mcp.json")["mcpServers"].(map[string]any); servers["notes"] == nil {
		t.Errorf(".mcp.json lost the user's notes server: %v", servers)
	}
}

func TestApplyOverChangedDeclaration_NeedsConsentAndTakesOnlyThatEntry(t *testing.T) {
	project := setUpUserEntries(t)
	editProject(t, project, func(cfg map[string]any) {
		cfg["mcp"].(map[string]any)["notes"] = testServer("notes-server@2.0.0")
		settings := cfg["adapters"].(map[string]any)["opencode"].(map[string]any)["settings"].(map[string]any)
		settings["theme"] = "team"
	})
	before := readProjectJSON(t, project, "opencode.json")

	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--json"}, &out); err == nil {
		t.Fatal("apply must not replace the user's entries without consent")
	}
	if got := readProjectJSON(t, project, "opencode.json"); !reflect.DeepEqual(got, before) {
		t.Errorf("a refused apply changed opencode.json: %v", got)
	}

	applyProject(t, "--overwrite-unmanaged")
	opencode := readProjectJSON(t, project, "opencode.json")
	notes := opencode["mcp"].(map[string]any)["notes"].(map[string]any)["command"]
	if opencode["theme"] != "team" || !reflect.DeepEqual(notes, []any{"npx", "notes-server@2.0.0"}) {
		t.Fatalf("theme = %v and notes = %v, want the declared values after consent", opencode["theme"], notes)
	}
	removeProject(t)

	want := parseJSON(t, userOpenCodeJSON)
	delete(want, "theme")
	delete(want["mcp"].(map[string]any), "notes")
	if got := readProjectJSON(t, project, "opencode.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("opencode.json after remove = %v\nwant every user entry consent did not replace: %v", got, want)
	}
	want = parseJSON(t, userMCPJSON)
	delete(want["mcpServers"].(map[string]any), "notes")
	if got := readProjectJSON(t, project, ".mcp.json"); !reflect.DeepEqual(got, want) {
		t.Errorf(".mcp.json after remove = %v\nwant %v", got, want)
	}
}
