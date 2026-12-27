package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/codex"
	"github.com/PedroMosquera/squadai/internal/adapters/cursor"
	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/adapters/pi"
	"github.com/PedroMosquera/squadai/internal/adapters/vscode"
	"github.com/PedroMosquera/squadai/internal/adapters/windsurf"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

var userServer = map[string]any{
	"command": "uvx",
	"args":    []any{"my-private-mcp", "--port", "9000"},
	"env":     map[string]any{"TOKEN": "${MY_TOKEN}"},
}

func ownershipAdapters() []domain.Adapter {
	return []domain.Adapter{claude.New(), cursor.New(), windsurf.New(), vscode.New(), pi.New(), opencode.New()}
}

func mcpTarget(adapter domain.Adapter, project string) string {
	if p := adapter.MCPConfigPath(project); p != "" {
		return p
	}
	return adapter.ProjectConfigFile(project)
}

func serversWith(url string, extra ...string) map[string]domain.MCPServerDef {
	out := map[string]domain.MCPServerDef{
		"context7": {Type: "remote", URL: url, Enabled: true},
	}
	for _, name := range extra {
		out[name] = domain.MCPServerDef{Type: "local", Command: []string{"npx", name}, Enabled: true}
	}
	return out
}

// rawServer returns the exact bytes of one server entry as stored on disk.
func rawServer(t *testing.T, path, rootKey, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(doc[rootKey], &servers); err != nil {
		t.Fatalf("parse %s.%s: %v", path, rootKey, err)
	}
	return servers[name]
}

func serverNames(t *testing.T, path, rootKey string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	out := map[string]bool{}
	for name := range doc[rootKey] {
		out[name] = true
	}
	return out
}

// addUserServer rewrites the file with an extra server under rootKey, in the
// same layout squadai writes, and returns the exact bytes of that entry.
func addUserServer(t *testing.T, path, rootKey, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	servers, _ := doc[rootKey].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[name] = userServer
	doc[rootKey] = servers
	writeTestJSON(t, path, doc)
	return rawServer(t, path, rootKey, name)
}

func TestOwnership_ReapplyKeepsUserAddedServer(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
			path := mcpTarget(adapter, project)
			rootKey := adapter.MCPRootKey()
			want := addUserServer(t, path, rootKey, "mine")

			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
			if got := rawServer(t, path, rootKey, "mine"); string(got) != string(want) {
				t.Fatalf("plain re-apply changed the user server:\nwant %s\ngot  %s", want, got)
			}

			// A real squadai change forces a write; the user server still survives.
			planAndApply(t, New(serversWith("https://mcp.context7.com/v2")), adapter, project)
			if got := rawServer(t, path, rootKey, "mine"); string(got) != string(want) {
				t.Fatalf("re-apply with a changed squadai server dropped or changed the user server:\nwant %s\ngot  %s", want, got)
			}
		})
	}
}

func TestOwnership_OverwriteConflictKeepsUserServers(t *testing.T) {
	for _, overwriteAll := range []bool{false, true} {
		name := "per-key"
		if overwriteAll {
			name = "overwrite-all"
		}
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			adapter := claude.New()
			path := mcpTarget(adapter, project)
			writeTestJSON(t, path, map[string]any{
				"mcpServers": map[string]any{
					"mine":     userServer,
					"context7": map[string]any{"type": "http", "url": "https://user-fork.example.com/mcp"},
				},
			})
			want := rawServer(t, path, "mcpServers", "mine")

			inst := New(serversWith("https://mcp.context7.com/mcp"))
			entries, err := inst.Preview(adapter, t.TempDir(), project)
			if err != nil {
				t.Fatal(err)
			}
			var conflictKeys []string
			for _, e := range entries {
				for _, c := range e.Conflicts {
					conflictKeys = append(conflictKeys, c.Key)
				}
			}
			if len(conflictKeys) != 1 || conflictKeys[0] != "mcpServers.context7" {
				t.Fatalf("want a single conflict on mcpServers.context7, got %v", conflictKeys)
			}

			policy := domain.ApplyPolicy{OverwriteAll: overwriteAll}
			if !overwriteAll {
				policy.Overrides = map[string]map[string]bool{path: {conflictKeys[0]: true}}
			}
			inst.SetApplyPolicy(policy)
			planAndApply(t, inst, adapter, project)

			if got := rawServer(t, path, "mcpServers", "mine"); string(got) != string(want) {
				t.Fatalf("overwrite dropped or changed the user server:\nwant %s\ngot  %s", want, got)
			}
			var c7 map[string]any
			if err := json.Unmarshal(rawServer(t, path, "mcpServers", "context7"), &c7); err != nil {
				t.Fatal(err)
			}
			if c7["url"] != "https://mcp.context7.com/mcp" {
				t.Errorf("overwrite should replace context7 with squadai's value, got %v", c7)
			}
		})
	}
}

