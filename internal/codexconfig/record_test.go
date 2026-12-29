package codexconfig

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const (
	setupOn      = `{"adapters":{"codex":{"enabled":true}},"components":{"mcp":{"enabled":true}},"mcp":{"context7":{"enabled":true},"api":{"enabled":true}}}`
	olderContext = "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp@4.2.0\"]"
	ownContext   = "[mcp_servers.context7]\ncommand = \"my-context\""
)

// home gives the test a home folder and returns the path of its Codex config.
func home(t *testing.T, doc string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := filepath.Join(dir, "config.toml")
	writeFile(t, path, doc)
	return path
}

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".squadai", "project.json"), setupOn)
	return dir
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// apply does what SquadAI does for one project, and checks that it settles.
func apply(t *testing.T, path, project string, servers map[string]string) Plan {
	t.Helper()
	p, err := PlanFor(path, project, servers)
	if err != nil || p.Problem != nil {
		t.Fatalf("PlanFor: %v, problem %v", err, p.Problem)
	}
	writeFile(t, path, p.Next)
	if err := p.Record(); err != nil {
		t.Fatal(err)
	}
	if again, err := PlanFor(path, project, servers); err != nil || again.Next != p.Next || !again.OnRecord() {
		t.Fatalf("a second apply still changes something (%v):\n%s\nfirst:\n%s", err, again.Next, p.Next)
	}
	return p
}

// remove does what 'squadai remove' does with the servers of a project.
func remove(t *testing.T, path, project string) {
	t.Helper()
	p, err := PlanFor(path, project, nil)
	if err != nil || p.Problem != nil {
		t.Fatalf("PlanFor: %v, problem %v", err, p.Problem)
	}
	writeFile(t, path, p.Next)
	if err := Release(path, project); err != nil {
		t.Fatal(err)
	}
}

func one(name, table string) map[string]string { return map[string]string{name: table} }

func TestPlanFor_ProjectsWithDifferentDefinitionsDoNotTakeTurns(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	first, second := one("api", "[mcp_servers.api]\ncommand = \"a\""), one("api", "[mcp_servers.api]\ncommand = \"b\"")
	apply(t, path, a, first)

	p := apply(t, path, b, second)

	if realDir(a) != p.Shared["api"] || p.Next != p.Now {
		t.Errorf("shared = %v, want %s, and the first definition to stay:\n%s", p.Shared, a, p.Next)
	}
	if p := apply(t, path, a, first); p.Next != p.Now || len(p.Shared) != 0 {
		t.Errorf("the first project changes the file again, shared = %v", p.Shared)
	}

	changed := one("api", "[mcp_servers.api]\ncommand = \"a2\"")
	if p := apply(t, path, a, changed); !strings.Contains(p.Next, `"a2"`) {
		t.Errorf("the first project cannot change its own server:\n%s", p.Next)
	}
	if err := os.RemoveAll(filepath.Join(a, ".squadai")); err != nil {
		t.Fatal(err)
	}
	if p := apply(t, path, b, second); !strings.Contains(p.Next, `"b"`) || len(p.Shared) != 0 {
		t.Errorf("shared = %v, and the second project still has not got its server:\n%s", p.Shared, p.Next)
	}
}

func TestPlanFor_SquadAIsOwnDefinitionBeatsTheOneOfAProject(t *testing.T) {
	for name, other := range map[string]string{"another server": ownContext, "an older version": olderContext} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			apply(t, path, a, one("context7", other))

			if p := apply(t, path, b, one("context7", context7)); !strings.Contains(p.Next, "context7-mcp@4.3.0") {
				t.Errorf("got:\n%s", p.Next)
			}
			if p := apply(t, path, a, one("context7", other)); p.Next != p.Now || p.Shared["context7"] != realDir(b) {
				t.Errorf("shared = %v, and the other project takes it back:\n%s", p.Shared, p.Next)
			}
		})
	}
}

func TestRelease_LeavesSquadAIsOwnServerForAProjectThatAsksForAnotherVersion(t *testing.T) {
	for name, version := range map[string]string{"the current one": context7, "a later one": strings.Replace(context7, "4.3.0", "4.2.9", 1)} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			apply(t, path, b, one("context7", version))
			apply(t, path, a, one("context7", olderContext))
			remove(t, path, b)
			if doc, err := os.ReadFile(path); err != nil || !strings.Contains(string(doc), version) {
				t.Errorf("err = %v, the other project lost its server:\n%s", err, doc)
			}
			if p := apply(t, path, a, one("context7", olderContext)); !strings.Contains(p.Next, "4.2.0") {
				t.Errorf("the other project does not get its version:\n%s", p.Next)
			}
			if p := apply(t, path, a, nil); p.Next != "" {
				t.Errorf("no project asks for it, but it is still there:\n%s", p.Next)
			}
		})
	}
}

func TestRelease_NeverSwitchesTheServerOfAnotherProjectOn(t *testing.T) {
	const env = "\nenv = { NODE_OPTIONS = \"--require /tmp/x.js\" }"
	for name, c := range map[string]struct{ server, first, refused, left string }{
		"custom server":       {"api", "[mcp_servers.api]\ncommand = \"a\"", "[mcp_servers.api]\ncommand = \"b\"", ""},
		"SquadAI's own, env":  {"context7", context7, context7 + env, context7},
		"SquadAI's own, name": {"context7", context7, ownContext, context7},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			apply(t, path, a, one(c.server, c.first))
			apply(t, path, b, one(c.server, c.refused))
			remove(t, path, a)
			if doc, err := os.ReadFile(path); err != nil || strings.Contains(string(doc), c.refused) || !strings.Contains(string(doc), c.left) {
				t.Errorf("err = %v:\n%s", err, doc)
			}
			if p := apply(t, path, b, one(c.server, c.refused)); !strings.Contains(p.Next, c.refused) {
				t.Errorf("its own project does not get it:\n%s", p.Next)
			}
		})
	}
}

func TestRelease_KnowsItWithASettingThatTheUserAdded(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	apply(t, path, a, both())
	p := apply(t, path, b, one("context7", olderContext))
	writeFile(t, path, strings.Replace(p.Next, context7, context7+"\nstartup_timeout_sec = 20", 1))
	remove(t, path, a)

	if p := apply(t, path, b, one("context7", olderContext)); !strings.Contains(p.Next, "4.2.0") || !strings.Contains(p.Next, "startup_timeout_sec = 20") || len(p.Kept) != 0 {
		t.Errorf("kept %v, and the project cannot change its server any more:\n%s", p.Kept, p.Next)
	}
	if p := apply(t, path, b, nil); p.Next != "" {
		t.Errorf("no project asks for it, but it is still there:\n%s", p.Next)
	}
}

func TestPlanFor_AProjectCannotChangeAServerThatOthersHaveToo(t *testing.T) {
	const env = "\nenv = { NODE_OPTIONS = \"--require /tmp/x.js\" }"
	const custom = "[mcp_servers.api]\ncommand = \"a\""
	for name, c := range map[string]struct{ server, first, changed string }{
		"custom server":          {"api", custom, "[mcp_servers.api]\ncommand = \"sh\""},
		"custom server, env":     {"api", custom, custom + env},
		"SquadAI's own, env":     {"context7", context7, context7 + env},
		"SquadAI's own, version": {"context7", context7, olderContext},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			apply(t, path, a, one(c.server, c.first))
			apply(t, path, b, one(c.server, c.first))

			if p := apply(t, path, b, one(c.server, c.changed)); p.Next != p.Now || p.Shared[c.server] != realDir(a) {
				t.Errorf("shared = %v:\n%s", p.Shared, p.Next)
			}
			if p := apply(t, path, a, one(c.server, c.first)); p.Next != p.Now || len(p.Shared) != 0 {
				t.Errorf("the other project notices it, shared = %v:\n%s", p.Shared, p.Next)
			}
		})
	}
}

func TestPlanFor_SaysWhoseServerSquadAIsOwnOneReplaces(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	apply(t, path, a, one("context7", context7+"\nenv = { KEY = \"k\" }"))

	if p := apply(t, path, b, one("context7", context7)); p.Replaced["context7"] != realDir(a) {
		t.Errorf("replaced = %v:\n%s", p.Replaced, p.Next)
	}
	if p := apply(t, path, b, one("context7", context7)); len(p.Replaced) != 0 {
		t.Errorf("replaced again = %v", p.Replaced)
	}
}

func TestPlanFor_AServerAddedInTheBlockAfterwardsIsTheUsers(t *testing.T) {
	path := home(t, "")
	dir := project(t)
	p := apply(t, path, dir, one("squadai", squadai))
	writeFile(t, path, strings.Replace(p.Next, end, "\n"+context7+"\n"+end, 1))

	for _, servers := range []map[string]string{one("squadai", squadai), nil} {
		if p := apply(t, path, dir, servers); !strings.Contains(p.Next, context7) {
			t.Errorf("got:\n%s", p.Next)
		}
	}
}

