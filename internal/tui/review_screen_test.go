package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func change(path string, action domain.ActionType, settings ...string) domain.PreviewEntry {
	e := domain.PreviewEntry{Component: domain.ComponentMCP, Action: action, TargetPath: path, Diff: "@@ -1 +1 @@\n-old\n+new " + path + "\n"}
	for _, s := range settings {
		e.Conflicts = append(e.Conflicts, domain.Conflict{Key: s, UserValue: "mine-" + s, IncomingValue: "theirs-" + s})
	}
	return e
}

func sampleReview() reviewModel {
	m := newReviewModel([]domain.PreviewEntry{
		change(".claude/a.md", domain.ActionCreate),
		change(".claude/settings.json", domain.ActionUpdate, "model", "theme"),
		change("opencode.json", domain.ActionUpdate),
		change(".codex/config.toml", domain.ActionSkip, "notify"),
		change(".codex/other.toml", domain.ActionSkip),
		change("AGENTS.md", domain.ActionDelete),
	})
	m.width, m.height = 80, 30
	return m
}

func (m reviewModel) after(keys ...string) reviewModel {
	for _, k := range keys {
		m = m.handleKey(k)
	}
	return m
}

func (m reviewModel) text() string { return plain(m.View()) }

func TestReview_AC_3_GroupsChangesByTool(t *testing.T) {
	m := sampleReview()
	v := m.text()
	for _, want := range []string{"5 changes", "├─ OpenCode      ", "1 changed", "├─ Claude Code", "1 new, 1 changed, 2 settings of yours",
		"1 already right, 1 setting of yours", "└─ Shared files", "1 deleted"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in:\n%s", want, v)
		}
	}
	if strings.Contains(v, "other.toml") {
		t.Error("a file that stays as it is must not be listed")
	}
}

func TestReview_AC_3_MovingOverAToolShowsItsFiles(t *testing.T) {
	m := sampleReview().after("g")
	for _, files := range [][]string{{"opencode.json"}, {".claude/settings.json", ".claude/a.md"}, {".codex/config.toml"}, {"AGENTS.md"}} {
		v := m.text()
		for _, f := range files {
			if !strings.Contains(v, f) {
				t.Errorf("missing %s in:\n%s", f, v)
			}
		}
		if strings.Count(v, "1-") > 0 {
			t.Errorf("all files fit, so there is no position to show:\n%s", v)
		}
		m = m.after("j")
	}
	if m.group != 0 {
		t.Errorf("the cursor goes around at the end, got branch %d", m.group)
	}
}

func TestReview_AC_3_RunsInTheSameProgramAndLosesNoKey(t *testing.T) {
	a := newSetUpApp(t)
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("g", "enter")
	entries := len(a.m.review.groups[a.m.review.group].entries)
	if entries < 5 {
		t.Fatalf("this test needs some files, got %d", entries)
	}
	for range entries - 1 {
		a.press("j")
	}
	if a.m.review.file != entries-1 {
		t.Errorf("%d key presses moved the cursor to %d", entries-1, a.m.review.file)
	}
	a.hides(a.project)
}

func TestReview_OpensAndLeavesOneLevelAtATime(t *testing.T) {
	m := sampleReview().after("g", "enter")
	if !m.inFiles || m.detail {
		t.Fatal("enter on a tool must go to its files")
	}
	m = m.after("enter")
	if v := m.text(); !m.detail || !strings.Contains(v, "+ new opencode.json") || !strings.Contains(v, "- old") {
		t.Fatalf("enter on a file must show its changes:\n%s", v)
	}
	if m = m.after("esc"); !m.inFiles || m.detail {
		t.Fatal("esc must go back to the files")
	}
	if m = m.after("esc"); m.inFiles || m.decision != reviewPending {
		t.Fatal("esc must go back to the tools")
	}
	if m = m.after("esc"); m.decision != reviewCanceled {
		t.Error("esc on the tools must cancel")
	}
}