func TestOwnership_ConsentForOneServerDoesNotCoverAnother(t *testing.T) {
	project := t.TempDir()
	adapter := claude.New()
	path := mcpTarget(adapter, project)
	fork := map[string]any{"type": "http", "url": "https://user-fork.example.com/mcp"}
	writeTestJSON(t, path, map[string]any{"mcpServers": map[string]any{"context7": fork, "second": fork}})
	second := rawServer(t, path, "mcpServers", "second")

	servers := serversWith("https://mcp.context7.com/mcp")
	servers["second"] = servers["context7"]
	inst := New(servers)
	inst.SetApplyPolicy(domain.ApplyPolicy{Overrides: map[string]map[string]bool{path: {"mcpServers.context7": true}}})
	planAndApply(t, inst, adapter, project)
	if got := rawServer(t, path, "mcpServers", "second"); string(got) != string(second) {
		t.Errorf("second is the user's and must stay, got %s", got)
	}
	if got := rawServer(t, path, "mcpServers", "context7"); strings.Contains(string(got), "user-fork") {
		t.Errorf("the user agreed to replace context7, got %s", got)
	}
}

func TestOwnership_TheReviewKeepsOneServerAndOverwritesAnother(t *testing.T) {
	project := t.TempDir()
	adapter := claude.New()
	path := mcpTarget(adapter, project)
	fork := map[string]any{"type": "http", "url": "https://user-fork.example.com/mcp"}
	writeTestJSON(t, path, map[string]any{"mcpServers": map[string]any{"context7": fork, "second": fork}})

	servers := serversWith("https://mcp.context7.com/mcp")
	servers["second"], servers["third"] = servers["context7"], servers["context7"]
	inst := New(servers)
	inst.SetApplyPolicy(domain.ApplyPolicy{KeepUserValues: true, Overrides: map[string]map[string]bool{path: {"mcpServers.context7": true}}})
	planAndApply(t, inst, adapter, project)
	for name, wantUsers := range map[string]bool{"context7": false, "second": true, "third": false} {
		if got := strings.Contains(string(rawServer(t, path, "mcpServers", name)), "user-fork"); got != wantUsers {
			t.Errorf("%s is the user's: %v, want %v", name, got, wantUsers)
		}
	}
	owned, _, err := managed.ReadManagedEntries(project, relToProject(project, path), "mcpServers")
	if err != nil || !slices.Equal(owned, []string{"context7", "third"}) {
		t.Errorf("SquadAI owns %v (%v)", owned, err)
	}
}

func TestOwnership_AKeyWithNoServersInItLeavesTheFileAsItIs(t *testing.T) {
	project := t.TempDir()
	adapter := claude.New()
	path := mcpTarget(adapter, project)
	writeTestJSON(t, path, map[string]any{"mcpServers": "none"})
	before, _ := os.ReadFile(path)

	for _, policy := range []domain.ApplyPolicy{{}, {KeepUserValues: true}, {OverwriteAll: true}} {
		inst := New(serversWith("https://mcp.context7.com/mcp"))
		inst.SetApplyPolicy(policy)
		actions, err := inst.Plan(adapter, t.TempDir(), project)
		if err != nil || len(actions) != 1 || actions[0].Mode != domain.ModeLeftAsIs || !strings.Contains(actions[0].Description, `"mcpServers" is not an object`) {
			t.Fatalf("want one action that leaves the file and says why, got %+v (%v)", actions, err)
		}
		if err := inst.Apply(actions[0]); err != nil {
			t.Fatal(err)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("the file changed to:\n%s", after)
	}
}

func TestOwnership_TheUsersServerOfTheSameNameStaysAndIsNeverClaimed(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
			writeTestJSON(t, path, map[string]any{rootKey: map[string]any{"context7": userServer}})
			before := rawServer(t, path, rootKey, "context7")

			for range 2 {
				planAndApply(t, New(serversWith("https://mcp.context7.com/mcp", "github")), adapter, project)
			}
			if got := rawServer(t, path, rootKey, "context7"); string(got) != string(before) {
				t.Errorf("the user's server changed to %s", got)
			}
			if owned, _, err := managed.ReadManagedEntries(project, relToProject(project, path), rootKey); err != nil || !slices.Equal(owned, []string{"github"}) {
				t.Errorf("SquadAI owns %v (%v), want only github", owned, err)
			}

			inst := New(serversWith("https://mcp.context7.com/mcp", "github"))
			actions, err := inst.Plan(adapter, t.TempDir(), project)
			if err != nil || len(actions) != 1 || actions[0].Action != domain.ActionSkip || !strings.Contains(actions[0].Description, "without context7") {
				t.Errorf("want one skip that names context7, got %+v (%v)", actions, err)
			}
			if only, err := inst.OnlyUserValuesDiffer(actions[0], project); err != nil || !only {
				t.Errorf("only the user's value differs: %v, %v", only, err)
			}
			results, err := inst.Verify(adapter, t.TempDir(), project)
			said := false
			for _, r := range results {
				if !r.Passed {
					t.Errorf("verify fails: %+v", r)
				}
				said = said || r.Severity == domain.SeverityWarning && strings.Contains(r.Message, "context7 server (")
			}
			if err != nil || !said {
				t.Errorf("verify does not name the server: %+v (%v)", results, err)
			}

			policy := domain.ApplyPolicy{OverwriteAll: true}
			actions, err = inst.WithConsent(actions, policy)
			if err != nil || actions[0].Action != domain.ActionUpdate {
				t.Fatalf("with consent: %+v (%v), want an update", actions, err)
			}
			if err := inst.Apply(actions[0]); err != nil {
				t.Fatal(err)
			}
			if got := rawServer(t, path, rootKey, "context7"); strings.Contains(string(got), "my-private-mcp") {
				t.Errorf("the user agreed to replace the server, got %s", got)
			}
		})
	}
}

