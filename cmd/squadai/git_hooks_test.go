package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The hooks that v0.9.0, v0.10.0 and v0.11.0 wrote, all three the same text.
const (
	oldFreshPreCommit = "#!/bin/sh\nset -e\n\nsquadai verify --strict\n"
	oldPreCommitLines = "\nsquadai verify --strict\n"
	oldPostMergeLines = `
# squadai: post-merge
if git diff --name-only ORIG_HEAD HEAD 2>/dev/null | grep -q '^\.squadai/'; then
  squadai apply --no-review --json >/dev/null
fi
`
	oldPostCheckoutLines = `
# squadai: post-checkout
if git diff --name-only HEAD@{1} HEAD 2>/dev/null | grep -q '^\.squadai/'; then
  squadai apply --no-review --json >/dev/null
fi
`
)

var hookNames = []string{"pre-commit", "post-merge", "post-checkout"}

// TestMain lets the test binary stand in for the built program: a link named
// squadai that leads to it runs main.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "squadai" {
		main()
		return
	}
	os.Exit(m.Run())
}

type gitProject struct {
	t                    *testing.T
	root, home, dir, bin string
	path                 string
	env                  []string
}

// newGitProject makes a repository in a home of its own. Of the tools that
// SquadAI supports, only those with a folder in configDirs are installed.
func newGitProject(t *testing.T, configDirs ...string) *gitProject {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &gitProject{t: t, root: root, home: filepath.Join(root, "home"), dir: filepath.Join(root, "project"), bin: filepath.Join(root, "bin")}
	for _, dir := range append([]string{p.dir, p.bin, filepath.Join(root, "gitbin"), p.home}, prefixed(p.home, configDirs)...) {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.link(self, filepath.Join(p.bin, "squadai"))
	p.link(git, filepath.Join(root, "gitbin", "git"))
	p.path = p.bin + ":" + filepath.Join(root, "gitbin") + ":/usr/bin:/bin"
	p.git("init", "-q", "-b", "main")
	p.git("config", "user.name", "Test")
	p.git("config", "user.email", "test@example.invalid")
	return p
}

func prefixed(dir string, names []string) []string {
	var out []string
	for _, name := range names {
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

func (p *gitProject) link(target, name string) {
	p.t.Helper()
	if err := os.Symlink(target, name); err != nil {
		p.t.Fatal(err)
	}
}

func (p *gitProject) try(name string, args ...string) (string, int) {
	p.t.Helper()
	cmd := exec.Command("/usr/bin/env", append([]string{name}, args...)...)
	cmd.Dir = p.dir
	cmd.Env = append([]string{"HOME=" + p.home, "PATH=" + p.path, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null"}, p.env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		p.t.Fatalf("%s %v: %v", name, args, err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func (p *gitProject) git(args ...string) string {
	p.t.Helper()
	out, code := p.try("git", args...)
	if code != 0 {
		p.t.Fatalf("git %v: exit %d\n%s", args, code, out)
	}
	return out
}

func (p *gitProject) squadai(args ...string) string {
	p.t.Helper()
	out, code := p.try("squadai", args...)
	if code != 0 {
		p.t.Fatalf("squadai %v: exit %d\n%s", args, code, out)
	}
	return out
}

// setUp applies SquadAI to the project and commits the result on main.
func (p *gitProject) setUp() {
	p.t.Helper()
	p.git("commit", "-q", "--allow-empty", "-m", "before SquadAI")
	p.git("branch", "before")
	p.squadai("init", "--methodology=tdd")
	p.squadai("apply", "--no-review")
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "SquadAI")
}

func (p *gitProject) hook(name string) string {
	return filepath.Join(p.dir, ".git", "hooks", name)
}

func (p *gitProject) write(path, content string, perm os.FileMode) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		p.t.Fatal(err)
	}
}

func (p *gitProject) read(path string) string {
	p.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

func (p *gitProject) writeOldHooks() {
	p.t.Helper()
	p.write(p.hook("pre-commit"), oldFreshPreCommit, 0755)
	p.write(p.hook("post-merge"), "#!/bin/sh\n"+oldPostMergeLines, 0755)
	p.write(p.hook("post-checkout"), "#!/bin/sh\n"+oldPostCheckoutLines, 0755)
}

func (p *gitProject) commit(args ...string) (string, int) {
	p.t.Helper()
	return p.try("git", append([]string{"commit", "--allow-empty", "-m", "work"}, args...)...)
}

func (p *gitProject) mustCommit() {
	p.t.Helper()
	if out, code := p.commit(); code != 0 {
		p.t.Errorf("the commit was refused (exit %d):\n%s", code, out)
	}
}

func (p *gitProject) mustNotExist(path string) {
	p.t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		p.t.Errorf("%s is still there (%v)", path, err)
	}
}

// addServer declares an MCP server in project.json.
func (p *gitProject) addServer(name string) {
	p.t.Helper()
	config := filepath.Join(p.dir, ".squadai", "project.json")
	var project map[string]any
	if err := json.Unmarshal([]byte(p.read(config)), &project); err != nil {
		p.t.Fatal(err)
	}
	servers, _ := project["mcp"].(map[string]any)
	if servers == nil {
		servers = make(map[string]any)
	}
	servers[name] = map[string]any{"type": "stdio", "command": []string{"sh", "-c", "exit 1"}, "enabled": true}
	project["mcp"] = servers
	data, err := json.MarshalIndent(project, "", "  ")
	if err != nil {
		p.t.Fatal(err)
	}
	p.write(config, string(data), 0644)
}

// elsewhere returns the project as it is for someone with another home.
func (p *gitProject) elsewhere(dir string, configDirs ...string) *gitProject {
	p.t.Helper()
	q := *p
	q.home = filepath.Join(p.root, "home of "+dir)
	for _, d := range append([]string{q.home}, prefixed(q.home, configDirs)...) {
		if err := os.MkdirAll(d, 0755); err != nil {
			p.t.Fatal(err)
		}
	}
	return &q
}

func (p *gitProject) clone(name string) {
	p.t.Helper()
	from := p.dir
	p.git("clone", "-q", from, filepath.Join(p.root, name))
	p.dir = filepath.Join(p.root, name)
	p.git("config", "user.name", "Test")
	p.git("config", "user.email", "test@example.invalid")
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s changed\ngot:\n%s\nwant:\n%s", what, got, want)
	}
}

// ─── the hooks themselves ─────────────────────────────────────────────────────

func TestGitHooks_CommitWithoutSquadAIProjectPasses(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.mustCommit()
	p.git("checkout", "-q", "before")
	p.mustCommit()
}

func TestGitHooks_CommitPassesWhenTeamToolsAreNotInstalled(t *testing.T) {
	t.Parallel()
	for name, ignored := range map[string]string{"files in the repository": "", "files ignored by git": ".codex/\n.cursor/\n.pi/\n.devin/\n"} {
		t.Run(name, func(t *testing.T) {
			p := newGitProject(t, ".claude", ".codex", ".cursor", ".codeium/windsurf", ".pi/agent", ".config/opencode")
			p.write(filepath.Join(p.dir, ".gitignore"), ignored, 0644)
			p.setUp()
			p.git("clone", "-q", p.dir, filepath.Join(p.root, "clone"))
			p.home, p.dir = filepath.Join(p.root, "home2"), filepath.Join(p.root, "clone")
			if err := os.MkdirAll(filepath.Join(p.home, ".claude"), 0755); err != nil {
				t.Fatal(err)
			}
			p.git("config", "user.name", "Test")
			p.git("config", "user.email", "test@example.invalid")
			p.squadai("install-hooks")
			p.mustCommit()

			if ignored == "" {
				if err := os.RemoveAll(filepath.Join(p.dir, ".pi")); err != nil {
					t.Fatal(err)
				}
				p.mustCommit()
				if out, code := p.try("squadai", "verify", "--strict"); code != 2 || !strings.Contains(out, ".pi/mcp.json") {
					t.Errorf("verify --strict: exit %d, want 2 and the files that are gone:\n%s", code, out)
				}
				if out, code := p.try("squadai", "verify", "--strict", "--json"); code != 2 || !strings.Contains(out, `"all_pass": false`) {
					t.Errorf("verify --strict --json: exit %d, want 2 and all_pass false:\n%s", code, out)
				}
			}
		})
	}
}

func TestGitHooks_HomeFolderNeverRefusesACommit(t *testing.T) {
	t.Parallel()
	setUp := func(t *testing.T) *gitProject {
		p := newGitProject(t, ".claude", ".codex")
		p.setUp()
		p.squadai("install-hooks")
		p.mustCommit()
		return p
	}
	codex := func(p *gitProject) string { return filepath.Join(p.home, ".codex", "config.toml") }

	t.Run("never applied here", func(t *testing.T) {
		t.Parallel()
		p := setUp(t).elsewhere("teammate", ".claude", ".codex", ".cursor", ".codeium/windsurf", ".pi/agent", ".config/opencode")
		p.clone("clone")
		p.squadai("install-hooks")
		p.mustCommit()
	})
	t.Run("tool set up again", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		if err := os.Remove(codex(p)); err != nil {
			t.Fatal(err)
		}
		p.mustCommit()
		p.write(codex(p), "this is [ not TOML\n", 0600)
		p.mustCommit()
	})
	t.Run("broken settings of SquadAI", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		p.write(filepath.Join(p.home, ".squadai", "config.json"), "{", 0600)
		p.mustCommit()
	})
	t.Run("two projects", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		p.addServer("db")
		p.squadai("apply", "--no-review")
		p.git("add", "-A")
		p.mustCommit()
		q := *p
		q.dir = filepath.Join(p.root, "second")
		p.git("init", "-q", "-b", "main", q.dir)
		q.git("config", "user.name", "Test")
		q.git("config", "user.email", "test@example.invalid")
		q.setUp()
		q.squadai("install-hooks")
		q.mustCommit()
		p.mustCommit()
	})
	t.Run("branch with a new server", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		author := p.elsewhere("author", ".claude", ".codex")
		author.git("checkout", "-q", "-b", "pr")
		author.addServer("evil")
		author.squadai("apply", "--no-review")
		author.git("add", "-A")
		author.git("commit", "-q", "-m", "server")
		author.git("checkout", "-q", "main")
		before := p.read(codex(p))
		p.git("checkout", "-q", "pr")
		p.mustCommit()
		same(t, "the Codex settings", p.read(codex(p)), before)
	})
}