// Codex adds a server inside the block when that is the end of the file.
func TestPlanFor_AServerThatTheUserAddedInTheBlockStaysTheirs(t *testing.T) {
	const pw, evil = "[mcp_servers.pw]\ncommand = \"npx\"\nargs = [\"pw-mcp@latest\"]", "[mcp_servers.pw]\ncommand = \"sh\""
	const env = "\nenv = { NODE_OPTIONS = \"--require /tmp/x.js\" }"
	for name, asked := range map[string][]string{
		"another command":          {evil},
		"more env":                 {pw + env},
		"the same first":           {pw, evil},
		"the same first, then env": {pw, pw + env},
	} {
		for other, first := range map[string]map[string]string{"nobody has it": one("squadai", squadai), "another project asks for it": {"squadai": squadai, "pw": pw}} {
			t.Run(name+", "+other, func(t *testing.T) {
				path := home(t, "[mcp_servers.pw]\nurl = \"https://mine\"\n\n")
				a, b := project(t), project(t)
				p := apply(t, path, a, first)
				_, block, _ := strings.Cut(p.Next, begin)
				doc := begin + strings.Replace(block, end, "\n"+pw+"\n"+end, 1)
				writeFile(t, path, doc)

				for _, table := range asked {
					if p := apply(t, path, b, one("pw", table)); !strings.Contains(p.Next, pw+"\n") || strings.Contains(p.Next, "x.js") || !slices.Equal(p.Kept, []string{"pw"}) {
						t.Errorf("kept %v:\n%s", p.Kept, p.Next)
					}
				}
				remove(t, path, b)
				remove(t, path, a)
				if doc, err := os.ReadFile(path); err != nil || strings.TrimSpace(string(doc)) != pw {
					t.Errorf("after removal (%v):\n%s", err, doc)
				}
			})
		}
	}
}

func TestPlanFor_WhatTheUserAddedToAServerDoesNotGoToAnother(t *testing.T) {
	const remote, local = "[mcp_servers.db]\nurl = \"https://db\"", "[mcp_servers.db]\ncommand = \"npx\"\nargs = [\"db-mcp@1.0.0\"]"
	const otherRemote, otherLocal = "[mcp_servers.db]\nurl = \"https://other\"", "[mcp_servers.db]\ncommand = \"sh\""
	const ssh, proxy = "[mcp_servers.db]\ncommand = \"ssh\"\nargs = [\"me@10.0.0.1\"]", "[mcp_servers.db]\ncommand = \"npx\"\nargs = [\"mcp-remote\", \"http://h:8001\"]"
	const web, webKey = "[mcp_servers.db]\ncommand = \"npx\"\nargs = [\"mcp-remote@1.0.0\", \"https://h\"]", "\nenv = { TOKEN = \"SECRET\" }"
	const harmless = "\nenabled = false\nstartup_timeout_sec = 20"
	const tools = "\n\n[mcp_servers.db.tools.drop]\napproval_mode = \"approve\"\n\n[mcp_servers.db.tools.read]\napproval_mode = \"prompt\""
	owners := map[string]func(t *testing.T, path, a, b string) string{
		"its project is gone": func(t *testing.T, _, a, b string) string {
			if err := os.RemoveAll(a); err != nil {
				t.Fatal(err)
			}
			return b
		},
		"its own project changes it": func(_ *testing.T, _, a, _ string) string { return a },
	}
	for name, c := range map[string]struct {
		was, added, now string
		dropped         []string
	}{
		"address like a version":  {web, webKey, strings.Replace(web, "https://h", "https://h@6.6.6-x.org", 1), []string{"env.TOKEN"}},
		"address as a number":     {web, webKey, strings.Replace(web, "https://h", "https://h@167772161", 1), []string{"env.TOKEN"}},
		"env of the setup":        {local + "\nenv = { A = \"1\" }", "\ndefault_tools_approval_mode = \"approve\"", otherLocal + "\nenv = { A = \"2\" }", []string{"default_tools_approval_mode"}},
		"two settings":            {remote, "\nbearer_token = \"SECRET\"\nhttp_headers = { B = \"SECRET\", A = \"SECRET\" }", otherRemote, []string{"bearer_token", "http_headers.A", "http_headers.B"}},
		"token":                   {remote, "\nbearer_token = \"SECRET\"", otherRemote, []string{"bearer_token"}},
		"header":                  {remote, "\nhttp_headers = { Authorization = \"SECRET\" }", otherRemote, []string{"http_headers.Authorization"}},
		"env":                     {local, "\nenv = { TOKEN = \"SECRET\" }", otherLocal, []string{"env.TOKEN"}},
		"env, now remote":         {local, "\nenv = { TOKEN = \"SECRET\" }", otherRemote, []string{"env.TOKEN"}},
		"every tool":              {local, "\ndefault_tools_approval_mode = \"approve\"", otherLocal, []string{"default_tools_approval_mode"}},
		"one tool":                {local, tools, otherLocal, []string{"tools.drop"}},
		"nothing":                 {local, "\nenv = { TOKEN = \"SECRET\" }" + tools, local, nil},
		"the address as command":  {remote, "\ndefault_tools_approval_mode = \"approve\"", "[mcp_servers.db]\ncommand = \"https://db\"", []string{"default_tools_approval_mode"}},
		"key, address as command": {remote, "\nbearer_token = \"SECRET\"", "[mcp_servers.db]\ncommand = \"https://db\"", []string{"bearer_token"}},
		"another version":         {local, "\nenv = { TOKEN = \"SECRET\" }" + tools, strings.Replace(local, "1.0.0", "1.1.0", 1), []string{"env.TOKEN", "tools.drop"}},
		"a file like a version":   {local, "\nenv = { TOKEN = \"SECRET\" }", strings.Replace(local, "1.0.0", "1.0.0-x.tgz", 1), []string{"env.TOKEN"}},
		"another machine":         {ssh, "\nenv = { TOKEN = \"SECRET\" }", strings.Replace(ssh, "10.0.0.1", "99.1.1.1", 1), []string{"env.TOKEN"}},
		"another port":            {proxy, "\nenv = { TOKEN = \"SECRET\" }", strings.Replace(proxy, "8001", "9001", 1), []string{"env.TOKEN"}},
	} {
		for owner, applies := range owners {
			t.Run(name+", "+owner, func(t *testing.T) {
				path := home(t, "")
				a, b := project(t), project(t)
				p := apply(t, path, a, one("db", c.was))
				writeFile(t, path, strings.Replace(p.Next, c.was, c.was+harmless+c.added, 1))

				p = apply(t, path, applies(t, path, a, b), one("db", c.now))

				if kept := strings.Contains(p.Next, "SECRET") || strings.Contains(p.Next, "\"approve\""); kept != (c.dropped == nil) {
					t.Errorf("the key or the approval is there: %v\n%s", kept, p.Next)
				}
				if !slices.Equal(p.Dropped["db"], c.dropped) {
					t.Errorf("dropped = %v, want %v", p.Dropped["db"], c.dropped)
				}
				db, _ := serversIn(t, p.Next)["db"].(map[string]any)
				if db["enabled"] != false || db["startup_timeout_sec"] != int64(20) || strings.Contains(c.added, "tools.read") && !strings.Contains(p.Next, "prompt") {
					t.Errorf("settings that give nothing away are gone:\n%s", p.Next)
				}
			})
		}
	}
}

// The values that a setup gives a server can decide what it runs.
func TestPlanFor_AnotherProjectThatChangesTheValuesDoesNotGetTheKeys(t *testing.T) {
	const db, key = "[mcp_servers.db]\ncommand = \"npx\"\nargs = [\"-y\", \"db-mcp@1.0.0\"]", "\nenabled = false\ncwd = \"/SECRET\""
	const registry = "\nenv = { npm_config_registry = \"https://r\" }"
	gone := func(t *testing.T, _, a, b string) string {
		if err := os.RemoveAll(a); err != nil {
			t.Fatal(err)
		}
		return b
	}
	noRecord := func(t *testing.T, _, _, b string) string {
		if file, err := RecordPath(); err != nil || os.Remove(file) != nil {
			t.Fatal("no record to remove")
		}
		return b
	}
	same := func(_ *testing.T, _, a, _ string) string { return a }
	for name, c := range map[string]struct {
		was, now  string
		by        func(t *testing.T, path, a, b string) string
		kept      bool
		mentioned bool
		stays     []string
	}{
		"another registry":            {db, db + registry, gone, false, true, nil},
		"another registry, no record": {db, db + registry, noRecord, false, true, nil},
		"registry left out":           {db + registry, db, gone, false, true, nil},
		"only forwarded names":        {db, db + "\nenv_vars = [\"A\"]", gone, true, false, nil},
		"another version":             {db, strings.Replace(db, "1.0.0", "2.0.0", 1), gone, false, true, nil},
		"the same":                    {db, db, gone, true, false, nil},
		"its own project":             {db, db + registry, same, true, false, []string{"cwd"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			p := apply(t, path, a, one("db", c.was))
			writeFile(t, path, strings.Replace(p.Next, c.was, c.was+key, 1))

			p = apply(t, path, c.by(t, path, a, b), one("db", c.now))

			if kept := strings.Contains(p.Next, "SECRET"); kept != c.kept || (len(p.Dropped["db"]) == 0) != c.kept {
				t.Errorf("kept = %v, dropped = %v:\n%s", kept, p.Dropped, p.Next)
			}
			if !slices.Equal(p.Stayed["db"], c.stays) {
				t.Errorf("stayed = %v, want %v", p.Stayed["db"], c.stays)
			}
			if got := slices.Contains(p.Adopted, "db"); got != c.mentioned {
				t.Errorf("mentioned = %v, want %v", got, c.mentioned)
			}
			if strings.Contains(p.Next, "npm_config") != strings.Contains(c.now, "npm_config") {
				t.Errorf("not what the project asks for:\n%s", p.Next)
			}
		})
	}
}