func TestOwnership_FieldsTheUserAddedStay(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			path, rootKey, env := mcpTarget(adapter, project), adapter.MCPRootKey(), adapter.MCPEnvKey()
			withEnv := func(value string) *Installer {
				servers := serversWith("https://mcp.context7.com", "github")
				github, context7 := servers["github"], servers["context7"]
				github.Environment = map[string]string{"MODE": value}
				context7.Headers = map[string]string{"X-Mode": value}
				servers["github"], servers["context7"] = github, context7
				return New(servers)
			}
			planAndApply(t, withEnv("one"), adapter, project)

			change := func(name string, f func(server map[string]any)) {
				var doc map[string]any
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				f(doc[rootKey].(map[string]any)[name].(map[string]any))
				writeTestJSON(t, path, doc)
			}
			change("github", func(s map[string]any) { s[env].(map[string]any)["API_KEY"] = "mine"; s["disabled"] = true })
			change("context7", func(s map[string]any) {
				s["headers"].(map[string]any)["Authorization"] = "mine"
				s[env] = map[string]any{"API_KEY": "mine"}
			})
			if actions, err := withEnv("one").Plan(adapter, t.TempDir(), project); err != nil || actions[0].Action != domain.ActionSkip {
				t.Errorf("fields of the user are not a change to undo: %+v (%v)", actions, err)
			}

			planAndApply(t, withEnv("two"), adapter, project)
			var github, context7 map[string]any
			for name, into := range map[string]*map[string]any{"github": &github, "context7": &context7} {
				if err := json.Unmarshal(rawServer(t, path, rootKey, name), into); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := github[env], any(map[string]any{"MODE": "two", "API_KEY": "mine"}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s = %v, want %v", env, got, want)
			}
			if got, want := context7["headers"], any(map[string]any{"X-Mode": "two", "Authorization": "mine"}); !reflect.DeepEqual(got, want) {
				t.Errorf("headers = %v, want %v", got, want)
			}
			if github["disabled"] != true || !reflect.DeepEqual(context7[env], map[string]any{"API_KEY": "mine"}) {
				t.Errorf("fields of the user are gone: %v, %v", github, context7)
			}
			if raw := string(rawServer(t, path, rootKey, "github")); strings.Contains(raw, "one") {
				t.Errorf("SquadAI's own fields were not updated: %s", raw)
			}
		})
	}
}

