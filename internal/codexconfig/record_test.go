package codexconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

func TestRelease_KnowsTheDefinitionThatAnotherProjectGetsBack(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	older := one("context7", olderContext)
	apply(t, path, a, older)
	apply(t, path, b, one("context7", context7))

	p, err := PlanFor(path, b, nil)
	if err != nil || !strings.Contains(p.Next, "4.2.0") {
		t.Fatalf("err = %v, the other project's version is not back:\n%s", err, p.Next)
	}
	writeFile(t, path, p.Next)
	if err := Release(path, b); err != nil {
		t.Fatal(err)
	}

	if p := apply(t, path, a, nil); p.Next != "" {
		t.Errorf("no project asks for it, but it is still there:\n%s", p.Next)
	}
}

func TestRelease_KnowsItWithASettingThatTheUserAdded(t *testing.T) {
	path := home(t, "")
	a, b := project(t), project(t)
	first, second := one("api", "[mcp_servers.api]\ncommand = \"a\""), one("api", "[mcp_servers.api]\ncommand = \"b\"")
	apply(t, path, a, first)
	p := apply(t, path, b, second)
	writeFile(t, path, strings.Replace(p.Next, "command = \"a\"", "command = \"a\"\nstartup_timeout_sec = 20", 1))

	p, err := PlanFor(path, a, nil)
	if err != nil || !strings.Contains(p.Next, `"b"`) || !strings.Contains(p.Next, "startup_timeout_sec = 20") {
		t.Fatalf("err = %v, the second project has not got its server:\n%s", err, p.Next)
	}
	writeFile(t, path, p.Next)
	if err := Release(path, a); err != nil {
		t.Fatal(err)
	}

	if p := apply(t, path, b, one("api", "[mcp_servers.api]\ncommand = \"b2\"")); !strings.Contains(p.Next, `"b2"`) || len(p.Kept) != 0 {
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
	if p := apply(t, path, project(t), one("context7", context7)); strings.Contains(p.Next, "github") {
		t.Errorf("Codex does not start with this:\n%s", p.Next)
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
		"old value in the setup's env":   {"[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"old\", KEY = \"s\" }", one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv = { TOKEN = \"new\" }"), []string{"new", "KEY"}, []string{"old"}},
		"env that the user added":        {olderContext + "\nenv = { KEY = \"s\" }", one("context7", context7), []string{"4.3.0", `KEY = "s"`}, []string{"4.2.0"}},
		"setting that the user added":    {olderContext + "\nstartup_timeout_sec = 20\nenv_vars = [\"MINE\"]", one("context7", context7), []string{"4.3.0", "startup_timeout_sec = 20", "MINE"}, []string{"4.2.0"}},
		"list the setup has too":         {"[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"MINE\", \"T\"]", one("api", "[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"T\"]"), []string{"MINE", "T"}, nil},
		"list item the setup dropped":    {"[mcp_servers.api]\ncommand = \"a\"\nenv_vars = [\"MINE\", \"T\"]", one("api", "[mcp_servers.api]\ncommand = \"a\""), []string{"MINE"}, nil},
		"server of the user":             {ownContext, one("context7", context7), []string{"my-context"}, []string{"4.3.0"}},
		"server of the user, not asked":  {ownContext, nil, []string{"my-context"}, nil},
		"unknown server":                 {"[mcp_servers.mine]\ncommand = \"mine\"", both(), []string{"mcp_servers.mine", "4.3.0"}, nil},
		"added by hand without version":  {bare, nil, []string{"@upstash/context7-mcp\""}, []string{"squadai:mcp"}},
		"without version, but asked for": {bare, one("context7", context7), []string{"4.3.0"}, []string{"mcp\""}},
		"custom server that changed":     {"[mcp_servers.api]\ncommand = \"a\"\nargs = [\"x@1.0.0\"]", one("api", "[mcp_servers.api]\ncommand = \"a\"\nargs = [\"x@2.0.0\"]"), []string{"2.0.0"}, []string{"1.0.0"}},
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
	if p.Next != mine || !slices.Equal(p.Kept, []string{"api"}) {
		t.Errorf("kept %v:\n%s", p.Kept, p.Next)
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