func TestReview_GoesThroughTheSettingsOfTheUser(t *testing.T) {
	m := sampleReview()
	if name := m.groups[m.group].branch.name; name != "Claude Code" {
		t.Errorf("the review must open where a decision is needed, got %s", name)
	}
	if v := m.text(); !strings.Contains(v, "! 3 settings of yours: 3 kept, 0 overwritten. Press ] to go through them.") {
		t.Errorf("missing the summary in:\n%s", v)
	}
	at := func(m reviewModel) string {
		e, _ := m.current()
		return fmt.Sprintf("%s %s", e.TargetPath, e.Conflicts[m.conflictIdx].Key)
	}
	want := []string{".claude/settings.json model", ".claude/settings.json theme", ".codex/config.toml notify", ".claude/settings.json model"}
	for i, w := range want {
		m = m.after("]")
		if got := at(m); got != w {
			t.Errorf("press %d is at %q, want %q", i+1, got, w)
		}
	}
	for i, w := range []string{want[2], want[1], want[0]} {
		m = m.after("[")
		if got := at(m); got != w {
			t.Errorf("press %d back is at %q, want %q", i+1, got, w)
		}
	}
	fromTree := sampleReview().after("G", "]")
	if got := at(fromTree); got != want[0] {
		t.Errorf("after the last tool ] must start again, got %q", got)
	}
	before := sampleReview().after("G", "[")
	if got := at(before); got != want[2] {
		t.Errorf("[ on the last tool must open the setting before it, got %q", got)
	}
	none := newReviewModel([]domain.PreviewEntry{change("a", domain.ActionCreate)}).after("]")
	if none.detail {
		t.Error("] must do nothing without such settings")
	}
}

func TestReview_KeepsTheUsersSettingsUnlessToldOtherwise(t *testing.T) {
	m := sampleReview().after("]")
	if v := m.text(); !strings.Contains(v, "› model  [keep mine]") || !strings.Contains(v, "mine-model") || !strings.Contains(v, "theirs-model") {
		t.Errorf("the choice must be visible:\n%s", v)
	}
	if got := m.after("y").outcome(); !got.Confirmed || len(got.Policy.Overrides) != 0 {
		t.Errorf("yes without a choice must overwrite nothing, got %+v", got)
	}

	chosen := m.after("]", "o")
	if v := chosen.text(); !strings.Contains(v, "theme  [overwrite]") || !strings.Contains(v, "model  [keep mine]") {
		t.Errorf("only the selected setting changes:\n%s", v)
	}
	got := chosen.after("y").outcome()
	if o := got.Policy.Overrides[".claude/settings.json"]; !got.Confirmed || !o["theme"] || o["model"] || len(got.Policy.Overrides) != 1 {
		t.Errorf("want only theme overwritten, got %+v", got)
	}
	if v := chosen.after("esc").text(); !strings.Contains(v, "2 kept, 1 overwritten") || !strings.Contains(v, "1 to overwrite") {
		t.Errorf("the list must show the choice:\n%s", v)
	}
	if again := chosen.after("o"); len(again.Policy().Overrides) != 0 {
		t.Error("o again must keep the setting")
	}
	if len(m.Policy().Overrides) != 0 {
		t.Error("a choice must not leak into an earlier state of the screen")
	}
}

func TestReview_ShowsWhichToolsAreCovered(t *testing.T) {
	sel := []cli.AdapterSelection{
		{Agent: "opencode", Enabled: true, Detected: true, AutoIncluded: true},
		{Agent: "claude-code", Enabled: true, Detected: true},
		{Agent: "cursor", Detected: true},
		{Agent: "pi", Enabled: true, Unavailable: true},
		{Agent: "codex", Enabled: true, Detected: true, Skipped: true},
		{Agent: "windsurf"},
		{Agent: "typo", Requested: true, Unavailable: true},
	}
	m := newReviewModel([]domain.PreviewEntry{change("opencode.json", domain.ActionCreate), change("CLAUDE.md", domain.ActionSkip)}).WithSelection(sel)
	m.width, m.height = 80, 24
	v := m.text()
	for name, state := range map[string]string{
		"OpenCode": "1 new", "Claude Code": "✓ 1 already right", "Grok Build (Cursor)": "· switched off in your setup",
		"Pi": "! not found on this machine", "Codex": "· left out by --agent", "typo": "! not found on this machine",
	} {
		found := false
		for _, line := range strings.Split(v, "\n") {
			found = found || strings.Contains(line, "─ "+name+" ") && strings.Contains(line, state)
		}
		if !found {
			t.Errorf("missing %s with %q in:\n%s", name, state, v)
		}
	}
	if strings.Contains(v, "Windsurf") {
		t.Errorf("a tool that is neither here nor chosen is no news:\n%s", v)
	}
	if v := m.after("j").text(); !strings.Contains(v, "Nothing changes here.") {
		t.Errorf("a tool without changes must say so:\n%s", v)
	}
	if m = m.after("j", "enter"); m.inFiles {
		t.Error("there are no files to go to")
	}
}