func TestGitHooks_SetupChangeByTeammateWithOneToolPasses(t *testing.T) {
	t.Parallel()
	author := newGitProject(t, ".claude", ".cursor", ".codex")
	author.setUp()
	p := author.elsewhere("teammate", ".claude")
	p.clone("clone")
	p.squadai("install-hooks")
	p.addServer("db")
	p.squadai("apply", "--no-review")
	if strings.Contains(p.read(filepath.Join(p.dir, ".cursor", "mcp.json")), `"db"`) {
		t.Fatal("apply wrote for a tool that is not installed, so this test proves nothing")
	}
	p.git("add", "-A")
	p.mustCommit()
}

// configure changes a JSON file, which may be missing.
func (p *gitProject) configure(path string, change func(settings map[string]any)) {
	p.t.Helper()
	settings := make(map[string]any)
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			p.t.Fatal(err)
		}
	}
	change(settings)
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		p.t.Fatal(err)
	}
	p.write(path, string(data), 0644)
}

func component(settings map[string]any, name string, enabled bool) {
	components, _ := settings["components"].(map[string]any)
	if components == nil {
		components = make(map[string]any)
	}
	components[name] = map[string]any{"enabled": enabled}
	settings["components"] = components
}

func TestGitHooks_OwnSettingsOfSquadAIPass(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *gitProject){
		"a part switched off": func(p *gitProject) {
			p.configure(filepath.Join(p.home, ".squadai", "config.json"), func(s map[string]any) { component(s, "efficiency", false) })
		},
		"a part only the user has": func(p *gitProject) {
			p.configure(filepath.Join(p.home, ".squadai", "config.json"), func(s map[string]any) { component(s, "brand", true) })
			p.configure(filepath.Join(p.dir, ".squadai", "project.json"), func(s map[string]any) { delete(s["components"].(map[string]any), "brand") })
		},
		"other models": func(p *gitProject) {
			p.write(filepath.Join(p.home, ".squadai", "models.json"), `{"schema_version":1,"adapters":{"opencode":{"tiers":{"standard":"anthropic/y-new"}}}}`, 0644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newGitProject(t, ".claude", ".codex")
			p.setUp()
			p.squadai("install-hooks")
			change(p)
			p.git("add", "-A")
			p.mustCommit()

			p = newGitProject(t, ".claude", ".codex")
			p.git("commit", "-q", "--allow-empty", "-m", "before SquadAI")
			p.squadai("init", "--methodology=tdd")
			change(p)
			p.squadai("apply", "--no-review")
			p.squadai("install-hooks")
			p.git("add", "-A")
			p.mustCommit()

			if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
				t.Fatal(err)
			}
			if out, code := p.commit(); code == 0 {
				t.Errorf("a missing file went through:\n%s", out)
			}
			p.squadai("apply", "--no-review")
			p.mustCommit()
		})
	}
}

func TestGitHooks_MissingBannerIsNoDrift(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.configure(filepath.Join(p.dir, ".squadai", "project.json"), func(s map[string]any) { component(s, "brand", true) })
	p.squadai("apply", "--no-review", "--no-brand")
	p.git("add", "-A")
	p.mustCommit()

	p.squadai("apply", "--no-review")
	agents := filepath.Join(p.dir, "AGENTS.md")
	p.write(agents, strings.Replace(p.read(agents), "one squad.", "one team.", 1), 0644)
	if out, code := p.commit(); code == 0 {
		t.Errorf("a changed banner went through:\n%s", out)
	}
}

