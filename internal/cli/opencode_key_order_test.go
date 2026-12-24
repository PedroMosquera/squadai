package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

const unsortedOpenCode = `{
  "theme": "dark",
  "permission": {
    "webfetch": "allow",
    "bash": {
      "npm *": "allow",
      "n*": "deny"
    },
    "edit": "ask"
  },
  "mcp": {
    "zeta": {
      "type": "local",
      "command": [
        "zeta"
      ]
    },
    "alpha": {
      "type": "local",
      "command": [
        "alpha"
      ]
    }
  },
  "autoupdate": false
}
`

// keyPaths lists the object keys of a JSON document in file order, each with
// its parents.
func keyPaths(t *testing.T, data []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func(prefix string) []string
	walk = func(prefix string) []string {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("%v\n%s", err, data)
		}
		var out []string
		switch tok {
		case json.Delim('{'):
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					t.Fatal(err)
				}
				path := prefix + "/" + key.(string)
				out = append(append(out, path), walk(path)...)
			}
			_, _ = dec.Token()
		case json.Delim('['):
			for dec.More() {
				walk(prefix)
			}
			_, _ = dec.Token()
		}
		return out
	}
	return walk("")
}

func TestApplyThenRemove_AC_1_AC_2_OpenCodeKeyOrderSurvives(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	path := filepath.Join(project, "opencode.json")
	writeUserFile(t, path, unsortedOpenCode)
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	run := func(name string, fn func(*bytes.Buffer) error) {
		var out bytes.Buffer
		if err := fn(&out); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out.String())
		}
	}
	apply := func(out *bytes.Buffer) error { return RunApply([]string{"--no-review"}, out) }

	writeProjectFile(t, project, &domain.ProjectConfig{
		Version: 1,
		Adapters: map[string]domain.AdapterConfig{
			string(domain.AgentOpenCode): {Enabled: true, Settings: map[string]any{"share": "disabled"}},
		},
		Components: map[string]domain.ComponentConfig{
			string(domain.ComponentSettings):    {Enabled: true},
			string(domain.ComponentPermissions): {Enabled: true},
			string(domain.ComponentMCP):         {Enabled: true},
			string(domain.ComponentPlugins):     {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{"middle": {Type: "local", Command: []string{"middle"}, Enabled: true}},
		Plugins: map[string]domain.PluginDef{"extra": {
			Enabled: true, InstallMethod: "package", Package: "npm:extra-plugin@1.0.0", SupportedAgents: []string{"opencode"},
		}},
	})

	var preview bytes.Buffer
	if err := RunDiff(nil, &preview); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(preview.String(), "Would update: "+path); n < 4 {
		t.Fatalf("precondition: diff must show all four writers of opencode.json, got %d\n%s", n, preview.String())
	}
	if moved := `-  "theme": "dark"`; strings.Contains(preview.String(), moved) {
		t.Errorf("AC-1: the preview shows a user key moving\n%s", preview.String())
	}

	run("apply", apply)
	applied := read()
	users := keyPaths(t, []byte(unsortedOpenCode))
	isUsers := make(map[string]bool, len(users))
	for _, p := range users {
		isUsers[p] = true
	}
	var kept, added []string
	for _, p := range keyPaths(t, applied) {
		if isUsers[p] {
			kept = append(kept, p)
		} else {
			added = append(added, p)
		}
	}
	for _, want := range []string{"/mcp/middle", "/plugin", "/share", "/permission/bash/sudo rm*"} {
		if !strings.Contains(strings.Join(added, "\n")+"\n", want+"\n") {
			t.Fatalf("precondition: every writer of opencode.json must run; %s is missing\n%s", want, applied)
		}
	}
	if got, want := strings.Join(kept, "\n"), strings.Join(users, "\n"); got != want {
		t.Errorf("AC-1: apply moved the user's keys\n got:\n%s\nwant:\n%s", got, want)
	}

	run("second apply", apply)
	if again := read(); !bytes.Equal(again, applied) {
		t.Errorf("AC-2: the second apply changed the file\nfirst:\n%s\nsecond:\n%s", applied, again)
	}

	run("remove", func(out *bytes.Buffer) error { return RunRemove([]string{"--force"}, out) })
	if got := string(read()); got != unsortedOpenCode {
		t.Errorf("AC-1: remove must give the user's file back\n got:\n%s\nwant:\n%s", got, unsortedOpenCode)
	}
}
