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
    "notes": {"command": ["npx", "notes-server@1.0.0"], "type": "local"}
  },
  "plugin": ["@example-org/tools@1.2.3"],
  "theme": "mine"
}
`
	userMCPJSON = `{
  "mcpServers": {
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
			"notes":  map[string]any{"type": "local", "command": []string{"npx", "notes-server@1.0.0"}, "enabled": true},
			"search": map[string]any{"type": "local", "command": []string{"npx", "search-server@1.0.0"}, "enabled": true},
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

func applyProject(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
}

// wantUserValues checks that every top-level key of the user's original file
// is back to the user's value.
func wantUserValues(t *testing.T, project, file, original string) {
	t.Helper()
	var want, got map[string]any
	if err := json.Unmarshal([]byte(original), &want); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(project, file))
	if err != nil {
		t.Errorf("%s must survive: %v", file, err)
		return
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	for key := range want {
		if !reflect.DeepEqual(got[key], want[key]) {
			t.Errorf("%s: %s = %v, want the user's %v", file, key, got[key], want[key])
		}
	}
}

func TestApplyThenRemove_KeepsEntriesTheUserAlreadyHad(t *testing.T) {
	project := setUpUserEntries(t)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}

	wantUserValues(t, project, "opencode.json", userOpenCodeJSON)
	wantUserValues(t, project, ".mcp.json", userMCPJSON)
	wantUserValues(t, project, ".claude/settings.json", userClaudeSettingsJSON)
}

func TestApplyAfterDroppingDeclarations_KeepsEntriesTheUserAlreadyHad(t *testing.T) {
	project := setUpUserEntries(t)

	editProject(t, project, func(cfg map[string]any) {
		delete(cfg["mcp"].(map[string]any), "notes")
		cfg["plugins"] = map[string]any{}
	})
	applyProject(t)

	wantUserValues(t, project, ".claude/settings.json", userClaudeSettingsJSON)
	for file, own := range map[string][]string{
		"opencode.json": {"notes-server@1.0.0", "@example-org/tools@1.2.3"},
		".mcp.json":     {"notes-server@1.0.0"},
	} {
		body, err := os.ReadFile(filepath.Join(project, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range own {
			if !bytes.Contains(body, []byte(entry)) {
				t.Errorf("%s lost the user's %s:\n%s", file, entry, body)
			}
		}
		if bytes.Contains(body, []byte("@example-org/extra@2.0.0")) {
			t.Errorf("%s keeps a package only SquadAI declared:\n%s", file, body)
		}
	}
}