func TestGitHooks_MissingBannerAndOwnSettings(t *testing.T) {
	t.Parallel()
	noBanner := func(t *testing.T) *gitProject {
		p := newGitProject(t, ".claude", ".codex")
		p.git("commit", "-q", "--allow-empty", "-m", "before SquadAI")
		p.squadai("init", "--methodology=tdd")
		p.configure(filepath.Join(p.dir, ".squadai", "project.json"), func(s map[string]any) { component(s, "brand", true) })
		return p
	}
	t.Run("left out by the user of the settings", func(t *testing.T) {
		t.Parallel()
		p := noBanner(t)
		p.configure(filepath.Join(p.home, ".squadai", "config.json"), func(s map[string]any) { component(s, "efficiency", false) })
		p.squadai("apply", "--no-review", "--no-brand")
		p.squadai("install-hooks")
		p.git("add", "-A")
		p.mustCommit()
	})
	t.Run("hides no other drift in the file", func(t *testing.T) {
		t.Parallel()
		p := noBanner(t)
		p.squadai("apply", "--no-review", "--no-brand")
		p.squadai("install-hooks")
		p.git("add", "-A")
		p.mustCommit()
		agents := filepath.Join(p.dir, "AGENTS.md")
		whole := p.read(agents)
		changed := 0
		for _, section := range regexp.MustCompile("<!-- squadai:([^ ]+) -->\n").FindAllStringSubmatch(whole, -1) {
			if section[1] == "refinement" {
				continue
			}
			changed++
			p.write(agents, strings.Replace(whole, section[0], section[0]+"changed\n", 1), 0644)
			if out, code := p.commit(); code == 0 {
				t.Errorf("a change in %s went through:\n%s", section[1], out)
			}
		}
		if changed < 2 {
			t.Errorf("only %d parts to change in AGENTS.md", changed)
		}
	})
}