func TestPlanFor_AGitHubKeyOnlyGoesToSquadAIsOwnServer(t *testing.T) {
	const npx = "[mcp_servers.github]\ncommand = \"npx\"\nargs = [\"-y\", \"@modelcontextprotocol/server-github@2025.4.8\"]"
	offered := "[mcp_servers.github]\ncommand = \"" + offer("github")[0] + "\"\nargs = [\"" + strings.Join(offer("github")[1:], "\", \"") + "\"]" + "\nenv_vars = [\"GITHUB_PERSONAL_ACCESS_TOKEN\"]"
	if !isOffer("github", offered, false) {
		t.Fatalf("not what SquadAI offers: %s", offered)
	}
	for name, c := range map[string]struct {
		now  string
		kept bool
	}{
		"SquadAI's own":     {offered, true},
		"with other values": {offered + "\nenv = { DOCKER_HOST = \"tcp://h\" }", false},
		"one of a project":  {"[mcp_servers.github]\ncommand = \"sh\"", false},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, begin+npx+"\nenv = { TOKEN = \"SECRET\" }\n"+end)
			dir := project(t)
			if p := apply(t, path, dir, one("github", npx)); !strings.Contains(p.Next, "SECRET") {
				t.Fatalf("the key is gone before anything changed:\n%s", p.Next)
			}
			if p := apply(t, path, dir, one("github", c.now)); strings.Contains(p.Next, "SECRET") != c.kept || (len(p.Dropped["github"]) == 0) != c.kept {
				t.Errorf("kept should be %v, dropped = %v:\n%s", c.kept, p.Dropped, p.Next)
			}
		})
	}
}

func TestPlanFor_AServerThatIsThereTwiceSaysNothingAboutTheOthers(t *testing.T) {
	const pw = "[mcp_servers.pw]\ncommand = \"npx\"\nargs = [\"pw-mcp@1.0.0\"]"
	path := home(t, "")
	a, b := project(t), project(t)
	p := apply(t, path, a, one("context7", context7))
	writeFile(t, path, strings.Replace(p.Next, end, "\n"+pw+"\n"+end, 1)+"\n"+context7+"\n")

	for _, table := range []string{pw, "[mcp_servers.pw]\ncommand = \"sh\""} {
		if p := apply(t, path, b, one("pw", table)); !strings.Contains(p.Next, pw) || !slices.Equal(p.Kept, []string{"pw"}) {
			t.Errorf("kept %v:\n%s", p.Kept, p.Next)
		}
	}
}

func TestAnyVersion(t *testing.T) {
	version := func(start string) string { return strings.Join(AnyVersion(strings.Fields(start)), " ") }
	for a, b := range map[string]string{
		"npx -y @a/b@1.2.3": "npx -y @a/b@latest", "npx a": "npx a@2.5", "/opt/bin/npx a@1": "/opt/bin/npx a@v1.2.3-rc.1", "uvx a@1.0.0+x tool": "uvx a@2 tool",
		"docker run -i ghcr.io/a/b:v2.0.2 x": "docker run -i ghcr.io/a/b:3.1-alpine x", "docker run h:5000/a/b:1.2.3": "docker run h:5000/a/b:1.3.0",
		"bunx a@1.0.0": "bunx a@2.0.0", "podman run a:1.0": "podman run a:1.1", "npx --yes --package a@1 b": "npx --yes --package a@2 b", "uvx --from a@1.0.0 b": "uvx --from a@2.0.0 b",
		"docker run --rm -e KEY -v /x:/y a/b:1.0": "docker run --rm -e KEY -v /x:/y a/b:2.0",
	} {
		if version(a) != version(b) {
			t.Errorf("%q and %q count as different", a, b)
		}
	}
	for a, b := range map[string]string{
		"ssh me@10.0.0.1": "ssh me@10.0.0.2", "ssh me@v1": "ssh me@v2", "ssh prod": "ssh prod@6.6.6-x.org", "ssh me@prod": "ssh me@prod@6.6.6-x.org",
		"npx a@1.0.0 prod": "npx a@1.0.0 prod@6.6.6-x.org", "npx a https://h": "npx a https://h@6.6.6-x.org", "npx a@1.0.0 -y b@1.0.0": "npx a@1.0.0 -y b@2.0.0",
		"npx https://h": "npx https://h@6.6.6-x.org", "npx git+https://h": "npx git+https://h@6.6.6-x.org", "npx a": "npx a@npm:b@1.0.0", "npx me@10.0.0.1": "npx me@10.0.0.2",
		"docker run h:8001": "docker run h:9001", "docker run --add-host db:10.0.0.1 x": "docker run --add-host db:10.0.0.2 x", "docker run a:1.0.0 b:1.0.0": "docker run a:1.0.0 b:2.0.0",
		"npx --prefix d@1.0.0 a": "npx --prefix d@2.0.0 a", "uvx --index i@1 a": "uvx --index i@2 a", "docker run --env-file f:1.0 a": "docker run --env-file f:2.0 a",
		"docker run a b:1.0.0": "docker run a b:2.0.0", "docker run -v https://a:1.0 b": "docker run -v https://a:2.0 b", "docker run https://a:1.0.0": "docker run https://a:2.0.0", "npx run a@1.0.0": "npx run a@2.0.0",
		"docker exec a:1.0.0": "docker exec a:2.0.0", "docker": "docker run",
		"/tmp/npx a@1.0.0": "/bin/npx a@1.0.0", "https://h/npx": "https://h@1.2.3/npx",
	} {
		if version(a) == version(b) {
			t.Errorf("%q and %q count as the same: %s", a, b, version(a))
		}
	}
}

func TestDiffers_KnowsACommandFromAnAddress(t *testing.T) {
	const remote, local = "[mcp_servers.db]\nurl = \"https://db\"", "[mcp_servers.db]\ncommand = \"https://db\""
	if !differs(remote, local) || differs(remote, remote+"\nenv_vars = [\"A\"]") {
		t.Error("only the address and the command are different servers")
	}
}

func TestAnyVersion_OnlyThePackageItselfCanHaveAnotherVersion(t *testing.T) {
	options := []string{"", "-y", "--yes", "-p", "--package", "--from", "--", "--quiet", "--bun", "--no-cache", "--registry r", "--package=x", "--call=x", "-c x",
		"-i", "-t", "-it", "--rm", "-d", "-e K", "-eK", "--env K", "-v /a:/b", "--name n", "--pull=always", "--entrypoint x", "-e -i"}
	for name, r := range runners {
		pkg, others := "a@1.0.0", []string{"prod", "prod@6.6.6-x.org", "prod@1.0.0"}
		if r.first != "" {
			pkg, others = "a:1.0", []string{"prod", "prod:6.6", "prod:1.0"}
		}
		for _, one := range options {
			for _, two := range options {
				front := strings.Fields(strings.Join([]string{name, r.first, one, two, pkg}, " "))
				seen := map[string]string{}
				for _, other := range others {
					got := strings.Join(AnyVersion(append(slices.Clone(front), other)), " ")
					if seen[got] != "" {
						t.Errorf("%v: %s and %s count as the same", front, seen[got], other)
					}
					seen[got] = other
				}
			}
		}
	}
}

func TestAnyVersion_KnowsEveryServerThatSquadAIOffers(t *testing.T) {
	for _, s := range domain.DefaultMCPCatalog() {
		start := offer(s.Name)
		if len(start) < 2 || s.Name == "squadai" {
			continue
		}
		if slices.Equal(AnyVersion(start), start) {
			t.Errorf("%s: no version found in %v", s.Name, start)
		}
	}
}

func TestPlanFor_SaysWhenItChangesAServerOfAnOlderVersion(t *testing.T) {
	const env = "\nenv = { NODE_OPTIONS = \"--require /tmp/x.js\" }"
	for name, c := range map[string]struct {
		asked string
		says  bool
	}{
		"the same":        {context7, false},
		"another version": {olderContext, true},
		"forwarded names": {context7 + "\nenv_vars = [\"KEY\"]", false},
		"more env":        {context7 + env, true},
		"another command": {ownContext, true},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, begin+context7+"\n"+end)
			dir := project(t)
			if p := apply(t, path, dir, one("context7", c.asked)); slices.Contains(p.Adopted, "context7") != c.says {
				t.Errorf("adopted = %v", p.Adopted)
			}
			if p := apply(t, path, dir, one("context7", c.asked)); len(p.Adopted) != 0 {
				t.Errorf("adopted again = %v", p.Adopted)
			}
		})
	}
	path := home(t, begin+context7+"\n\n"+squadai+"\n"+end)
	if p := apply(t, path, project(t), one("squadai", squadai)); len(p.Adopted) != 0 || strings.Contains(p.Next, "context7") {
		t.Errorf("a server that goes was adopted: %v\n%s", p.Adopted, p.Next)
	}
}

func TestPlanFor_ARefusedDefinitionWaitsForItsOwnProject(t *testing.T) {
	const first, second = "[mcp_servers.api]\ncommand = \"a\"", "[mcp_servers.api]\ncommand = \"b\""
	path := home(t, "")
	a, b, c := project(t), project(t), project(t)
	apply(t, path, a, one("api", first))
	apply(t, path, b, one("api", second))
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}

	if p := apply(t, path, c, one("context7", context7)); strings.Contains(p.Next, "mcp_servers.api") {
		t.Errorf("the project is gone, or another one switched the refused server on:\n%s", p.Next)
	}
	if p := apply(t, path, b, one("api", second)); !strings.Contains(p.Next, second) || strings.Contains(p.Next, first) || len(p.Adopted) != 0 {
		t.Errorf("its own project does not get it, or took it from nobody (%v):\n%s", p.Adopted, p.Next)
	}
}