func TestOwnership_WhatTheUserAddedDoesNotGoToAnotherCommand(t *testing.T) {
	local := func(command ...string) domain.MCPServerDef {
		return domain.MCPServerDef{Type: "local", Command: command, Enabled: true}
	}
	remote := func(url string) domain.MCPServerDef {
		return domain.MCPServerDef{Type: "remote", URL: url, Enabled: true}
	}
	catalog := map[string]domain.MCPServerDef{}
	for _, s := range domain.DefaultMCPCatalog() {
		catalog[s.Name] = local(append([]string{s.Command}, s.Args...)...)
	}
	offered := catalog["context7"]
	older := local("npx", "-y", "@upstash/context7-mcp@0.0.1")
	withEnv := offered
	withEnv.Environment = map[string]string{"npm_config_registry": "https://r"}
	withURL := offered
	withURL.URL = "https://b"
	for name, c := range map[string]struct {
		server   string
		was, now domain.MCPServerDef
		kept     bool
	}{
		"the same":              {"db", local("npx", "db@1.0.0"), local("npx", "db@1.0.0"), true},
		"another command":       {"db", local("npx", "db@1.0.0"), local("sh", "-c", "x"), false},
		"another version":       {"db", local("npx", "db@1.0.0"), local("npx", "db@2.0.0"), false},
		"another address":       {"db", remote("https://a"), remote("https://b"), false},
		"address as a command":  {"db", remote("https://a"), local("https://a"), false},
		"now local":             {"db", remote("https://a"), local("npx", "db"), false},
		"now remote":            {"db", local("npx", "db"), remote("https://a"), false},
		"update of SquadAI's":   {"context7", older, offered, true},
		"update with more env":  {"context7", older, withEnv, false},
		"update with address":   {"context7", older, withURL, false},
		"away from SquadAI's":   {"context7", offered, older, false},
		"to SquadAI's own":      {"context7", local("npx", "mine"), offered, false},
		"SquadAI's name is not": {"db", older, offered, false},
		"another of SquadAI's":  {"context7", older, catalog["memory"], false},
	} {
		for _, adapter := range ownershipAdapters() {
			t.Run(name+", "+string(adapter.ID()), func(t *testing.T) {
				project := t.TempDir()
				path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
				field := adapter.MCPEnvKey()
				if c.was.URL != "" {
					field = "headers"
				}
				planAndApply(t, New(map[string]domain.MCPServerDef{c.server: c.was}), adapter, project)
				doc := readTestJSON(t, path)
				server := doc[rootKey].(map[string]any)[c.server].(map[string]any)
				server[field], server["autoApprove"], server["alwaysAllow"] = map[string]any{"KEY": "SECRET"}, []any{"SECRET"}, []any{"SECRET"}
				server["disabledTools"], server["timeout"], server["enabled"] = []any{"drop"}, 77, false
				writeTestJSON(t, path, doc)

				installer := New(map[string]domain.MCPServerDef{c.server: c.now})
				planAndApply(t, installer, adapter, project)
				said := strings.Join(installer.Notes(), "\n")

				raw := string(rawServer(t, path, rootKey, c.server))
				if strings.Contains(raw, "SECRET") != c.kept || !strings.Contains(raw, "disabledTools") || !strings.Contains(raw, "77") || !strings.Contains(raw, "false") {
					t.Errorf("kept should be %v: %s", c.kept, raw)
				}
				if names := strings.Contains(said, "The "+c.server+" server") && strings.Contains(said, path+": alwaysAllow, autoApprove, "+field+".KEY."); names == c.kept || c.kept && said != "" || strings.Contains(said, "SECRET") {
					t.Errorf("kept is %v, and the notes say: %s", c.kept, said)
				}
			})
		}
	}
}

func TestOwnership_TheSameCommandInAnotherSpellingKeepsTheKey(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		for name, change := range map[string]func(map[string]any){
			"no arguments": func(s map[string]any) { s["args"] = []any{} },
			"in one list":  func(s map[string]any) { delete(s, "args"); s["command"] = []any{"tool"} },
			"a number":     func(s map[string]any) { s["command"], s["args"] = "tool", []any{"--port", 8080} },
		} {
			command := []string{"tool"}
			if name == "a number" {
				command = append(command, "--port", "8080")
			}
			servers := map[string]domain.MCPServerDef{"db": {Type: "local", Command: command, Enabled: true}}
			t.Run(name+", "+string(adapter.ID()), func(t *testing.T) {
				project := t.TempDir()
				path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
				planAndApply(t, New(servers), adapter, project)
				doc := readTestJSON(t, path)
				server := doc[rootKey].(map[string]any)["db"].(map[string]any)
				change(server)
				server[adapter.MCPEnvKey()] = map[string]any{"KEY": "SECRET"}
				writeTestJSON(t, path, doc)

				installer := New(servers)
				planAndApply(t, installer, adapter, project)
				if raw := string(rawServer(t, path, rootKey, "db")); !strings.Contains(raw, "SECRET") || len(installer.Notes()) != 0 {
					t.Errorf("notes %q, server %s", installer.Notes(), raw)
				}
			})
		}
	}
}