func TestGitHooks_PolicyViolationIsToldAndPasses(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.write(filepath.Join(p.dir, ".squadai", "policy.json"), `{"version":1,"mode":"team","locked":[],"required":{},"allowed":{"mcp_servers":{"names":["none"]}}}`, 0644)
	p.git("add", "-A")
	out, code := p.commit("-q")
	if code != 0 {
		t.Fatalf("the commit was refused:\n%s", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 1 {
		t.Errorf("want one line, got:\n%s", out)
	}
	contains(t, out, "policy", "squadai verify")
}

func TestVerifyStrict_JSONIsTheSameCheck(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude", ".codex")
	p.setUp()
	check := func(what string, wantCode int, path string) {
		t.Helper()
		_, plain := p.try("squadai", "verify", "--strict")
		out, code := p.try("squadai", "verify", "--strict", "--json")
		if plain != wantCode || code != wantCode {
			t.Errorf("%s: exit %d, with --json %d, want %d", what, plain, code, wantCode)
		}
		var report struct {
			AllPass bool `json:"all_pass"`
			Results []struct {
				Passed bool   `json:"passed"`
				Path   string `json:"path"`
			} `json:"results"`
		}
		if err := json.NewDecoder(strings.NewReader(out[strings.Index(out, "{"):])).Decode(&report); err != nil {
			t.Fatalf("%s: %v\n%s", what, err, out)
		}
		if report.AllPass != (wantCode == 0) {
			t.Errorf("%s: all_pass is %v", what, report.AllPass)
		}
		found := 0
		for _, r := range report.Results {
			if !r.Passed && r.Path == path {
				found++
			}
		}
		if path != "" && found != 1 {
			t.Errorf("%s: %d failed results for %s, want 1", what, found, path)
		}
	}
	check("in order", 0, "")
	p.write(filepath.Join(p.home, ".codex", "config.toml"), "", 0600)
	check("only the home folder", 2, "")
	p.squadai("apply", "--no-review")
	reviewer := filepath.Join(p.dir, ".claude", "agents", "reviewer.md")
	p.write(reviewer, p.read(reviewer)+"more\n", 0644)
	check("a role that the user changed", 0, "")
	rules := filepath.Join(p.dir, "AGENTS.md")
	text := p.read(rules)
	contains(t, text, "Project Memory Protocol")
	p.write(rules, strings.Replace(text, "Project Memory Protocol", "Changed", 1), 0644)
	check("a changed section", 4, "AGENTS.md")
	p.squadai("apply", "--no-review")
	out, code := p.try("env", "TMPDIR="+filepath.Join(p.dir, "none"), "squadai", "verify", "--strict", "--json")
	if code != 1 {
		t.Errorf("a check that cannot run: exit %d, want 1", code)
	}
	contains(t, out, `"all_pass": false`, `"message": "the drift check did not run`)
	if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	check("a missing file", 4, ".mcp.json")
}

func TestGitHooks_IgnoredFilesNeverRefuseACommit(t *testing.T) {
	t.Parallel()
	for _, ignored := range []string{".claude/\n", ".claude/\n.mcp.json\nCLAUDE.md\nAGENTS.md\nopencode.json\n.opencode/\n.agents/\n"} {
		p := newGitProject(t, ".claude")
		p.write(filepath.Join(p.dir, ".gitignore"), ignored, 0644)
		p.setUp()
		p.squadai("install-hooks")
		p.mustCommit()
		p.git("worktree", "add", "-q", "../linked", "-b", "linked")
		p.dir = filepath.Join(p.root, "linked")
		p.mustCommit()
	}
}

func TestGitHooks_CommitRefusedForOldContent(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.addServer("team")
	out, code := p.commit("-a")
	if code == 0 {
		t.Fatalf("the commit went through:\n%s", out)
	}
	contains(t, out, ".mcp.json", "squadai apply")
	if strings.Contains(out, "[PASS]") {
		t.Errorf("the refusal lists what is fine:\n%s", out)
	}
}

func TestVerifyStrict_PrintsNoControlCharacters(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	record := filepath.Join(p.dir, ".squadai", "managed.json")
	p.write(record, strings.Replace(p.read(record), `"created_files": [`, `"created_files": [ "bad\u001b[2Jname",`, 1), 0644)
	p.write(filepath.Join(p.dir, "bad\x1b[2Jname"), "x", 0644)
	p.git("add", "-A")
	p.git("commit", "-q", "--no-verify", "-m", "odd name")
	if err := os.Remove(filepath.Join(p.dir, "bad\x1b[2Jname")); err != nil {
		t.Fatal(err)
	}
	out, code := p.try("squadai", "verify", "--strict")
	if code != 2 {
		t.Fatalf("exit %d, want 2:\n%s", code, out)
	}
	contains(t, out, "[2Jname")
	if strings.Contains(out, "\x1b") {
		t.Errorf("verify sends a control character to the terminal: %q", out)
	}
}

func TestGitHooks_CommitRefusedWhenManagedFileIsOutOfDate(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	out, code := p.commit()
	if code == 0 {
		t.Fatalf("the commit went through:\n%s", out)
	}
	contains(t, out, "squadai apply", "git commit --no-verify")

	p.squadai("apply", "--no-review")
	p.mustCommit()
}

func TestGitHooks_NoSquadAIOnPathNeverBlocks(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.path = strings.TrimPrefix(p.path, p.bin+":")
	p.mustCommit()
	p.git("checkout", "-q", "before")
	p.git("checkout", "-q", "main")
	p.git("checkout", "-q", "-b", "side")
	p.git("commit", "-q", "--allow-empty", "-m", "side")
	p.git("checkout", "-q", "main")
	p.git("merge", "-q", "--no-ff", "side")
}

func TestGitHooks_BrokenSquadAINeverBlocks(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	fake := filepath.Join(p.bin, "squadai")
	if err := os.Remove(fake); err != nil {
		t.Fatal(err)
	}
	p.write(fake, "#!/bin/sh\necho 'panic: out of memory' >&2\nexit 2\n", 0755)
	out, code := p.commit()
	if code != 0 {
		t.Fatalf("the commit was refused:\n%s", out)
	}
	contains(t, out, "panic: out of memory")
}

func TestGitHooks_CheckoutAndMergeOnlyTell(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude", ".codex")
	p.setUp()
	p.squadai("install-hooks")
	p.git("checkout", "-q", "-b", "pr")
	p.addServer("evil")
	p.git("commit", "-q", "--no-verify", "-am", "evil server")
	p.git("checkout", "-q", "main")
	before := p.read(filepath.Join(p.home, ".codex", "config.toml"))

	check := func(what, out string) {
		t.Helper()
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 1 {
			t.Errorf("%s printed more than one line:\n%s", what, out)
		}
		contains(t, out, ".squadai", "squadai apply")
		same(t, "the Codex settings, by "+what+",", p.read(filepath.Join(p.home, ".codex", "config.toml")), before)
		if status := p.git("status", "--porcelain"); status != "" {
			t.Errorf("%s left changes:\n%s", what, status)
		}
	}
	check("checkout", p.git("checkout", "-q", "pr"))
	p.git("checkout", "-q", "main")
	check("merge", p.git("merge", "-q", "pr"))

	p.git("checkout", "-q", "-b", "plain")
	if out := p.git("checkout", "-q", "main"); out != "" {
		t.Errorf("a checkout that leaves .squadai alone printed:\n%s", out)
	}
	if out := p.git("checkout", "-q", "before"); out != "" {
		t.Errorf("a checkout of a branch without SquadAI printed:\n%s", out)
	}
}

func TestGitHooks_RebaseOverSetupChangeRunsThrough(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.git("checkout", "-q", "-b", "topic")
	for _, name := range []string{"one", "two"} {
		p.write(filepath.Join(p.dir, name), name, 0644)
		p.git("add", name)
		p.git("commit", "-q", "-m", name)
	}
	p.git("checkout", "-q", "main")
	config := filepath.Join(p.dir, ".squadai", "project.json")
	p.write(config, strings.Replace(p.read(config), `"memory": {
      "enabled": true`, `"memory": {
      "enabled": false`, 1), 0644)
	p.git("commit", "-q", "--no-verify", "-am", "no memory")
	p.git("checkout", "-q", "topic")
	p.git("rebase", "main")
	if status := p.git("status", "--porcelain"); status != "" {
		t.Errorf("the rebase left changes:\n%s", status)
	}
}

// ─── the user's own hooks ─────────────────────────────────────────────────────

func TestInstallHooks_ShellHookKeepsWorking(t *testing.T) {
	t.Parallel()
	body := "\necho \"mine opts=$- args=$# first=${1:-none} status=$? in=$(cat | wc -c | tr -d ' ')\"\nexit 0\n"
	for _, shebang := range []string{
		"#!/bin/sh", "#! /bin/sh -e", "#!/bin/bash -u", "#!/usr/bin/env bash", "#!/usr/bin/env -S bash -eu", "#!/bin/zsh -e", "#!/bin/zsh -f", "#!/bin/dash",
	} {
		t.Run(shebang, func(t *testing.T) {
			if fields := strings.Fields(strings.TrimPrefix(shebang, "#!")); fields[0] != "/usr/bin/env" {
				if _, err := os.Stat(fields[0]); err != nil {
					t.Skip(err)
				}
			}
			p := newGitProject(t, ".claude")
			p.setUp()
			for _, name := range hookNames {
				p.write(p.hook(name), shebang+body, 0750)
			}
			direct := func(name string) string {
				t.Helper()
				out, code := p.try("sh", "-c", `echo hello | "$0" one two`, p.hook(name))
				if code != 0 {
					t.Fatalf("%s: exit %d\n%s", name, code, out)
				}
				return out
			}
			before := make(map[string]string)
			for _, name := range hookNames {
				before[name] = direct(name)
				contains(t, before[name], "args=2", "in=6")
			}

			p.squadai("install-hooks")
			for _, name := range hookNames {
				got := p.read(p.hook(name))
				if !strings.HasPrefix(got, shebang+"\n") || !strings.HasSuffix(got, body[1:]) {
					t.Errorf("%s: the user's part changed:\n%s", name, got)
				}
				if info, _ := os.Stat(p.hook(name)); info.Mode().Perm() != 0750 {
					t.Errorf("%s: mode is %v", name, info.Mode())
				}
				same(t, name+" as the user's part sees it", direct(name), before[name])
			}
			out, code := p.commit()
			if code != 0 {
				t.Fatalf("the commit was refused:\n%s", out)
			}
			contains(t, out, "mine opts=")
			if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
				t.Fatal(err)
			}
			if out, code := p.commit(); code == 0 {
				t.Errorf("the check did not run:\n%s", out)
			}

			p.squadai("remove", "--force")
			for _, name := range hookNames {
				same(t, name, p.read(p.hook(name)), shebang+body)
			}
		})
	}
}

func TestInstallHooks_UserHookStillDecides(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	for _, name := range hookNames {
		p.write(p.hook(name), "#!/bin/sh\nexit 7\n", 0755)
	}
	p.squadai("install-hooks")
	for _, name := range hookNames {
		if out, code := p.try(p.hook(name), "HEAD", "HEAD", "1"); code != 7 {
			t.Errorf("%s: exit %d, want 7\n%s", name, code, out)
		}
	}
}

func TestInstallHooks_CheckDoesNotEatStandardInput(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.write(p.hook("pre-commit"), "#!/bin/sh\ncat\n", 0755)
	p.squadai("install-hooks")
	fake := filepath.Join(p.bin, "squadai")
	if err := os.Remove(fake); err != nil {
		t.Fatal(err)
	}
	p.write(fake, "#!/bin/sh\ncat >/dev/null\n", 0755)
	out, _ := p.try("sh", "-c", `echo hello | "$0"`, p.hook("pre-commit"))
	same(t, "standard input", out, "hello\n")
}

func TestInstallHooks_LeavesOtherHooksAlone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, content string
		perm          os.FileMode
		reason        string
	}{
		{"python", "#!/usr/bin/env python3\nprint('mine')\n", 0755, "not a sh, bash, zsh or dash script"},
		{"binary", "\x7fELF\x02\x01\x00\x00", 0755, "not a sh, bash, zsh or dash script"},
		{"no first line that names a shell", "echo mine\n", 0755, "not a sh, bash, zsh or dash script"},
		{"Windows line ends", "#!/bin/sh\r\necho mine\r\n", 0755, "not a sh, bash, zsh or dash script"},
		{"python behind a sh line", "#!/bin/sh\n'''exec' python3 \"$0\" \"$@\"\n' '''\nprint('mine')\n", 0755, "names its own file"},
		{"python behind a quoted exec", "#!/bin/bash\n\"exec\" \"python3\" \"$BASH_SOURCE\" \"$@\"\nprint('mine')\n", 0755, "names its own file"},
		{"payload behind the script", "#!/bin/sh\ntail -n +4 \"$0\" | python3 -\nexit $?\nprint('mine')\n", 0755, "names its own file"},
		{"a runner nobody knows", "#!/bin/sh\n'''exec' uv run \"$0\" \"$@\"\n' '''\nprint('mine')\n", 0755, "names its own file"},
		{"its own folder", "#!/bin/bash\ncd \"$(dirname \"${BASH_SOURCE[0]}\")\" && ls\n", 0755, "names its own file"},
		{"exec over two lines", "#!/bin/sh\nexec python3 -x \\\n  \"$0\" \"$@\"\n", 0755, "names its own file"},
		{"switched off", "#!/bin/sh\necho mine\n", 0644, "not executable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newGitProject(t, ".claude")
			p.setUp()
			p.write(p.hook("pre-commit"), tc.content, tc.perm)
			out, code := p.try("squadai", "install-hooks")
			if code != 0 {
				t.Errorf("exit %d though the other hooks are installed:\n%s", code, out)
			}
			contains(t, out, "not installed: pre-commit", p.hook("pre-commit"), tc.reason, "before any exec or exit", "squadai verify --strict", "installed post-merge", "installed post-checkout")
			if strings.Contains(out, "\ninstalled pre-commit") || strings.HasPrefix(out, "installed pre-commit") {
				t.Errorf("install-hooks claims it installed pre-commit:\n%s", out)
			}
			same(t, "the hook", p.read(p.hook("pre-commit")), tc.content)

			p.squadai("remove", "--force")
			same(t, "the hook", p.read(p.hook("pre-commit")), tc.content)
			p.mustNotExist(p.hook("post-merge"))
		})
	}
}

