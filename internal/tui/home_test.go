package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
)

func (a *app) remove(paths ...string) {
	a.t.Helper()
	for _, p := range paths {
		if err := os.Remove(filepath.Join(a.project, p)); err != nil {
			a.t.Fatal(err)
		}
	}
}

func branchOf(t *testing.T, m Model, id domain.AgentID) branch {
	t.Helper()
	for _, b := range m.homeBranches() {
		if b.owner == id {
			return b
		}
	}
	t.Fatalf("no branch for %q in %+v", id, m.homeBranches())
	return branch{}
}

func TestHome_AC_2_ShowsToolsStateAndActions(t *testing.T) {
	a := newAppliedApp(t)
	a.shows("demo-app", "v1.2.3", "files checked, last apply just now. Nothing to apply.",
		"├─ OpenCode", "├─ Claude Code", "└─ Shared files",
		"1  Apply", "2  Check", "3  Change setup", "4  Skills", "5  History", "6  Commands", "7  Remove SquadAI")
	a.hides("missing", "Windsurf")

	a.remove(".mcp.json", ".claude/agents/squadai-manager.md")
	a.openMenu()
	a.shows("! 2 files changed since the last apply", "2 missing", "Put back 2 files. You see every change before it is written.")
	a.hides("Nothing to apply")
	if b := branchOf(t, a.m, domain.AgentOpenCode); b.mark != markGood {
		t.Errorf("OpenCode lost nothing, got %+v", b)
	}

	a.applyAll()
	a.openMenu()
	a.shows("Nothing to apply.")
	a.hides("missing")
	if _, err := os.Stat(filepath.Join(a.project, ".mcp.json")); err != nil {
		t.Error(err)
	}
}

func TestHome_AC_2_NumbersAndCursorOpenTheActions(t *testing.T) {
	a := newAppliedApp(t)
	for i, want := range []screen{screenRunning, screenCheck, screenSetup, screenSkillBrowser, screenHistory, screenCommands, screenRemoveConfirm} {
		number := string(rune('1' + i))
		opened, _ := a.m.Update(keyMsg(number))
		if got := opened.(Model).screen; got != want {
			t.Errorf("%s opens screen %d, want %d", number, got, want)
		}
		moved := a.m
		moved.cursor = 0
		for range i {
			next, _ := moved.Update(keyMsg("down"))
			moved = next.(Model)
		}
		opened, _ = moved.Update(keyMsg("enter"))
		if got := opened.(Model).screen; got != want {
			t.Errorf("enter on row %d opens screen %d, want %d", i+1, got, want)
		}
	}
	for _, key := range []string{"8", "0", "9"} {
		if next, _ := a.m.Update(keyMsg(key)); next.(Model).screen != screenMenu {
			t.Errorf("%s is no action, but left the menu", key)
		}
	}
	if next, _ := a.m.Update(keyMsg("q")); !next.(Model).quitting {
		t.Error("q must quit")
	}
}