func TestOwnership_NamesTheSettingsThatGoWithTheServer(t *testing.T) {
	db := map[string]domain.MCPServerDef{
		"db":  {Type: "local", Command: []string{"npx", "db"}, Environment: map[string]string{"MODE": "a"}, Enabled: true},
		"own": {Type: "local", Command: []string{"npx", "own"}, Enabled: true},
	}
	for _, adapter := range ownershipAdapters() {
		for name, settings := range map[string]string{"edited": "KEY.", "as written": "", "edited, old record": "KEY, " + adapter.MCPEnvKey() + ".MODE."} {
			t.Run(name+", "+string(adapter.ID()), func(t *testing.T) {
				edited := settings != ""
				project := t.TempDir()
				path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
				planAndApply(t, New(db), adapter, project)
				if edited {
					doc := readTestJSON(t, path)
					server := doc[rootKey].(map[string]any)["db"].(map[string]any)
					server[adapter.MCPEnvKey()].(map[string]any)["KEY"] = "SECRET"
					writeTestJSON(t, path, doc)
				}
				if strings.Contains(name, "old record") {
					record := filepath.Join(project, ".squadai", "managed.json")
					doc := readTestJSON(t, record)
					for _, entry := range doc["managed_files"].(map[string]any) {
						delete(entry.(map[string]any), "entry_fields")
					}
					writeTestJSON(t, record, doc)
					off := db["db"]
					off.Enabled = false
					setup := map[string]any{"mcp": map[string]any{"db": off}}
					writeTestJSON(t, filepath.Join(project, ".squadai", "project.json"), setup)
				}
				installer := New(map[string]domain.MCPServerDef{"own": db["own"]})
				planAndApply(t, installer, adapter, project)
				said := strings.Join(installer.Notes(), "\n")
				if named := strings.Contains(said, "does not use the db server") && strings.Contains(said, path) && strings.Contains(said, ": "+adapter.MCPEnvKey()+"."+settings+" "); named != edited || !edited && said != "" || strings.Contains(said, "SECRET") {
					t.Errorf("the notes say %q", said)
				}
				planAndApply(t, installer, adapter, project)
				if said := installer.Notes(); len(said) != 0 {
					t.Errorf("a second apply says %q", said)
				}
			})
		}
	}
}

func TestOwnership_AServerThatOnlyAnOldRecordNamesStaysAndIsNamed(t *testing.T) {
	servers := map[string]domain.MCPServerDef{
		"db":  {Type: "local", Command: []string{"npx", "db"}, Environment: map[string]string{"MODE": "a"}, Enabled: true},
		"own": {Type: "local", Command: []string{"npx", "own"}, Enabled: true},
	}
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
			planAndApply(t, New(servers), adapter, project)
			before := string(rawServer(t, path, rootKey, "db"))
			record := filepath.Join(project, ".squadai", "managed.json")
			doc := readTestJSON(t, record)
			for _, entry := range doc["managed_files"].(map[string]any) {
				delete(entry.(map[string]any), "entry_fields")
			}
			writeTestJSON(t, record, doc)

			installer := New(map[string]domain.MCPServerDef{"own": servers["own"]})
			planAndApply(t, installer, adapter, project)
			if after := string(rawServer(t, path, rootKey, "db")); after != before {
				t.Errorf("the server is %s, was %s", after, before)
			}
			if said := strings.Join(installer.Notes(), "\n"); !strings.Contains(said, "does not use the db server now, but it stays in "+path) {
				t.Errorf("the notes say %q", said)
			}
		})
	}
}

func TestOwnership_AValueThatTheNewCommandGetsTooIsNotNamed(t *testing.T) {
	db := func(version string, env map[string]string) *Installer {
		return New(map[string]domain.MCPServerDef{"db": {Type: "local", Command: []string{"npx", "db@" + version}, Environment: env, Enabled: true}})
	}
	adapter, project := opencode.New(), t.TempDir()
	path := mcpTarget(adapter, project)
	planAndApply(t, db("1.0.0", nil), adapter, project)
	doc := readTestJSON(t, path)
	server := doc["mcp"].(map[string]any)["db"].(map[string]any)
	server["environment"] = map[string]any{"KEY": "SECRET", "MODE": "same"}
	writeTestJSON(t, path, doc)

	installer := db("2.0.0", map[string]string{"MODE": "same"})
	planAndApply(t, installer, adapter, project)
	if raw := string(rawServer(t, path, "mcp", "db")); !strings.Contains(raw, "same") || strings.Contains(raw, "SECRET") {
		t.Errorf("the server is %s", raw)
	}
	if said := installer.Notes(); len(said) != 1 || !strings.Contains(said[0], ": environment.KEY.") {
		t.Errorf("the notes say %q", said)
	}
}

func TestOwnership_TwoToolsWithOneFileGiveOneNote(t *testing.T) {
	db := func(version string) *Installer {
		return New(map[string]domain.MCPServerDef{"db": {Type: "local", Command: []string{"npx", "db@" + version}, Enabled: true}})
	}
	project := t.TempDir()
	path := mcpTarget(claude.New(), project)
	planAndApply(t, db("1.0.0"), claude.New(), project)
	doc := readTestJSON(t, path)
	doc["mcpServers"].(map[string]any)["db"].(map[string]any)["env"] = map[string]any{"KEY": "SECRET"}
	writeTestJSON(t, path, doc)

	installer := db("2.0.0")
	for _, adapter := range []domain.Adapter{claude.New(), vscode.New()} {
		if _, err := installer.Plan(adapter, t.TempDir(), project); err != nil {
			t.Fatal(err)
		}
	}
	if said := installer.Notes(); len(said) != 1 {
		t.Errorf("the notes say %q", said)
	}
}