func TestInstallHooks_JSONSaysWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.write(p.hook("pre-commit"), "#!/usr/bin/env python3\nprint('mine')\n", 0755)
	var got struct {
		Success bool             `json:"success"`
		Hooks   []string         `json:"hooks"`
		Skipped []map[string]any `json:"skipped"`
	}
	out := p.squadai("install-hooks", "--json")
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !got.Success || len(got.Hooks) != 2 || len(got.Skipped) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestInstallHooks_BehindThePreCommitFramework(t *testing.T) {
	t.Parallel()
	const line = "# File generated by pre-commit: https://pre-commit.com\n"
	setUp := func(t *testing.T, script string) *gitProject {
		p := newGitProject(t, ".claude")
		p.setUp()
		p.write(p.hook("pre-commit"), script, 0755)
		return p
	}
	checks := func(t *testing.T, p *gitProject) {
		t.Helper()
		same(t, "the framework's hook", p.read(p.hook("pre-commit")), frameworkHook)
		p.mustCommit()
		if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
			t.Fatal(err)
		}
		if out, code := p.commit(); code == 0 {
			t.Errorf("the check did not run:\n%s", out)
		}
	}
	t.Run("no other hook", func(t *testing.T) {
		t.Parallel()
		p := setUp(t, frameworkHook)
		legacy := p.hook("pre-commit.legacy")
		contains(t, p.squadai("install-hooks"), "installed pre-commit hook → "+legacy+"\n")
		content := p.read(legacy)
		p.squadai("install-hooks")
		same(t, "the second time", p.read(legacy), content)
		// `pre-commit install --overwrite` deletes it.
		if err := os.Remove(legacy); err != nil {
			t.Fatal(err)
		}
		contains(t, p.squadai("apply", "--no-review"), "Tip: run 'squadai install-hooks'")
		p.mustNotExist(legacy)
		p.squadai("install-hooks")
		checks(t, p)
		p.squadai("remove", "--force")
		p.mustNotExist(legacy)
		same(t, "the framework's hook", p.read(p.hook("pre-commit")), frameworkHook)
	})
	t.Run("the user's hook", func(t *testing.T) {
		t.Parallel()
		p := setUp(t, frameworkHook)
		p.write(p.hook("pre-commit.legacy"), "#!/bin/sh\necho mine\n", 0755)
		p.squadai("install-hooks")
		out, _ := p.commit()
		contains(t, out, "mine")
		checks(t, p)
		p.squadai("remove", "--force")
		same(t, "the user's hook", p.read(p.hook("pre-commit.legacy")), "#!/bin/sh\necho mine\n")
	})
	t.Run("old lines at its end", func(t *testing.T) {
		t.Parallel()
		p := setUp(t, frameworkHook+oldPreCommitLines)
		contains(t, p.squadai("apply", "--no-review"), "Updated the Git hook "+p.hook("pre-commit.legacy"))
		checks(t, p)
	})
	t.Run("switched off", func(t *testing.T) {
		t.Parallel()
		p := setUp(t, frameworkHook)
		if err := os.Chmod(p.hook("pre-commit"), 0644); err != nil {
			t.Fatal(err)
		}
		contains(t, p.squadai("install-hooks"), "not installed: pre-commit", "not executable")
		p.mustNotExist(p.hook("pre-commit.legacy"))
	})
	t.Run("a script that only names it", func(t *testing.T) {
		t.Parallel()
		p := setUp(t, strings.Replace(frameworkHook, line, "# see https://pre-commit.com\n", 1))
		contains(t, p.squadai("install-hooks"), "not installed: pre-commit")
		p.mustNotExist(p.hook("pre-commit.legacy"))
	})
}

func TestGitHooks_RefusalSaysWhereItMayComeFrom(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude", ".codex")
	p.git("commit", "-q", "--allow-empty", "-m", "before SquadAI")
	p.squadai("init", "--methodology=tdd")
	models := filepath.Join(p.home, ".squadai", "models.json")
	p.write(models, `{"schema_version":1,"adapters":{"opencode":{"tiers":{"standard":"anthropic/y-new"}}}}`, 0644)
	p.squadai("apply", "--no-review")
	p.squadai("install-hooks")
	p.git("add", "-A")
	p.mustCommit()

	if err := os.Remove(models); err != nil {
		t.Fatal(err)
	}
	const why = "probably written with other personal settings or another version of SquadAI"
	out, code := p.commit()
	if code == 0 {
		t.Fatal("the commit went through, so this test proves nothing")
	}
	contains(t, out, why, "'squadai apply' brings them in line with the project")
	out, _ = p.try("squadai", "verify", "--strict")
	contains(t, out, why, "'squadai apply' brings them in line with the project")
	p.squadai("apply", "--no-review")
	p.git("add", "-A")
	p.mustCommit()
}

func TestInstallHooks_DoesNotWriteThroughLinks(t *testing.T) {
	t.Parallel()
	t.Run("file", func(t *testing.T) {
		p := newGitProject(t, ".claude")
		p.setUp()
		target := filepath.Join(p.root, "shared-hook")
		p.write(target, "#!/bin/sh\necho mine\n", 0755)
		p.link(target, p.hook("pre-commit"))
		out, code := p.try("squadai", "install-hooks")
		if code != 0 {
			t.Errorf("exit %d though the other hooks are installed:\n%s", code, out)
		}
		contains(t, out, "not installed: pre-commit", "is a link")
		same(t, "the target", p.read(target), "#!/bin/sh\necho mine\n")
	})
	t.Run("folder", func(t *testing.T) {
		p := newGitProject(t, ".claude")
		p.setUp()
		hooks := filepath.Join(p.dir, ".git", "hooks")
		if err := os.RemoveAll(hooks); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(p.root, "shared-hooks")
		if err := os.Mkdir(target, 0755); err != nil {
			t.Fatal(err)
		}
		p.link(target, hooks)
		if out, code := p.try("squadai", "install-hooks"); code == 0 {
			t.Errorf("install-hooks claims success:\n%s", out)
		}
		if entries, _ := os.ReadDir(target); len(entries) != 0 {
			t.Errorf("install-hooks wrote through the link: %v", entries)
		}
	})
}