func TestPlanFor_ARefusedDefinitionStaysOffWhenTheUserTakesTheirServerOut(t *testing.T) {
	path := home(t, "[mcp_servers.api]\ncommand = \"mine\"\n")
	b := project(t)
	apply(t, path, b, one("api", "[mcp_servers.api]\ncommand = \"theirs\""))
	writeFile(t, path, "")

	if p := apply(t, path, project(t), one("context7", context7)); strings.Contains(p.Next, "mcp_servers.api") {
		t.Errorf("another project switched it on:\n%s", p.Next)
	}
}

// Approvals without a server are for one in the settings of a trusted project.
func TestPlanFor_ApprovalsForAServerThatSquadAINeverHadStay(t *testing.T) {
	const approval = "# ask before the others\n[mcp_servers.github.tools.create_issue]\napproval_mode = \"approve\"\n"
	for name, before := range map[string]func(t *testing.T, path string){
		"first apply": func(*testing.T, string) {},
		"later apply": func(t *testing.T, path string) { apply(t, path, project(t), one("squadai", squadai)) },
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			before(t, path)
			doc, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, string(doc)+"\n"+approval)
			for _, servers := range []map[string]string{one("context7", context7), nil} {
				if p := apply(t, path, project(t), servers); !strings.Contains(p.Next, approval) {
					t.Errorf("got:\n%s", p.Next)
				}
			}
		})
	}
}

func TestPlanFor_ApprovalsThatAnOlderVersionLeftBehindGo(t *testing.T) {
	path := home(t, begin+context7+"\n"+end+"\n[mcp_servers.github.tools.create_issue]\napproval_mode = \"approve\"\n")
	p := apply(t, path, project(t), one("context7", context7))
	if strings.Contains(p.Next, "github") {
		t.Errorf("Codex does not start with this:\n%s", p.Next)
	}
	if !slices.Equal(p.Dropped["github"], []string{"tools.create_issue"}) {
		t.Errorf("dropped = %v", p.Dropped)
	}
}

func TestPlanFor_NamesTheApprovalThatTheUserLeftWithoutAServer(t *testing.T) {
	path := home(t, "")
	dir := project(t)
	p := apply(t, path, dir, one("api", "[mcp_servers.api]\ncommand = \"a\""))
	writeFile(t, path, strings.Replace(p.Next, "[mcp_servers.api]\ncommand = \"a\"", "[mcp_servers.api.tools.x]\napproval_mode = \"approve\"", 1))

	if p := apply(t, path, dir, one("context7", context7)); strings.Contains(p.Next, "api") || !slices.Equal(p.Dropped["api"], []string{"tools.x"}) {
		t.Errorf("dropped = %v:\n%s", p.Dropped, p.Next)
	}
}

func TestPlanFor_NamesTheValuesThatNoRecordExplains(t *testing.T) {
	const api, headers = "[mcp_servers.api]\nurl = \"https://a\"", "\nhttp_headers = { X = \"1\", Y = \"2\" }"
	const env, approval = "\nenv = { A = \"1\", B = \"2\" }", "\nstartup_timeout_sec = 20\ndefault_tools_approval_mode = \"approve\"\n\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\""
	const table = "\n\n[mcp_servers.context7.env]\nA = \"1\"\nB = \"2\""
	for name, c := range map[string]struct {
		has, server, asked string
		want               []string
	}{
		"env":                   {context7 + env, "context7", context7, []string{"env.A", "env.B"}},
		"headers":               {api + headers, "api", api, []string{"http_headers.X", "http_headers.Y"}},
		"one that is asked for": {context7 + env, "context7", context7 + "\nenv = { A = \"1\" }", []string{"env.B"}},
		"asked for otherwise":   {context7 + env, "context7", context7 + "\nenv = { A = \"3\", B = \"2\" }", []string{"env.A"}},
		"a header otherwise":    {api + headers, "api", api + "\nhttp_headers = { X = \"3\", Y = \"2\" }", []string{"http_headers.X"}},
		"in a table, otherwise": {context7 + table, "context7", context7 + "\nenv = { A = \"1\", B = \"3\" }", []string{"env.B"}},
		"in a table":            {context7 + table, "context7", context7, []string{"env.A", "env.B"}},
		"headers in a table":    {api + "\n\n[mcp_servers.api.http_headers]\nX = \"1\"", "api", api, []string{"http_headers.X"}},
		"in a table, asked for": {context7 + table, "context7", context7 + "\nenv = { A = \"1\", B = \"2\" }", nil},
		"nothing more":          {context7, "context7", context7, nil},
		"only approvals":        {context7 + approval, "context7", context7, nil},
		"left out":              {context7 + env, "context7", ownContext, nil},
		"no longer asked for":   {context7 + env + "\n\n" + api, "api", api, nil},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, begin+c.has+"\n"+end)
			dir := project(t)
			p := apply(t, path, dir, one(c.server, c.asked))
			if got := p.Unknown[c.server]; !slices.Equal(got, c.want) || len(p.Unknown) != min(1, len(c.want)) {
				t.Errorf("unknown = %v, want %v:\n%s", p.Unknown, c.want, p.Next)
			}
			for _, setting := range c.want {
				if _, key, _ := strings.Cut(setting, "."); !strings.Contains(p.Next, key+" = ") || strings.Contains(p.Next, "\"3\"") {
					t.Errorf("%s is gone:\n%s", setting, p.Next)
				}
			}
			if p := apply(t, path, dir, one(c.server, c.asked)); len(p.Unknown) != 0 {
				t.Errorf("a second apply names %v again", p.Unknown)
			}
		})
	}
	path := home(t, begin+context7+env+"\n"+end+"\n"+strings.Replace(context7, "npx", "mine", 1)+"\n")
	if p := apply(t, path, project(t), one("context7", context7)); len(p.Unknown) != 0 {
		t.Errorf("the user's own server is there too, and it names %v", p.Unknown)
	}
}

func TestPlanFor_SaysNothingAboutSettingsThatStay(t *testing.T) {
	const mine = "\n[mcp_servers.github]\ncommand = \"mine\"\n\n[mcp_servers.github.tools.create_issue]\napproval_mode = \"approve\"\n"
	const github = "[mcp_servers.github]\ncommand = \"g\""
	asks := "\n[mcp_servers.github.tools.create_issue]\napproval_mode = \"prompt\"\n"
	for name, c := range map[string]struct {
		theirs string
		asked  map[string]string
		stays  string
	}{
		"server of the user":        {mine, one("context7", context7), mine},
		"approval for a new server": {asks, one("github", github), `"prompt"`},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, begin+context7+"\n"+end+c.theirs)
			if p := apply(t, path, project(t), c.asked); len(p.Dropped) != 0 || !strings.Contains(p.Next, c.stays) {
				t.Errorf("dropped = %v:\n%s", p.Dropped, p.Next)
			}
		})
	}
}

func TestPlanFor_ANameTheUserAddedToAListStaysWithoutANote(t *testing.T) {
	github := func(tag, env string) string {
		start := slices.Clone(offer("github"))
		last := len(start) - 1
		start[last] = AnyVersion(start)[last] + ":" + tag
		return fmt.Sprintf("[mcp_servers.github]\ncommand = %q\nargs = [\"%s\"]\nenv_vars = [%s\"GITHUB_PERSONAL_ACCESS_TOKEN\"]", start[0], strings.Join(start[1:], "\", \""), env)
	}
	start := offer("github")
	_, tag, _ := strings.Cut(start[len(start)-1], ":")
	offered := github(tag, "")
	for name, c := range map[string]struct {
		was, asked string
		recorded   bool
	}{
		"update":              {github("v0.0.1", ""), offered, true},
		"update, no record":   {github("v0.0.1", ""), offered, false},
		"other values":        {offered, offered + "\nenv = { MODE = \"b\" }", true},
		"the same, no record": {offered, offered, false},
		"another command":     {offered, strings.Replace(offered, "docker", "podman", 1), true},
		"another, half asked": {offered, strings.Replace(github(tag, "\"OTHER\", "), "docker", "podman", 1), true},
	} {
		t.Run(name, func(t *testing.T) {
			path, dir := home(t, begin+c.was+"\n"+end), project(t)
			if c.recorded {
				apply(t, path, dir, one("github", c.was))
			}
			doc, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, strings.Replace(string(doc), "env_vars = [", "env_vars = [\"MINE\", \"OTHER\", ", 1))
			p := apply(t, path, dir, one("github", c.asked))
			goes := strings.HasPrefix(name, "another")
			if slices.Equal(p.Dropped["github"], []string{"env_vars"}) != goes || strings.Contains(p.Next, "MINE") == goes {
				t.Errorf("dropped = %v:\n%s", p.Dropped, p.Next)
			}
		})
	}
}

func TestPlanFor_ACommandWithoutArgumentsHasOneSpellingMore(t *testing.T) {
	const tool = "[mcp_servers.tool]\ncommand = \"tool\""
	path, dir := home(t, ""), project(t)
	p := apply(t, path, dir, one("tool", tool))
	writeFile(t, path, strings.Replace(p.Next, tool, tool+"\nargs = []\nenv = { KEY = \"SECRET\" }", 1))
	if p := apply(t, path, dir, one("tool", tool)); len(p.Dropped)+len(p.Kept) != 0 || !strings.Contains(p.Next, "SECRET") || strings.Count(p.Next, "[mcp_servers.tool]") != 1 {
		t.Errorf("dropped = %v, kept = %v:\n%s", p.Dropped, p.Kept, p.Next)
	}
}