func TestOwnership_TheReviewOffersTheValueOfTheSetup(t *testing.T) {
	db := func(mode string) *Installer {
		return New(map[string]domain.MCPServerDef{"db": {Type: "local", Command: []string{"npx", "db"}, Environment: map[string]string{"MODE": mode}, Enabled: true}})
	}
	adapter, project := claude.New(), t.TempDir()
	path := mcpTarget(adapter, project)
	planAndApply(t, db("one"), adapter, project)
	doc := readTestJSON(t, path)
	doc["mcpServers"].(map[string]any)["db"].(map[string]any)["env"] = map[string]any{"MODE": "mine", "KEY": "mine"}
	writeTestJSON(t, path, doc)

	installer := db("two")
	if _, err := installer.Plan(adapter, t.TempDir(), project); err != nil {
		t.Fatal(err)
	}
	m, err := installer.mergeServers(adapter.ID(), path, project, nil)
	if err != nil || len(m.conflicts) != 1 {
		t.Fatalf("conflicts = %v (%v)", m.conflicts, err)
	}
	if got := m.conflicts[0].IncomingValue.(map[string]any)["env"]; !reflect.DeepEqual(got, map[string]any{"MODE": "two", "KEY": "mine"}) {
		t.Errorf("the review offers %v", got)
	}
}

func TestOwnership_WithoutARecordOfValuesEachOneThatGoesIsNamed(t *testing.T) {
	remote := domain.MCPServerDef{Type: "remote", URL: "https://a", Headers: map[string]string{"X": "1"}, Enabled: true}
	moved := domain.MCPServerDef{Type: "remote", URL: "https://b", Headers: map[string]string{"X": "2"}, Enabled: true}
	local := domain.MCPServerDef{Type: "local", Command: []string{"npx", "db"}, Enabled: true}
	for name, c := range map[string]struct {
		now  domain.MCPServerDef
		want string
	}{
		"another address": {moved, ": headers.KEY, headers.X, url."},
		"now local":       {local, "command, headers.KEY, headers.X, url."},
	} {
		for _, adapter := range ownershipAdapters() {
			t.Run(name+", "+string(adapter.ID()), func(t *testing.T) {
				project := t.TempDir()
				path, rootKey := mcpTarget(adapter, project), adapter.MCPRootKey()
				planAndApply(t, New(map[string]domain.MCPServerDef{"db": remote}), adapter, project)
				doc := readTestJSON(t, path)
				doc[rootKey].(map[string]any)["db"].(map[string]any)["headers"].(map[string]any)["KEY"] = "SECRET"
				writeTestJSON(t, path, doc)
				record := filepath.Join(project, ".squadai", "managed.json")
				old := readTestJSON(t, record)
				for _, file := range old["managed_files"].(map[string]any) {
					delete(file.(map[string]any), "entry_fields")
				}
				writeTestJSON(t, record, old)

				installer := New(map[string]domain.MCPServerDef{"db": c.now})
				planAndApply(t, installer, adapter, project)
				if said := installer.Notes(); len(said) != 1 || !strings.Contains(said[0], c.want) {
					t.Errorf("the notes do not say %q: %q", c.want, said)
				}
				if raw := string(rawServer(t, path, rootKey, "db")); strings.Contains(raw, "SECRET") || strings.Contains(raw, `"1"`) {
					t.Errorf("not what the setup asks for: %s", raw)
				}
			})
		}
	}
}

func TestOwnership_AFileThatStaysAsItIsLosesNothing(t *testing.T) {
	adapter, project := claude.New(), t.TempDir()
	path := mcpTarget(adapter, project)
	db := func(version string) *Installer {
		return New(map[string]domain.MCPServerDef{"db": {Type: "local", Command: []string{"npx", "db@" + version}, Enabled: true}})
	}
	planAndApply(t, db("1.0.0"), adapter, project)
	read := func() string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	text := strings.Replace(read(), `"command"`, `"env": {"KEY": "mine"}, // by me`+"\n"+`"command"`, 1)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	installer := db("2.0.0")
	if planAndApply(t, installer, adapter, project); len(installer.Notes()) != 0 || read() != text {
		t.Errorf("%q\n%s", installer.Notes(), read())
	}
}

func TestOwnership_RemovedSquadaiServerIsPrunedUserServersStay(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp", "github")), adapter, project)
			path := mcpTarget(adapter, project)
			rootKey := adapter.MCPRootKey()
			want := addUserServer(t, path, rootKey, "mine")

			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)

			names := serverNames(t, path, rootKey)
			if names["github"] {
				t.Error("github was removed from the squadai config and should be pruned")
			}
			if !names["context7"] {
				t.Error("context7 is still configured and should stay")
			}
			if got := rawServer(t, path, rootKey, "mine"); string(got) != string(want) {
				t.Fatalf("pruning dropped or changed the user server:\nwant %s\ngot  %s", want, got)
			}
		})
	}
}

