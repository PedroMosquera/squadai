package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// withFilesInTheWay gives Claude Code a settings file with a comment and Codex a
// config that names a server twice. SquadAI can change neither.
func (a *app) withFilesInTheWay() {
	a.t.Helper()
	a.write(".claude/settings.json", "{\n  // mine\n  \"model\": \"opus\"\n}\n")
	twice := "[mcp_servers.context7]\ncommand = \"a\"\n\n[mcp_servers.context7]\ncommand = \"b\"\n"
	if err := os.WriteFile(filepath.Join(a.home, ".codex/config.toml"), []byte(twice), 0o600); err != nil {
		a.t.Fatal(err)
	}
}

func TestHome_IsNoAllClearWhileFilesCouldNotBeSetUp(t *testing.T) {
	a := newSetUpApp(t)
	a.withFilesInTheWay()
	a.applyAll()
	a.openMenu()
	a.shows("! 2 files could not be set up", "First one: .claude/settings.json. Check says why.")
	a.hides("match", "Nothing to apply")
	for _, id := range []domain.AgentID{domain.AgentClaudeCode, domain.AgentCodex} {
		if b := branchOf(t, a.m, id); b.mark != markWarn {
			t.Errorf("want a warning, got %+v", b)
		}
	}
	if b := branchOf(t, a.m, domain.AgentOpenCode); b.mark != markGood {
		t.Errorf("OpenCode has all its files, got %+v", b)
	}

	a.press("1")
	a.wait("the review", on(screenReview))
	a.shows("Nothing to change")
	a.hides("match your setup")
}

func TestHome_CountsFilesBehindALinkOutOfTheProjectAsNotSetUp(t *testing.T) {
	a := newSetUpApp(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(a.project, ".opencode")); err != nil {
		t.Fatal(err)
	}
	a.applyAll()
	a.openMenu()
	a.shows("could not be set up")
	if b := branchOf(t, a.m, domain.AgentOpenCode); b.mark != markWarn {
		t.Errorf("want a warning, got %+v", b)
	}
}

func TestSetupDone_NamesTheFilesThatCouldNotBeSetUp(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode, domain.AgentCodex)
	a.withFilesInTheWay()
	a.finishQuickSetup()
	a.hides("all set")
	want(t, a.body(), "! Set up, except for 2 files", "left .claude/settings.json as it is: line 2 has a comment",
		"config.toml: line 4: table context7 already exists", "until you trust them")
}

func TestSetupDone_PassesOnWhatApplyWantsYouToKnow(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode, domain.AgentCodex)
	a.finishQuickSetup()
	want(t, a.body(), "✓ You're all set", "Codex skips new and changed hooks until you trust them")
}

func (a *app) finishQuickSetup() {
	a.t.Helper()
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter", "enter")
	a.wait("the review", on(screenReview))
	a.press("y")
	a.wait("the end of the setup", on(screenQuickDone))
}

func want(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), part) {
			t.Errorf("want %q in:\n%s", part, text)
		}
	}
}