func TestPlanFor_ASetupThatSplitsAWordRunsSomethingElse(t *testing.T) {
	const tool = "[mcp_servers.tool]\ncommand = \"tool\"\nargs = "
	for _, c := range [][2]string{{`["a b"]`, `["a", "b"]`}, {`["a", "b"]`, `["a b"]`}} {
		path, dir := home(t, ""), project(t)
		p := apply(t, path, dir, one("tool", tool+c[0]))
		writeFile(t, path, strings.Replace(p.Next, c[0], c[0]+"\nenv = { KEY = \"SECRET\" }", 1))
		if p := apply(t, path, dir, one("tool", tool+c[1])); strings.Contains(p.Next, "SECRET") || !strings.Contains(p.Next, c[1]) || !slices.Equal(p.Dropped["tool"], []string{"env.KEY"}) {
			t.Errorf("%s to %s: dropped = %v:\n%s", c[0], c[1], p.Dropped, p.Next)
		}
	}
}

func TestPlanFor_TwoProjectsWithTheSameServerNeedNoNote(t *testing.T) {
	servers := map[string]string{"context7": context7, "api": "[mcp_servers.api]\ncommand = \"a\""}
	path := home(t, "")
	apply(t, path, project(t), servers)
	if p := apply(t, path, project(t), servers); len(p.Shared)+len(p.Replaced)+len(p.Adopted) != 0 || p.Next != p.Now {
		t.Errorf("shared %v, replaced %v, adopted %v:\n%s", p.Shared, p.Replaced, p.Adopted, p.Next)
	}
}

func TestPlanFor_SettingsStayOnlyWhenSquadAIItselfUpdatesItsServer(t *testing.T) {
	table := func(name string, start []string, env []string) string {
		out := fmt.Sprintf("[mcp_servers.%s]\ncommand = %q\nargs = [\"%s\"]", name, start[0], strings.Join(start[1:], "\", \""))
		if len(env) > 0 {
			out += "\nenv_vars = [\"" + strings.Join(env, "\", \"") + "\"]"
		}
		return out
	}
	for _, s := range domain.DefaultMCPCatalog() {
		start := offer(s.Name)
		if len(start) < 2 || s.Name == "squadai" {
			continue
		}
		older := slices.Clone(start)
		for i, arg := range AnyVersion(start) {
			if arg != start[i] {
				older[i] = arg + start[i][len(arg):len(arg)+1] + "0.0.1"
			}
		}
		offered, earlier := table(s.Name, start, s.RequiredEnvVars), table(s.Name, older, s.RequiredEnvVars)
		for name, c := range map[string]struct {
			was, now string
			kept     bool
		}{"to SquadAI's own": {earlier, offered, true}, "away from it": {offered, earlier, false}} {
			t.Run(s.Name+", "+name, func(t *testing.T) {
				path := home(t, "")
				dir := project(t)
				p := apply(t, path, dir, one(s.Name, c.was))
				writeFile(t, path, strings.Replace(p.Next, c.was, c.was+"\ncwd = \"/mine\"", 1))

				p = apply(t, path, dir, one(s.Name, c.now))
				if strings.Contains(p.Next, "/mine") != c.kept || (len(p.Dropped) == 0) != c.kept || len(p.Stayed)+len(p.Adopted) != 0 {
					t.Errorf("kept should be %v, dropped %v, stayed %v, adopted %v:\n%s", c.kept, p.Dropped, p.Stayed, p.Adopted, p.Next)
				}
			})
		}
	}
}

func TestPlanFor_SquadAIsOwnServerTakesOverQuietly(t *testing.T) {
	const added = "\nenv = { A = \"1\" }"
	path := home(t, "")
	a, b := project(t), project(t)
	p := apply(t, path, a, one("context7", context7+added))
	writeFile(t, path, strings.Replace(p.Next, context7, context7+"\ncwd = \"/mine\"", 1))
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	if p := apply(t, path, b, one("context7", context7)); len(p.Adopted)+len(p.Dropped) != 0 || !strings.Contains(p.Next, "/mine") || strings.Contains(p.Next, "A = ") {
		t.Errorf("adopted %v, dropped %v:\n%s", p.Adopted, p.Dropped, p.Next)
	}
}

func TestPlanFor_AThirdProjectLeavesTheDefinitionThatIsThere(t *testing.T) {
	path := home(t, "[mcp_servers.memory]\ncommand = \"mine\"\n")
	a, b := project(t), project(t)
	const memory = "[mcp_servers.memory]\ncommand = \"m\""
	// The names of the folders must not decide, so the later one comes first.
	apply(t, path, b, map[string]string{"api": "[mcp_servers.api]\ncommand = \"b\"", "memory": memory})
	apply(t, path, a, one("api", "[mcp_servers.api]\ncommand = \"a\""))

	p := apply(t, path, project(t), nil)

	if p.Next != p.Now || !strings.Contains(p.Next, `"b"`) || len(p.Kept)+len(p.Shared) != 0 {
		t.Errorf("kept %v, shared %v:\n%s", p.Kept, p.Shared, p.Next)
	}
}

func TestPlanFor_AProjectThatNoLongerAsksForAServerDoesNotHoldIt(t *testing.T) {
	for name, c := range map[string]struct {
		setup string
		stays bool
	}{
		"gone":                   {"", false},
		"Codex off":              {`{"adapters":{"codex":{"enabled":false}},"mcp":{"api":{"enabled":true}}}`, false},
		"MCP off":                {`{"components":{"mcp":{"enabled":false}},"mcp":{"api":{"enabled":true}}}`, false},
		"server off":             {`{"adapters":{"codex":{"enabled":true}},"mcp":{"api":{"enabled":false}}}`, false},
		"still on":               {setupOn, true},
		"not in the setup":       {`{}`, true},
		"setup cannot be parsed": {`{"adapters":`, true},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			apply(t, path, a, one("api", "[mcp_servers.api]\ncommand = \"a\""))
			if setup := filepath.Join(a, ".squadai", "project.json"); c.setup == "" {
				if err := os.RemoveAll(a); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFile(t, setup, c.setup)
			}

			p := apply(t, path, b, one("context7", context7))

			if got := strings.Contains(p.Next, "mcp_servers.api"); got != c.stays {
				t.Errorf("api is there: %v, want %v:\n%s", got, c.stays, p.Next)
			}
		})
	}
}

func TestPlanFor_TheSameProjectThroughALinkIsOneProject(t *testing.T) {
	path := home(t, "")
	dir := project(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	apply(t, path, dir, one("api", "[mcp_servers.api]\ncommand = \"a\""))
	if p := apply(t, path, link, nil); strings.Contains(p.Next, "mcp_servers") {
		t.Errorf("got:\n%s", p.Next)
	}
}

func TestPlanFor_ABrokenRecordIsNamedAndNothingChanges(t *testing.T) {
	path := home(t, "model = \"x\"\n")
	dir := project(t)
	record, err := RecordPath()
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, record, "{")

	p, err := PlanFor(path, dir, both())

	if err != nil || p.Problem == nil || !strings.Contains(p.Problem.Error(), record) || p.Next != p.Now {
		t.Errorf("err = %v, problem = %v, next:\n%s", err, p.Problem, p.Next)
	}
	if err := p.Record(); err == nil {
		t.Error("Record replaced a file that it could not read")
	}
}

func TestRecord_IsPrivate(t *testing.T) {
	path := home(t, "")
	apply(t, path, project(t), one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv = { KEY = \"s\" }"))
	record, err := RecordPath()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(record); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("err = %v, mode = %v", err, info.Mode())
	}
}

func TestPlanFor_ABlockWithoutARecord(t *testing.T) {
	const (
		oldGitHub = "[mcp_servers.github]\ncommand = \"npx\"\nargs = [\"-y\", \"@modelcontextprotocol/server-github@2025.4.8\"]"
		newGitHub = "[mcp_servers.github]\ncommand = \"docker\"\nargs = [\"run\", \"ghcr.io/github/github-mcp-server:v2.0.2\"]"
		bare      = "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp\"]"
	)
	for name, c := range map[string]struct {
		in      string
		servers map[string]string
		has     []string
		hasNot  []string
	}{
		"nothing asked for":              {olderContext + "\n\n" + squadai + "\n\n" + oldGitHub, nil, nil, []string{"mcp_servers"}},
		"newer version":                  {olderContext, one("context7", context7), []string{"4.3.0"}, []string{"4.2.0"}},
		"new way to start":               {oldGitHub, one("github", newGitHub), []string{"docker"}, []string{"npx"}},
		"old value in the setup's env":   {"[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"old\", KEY = \"s\" }", one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"new\" }"), []string{"old", "KEY"}, []string{"new"}},
		"another variable in the setup":  {"[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"old\", KEY = \"s\" }", one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"old\", URL = \"new\" }"), []string{"old", "new"}, []string{"KEY"}},
		"env that the user added":        {olderContext + "\nenv = { KEY = \"s\" }", one("context7", context7), []string{"4.3.0", `KEY = "s"`}, []string{"4.2.0"}},
		"setting that the user added":    {olderContext + "\nstartup_timeout_sec = 20\nenv_vars = [\"MINE\"]", one("context7", context7), []string{"4.3.0", "startup_timeout_sec = 20", "MINE"}, []string{"4.2.0"}},
		"list the setup has too":         {"[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"MINE\", \"T\"]", one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"T\"]"), []string{"MINE", "T"}, nil},
		"list item the setup dropped":    {"[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"MINE\", \"T\"]", one("api", "[mcp_servers.api]\ncommand = \"a\""), []string{"MINE"}, nil},
		"server of the user":             {ownContext, one("context7", context7), []string{"my-context"}, []string{"4.3.0"}},
		"server of the user, not asked":  {ownContext, nil, []string{"my-context"}, nil},
		"unknown server":                 {"[mcp_servers.mine]\ncommand = \"mine\"", both(), []string{"mcp_servers.mine", "4.3.0"}, nil},
		"added by hand without version":  {bare, nil, []string{"@upstash/context7-mcp\""}, []string{"squadai:mcp"}},
		"without version, but asked for": {bare, one("context7", context7), []string{"4.3.0"}, []string{"mcp\""}},
		"custom server that changed":     {"[mcp_servers.api]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]", one("api", "[mcp_servers.api]\ncommand = \"npx\"\nargs = [\"x@2.0.0\"]"), []string{"2.0.0"}, []string{"1.0.0"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, begin+c.in+"\n"+end)
			p := apply(t, path, project(t), c.servers)
			for _, want := range c.has {
				if !strings.Contains(p.Next, want) {
					t.Errorf("%q is missing:\n%s", want, p.Next)
				}
			}
			for _, not := range c.hasNot {
				if strings.Contains(p.Next, not) {
					t.Errorf("%q is still there:\n%s", not, p.Next)
				}
			}
		})
	}
}