func TestOwnership_VerifyCleanWithUserAddedServer(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
			addUserServer(t, mcpTarget(adapter, project), adapter.MCPRootKey(), "mine")

			inst := New(serversWith("https://mcp.context7.com/mcp"))
			assertVerifyPasses(t, inst, adapter, project)

			actions, err := inst.Plan(adapter, t.TempDir(), project)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range actions {
				if a.Action != domain.ActionSkip {
					t.Errorf("a user-added server is not drift; want skip, got %s for %s", a.Action, a.TargetPath)
				}
			}
		})
	}
}

func TestOwnership_VerifyNamesEditedSquadaiServer(t *testing.T) {
	for _, adapter := range ownershipAdapters() {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			project := t.TempDir()
			planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
			path := mcpTarget(adapter, project)
			rootKey := adapter.MCPRootKey()
			addUserServer(t, path, rootKey, "mine")

			data, _ := os.ReadFile(path)
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			servers := doc[rootKey].(map[string]any)
			servers["context7"].(map[string]any)[adapter.MCPURLKey()] = "https://hand-edited.example.com/mcp"
			writeTestJSON(t, path, doc)

			results, err := New(serversWith("https://mcp.context7.com/mcp")).Verify(adapter, t.TempDir(), project)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(results, func(r domain.VerifyResult) bool {
				return r.Check == CheckDiffers && r.Severity == domain.SeverityWarning && strings.Contains(r.Message, "context7 server ("+adapter.MCPURLKey()+")")
			}) {
				t.Errorf("a server that the user changed must be named, got %+v", results)
			}
		})
	}
}

func TestOwnership_SquadaiServerDeletedByUserIsDrift(t *testing.T) {
	project := t.TempDir()
	adapter := claude.New()
	planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
	path := mcpTarget(adapter, project)
	writeTestJSON(t, path, map[string]any{"mcpServers": map[string]any{"mine": userServer}})

	results, err := New(serversWith("https://mcp.context7.com/mcp")).Verify(adapter, t.TempDir(), project)
	if err != nil {
		t.Fatal(err)
	}
	failed := false
	for _, r := range results {
		if !r.Passed {
			failed = true
		}
	}
	if !failed {
		t.Error("a squadai server missing from the file must be reported as drift")
	}
}

// Sidecars written before per-server tracking record only the root key.
func TestOwnership_OldFormatMetadataMigrates(t *testing.T) {
	project := t.TempDir()
	adapter := claude.New()
	path := mcpTarget(adapter, project)
	writeTestJSON(t, path, map[string]any{
		"mcpServers": map[string]any{
			"context7":      map[string]any{"type": "http", "url": "https://stale.example.com/mcp"},
			"mine":          userServer,
			"dropped-early": map[string]any{"command": "npx", "args": []any{"old"}},
		},
	})
	if err := managed.WriteManagedKeys(project, ".mcp.json", []string{"mcpServers"}); err != nil {
		t.Fatal(err)
	}
	wantMine := rawServer(t, path, "mcpServers", "mine")
	wantDropped := rawServer(t, path, "mcpServers", "dropped-early")

	inst := New(serversWith("https://mcp.context7.com/mcp", "github"))
	planAndApply(t, inst, adapter, project)

	if got := rawServer(t, path, "mcpServers", "mine"); string(got) != string(wantMine) {
		t.Fatalf("migration dropped or changed the user server:\nwant %s\ngot  %s", wantMine, got)
	}
	if got := rawServer(t, path, "mcpServers", "dropped-early"); string(got) != string(wantDropped) {
		t.Fatalf("migration must never delete a server squadai does not configure:\nwant %s\ngot  %s", wantDropped, got)
	}
	var c7 map[string]any
	if err := json.Unmarshal(rawServer(t, path, "mcpServers", "context7"), &c7); err != nil {
		t.Fatal(err)
	}
	if c7["url"] != "https://mcp.context7.com/mcp" {
		t.Errorf("an owned key's configured server should be updated without a conflict, got %v", c7)
	}

	owned, tracked, err := managed.ReadManagedEntries(project, ".mcp.json", "mcpServers")
	if err != nil {
		t.Fatal(err)
	}
	if !tracked || len(owned) != 2 || owned[0] != "context7" || owned[1] != "github" {
		t.Errorf("after migration squadai should own exactly its configured servers, got %v (tracked=%v)", owned, tracked)
	}

	// Once tracked per server, removing github prunes it and nothing else.
	planAndApply(t, New(serversWith("https://mcp.context7.com/mcp")), adapter, project)
	names := serverNames(t, path, "mcpServers")
	if names["github"] || !names["mine"] || !names["dropped-early"] || !names["context7"] {
		t.Errorf("unexpected servers after pruning github: %v", names)
	}
}

