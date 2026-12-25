package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

// everyScreen returns the model on each screen, with real content.
func everyScreen(t *testing.T) map[string]Model {
	t.Helper()
	a := newSetUpApp(t)
	out := map[string]Model{"home before apply": a.m}
	keep := func(name string) { out[name] = a.m }
	a.press("1")
	a.wait("the review", on(screenReview))
	keep("review")
	a.press("enter")
	keep("review files")
	a.press("enter")
	keep("review diff")
	a.press("y")
	a.wait("the result", on(screenResult))
	keep("result")
	running := a.m.begin(taskApply).addEvent(pipeline.Event{Type: pipeline.EventPipelineStart, Total: 9})
	out["running"] = running.addEvent(pipeline.Event{Type: pipeline.EventStepStart, Path: a.project + "/.mcp.json"})
	failed := a.m
	failed.err = errors.New("disk full")
	out["failed"] = failed
	done := a.m
	done.setupFlow = true
	out["setup done"] = done.show(screenQuickDone)
	out["canceled"] = a.m.show(screenApplyCanceled)
	a.openMenu()
	keep("home")
	a.press("2")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	a.press("p")
	keep("check")
	a.press("esc", "3")
	keep("setup")
	a.press("esc", "4")
	keep("skills")
	a.press("enter")
	keep("skill install")
	a.press("esc", "esc")
	a.openHistory()
	keep("history")
	a.press("enter")
	keep("restore")
	a.press("esc", "tab")
	keep("events")
	a.press("esc", "6")
	keep("commands")
	a.press("esc", "7")
	keep("remove")
	for s := screenQuickAgents; s <= screenQuickSummary; s++ {
		out[fmt.Sprintf("quick %d", s)] = a.m.startQuickSetup(true).showQuick(s)
	}
	wizard := a.m.startWizard()
	wizard.setupPreset = domain.PresetCustom
	for _, s := range wizard.wizardSteps() {
		out[fmt.Sprintf("wizard %d", s)] = wizard.showStep(s)
	}
	covered := make(map[screen]bool)
	for _, m := range out {
		covered[m.screen] = true
	}
	for s := range screenCount {
		if !covered[s] && s != screenInitProjectMemoryScaffold {
			t.Errorf("screen %d is not covered by this test", s)
		}
	}
	return out
}

func TestScreens_AC_1_TitleAndKeysStayInViewAtAnySize(t *testing.T) {
	sizes := [][2]int{{80, 24}, {200, 60}, {120, 30}, {60, 20}, {40, 16}}
	for name, m := range everyScreen(t) {
		for _, size := range sizes {
			next, _ := m.Update(teaSize(size))
			m := next.(Model)
			lines := strings.Split(plain(m.View()), "\n")
			if len(lines) != size[1] {
				t.Errorf("%s at %v has %d lines", name, size, len(lines))
				continue
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w > size[0] {
					t.Errorf("%s at %v: line %d is %d wide: %q", name, size, i+1, w, l)
				}
			}
			p := m.page()
			if m.screen == screenReview {
				next := m.review
				next.width, next.height = size[0], size[1]
				p = next.page()
			}
			if len(p.header) == 0 && !strings.HasPrefix(lines[0], "  ▞▚ SquadAI  ") {
				t.Errorf("%s at %v starts with %q, want its title", name, size, lines[0])
			}
			foot := strings.Join(lines[len(lines)-4:], " ")
			for _, k := range p.keys {
				if !strings.Contains(foot, k.key+" "+k.does) {
					t.Errorf("%s at %v: the key %q is not in view:\n%s", name, size, k.key, strings.Join(lines, "\n"))
				}
			}
		}
	}
}

// Going down to the end and up again must show every line of a page.
func TestScreens_AC_1_AllContentCanBeReached(t *testing.T) {
	for name, m := range everyScreen(t) {
		if m.screen == screenReview {
			continue // TestReview_LongListsStayInView
		}
		next, _ := m.Update(teaSize([2]int{80, 24}))
		m := next.(Model)
		seen := make(map[string]bool)
		look := func() {
			for _, l := range strings.Split(plain(m.View()), "\n") {
				seen[strings.TrimLeft(strings.TrimSpace(l), "› ")] = true
			}
		}
		look()
		for range 400 {
			next, _ := m.handleKey(keyMsg("down"))
			m = next.(Model)
			look()
		}
		for _, l := range m.page().body {
			line := strings.TrimLeft(strings.TrimSpace(plain(l)), "› ")
			if m.screen == screenMenu || line == "" || seen[line] {
				continue
			}
			if !strings.HasSuffix(line, "…") && lipgloss.Width(line) <= 76 {
				t.Errorf("%s: this line never came into view: %q", name, line)
			}
		}
	}
}

func TestScreens_AC_6_ASelectionIsMarkedWithoutColor(t *testing.T) {
	marked := 0
	for name, m := range everyScreen(t) {
		p := m.page()
		if m.screen == screenReview && m.review.detail || p.scrolls || m.screen == screenRunning || len(p.body) == 0 {
			continue
		}
		n := 0
		for _, l := range strings.Split(plain(m.View()), "\n") {
			if strings.Contains(l, "› ") {
				n++
			}
		}
		marked += n
		if n > 1 {
			t.Errorf("%s marks %d rows:\n%s", name, n, plain(m.View()))
		}
	}
	if marked < 10 {
		t.Errorf("only %d screens mark a row", marked)
	}
}

func TestScreens_AC_7_QuestionMarkExplainsTheKeys(t *testing.T) {
	for name, m := range everyScreen(t) {
		if m.screen == screenRemoveConfirm {
			continue // every character belongs to the confirmation there
		}
		next, _ := m.Update(keyMsg("?"))
		helped := next.(Model)
		v := plain(helped.View())
		if !strings.Contains(v, "On this screen") || !strings.Contains(v, "Everywhere") {
			t.Errorf("%s: ? must explain the keys, got:\n%s", name, v)
			continue
		}
		next, _ = helped.Update(keyMsg("x"))
		if closed := next.(Model); closed.screen != m.screen || plain(closed.View()) != plain(m.View()) {
			t.Errorf("%s: any key must close the help and do nothing else", name)
		}
	}
}

func TestResult_ShowsErrorAndOutput(t *testing.T) {
	a := newSetUpApp(t)
	a.m = a.m.begin(taskRemove)
	a.send(commandResult{output: "3 files done\n", err: errors.New("disk full")})
	a.shows("Could not remove everything", "✗ disk full", "3 files done")
	a.hides("✓")
	a.press("enter")
	if a.m.screen != screenMenu {
		t.Errorf("enter must go to the menu, got screen %d", a.m.screen)
	}
}