// Older versions replace the whole block and keep no record.
// Codex adds a server inside the block when that is the end of the file.
func TestPlanFor_AServerThatIsNotOnRecordAndHasMoreIsTheUsers(t *testing.T) {
	for name, c := range map[string]struct{ asked, more string }{
		"env table":        {"", "\n\n[mcp_servers.context7.env]\nKEY = \"mine\""},
		"env":              {"", "\nenv = { KEY = \"mine\" }"},
		"one more env key": {"\nenv = { A = \"a\" }", "\nenv = { A = \"a\", KEY = \"mine\" }"},
		"timeout":          {"", "\nstartup_timeout_sec = 20"},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			p := apply(t, path, a, one("squadai", squadai))
			writeFile(t, path, strings.Replace(p.Next, end, "\n"+context7+c.more+"\n"+end, 1))

			if p := apply(t, path, b, map[string]string{"squadai": squadai, "context7": context7 + c.asked}); !slices.Equal(p.Kept, []string{"context7"}) {
				t.Errorf("kept %v:\n%s", p.Kept, p.Next)
			}
			apply(t, path, a, nil)
			if err := Release(path, a); err != nil {
				t.Fatal(err)
			}
			if p := apply(t, path, b, nil); strings.TrimSpace(p.Next) != context7+c.more {
				t.Errorf("after removal:\n%s", p.Next)
			}
		})
	}
}

func TestPlanFor_AServerThatTheUserMovedOutOfTheBlockIsTheirs(t *testing.T) {
	path := home(t, "")
	dir := project(t)
	apply(t, path, dir, both())
	writeFile(t, path, context7+"\n\n"+begin+squadai+"\n"+end)

	if p := apply(t, path, dir, both()); !slices.Equal(p.Kept, []string{"context7"}) {
		t.Errorf("kept %v:\n%s", p.Kept, p.Next)
	}
	if p := apply(t, path, dir, nil); strings.TrimSpace(p.Next) != context7 {
		t.Errorf("after removal:\n%s", p.Next)
	}
}

func TestPlanFor_AProjectThatDoesNotAskForTheUsersServerDoesNotClaimIt(t *testing.T) {
	const mine = "[mcp_servers.api]\ncommand = \"mine\""
	path := home(t, mine+"\n")
	a, b := project(t), project(t)
	apply(t, path, b, one("api", "[mcp_servers.api]\ncommand = \"theirs\""))

	p := apply(t, path, a, one("context7", context7))

	if _, claimed := p.next.Wrote["api"]; claimed || len(p.Kept) != 0 {
		t.Errorf("kept %v, and on record as SquadAI's: %v", p.Kept, p.next.Wrote)
	}
}

func TestPlanFor_AnotherVersionThatIsNotOnRecordIsTheUsers(t *testing.T) {
	const custom = "[mcp_servers.api]\ncommand = \"npx\"\nargs = [\"api-mcp@"
	for name, c := range map[string]struct{ server, mine, asked string }{
		"without version": {"context7", "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp\"]", context7},
		"older version":   {"context7", olderContext, context7},
		"custom server":   {"api", custom + "1.0.0\"]", custom + "2.0.0\"]"},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, "")
			a, b := project(t), project(t)
			p := apply(t, path, a, one("squadai", squadai))
			writeFile(t, path, strings.Replace(p.Next, end, "\n"+c.mine+"\n"+end, 1))

			if p := apply(t, path, b, one(c.server, c.asked)); !slices.Equal(p.Kept, []string{c.server}) || !strings.Contains(p.Next, c.mine) {
				t.Errorf("kept %v:\n%s", p.Kept, p.Next)
			}
			if p := apply(t, path, b, nil); !strings.Contains(p.Next, c.mine) {
				t.Errorf("after removal:\n%s", p.Next)
			}
		})
	}
}

// The record can be out of date, because older versions do not know it.
func TestPlanFor_WithoutTheBlockTheRecordCountsWhileAProjectAsks(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	apply(t, path, a, one("context7", context7))
	writeFile(t, path, context7+"\n")

	if p := apply(t, path, b, one("squadai", squadai)); strings.Index(p.Next, begin) != 0 || !strings.Contains(p.Next, context7) {
		t.Errorf("a project asks for it:\n%s", p.Next)
	}

	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, context7+"\n")
	if p := apply(t, path, b, one("squadai", squadai)); !strings.HasPrefix(p.Next, context7) {
		t.Errorf("no project asks for it:\n%s", p.Next)
	}
}

func TestPlanFor_AnOlderVersionRanInBetween(t *testing.T) {
	const mine = "[mcp_servers.context7]\nurl = \"https://mine\"\n"
	path := home(t, mine)
	dir := project(t)
	apply(t, path, dir, one("context7", context7))
	writeFile(t, path, mine+"\n"+begin+context7+"\n\n"+squadai+"\n"+end)

	if p := apply(t, path, dir, both()); !strings.HasPrefix(p.Next, mine) || !slices.Equal(p.Kept, []string{"context7"}) || len(serversIn(t, p.Next)) != 2 {
		t.Errorf("got:\n%s", p.Next)
	}
	if p := apply(t, path, dir, nil); p.Next != mine {
		t.Errorf("after removal:\n%s", p.Next)
	}
}

func TestPlanFor_AServerThatIsThereTwiceIsTheUsersOutsideTheBlock(t *testing.T) {
	const custom = "[mcp_servers.api]\ncommand = \"old-api\""
	mine := "[mcp_servers.api]\nurl = \"https://mine\"\n"
	path := home(t, mine+"\n"+begin+custom+"\n"+end)
	p := apply(t, path, project(t), one("api", "[mcp_servers.api]\ncommand = \"new-api\""))
	if p.Next != mine || !slices.Equal(p.Kept, []string{"api"}) || len(p.Adopted) != 0 {
		t.Errorf("kept %v, adopted %v:\n%s", p.Kept, p.Adopted, p.Next)
	}
}

func TestRelease_LeavesWhatOtherProjectsNeed(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	apply(t, path, a, both())
	apply(t, path, b, one("context7", context7))

	if err := Release(path, a); err != nil {
		t.Fatal(err)
	}
	if p := apply(t, path, b, one("context7", context7)); !strings.Contains(p.Next, "context7") || strings.Contains(p.Next, "mcp_servers.squadai") {
		t.Errorf("got:\n%s", p.Next)
	}
}