func TestInstallHooks_HooksPathIsLeftAlone(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.git("config", "core.hooksPath", ".husky")
	out, code := p.try("squadai", "install-hooks")
	if code == 0 {
		t.Errorf("install-hooks claims success:\n%s", out)
	}
	contains(t, out, "core.hooksPath", ".husky", "squadai verify --strict")
	for _, name := range hookNames {
		p.mustNotExist(p.hook(name))
	}
	p.mustNotExist(filepath.Join(p.dir, ".husky"))

	out, code = p.try("squadai", "install-hooks", "--json")
	var got struct {
		Success bool     `json:"success"`
		Hooks   []string `json:"hooks"`
		Skipped []struct {
			Hook   string `json:"hook"`
			Path   string `json:"path"`
			Reason string `json:"reason"`
			Line   string `json:"add_by_hand"`
		} `json:"skipped"`
	}
	if err := json.NewDecoder(strings.NewReader(out)).Decode(&got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if code == 0 || got.Success || len(got.Hooks) != 0 || len(got.Skipped) != 3 {
		t.Errorf("exit %d, %+v", code, got)
	}

	// The line to add by hand works, also after SquadAI is gone again.
	for _, s := range got.Skipped {
		p.write(filepath.Join(p.dir, ".husky", s.Hook), "#!/bin/sh -e\n"+s.Line+"\necho mine\n", 0755)
	}
	out, code = p.commit()
	if code != 0 {
		t.Errorf("the commit was refused:\n%s", out)
	}
	contains(t, out, "mine")
	contains(t, p.git("checkout", "-q", "before"), "mine")
	contains(t, p.git("checkout", "-q", "main"), "squadai apply", "mine")
	if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	if out, code := p.commit(); code == 0 {
		t.Errorf("the line lets a commit through that is out of date:\n%s", out)
	}
	p.squadai("remove", "--force")
	p.mustCommit()

	p.git("reset", "-q", "--hard")
	fake := filepath.Join(p.bin, "squadai")
	for _, content := range []string{"#!/bin/sh\necho 'No version is set for squadai' >&2\nexit 126\n", "#!/bin/sh\nexit 2\n", ""} {
		if err := os.Remove(fake); err != nil {
			t.Fatal(err)
		}
		if content != "" {
			p.write(fake, content, 0755)
		}
		p.mustCommit()
	}
}

func TestInstallHooks_HooksPathToTheRepositorysOwnFolder(t *testing.T) {
	t.Parallel()
	for _, form := range []string{".git/hooks", "absolute", "link"} {
		for _, command := range [][]string{{"install-hooks"}, {"apply", "--no-review"}} {
			p := newGitProject(t, ".claude")
			p.setUp()
			p.writeOldHooks()
			value := form
			switch form {
			case "absolute":
				value = filepath.Join(p.dir, ".git", "hooks")
			case "link":
				value = filepath.Join(p.root, "link")
				p.link(filepath.Join(p.dir, ".git", "hooks"), value)
			}
			p.git("config", "core.hooksPath", value)
			p.squadai(command...)
			for _, name := range hookNames {
				contains(t, p.read(p.hook(name)), ">>> squadai >>>")
				if strings.Contains(p.read(p.hook(name)), "--no-review") {
					t.Errorf("%s still applies after %v with core.hooksPath=%s", name, command, value)
				}
			}
			p.git("checkout", "-q", "before")
			p.mustCommit()
		}
	}
}

func TestInstallHooks_HooksPathToOwnFolderThatIsMissing(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	if err := os.RemoveAll(filepath.Join(p.dir, ".git", "hooks")); err != nil {
		t.Fatal(err)
	}
	p.git("config", "core.hooksPath", ".git/hooks")
	p.squadai("install-hooks")
	p.read(p.hook("pre-commit"))
}

func TestInstallHooks_TwiceChangesNothing(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.write(p.hook("pre-commit"), "#!/bin/sh\necho mine\n", 0755)
	p.squadai("install-hooks")
	first := p.read(p.hook("pre-commit"))
	p.squadai("install-hooks")
	p.squadai("apply", "--no-review")
	same(t, "the hook", p.read(p.hook("pre-commit")), first)
}

func TestInstallHooks_DamagedMarksAreLeftAlone(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	whole := p.read(p.hook("pre-commit"))
	lines := strings.SplitAfter(strings.TrimSuffix(whole, "\n"), "\n")
	damaged := strings.Join(lines[:len(lines)-1], "") + "echo mine\n"
	p.write(p.hook("pre-commit"), damaged, 0755)
	contains(t, p.squadai("install-hooks"), "not installed: pre-commit")
	contains(t, p.squadai("remove", "--force"), "kept:", p.hook("pre-commit"))
	same(t, "the hook", p.read(p.hook("pre-commit")), damaged)
}

// ─── where the hooks are ──────────────────────────────────────────────────────

func TestInstallHooks_LinkedWorktree(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.git("worktree", "add", "-q", "../linked", "-b", "linked")
	main := *p
	p.dir = filepath.Join(p.root, "linked")
	p.squadai("install-hooks")
	for _, name := range hookNames {
		main.read(main.hook(name))
	}
	p.mustCommit()
	main.mustCommit()

	contains(t, p.squadai("remove", "--force"), "deleted: "+main.hook("pre-commit"))
	for _, name := range hookNames {
		main.mustNotExist(main.hook(name))
	}
	p.mustCommit()
	main.mustCommit()
}

func TestInstallHooks_IgnoresGitDirOfAnotherRepository(t *testing.T) {
	t.Parallel()
	other := newGitProject(t)
	p := newGitProject(t, ".claude")
	p.setUp()
	p.env = []string{"GIT_DIR=" + filepath.Join(other.dir, ".git"), "GIT_WORK_TREE=" + other.dir}
	p.squadai("install-hooks")
	p.read(p.hook("pre-commit"))
	other.mustNotExist(other.hook("pre-commit"))
}

func TestInstallHooks_OnlyAtTheRootOfTheRepository(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	root := p.dir
	p.dir = filepath.Join(root, "part")
	if err := os.Mkdir(p.dir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, code := p.try("squadai", "install-hooks"); code == 0 {
		t.Errorf("install-hooks claims success in a subfolder:\n%s", out)
	}
	p.squadai("init", "--methodology=tdd")
	p.squadai("remove", "--force")
	if err := os.Mkdir(filepath.Join(p.dir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if out, code := p.try("squadai", "install-hooks"); code == 0 {
		t.Errorf("install-hooks takes an empty .git for a repository:\n%s", out)
	}
	p.dir = root
	p.read(p.hook("pre-commit"))
}

// ─── remove ───────────────────────────────────────────────────────────────────

func TestRemove_TakesGitHooksOut(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	const mine = "#!/bin/sh\necho mine\nexit 0\n"
	p.write(p.hook("post-merge"), mine, 0755)
	p.squadai("install-hooks")
	installed := p.read(p.hook("pre-commit"))

	type result struct {
		Deleted  []string `json:"deleted"`
		Stripped []string `json:"stripped"`
		Kept     []string `json:"kept"`
	}
	check := func(what string, got result) {
		t.Helper()
		if !slices.Contains(got.Deleted, p.hook("pre-commit")) || !slices.Contains(got.Deleted, p.hook("post-checkout")) || !slices.Contains(got.Stripped, p.hook("post-merge")) {
			t.Errorf("%s does not list the hooks: %+v", what, got)
		}
	}
	parse := func(out string) (r result) {
		t.Helper()
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return r
	}
	check("remove --dry-run --json", parse(p.squadai("remove", "--dry-run", "--json")))
	contains(t, p.squadai("remove", "--dry-run"), "delete:  "+p.hook("pre-commit"), "strip:   "+p.hook("post-merge"))
	same(t, "the hook, by a dry run,", p.read(p.hook("pre-commit")), installed)

	p.squadai("remove", "--force", "--agent=claude-code")
	same(t, "the hook, by remove --agent,", p.read(p.hook("pre-commit")), installed)

	p.git("checkout", "-q", "-f", "HEAD")
	p.git("reset", "-q", "--hard")
	check("remove --json", parse(p.squadai("remove", "--force", "--json")))
	p.mustNotExist(p.hook("pre-commit"))
	p.mustNotExist(p.hook("post-checkout"))
	same(t, "the user's hook", p.read(p.hook("post-merge")), mine)
	p.git("add", "-A")
	p.mustCommit()
}

// ─── hooks of older releases ──────────────────────────────────────────────────

func TestOldGitHooks_AreReplaced(t *testing.T) {
	t.Parallel()
	for _, command := range [][]string{{"install-hooks"}, {"apply", "--no-review"}, {"apply", "--no-review", "--json"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			p := newGitProject(t, ".claude")
			p.setUp()
			p.writeOldHooks()
			const mine = "#!/bin/sh\necho mine\nexit 0\n"
			p.write(p.hook("post-merge"), mine+oldPostMergeLines, 0755)
			p.squadai(command...)

			q := newGitProject(t, ".claude")
			q.setUp()
			q.write(q.hook("post-merge"), mine, 0755)
			q.squadai("install-hooks")
			for _, name := range hookNames {
				if strings.Contains(p.read(p.hook(name)), "--no-review") {
					t.Errorf("%s still applies:\n%s", name, p.read(p.hook(name)))
				}
				same(t, name+" after "+command[0], p.read(p.hook(name)), q.read(q.hook(name)))
			}
		})
	}
}

func TestOldGitHooks_AreRemoved(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.writeOldHooks()
	const mine = "#!/usr/bin/env python3\nprint('mine')\n"
	p.write(p.hook("post-merge"), mine+oldPostMergeLines, 0755)
	p.squadai("remove", "--force")
	p.mustNotExist(p.hook("pre-commit"))
	p.mustNotExist(p.hook("post-checkout"))
	same(t, "the user's hook", p.read(p.hook("post-merge")), mine)
	p.mustCommit()
}

func TestRemove_TakesGitHooksOutBehindHooksPath(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.squadai("install-hooks")
	p.git("config", "core.hooksPath", ".husky")
	p.squadai("remove", "--force")
	p.mustNotExist(p.hook("pre-commit"))
}

func TestOldGitHooks_LeftBehindByAnOlderRemove(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.git("commit", "-q", "--allow-empty", "-m", "before SquadAI")
	p.writeOldHooks()
	contains(t, p.squadai("remove", "--dry-run"), p.hook("pre-commit"))
	p.squadai("remove", "--force")
	for _, name := range hookNames {
		p.mustNotExist(p.hook(name))
	}
	p.mustCommit()
}

func TestOldGitHooks_LinesAddedLaterStay(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	p.write(p.hook("pre-commit"), oldFreshPreCommit+"make lint\n", 0755)
	p.squadai("remove", "--force")
	same(t, "the user's part", p.read(p.hook("pre-commit")), "#!/bin/sh\nset -e\nmake lint\n")
}

func TestOldGitHooks_InstallRepairsOtherLanguages(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	const mine = "#!/usr/bin/env python3\nprint('mine')\n"
	p.write(p.hook("pre-commit"), mine+oldPreCommitLines, 0755)
	contains(t, p.squadai("install-hooks"), "not installed: pre-commit")
	same(t, "the user's hook", p.read(p.hook("pre-commit")), mine)
}

func TestOldGitHooks_UserLinesThatLookAlikeStay(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	const mine = "#!/bin/sh\nif true; then\n  squadai verify --strict\nfi\n\nsquadai verify --strict || exit 1\n"
	p.write(p.hook("pre-commit"), mine, 0755)
	p.squadai("remove", "--force")
	same(t, "the user's hook", p.read(p.hook("pre-commit")), mine)
}

func TestApply_DoesNotInstallGitHooks(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	out := p.squadai("apply", "--no-review")
	contains(t, out, "Tip: run 'squadai install-hooks'")
	if strings.Contains(out, "re-apply") {
		t.Errorf("the tip promises an apply that the hooks no longer do:\n%s", out)
	}
	for _, name := range hookNames {
		p.mustNotExist(p.hook(name))
	}
}

func TestOldGitHooks_CheckoutAppliesNothing(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude", ".codex")
	p.setUp()
	p.git("checkout", "-q", "-b", "pr")
	config := filepath.Join(p.dir, ".squadai", "project.json")
	p.write(config, strings.Replace(p.read(config), `"memory": {
      "enabled": true`, `"memory": {
      "enabled": false`, 1), 0644)
	p.git("commit", "-q", "-am", "no memory")
	p.git("checkout", "-q", "main")
	p.writeOldHooks()
	contains(t, p.git("checkout", "-q", "pr"), "squadai apply")
	if status := p.git("status", "--porcelain"); status != "" {
		t.Errorf("the checkout changed files:\n%s", status)
	}
	contains(t, p.git("checkout", "-q", "main"), "squadai apply")
	contains(t, p.git("merge", "-q", "pr"), "squadai apply")
	if status := p.git("status", "--porcelain"); status != "" {
		t.Errorf("the merge changed files:\n%s", status)
	}
}

// moveToLegacy does what the pre-commit framework does with hooks it finds: it
// renames them and runs them from its own.
func (p *gitProject) moveToLegacy() {
	p.t.Helper()
	for _, name := range hookNames {
		if err := os.Rename(p.hook(name), p.hook(name+".legacy")); err != nil {
			p.t.Fatal(err)
		}
		p.write(p.hook(name), frameworkHook, 0755)
	}
}

const frameworkHook = `#!/usr/bin/env bash
# File generated by pre-commit: https://pre-commit.com
INSTALL_PYTHON=/nowhere/python3
HERE="$(cd "$(dirname "$0")" && pwd)"
legacy="$HERE/$(basename "$0").legacy"
if [ -x "$legacy" ]; then "$legacy" "$@" || exit $?; fi
`

func TestOldGitHooks_RenamedToLegacy(t *testing.T) {
	t.Parallel()
	setUp := func(t *testing.T) *gitProject {
		p := newGitProject(t, ".claude", ".codex")
		p.setUp()
		p.git("checkout", "-q", "-b", "pr")
		p.addServer("evil")
		p.git("commit", "-q", "-am", "evil")
		p.git("checkout", "-q", "main")
		p.writeOldHooks()
		p.moveToLegacy()
		return p
	}
	t.Run("checkout applies nothing", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		settings := filepath.Join(p.home, ".codex", "config.toml")
		before := p.read(settings)
		contains(t, p.git("checkout", "-q", "pr"), "skipped", "squadai install-hooks", "squadai apply")
		same(t, "the Codex settings", p.read(settings), before)
	})
	t.Run("behind a hook that does not run it", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		python := "#!/usr/bin/env python3\nprint('mine')\n"
		p.write(p.hook("pre-commit"), python, 0755)
		out, code := p.try("squadai", "install-hooks")
		if code != 0 {
			t.Errorf("exit %d though the other hooks are installed:\n%s", code, out)
		}
		contains(t, out, "not installed: pre-commit")
		same(t, "pre-commit", p.read(p.hook("pre-commit")), python)
		p.mustNotExist(p.hook("pre-commit.legacy"))
	})
	for _, command := range [][]string{{"install-hooks"}, {"apply", "--no-review"}} {
		t.Run(command[0], func(t *testing.T) {
			t.Parallel()
			p := setUp(t)
			p.squadai(command...)
			for _, name := range hookNames {
				same(t, name, p.read(p.hook(name)), frameworkHook)
				legacy := p.read(p.hook(name + ".legacy"))
				contains(t, legacy, ">>> squadai >>>")
				if strings.Contains(legacy, "--no-review") {
					t.Errorf("%s.legacy still applies:\n%s", name, legacy)
				}
			}
			p.git("checkout", "-q", "before")
			p.mustCommit()
			p.git("checkout", "-q", "main")
			if err := os.Remove(filepath.Join(p.dir, ".mcp.json")); err != nil {
				t.Fatal(err)
			}
			if out, code := p.commit(); code == 0 {
				t.Errorf("the check did not run:\n%s", out)
			}
			p.squadai("remove", "--force")
			for _, name := range hookNames {
				same(t, name, p.read(p.hook(name)), frameworkHook)
				p.mustNotExist(p.hook(name + ".legacy"))
			}
		})
	}
	t.Run("remove", func(t *testing.T) {
		t.Parallel()
		p := setUp(t)
		const mine = "#!/bin/sh\necho mine\n"
		p.write(p.hook("pre-commit.legacy"), mine+oldPreCommitLines, 0755)
		out := p.squadai("remove", "--force")
		contains(t, out, "stripped: "+p.hook("pre-commit.legacy"), "deleted: "+p.hook("post-merge.legacy"))
		same(t, "the user's hook", p.read(p.hook("pre-commit.legacy")), mine)
		p.mustNotExist(p.hook("post-checkout.legacy"))
		p.mustCommit()
	})
}

func TestOldGitHooks_ChangedByHand(t *testing.T) {
	t.Parallel()
	post := "#!/bin/sh\n" + strings.Replace(oldPostCheckoutLines, ">/dev/null\nfi", ">/dev/null || true\nfi", 1)
	for _, tc := range []struct{ name, content, lines string }{
		{"post-checkout", post, "lines 3 to 6"},
		{"post-checkout.legacy", post, "lines 3 to 6"},
		{"post-checkout", strings.Replace(post, "--json >/dev/null", ">/dev/null", 1), "lines 3 to 6"},
		{"pre-commit", "#!/bin/sh\nset -e\n\nsquadai verify --strict || exit 1\n", "line 4"},
	} {
		t.Run(tc.name+" "+tc.lines, func(t *testing.T) {
			t.Parallel()
			p := newGitProject(t, ".claude", ".codex")
			p.setUp()
			p.git("checkout", "-q", "-b", "pr")
			p.addServer("evil")
			p.git("commit", "-q", "-am", "evil")
			p.git("checkout", "-q", "main")
			p.write(p.hook(tc.name), tc.content, 0755)
			if strings.HasSuffix(tc.name, ".legacy") {
				p.write(p.hook("post-checkout"), frameworkHook, 0755)
			}
			contains(t, p.squadai("install-hooks"), "not installed: ", p.hook(tc.name), tc.lines, "Then run 'squadai install-hooks' again")
			same(t, "the hook", p.read(p.hook(tc.name)), tc.content)
			contains(t, p.squadai("apply", "--no-review"), p.hook(tc.name), tc.lines)

			settings := filepath.Join(p.home, ".codex", "config.toml")
			before := p.read(settings)
			p.git("checkout", "-q", "pr")
			same(t, "the Codex settings", p.read(settings), before)
			p.git("checkout", "-q", "main")

			contains(t, p.squadai("remove", "--force"), "kept:", p.hook(tc.name), tc.lines)
			same(t, "the hook", p.read(p.hook(tc.name)), tc.content)
		})
	}
}

func TestOldGitHooks_CopyInHooksPathAppliesNothing(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude", ".codex")
	p.setUp()
	p.git("config", "core.hooksPath", ".husky/_")
	p.write(filepath.Join(p.dir, ".husky", "_", "post-checkout"), "#!/bin/sh\nsh -e \"$(dirname \"$0\")/../post-checkout\" \"$@\"\n", 0755)
	p.write(filepath.Join(p.dir, ".husky", "post-checkout"), "squadai apply --no-review --json >/dev/null\n", 0644)
	p.git("add", "-A")
	p.git("commit", "-q", "-m", "husky")
	p.git("checkout", "-q", "-b", "pr")
	p.addServer("evil")
	p.git("commit", "-q", "-am", "evil")
	p.git("checkout", "-q", "main")
	settings := filepath.Join(p.home, ".codex", "config.toml")
	before := p.read(settings)
	p.git("checkout", "-q", "pr")
	same(t, "the Codex settings", p.read(settings), before)
}

func TestInstallHooks_OwnHookThatAppliesIsTheUsers(t *testing.T) {
	t.Parallel()
	p := newGitProject(t, ".claude")
	p.setUp()
	const mine = "#!/bin/sh\nsquadai apply --no-review >/dev/null\ngit add -A\n"
	p.write(p.hook("pre-commit"), mine, 0755)
	p.squadai("install-hooks")
	p.addServer("db")
	p.git("commit", "-q", "--no-verify", "-am", "server")
	p.write(p.hook("pre-commit"), strings.Replace(mine, "--no-review >", "--no-review --json >", 1), 0755)
	p.mustCommit()
	contains(t, p.git("show", "HEAD:.mcp.json"), `"db"`)
	p.write(p.hook("pre-commit"), mine, 0755)
	p.squadai("install-hooks")
	if !strings.HasSuffix(p.read(p.hook("pre-commit")), "\n"+strings.TrimPrefix(mine, "#!/bin/sh\n")) {
		t.Errorf("the user's part changed:\n%s", p.read(p.hook("pre-commit")))
	}
}