func TestHome_TellsStatesApart(t *testing.T) {
	a := newSetUpApp(t)
	a.shows("! Setup saved, nothing applied yet", "to write")
	a.hides("✓ OpenCode", "Nothing to apply")
	a.applyAll()

	cfg, err := config.LoadProject(a.project)
	if err != nil {
		t.Fatal(err)
	}
	server := cfg.MCP["context7"]
	server.Command = append(server.Command, "--changed")
	cfg.MCP["context7"] = server
	if err := config.SaveProject(a.project, cfg); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.shows("not match your setup", "Apply shows the differences")

	if err := os.WriteFile(config.ProjectConfigPath(a.project), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.shows("✗ Could not read this project's setup")
	a.hides("match\n", "Nothing needs it")
}

func TestHome_WithoutASetupOffersOne(t *testing.T) {
	a := newApp(t)
	a.openMenu()
	a.shows("This folder has no setup yet", "› 3  Set up")
	a.hides("Your setup\n", "Nothing to apply")
	a.press("enter")
	if a.m.screen != screenQuickAgents {
		t.Errorf("Set up must start the questions, got screen %d", a.m.screen)
	}
}

func TestHome_NoClaimBeforeTheFilesWereRead(t *testing.T) {
	a := newAppliedApp(t)
	a.m.home = homeState{}
	a.shows("Looking at your files")
	a.hides("match", "Nothing needs it", "✓")
}

func TestHome_RefreshesItselfAndKeepsTheCursor(t *testing.T) {
	a := newAppliedApp(t)
	a.press("down", "down")
	a.remove(".mcp.json")
	visit := a.m.homeVisit
	a.send(homeTickMsg{visit: visit})
	a.wait("the missing file", func(m Model) bool { fixable, _ := m.home.changed(); return len(fixable) == 1 })
	if a.m.cursor != 2 {
		t.Errorf("a refresh moved the cursor to %d", a.m.cursor)
	}

	a.press("6")
	if _, cmd := a.m.Update(homeTickMsg{visit: visit}); cmd != nil {
		t.Error("the files must not be read while another screen is open")
	}
	stale := homeStateMsg{visit: visit - 1, state: homeState{}}
	if next, _ := a.m.Update(stale); !next.(Model).home.loaded {
		t.Error("the answer to an earlier visit must be ignored")
	}
}

func TestHomeState_SeparatesWhatApplyCanPutBack(t *testing.T) {
	gone := func(path string) governance.DriftResult {
		return governance.DriftResult{Path: path, Kind: governance.KindDriftDeleted, Detail: "file deleted"}
	}
	s := homeState{
		loaded:  true,
		files:   []governance.DriftResult{gone(".mcp.json"), gone("old.md"), {Path: "fine.md"}},
		pending: []string{".mcp.json"},
	}
	fixable, leftover := s.changed()
	if len(fixable) != 1 || fixable[0].Path != ".mcp.json" || len(leftover) != 1 || leftover[0].Path != "old.md" {
		t.Errorf("got fixable %+v and leftover %+v", fixable, leftover)
	}
}

func TestHomeBranches_NameEveryKindOfDifference(t *testing.T) {
	a := newSetUpApp(t)
	tool := func(id domain.AgentID, enabled, unavailable bool) cli.AdapterSelection {
		return cli.AdapterSelection{Agent: string(id), Enabled: enabled, Unavailable: unavailable}
	}
	a.m.home = homeState{
		loaded: true,
		files: []governance.DriftResult{
			{Path: ".claude/a.md"}, {Path: ".claude/b.md", Kind: governance.KindDriftDeleted},
			{Path: "CLAUDE.md", Kind: governance.KindDriftMarkers}, {Path: ".codex/config.toml"}, {Path: "AGENTS.md"},
		},
		pending: []string{".claude/b.md", ".claude/new.md", "opencode.json"},
		tools: []cli.AdapterSelection{
			tool(domain.AgentClaudeCode, true, false), tool(domain.AgentOpenCode, true, false),
			tool(domain.AgentCodex, false, false), tool(domain.AgentPi, true, true), tool(domain.AgentCursor, true, false),
			tool(domain.AgentWindsurf, false, false),
		},
	}
	want := map[domain.AgentID]branch{
		domain.AgentClaudeCode: {mark: markWarn, state: "3 files, 1 missing, 1 edited, 1 to write"},
		domain.AgentOpenCode:   {mark: markWarn, state: "1 to write"},
		domain.AgentCodex:      {mark: markWaiting, state: "1 file, not in your setup"},
		domain.AgentPi:         {mark: markWaiting, state: "not found on this machine"},
		domain.AgentCursor:     {mark: markGood, state: "reads the shared files"},
		"":                     {mark: markGood, state: "1 file"},
	}
	got := a.m.homeBranches()
	if len(got) != len(want) {
		t.Errorf("got %d branches, want %d: %+v", len(got), len(want), got)
	}
	for _, b := range got {
		if w := want[b.owner]; b.mark != w.mark || b.state != w.state {
			t.Errorf("%s: got %d %q, want %d %q", b.name, b.mark, b.state, w.mark, w.state)
		}
	}
}

func TestHome_SmallTerminals(t *testing.T) {
	a := newAppliedApp(t)
	a.remove(".mcp.json")
	a.openMenu()
	for _, size := range []struct {
		width, height int
		want, not     string
	}{
		{80, 24, "├─ OpenCode", "match your setup"},
		{60, 40, "├─ OpenCode", "match your setup"},
		{60, 22, "places", "├─ OpenCode"},
		{60, 17, "1 file changed", "Your setup"},
	} {
		a.m.width, a.m.height = size.width, size.height
		for row := range 7 {
			a.m.cursor = row
			view := a.view()
			if !strings.Contains(view, "› "+string(rune('1'+row))) {
				t.Errorf("%dx%d: row %d is not in view:\n%s", size.width, size.height, row+1, view)
			}
		}
		a.m.cursor = 0
		a.shows(size.want, "1 file changed", "7  Remove SquadAI", "You see every change")
		a.hides(size.not)
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.Local)
	for d, want := range map[time.Duration]string{
		-time.Second: "just now", 59 * time.Second: "just now", time.Minute: "1 minute ago", 90 * time.Minute: "1 hour ago",
		47 * time.Hour: "1 day ago", 72 * time.Hour: "3 days ago", 60 * 24 * time.Hour: "on 26 Oct 2026",
	} {
		if got := ago(now.Add(-d), now); got != want {
			t.Errorf("ago(%s) = %q, want %q", d, got, want)
		}
	}
}