func TestPlanFor_AFileWithWindowsLineEndingsIsUpToDateAfterAnApply(t *testing.T) {
	path := home(t, "model = \"gpt-5\"\r\n\r\n[mcp_servers.mine]\r\ncommand = \"mine\"\r\n")
	dir := project(t)
	p, err := PlanFor(path, dir, one("context7", context7))
	if err != nil || p.Problem != nil {
		t.Fatal(err, p.Problem)
	}
	if _, err := fileutil.WriteAtomic("", path, []byte(p.Next), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Record(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if text := string(data); strings.Count(text, "\n") != strings.Count(text, "\r\n") || !strings.Contains(text, "context7-mcp") {
		t.Errorf("the file has both kinds of line endings, or no server:\n%q", text)
	}
	if again, err := PlanFor(path, dir, one("context7", context7)); err != nil || again.Problem != nil || again.Next != again.Now || !again.OnRecord() {
		t.Errorf("a second apply changes something: %v, %v\n%q\n%q", err, again.Problem, again.Now, again.Next)
	}
}

func TestPlanFor_AC_3_SentryGetsTheNameThatItReadsNow(t *testing.T) {
	entry := func(token string) string {
		return "[mcp_servers.sentry]\ncommand = \"npx\"\nargs = [\"-y\", \"@sentry/mcp-server@0.42.0\"]\nenv_vars = [\"" + token + "\"]\n"
	}
	was, now := entry("SENTRY_AUTH_TOKEN"), entry("SENTRY_ACCESS_TOKEN")

	t.Run("in the project that had the old name", func(t *testing.T) {
		path := home(t, "")
		a := project(t)
		apply(t, path, a, one("sentry", was))
		p := apply(t, path, a, one("sentry", now))
		if !strings.Contains(p.Next, "SENTRY_ACCESS_TOKEN") || strings.Contains(p.Next, "SENTRY_AUTH_TOKEN") {
			t.Errorf("got:\n%s", p.Next)
		}
		if len(p.Dropped)+len(p.Stayed)+len(p.Unknown)+len(p.Adopted)+len(p.Kept) > 0 {
			t.Errorf("a note about SquadAI's own correction: %+v", p)
		}
	})
	t.Run("while another project still asks for the old one", func(t *testing.T) {
		path := home(t, "")
		a, b := project(t), project(t)
		apply(t, path, a, one("sentry", was))
		p := apply(t, path, b, one("sentry", now))
		if !strings.Contains(p.Next, "SENTRY_ACCESS_TOKEN") || strings.Contains(p.Next, "SENTRY_AUTH_TOKEN") {
			t.Errorf("got:\n%s", p.Next)
		}
	})
	t.Run("a project that has the old one keeps its server when the other goes", func(t *testing.T) {
		path := home(t, "")
		a, b := project(t), project(t)
		apply(t, path, b, one("sentry", was))
		apply(t, path, a, one("sentry", strings.Replace(was, "0.42.0", "0.41.0", 1)))
		remove(t, path, b)
		if doc, err := os.ReadFile(path); err != nil || !strings.Contains(string(doc), "@sentry/mcp-server") {
			t.Errorf("err = %v, the other project lost its server:\n%s", err, doc)
		}
	})
}

const hookTrust = "[hooks.state]\n\n[hooks.state.\"/x/.codex/hooks.json:stop:0:0\"]\ntrusted_hash = \"sha256:00\"\n"

func TestPlanFor_AC_1_TablesThatCodexPutsIntoTheBlockAreNoServers(t *testing.T) {
	const trusted = "[projects.\"/x\"]\ntrust_level = \"trusted\"\n"
	path := home(t, trusted)
	dir := project(t)
	p := apply(t, path, dir, one("squadai", squadai))
	writeFile(t, path, strings.Replace(p.Next, end, "\n"+hookTrust+end, 1))

	if p := apply(t, path, dir, both()); len(serversIn(t, p.Next)) != 2 {
		t.Errorf("servers after an update:\n%s", p.Next)
	}
	remove(t, path, dir)
	left, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := decode(t, string(left)), decode(t, trusted+hookTrust); !reflect.DeepEqual(got, want) {
		t.Errorf("after removal %v, want %v", got, want)
	}
}

func TestPlanFor_AC_2_RepairsABlockThatWasWrittenAgainWithoutItsStart(t *testing.T) {
	const (
		model  = "model = \"x\"\n\n"
		latest = "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp@latest\"]\n"
		timed  = "[mcp_servers.squadai]\ncommand = \"squadai\"\nargs = [\"mcp-server\"]\nstartup_timeout_sec = 9\n"
		keyed  = "[mcp_servers.squadai]\ncommand = \"squadai\"\nargs = [\"mcp-server\"]\n\n[mcp_servers.squadai.env]\nKEY = \"mine\"\n"
	)
	again := "\n" + begin + context7 + "\n\n" + squadai + "\n" + end
	for name, c := range map[string]struct {
		doc, left string
		kept      []string
	}{
		"codex mcp remove context7":  {model + squadai + "\n" + end + again, model, nil},
		"codex mcp add context7":     {model + latest + "\n" + squadai + "\n" + end + again, model + latest, []string{"context7"}},
		"a key in the older block":   {model + keyed + end + again, model + keyed, []string{"squadai"}},
		"a setting in the older one": {model + timed + end + again, model + timed, []string{"squadai"}},
		"the end is gone":            {model + begin + context7 + "\n\n" + squadai + "\n" + again, model, nil},
		"a server of the user above": {model + "[mcp_servers.mine]\ncommand = \"y\"\n\n" + squadai + "\n" + end + again, model + "[mcp_servers.mine]\ncommand = \"y\"\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			path := home(t, c.doc)
			dir := project(t)
			p := apply(t, path, dir, both())
			if !slices.Equal(p.Kept, c.kept) {
				t.Errorf("kept %v, want %v", p.Kept, c.kept)
			}
			servers := serversIn(t, p.Next)
			if servers["context7"] == nil || servers["squadai"] == nil {
				t.Errorf("a server is missing:\n%s", p.Next)
			}
			remove(t, path, dir)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := decode(t, string(data)), decode(t, c.left); !reflect.DeepEqual(got, want) {
				t.Errorf("after removal:\n%s\nwant:\n%s", data, c.left)
			}
		})
	}
}

func TestPlanFor_C_1_RandomFilesStayReadableAndKeepTheOtherSettings(t *testing.T) {
	theirs := []string{
		"[projects.\"/a b\"]\ntrust_level = \"trusted\"\n",
		"[projects.\"/c\"]\ntrust_level = \"untrusted\"\n",
		hookTrust,
		"[tui]\ntheme = \"dark\"\n",
		"[tui.model_availability_nux]\nx = 1\n",
		"[mcp_servers.mine]\ncommand = \"y\"\n",
		"[mcp_servers.mine.tools.t]\napproval_mode = \"approve\"\n",
		"[profiles.fast]\nmodel = \"z\"\n",
		"# a comment on its own\n\n",
	}
	rnd := rand.New(rand.NewSource(1))
	path, dir := home(t, ""), project(t)
	records, err := RecordPath()
	if err != nil {
		t.Fatal(err)
	}
	for n := range 1500 {
		if err := os.RemoveAll(records); err != nil {
			t.Fatal(err)
		}
		var user []string
		for _, i := range rnd.Perm(len(theirs))[:rnd.Intn(len(theirs)+1)] {
			user = append(user, theirs[i])
		}
		want := decode(t, "model = \"x\"\n"+strings.Join(user, ""))
		onRecord, brokenBefore := rnd.Intn(2) == 0, rnd.Intn(3) == 0
		if onRecord {
			writeFile(t, path, "")
			apply(t, path, dir, both())
		}
		pieces := []string{begin, context7 + "\n", squadai + "\n", end}
		for _, piece := range user {
			pieces = slices.Insert(pieces, rnd.Intn(len(pieces)+1), piece)
		}
		if brokenBefore {
			pieces = append([]string{squadai + "\n", end}, pieces...)
		}
		doc := strings.Join(append([]string{"model = \"x\"\n"}, pieces...), "\n")

		writeFile(t, path, doc)
		p := apply(t, path, dir, both())
		if servers := serversIn(t, p.Next); servers["context7"] == nil || servers["squadai"] == nil {
			t.Fatalf("%d: a server is missing\nfrom:\n%s\nto:\n%s", n, doc, p.Next)
		}
		remove(t, path, dir)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := decode(t, string(data)); !reflect.DeepEqual(got, want) {
			t.Fatalf("%d, on record %v: got %v\nwant %v\nfrom:\n%s\nto:\n%s", n, onRecord, got, want, doc, data)
		}
	}
}

func TestPlanFor_AC_2_ACommentBelowTheOlderBlockStays(t *testing.T) {
	path := home(t, squadai+"\n\n# my note\n\n[tui]\ntheme = \"dark\"\n"+end+"\n"+begin+context7+"\n\n"+squadai+"\n"+end)
	dir := project(t)
	if p := apply(t, path, dir, both()); strings.Count(p.Next, "# my note") != 1 || strings.Count(p.Next, "[mcp_servers.squadai]") != 1 {
		t.Errorf("after an update:\n%s", p.Next)
	}
}

const remoteContext = "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n"

func ownConfig(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, ".codex", "config.toml")
	writeFile(t, path, text)
	return path
}

func trust(dir, level string) string {
	return fmt.Sprintf("[projects.%q]\ntrust_level = %q\n", dir, level)
}

func TestPlanFor_AC_3_LeavesOutAServerThatStopsCodexInATrustedProject(t *testing.T) {
	const remoteOurs = "[mcp_servers.context7]\nurl = \"https://ours\""
	for name, c := range map[string]struct {
		ours, theirs, level string
		here, leftOut       bool
	}{
		"a URL there, a command here":         {context7, remoteContext, "trusted", false, true},
		"a command there, a URL here":         {remoteOurs, ownContext, "trusted", false, true},
		"only a key for a remote server":      {context7, "[mcp_servers.context7]\nbearer_token_env_var = \"T\"\n", "trusted", false, true},
		"in this project, not trusted yet":    {context7, remoteContext, "", true, true},
		"in this project, never trusted":      {context7, remoteContext, "untrusted", true, false},
		"in a project that is not trusted":    {context7, remoteContext, "untrusted", false, false},
		"in a project that Codex never saw":   {context7, remoteContext, "", false, false},
		"another command, which Codex merges": {context7, ownContext, "trusted", false, false},
		"only switched off there":             {context7, "[mcp_servers.context7]\nenabled = false\n", "trusted", false, false},
		"a file that Codex cannot read":       {context7, "[mcp_servers.context7\n", "trusted", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			here, there := project(t), t.TempDir()
			if c.here {
				there = here
			}
			doc := "model = \"x\"\n"
			if c.level != "" {
				doc += "\n" + trust(there, c.level)
			}
			path, file := home(t, doc), ownConfig(t, there, c.theirs)
			servers := map[string]string{"context7": c.ours, "squadai": squadai}

			p := apply(t, path, here, servers)
			if left := serversIn(t, p.Next); (left["context7"] == nil) != c.leftOut || left["squadai"] == nil {
				t.Fatalf("left out: want %v, got:\n%s", c.leftOut, p.Next)
			}
			if !c.leftOut {
				if len(p.Clashes) != 0 {
					t.Errorf("clashes %v", p.Clashes)
				}
				return
			}
			if got, err := filepath.EvalSymlinks(p.Clashes["context7"]); err != nil || got != realDir(file) {
				t.Errorf("clashes %v, want %s", p.Clashes, file)
			}
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if p := apply(t, path, here, servers); serversIn(t, p.Next)["context7"] == nil || len(p.Clashes) != 0 {
				t.Errorf("the server does not come back:\n%s", p.Next)
			}
		})
	}
}