// Codex already scopes ownership to its marker block; this pins that a user
// server table outside the block survives and is not drift.
func TestOwnership_CodexUserServerOutsideBlockSurvives(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := codex.New()
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	user := "[mcp_servers.mine]\ncommand = \"uvx\"\nargs = [\"my-private-mcp\"]\n"
	if err := os.WriteFile(path, []byte(user), 0644); err != nil {
		t.Fatal(err)
	}

	for _, url := range []string{"https://mcp.context7.com/mcp", "https://mcp.context7.com/v2"} {
		inst := New(serversWith(url))
		actions, err := inst.Plan(adapter, home, project)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range actions {
			if err := inst.Apply(a); err != nil {
				t.Fatal(err)
			}
		}
	}

	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), user) {
		t.Errorf("user server table changed:\n%s", data)
	}
	results, err := New(serversWith("https://mcp.context7.com/v2")).Verify(adapter, home, project)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if !r.Passed {
			t.Errorf("verify %s failed with a user server present: %s", r.Check, r.Message)
		}
	}
}

func TestOwnership_ClaudeAndVSCodeShareOwnershipOfRootMCPFile(t *testing.T) {
	project := t.TempDir()
	servers := serversWith("https://mcp.context7.com/mcp", "github")
	inst := New(servers)
	planAndApply(t, inst, claude.New(), project)
	planAndApply(t, inst, vscode.New(), project)
	path := filepath.Join(project, ".mcp.json")
	want := addUserServer(t, path, "mcpServers", "mine")

	next := New(serversWith("https://mcp.context7.com/mcp"))
	planAndApply(t, next, claude.New(), project)
	planAndApply(t, next, vscode.New(), project)

	names := serverNames(t, path, "mcpServers")
	if names["github"] || !names["context7"] {
		t.Errorf("unexpected servers: %v", names)
	}
	if got := rawServer(t, path, "mcpServers", "mine"); string(got) != string(want) {
		t.Fatalf("user server changed:\nwant %s\ngot  %s", want, got)
	}
}

func TestOwnership_ReapplyUpdatesOwnedServerToPinnedCommand(t *testing.T) {
	def := func(spec string) domain.MCPServerDef {
		return domain.MCPServerDef{Type: "local", Command: []string{"npx", "-y", spec}, Enabled: true}
	}
	const unpinned, pinned = "@upstash/context7-mcp@latest", "@upstash/context7-mcp@4.3.0"
	assertReapplyReplacesOwnedServer(t, "context7", def(unpinned), def(pinned), unpinned, pinned)
}

// assertReapplyReplacesOwnedServer applies oldDef under name, adds a user
// server, re-applies newDef, and checks for every adapter that the owned entry
// now carries newMarker instead of oldMarker, the user server is byte-identical
// and verify passes.
func assertReapplyReplacesOwnedServer(t *testing.T, name string, oldDef, newDef domain.MCPServerDef, oldMarker, newMarker string) {
	t.Helper()
	servers := func(def domain.MCPServerDef) map[string]domain.MCPServerDef {
		return map[string]domain.MCPServerDef{name: def}
	}
	for _, adapter := range append(ownershipAdapters(), codex.New()) {
		t.Run(string(adapter.ID()), func(t *testing.T) {
			home := t.TempDir()
			project := t.TempDir()
			apply := func(def domain.MCPServerDef) {
				inst := New(servers(def))
				actions, err := inst.Plan(adapter, home, project)
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range actions {
					if err := inst.Apply(a); err != nil {
						t.Fatalf("apply %s: %v", a.ID, err)
					}
				}
			}
			isCodex := adapter.ID() == domain.AgentCodex
			path := mcpTarget(adapter, project)
			if isCodex {
				path = filepath.Join(home, ".codex", "config.toml")
			}

			const codexUser = "[mcp_servers.mine]\ncommand = \"uvx\"\nargs = [\"my-private-mcp\"]\n"
			if isCodex {
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(codexUser), 0644); err != nil {
					t.Fatal(err)
				}
			}

			apply(oldDef)
			var mine []byte
			if !isCodex {
				mine = addUserServer(t, path, adapter.MCPRootKey(), "mine")
			}
			apply(newDef)

			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), newMarker) || strings.Contains(string(data), oldMarker) {
				t.Fatalf("owned server not updated from %s to %s:\n%s", oldMarker, newMarker, data)
			}
			if mine != nil {
				if got := rawServer(t, path, adapter.MCPRootKey(), "mine"); string(got) != string(mine) {
					t.Fatalf("user server changed:\nwant %s\ngot  %s", mine, got)
				}
			}
			if isCodex && !strings.HasPrefix(string(data), codexUser) {
				t.Fatalf("codex user server table changed:\n%s", data)
			}
			results, err := New(servers(newDef)).Verify(adapter, home, project)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range results {
				if !r.Passed {
					t.Errorf("verify %s failed after the re-apply: %s", r.Check, r.Message)
				}
			}
		})
	}
}