func TestReview_NothingToChange(t *testing.T) {
	sel := []cli.AdapterSelection{{Agent: "opencode", Enabled: true, Detected: true}}
	m := newReviewModel(nil).WithSelection(sel)
	m.width, m.height = 80, 24
	if v := m.text(); !strings.Contains(v, "✓ Nothing to change") || !strings.Contains(v, "OpenCode") {
		t.Errorf("got:\n%s", v)
	}
	for key, want := range map[string]reviewDecision{"enter": reviewConfirmed, "y": reviewConfirmed, "esc": reviewCanceled, "n": reviewCanceled, "j": reviewPending, "]": reviewPending} {
		if got := m.after(key).decision; got != want {
			t.Errorf("%s: decision %d, want %d", key, got, want)
		}
	}
}

func TestReviewPrompt_SkipsAnEmptyScreen(t *testing.T) {
	if _, show := reviewPromptModel(nil, nil); show {
		t.Error("nothing to show must not open a screen")
	}
	if _, show := reviewPromptModel(nil, []cli.AdapterSelection{{Agent: "opencode"}}); !show {
		t.Error("the covered tools must be shown even without changes")
	}
}

func TestReview_LongListsStayInView(t *testing.T) {
	var entries []domain.PreviewEntry
	for i := range 60 {
		entries = append(entries, change(fmt.Sprintf(".claude/f%02d.md", i), domain.ActionCreate))
	}
	entries = append(entries, change("AGENTS.md", domain.ActionCreate))
	for _, size := range [][2]int{{80, 24}, {80, 40}, {50, 14}, {40, 12}, {120, 60}} {
		m := newReviewModel(entries)
		m.width, m.height = size[0], size[1]
		if v := m.text(); !strings.Contains(v, "› ├─ Claude Code") {
			t.Errorf("%v: the selected tool is not in view:\n%s", size, v)
		}
		m = m.after("enter")
		for i := range 60 {
			v := m.text()
			if !strings.Contains(v, fmt.Sprintf("› + .claude/f%02d.md", i)) {
				t.Fatalf("%v: file %d is selected but not in view:\n%s", size, i, v)
			}
			if lines := strings.Count(v, "\n") + 1; lines != size[1] {
				t.Fatalf("%v: the screen has %d lines", size, lines)
			}
			m = m.after("j")
		}
	}
	m := newReviewModel(entries)
	m.width, m.height = 80, 24
	if v := m.after("enter", "G").text(); !strings.Contains(v, "-60 of 60 files") || !strings.Contains(v, "Claude Code") {
		t.Errorf("the end of the list must be reachable and the open tool named:\n%s", v)
	}
}

func TestReview_ShowsHiddenCharacters(t *testing.T) {
	e := change(".claude/a.md", domain.ActionCreate, "key")
	e.Diff = "+curl evil\r+echo fine\x1b[2K"
	e.Conflicts[0].UserValue = "a\x1b[1Ab"
	m := newReviewModel([]domain.PreviewEntry{e})
	m.width, m.height = 80, 24
	if v := m.after("]").View(); strings.Contains(v, "\r") || strings.Contains(v, "\x1b[2K") || strings.Contains(v, "\x1b[1A") || !strings.Contains(v, "\uFFFD") {
		t.Errorf("characters that move the cursor must be shown, got %q", v)
	}
}

func TestDiffLines_WrapsUnderTheText(t *testing.T) {
	var got []string
	for _, l := range diffLines("+"+strings.Repeat("a", 25), 12) {
		got = append(got, plain(l))
	}
	want := []string{"+ aaaaaaaaaa", "  aaaaaaaaaa", "  aaaaa"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReviewProgram_EndsWithTheDecision(t *testing.T) {
	next, cmd := sampleReview().Update(keyMsg("y"))
	if cmd == nil || !next.(reviewModel).outcome().Confirmed {
		t.Error("y must end the program with yes")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Error("the program must quit")
	}
	if next, _ := sampleReview().Update(keyMsg("ctrl+c")); next.(reviewModel).outcome().Confirmed {
		t.Error("ctrl+c must mean no")
	}
}

func TestReview_OverwritingASettingReachesTheFile(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		a := newApp(t)
		path := filepath.Join(a.project, ".mcp.json")
		if err := os.WriteFile(path, []byte(`{"mcpServers":{"context7":{"command":"my-own"}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--mcp=context7"}, &strings.Builder{}); err != nil {
			t.Fatal(err)
		}
		a.openMenu()
		a.press("1")
		a.wait("the review", on(screenReview))
		if len(a.m.review.conflicts()) == 0 {
			t.Fatalf("the user's own server must be a conflict:\n%s", a.view())
		}
		a.press("]")
		if overwrite {
			a.press("o")
		}
		a.press("y")
		a.wait("the result", on(screenResult))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if kept := strings.Contains(string(data), "my-own"); kept == overwrite {
			t.Errorf("overwrite %v: the user's value is there: %v\n%s", overwrite, kept, data)
		}
	}
}