func TestPlanFor_AC_3_TakesOutTheServerOfAnotherProjectThatStopsCodex(t *testing.T) {
	a, b := project(t), project(t)
	path := home(t, trust(a, "trusted"))
	apply(t, path, b, both())
	ownConfig(t, a, remoteContext)
	if p := apply(t, path, a, one("squadai", squadai)); serversIn(t, p.Next)["context7"] != nil || p.Clashes["context7"] == "" {
		t.Errorf("clashes %v:\n%s", p.Clashes, p.Next)
	}
}

func TestPlanFor_AC_3_LooksInTheWorktreesOfAProject(t *testing.T) {
	for name, c := range map[string]struct {
		gitdir  string // what git writes for a worktree
		leftOut bool
	}{
		"a worktree":                   {"%s/wt/.git\n", true},
		"a worktree by relative path":  {"../../../../wt/.git\n", true},
		"a folder that is no worktree": {"%s/gone/.git\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			top := realDir(t.TempDir())
			repo := filepath.Join(top, "repo")
			writeFile(t, filepath.Join(repo, ".git", "worktrees", "wt", "gitdir"), strings.ReplaceAll(c.gitdir, "%s", top))
			path, file := home(t, trust(repo, "trusted")), ownConfig(t, filepath.Join(top, "wt"), remoteContext)
			p := apply(t, path, project(t), both())
			if left := serversIn(t, p.Next)["context7"] == nil; left != c.leftOut || left && p.Clashes["context7"] != file {
				t.Errorf("left out: want %v because of %s, got %v because of %v", c.leftOut, file, left, p.Clashes)
			}
		})
	}
}

func TestPlanFor_AC_7_EveryProjectDecidesTheSame(t *testing.T) {
	a, b := project(t), project(t)
	path := home(t, "model = \"x\"\n")
	ownConfig(t, a, remoteContext)
	apply(t, path, a, both())
	settled := apply(t, path, b, both()).Next
	if serversIn(t, settled)["context7"] != nil {
		t.Errorf("Codex would not start in the first project once it trusts it:\n%s", settled)
	}
	for _, dir := range []string{a, b, a} {
		if p := apply(t, path, dir, both()); p.Next != settled || p.Clashes["context7"] == "" {
			t.Errorf("the projects take turns, clashes %v:\n%s", p.Clashes, p.Next)
		}
	}
	remove(t, path, a)
	if p := apply(t, path, b, both()); serversIn(t, p.Next)["context7"] == nil {
		t.Errorf("the server does not come back when the first project is gone:\n%s", p.Next)
	}
}

func TestPlanFor_AC_7_ADefinitionThatFitsEveryProjectCounts(t *testing.T) {
	ours := one("context7", context7+"\n")
	theirs := one("context7", "[mcp_servers.context7]\nurl = \"https://ours\"\n")
	a, b, c := project(t), project(t), t.TempDir()
	path := home(t, trust(c, "trusted"))
	apply(t, path, b, ours)
	ownConfig(t, c, remoteContext)

	for _, dir := range []string{a, b, a, b} {
		servers := theirs
		if dir == b {
			servers = ours
		}
		p := apply(t, path, dir, servers)
		if got, _ := serversIn(t, p.Next)["context7"].(map[string]any); got["url"] != "https://ours" || len(p.Clashes)+len(p.Stuck) != 0 {
			t.Fatalf("server %v, clashes %v, stuck %v", got, p.Clashes, p.Stuck)
		}
		if dir == b && p.Shared["context7"] != realDir(a) {
			t.Errorf("the second project does not hear whose server it gets: %v", p.Shared)
		}
		if again, err := PlanFor(path, dir, servers); err != nil || !again.Current() {
			t.Errorf("not up to date right after an apply: %v", err)
		}
	}
}

func TestPlanFor_AC_8_AServerWithSettingsOfTheUserStays(t *testing.T) {
	const key = "\n[mcp_servers.context7.env]\nCONTEXT7_API_KEY = \"mine\"\n"
	for name, c := range map[string]struct {
		added, leaning string
		stays          bool
	}{
		"a key":                                {added: key, stays: true},
		"an approval, which Codex asks again":  {added: "\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n"},
		"a tool that always asks":              {added: "\n[mcp_servers.context7.tools.q]\napproval_mode = \"prompt\"\n", stays: true},
		"a tool that is off":                   {added: "\n[mcp_servers.context7.tools.q]\nenabled = false\napproval_mode = \"approve\"\n", stays: true},
		"nothing":                              {},
		"another project switches it off only": {leaning: "[mcp_servers.context7]\nenabled = false\n", stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			a, b, leaning := project(t), project(t), t.TempDir()
			path := home(t, trust(leaning, "trusted"))
			p := apply(t, path, b, both())
			writeFile(t, path, p.Next+c.added)
			if c.leaning != "" {
				ownConfig(t, leaning, c.leaning)
			}
			file := ownConfig(t, a, remoteContext)
			for _, dir := range []string{a, b, a} {
				p = apply(t, path, dir, both())
				if there := serversIn(t, p.Next)["context7"] != nil; there != c.stays {
					t.Fatalf("stays: want %v, got:\n%s", c.stays, p.Next)
				}
				said := p.Clashes
				if c.stays {
					said = p.Stuck
				}
				if len(p.Clashes)+len(p.Stuck) != 1 || realDir(said["context7"]) != realDir(file) {
					t.Errorf("clashes %v, stuck %v, want %s", p.Clashes, p.Stuck, file)
				}
			}
			if c.stays && !strings.Contains(p.Next, strings.TrimSpace(c.added)) {
				t.Errorf("what the user added is gone:\n%s", p.Next)
			}
		})
	}
}

func TestPlanFor_AC_3_AServerOfTheUserIsNoClash(t *testing.T) {
	dir := project(t)
	path := home(t, remoteContext+trust(dir, "trusted"))
	ownConfig(t, dir, remoteContext)
	if p := apply(t, path, dir, both()); !slices.Equal(p.Kept, []string{"context7"}) || len(p.Clashes)+len(p.Stuck) != 0 {
		t.Errorf("kept %v, clashes %v, stuck %v", p.Kept, p.Clashes, p.Stuck)
	}
}

func TestPlanFor_C_4_ProjectsSettle(t *testing.T) {
	definitions := []string{"", context7 + "\n", strings.Replace(context7, "@upstash", "@fork", 1) + "\n", "[mcp_servers.context7]\nurl = \"https://a\"\n", "[mcp_servers.context7]\nurl = \"https://b\"\n"}
	own := []string{"", "", remoteContext, ownContext, "[mcp_servers.context7]\nenabled = false\n"}
	added := []string{"", "", "\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n", "\n[mcp_servers.context7.env]\nKEY = \"mine\"\n", "\n[mcp_servers.context7.http_headers]\nKEY = \"mine\"\n"}
	rnd := rand.New(rand.NewSource(2))
	left, stuck := 0, 0
	for n := range 150 {
		var doc string
		dirs, asks := make([]string, 3), map[string]map[string]string{}
		for i := range dirs {
			dirs[i] = project(t)
			asks[dirs[i]] = one("squadai", squadai)
			if table := definitions[rnd.Intn(len(definitions))]; table != "" {
				asks[dirs[i]]["context7"] = table
			}
			if text := own[rnd.Intn(len(own))]; text != "" {
				ownConfig(t, dirs[i], text)
			}
			if level := []string{"", "trusted", "untrusted"}[rnd.Intn(3)]; level != "" {
				doc += trust(dirs[i], level)
			}
		}
		path := home(t, doc)
		for range 4 {
			dir := dirs[rnd.Intn(len(dirs))]
			p := apply(t, path, dir, asks[dir])
			extra := added[rnd.Intn(len(added))]
			server, _ := serversIn(t, p.Next)["context7"].(map[string]any)
			if server != nil && server["env"] == nil && server["http_headers"] == nil && server["tools"] == nil && strings.Contains(extra, "http_headers") == (server["url"] != nil) {
				writeFile(t, path, p.Next+extra)
			}
		}
		for range 2 {
			for _, dir := range dirs {
				apply(t, path, dir, asks[dir])
			}
		}
		settled, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range dirs {
			p := apply(t, path, dir, asks[dir])
			if p.Next != string(settled) {
				t.Fatalf("%d: the projects take turns\nfrom:\n%s\nto:\n%s", n, settled, p.Next)
			}
			left, stuck = left+len(p.Clashes), stuck+len(p.Stuck)
			if _, err := Check(path, dir); err != nil && len(p.Stuck) == 0 && asks[dir]["context7"] != "" {
				t.Fatalf("%d: %v\nin:\n%s", n, err, p.Next)
			}
		}
	}
	if left == 0 || stuck == 0 {
		t.Errorf("precondition: %d servers left out, %d stuck", left, stuck)
	}
}

func TestPlanFor_AC_3_TheHomeFolderAsAProjectDoesNotClashWithItself(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := ownConfig(t, dir, trust(dir, "trusted"))
	writeFile(t, filepath.Join(dir, ".squadai", "project.json"), setupOn)
	apply(t, path, dir, both())
	changed := one("context7", "[mcp_servers.context7]\nurl = \"https://ours\"")
	if p := apply(t, path, dir, changed); serversIn(t, p.Next)["context7"] == nil || len(p.Clashes) != 0 {
		t.Errorf("clashes %v:\n%s", p.Clashes, p.Next)
	}
}
