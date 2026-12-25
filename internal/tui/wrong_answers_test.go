package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
)

func modelOn(t *testing.T, s screen) Model {
	t.Helper()
	m := NewModel("1.0.0", domain.ModePersonal, nil, t.TempDir())
	m.screen = s
	return m
}

func press(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(msg)
	return updated.(Model), cmd
}

func TestCanceledReview_NeverReportsSuccess(t *testing.T) {
	for _, quick := range []bool{true, false} {
		m := modelOn(t, screenRunning)
		m.quickFlow = quick
		m, _ = press(t, m, commandResult{output: "Apply canceled.\n", err: cli.ErrApplyCanceled})

		view := m.View()
		if !strings.Contains(view, "Nothing was applied") {
			t.Errorf("quick=%v: want the screen to say nothing was applied, got:\n%s", quick, view)
		}
		for _, wrong := range []string{"all set", "Done.", "Error"} {
			if strings.Contains(view, wrong) {
				t.Errorf("quick=%v: a canceled review must not say %q", quick, wrong)
			}
		}
	}
}

func TestCanceledReview_EnterOffersTheReviewAgain(t *testing.T) {
	m := modelOn(t, screenRunning)
	m.quickFlow = true
	m, _ = press(t, m, commandResult{err: cli.ErrApplyCanceled})

	again, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if again.screen != screenRunning || cmd == nil {
		t.Fatalf("enter must start apply again, got screen %d", again.screen)
	}
	if done, _ := press(t, again, commandResult{output: "applied"}); done.screen != screenQuickDone {
		t.Errorf("a confirmed second review must finish the quick setup, got screen %d", done.screen)
	}

	back, _ := press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if back.screen != screenMenu || back.quickFlow {
		t.Errorf("esc must leave the quick setup for the menu, got screen %d quickFlow %v", back.screen, back.quickFlow)
	}
}

func TestTeamStatus_ReadsTheSavedProject(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := cli.RunInit([]string{"--methodology=sdd", "--mcp=context7", "--plugins=code-review"}, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}

	m := modelOn(t, screenMenu)
	m.cursor = menuCursorFor(t, "team-status")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	view := m.View()
	for _, want := range []string{"sdd", "spec-writer", "context7", "code-review"} {
		if !strings.Contains(view, want) {
			t.Errorf("want %q from the saved project, got:\n%s", want, view)
		}
	}
}

func TestTeamStatus_ShowsWhatIsEnabledAndConfigured(t *testing.T) {
	m := modelOn(t, screenTeamStatus)
	m.savedConfig = &domain.MergedConfig{
		Methodology: domain.MethodologyTDD,
		Team:        map[string]domain.TeamRole{"night-owl": {Description: "Works late"}},
		MCP:         map[string]domain.MCPServerDef{"context7": {Enabled: true}, "sentry": {}},
		Plugins:     map[string]domain.PluginDef{"code-review": {Enabled: true}, "superpowers": {}},
	}
	view := m.View()
	for _, want := range []string{"night-owl", "context7", "code-review"} {
		if !strings.Contains(view, want) {
			t.Errorf("want %q, got:\n%s", want, view)
		}
	}
	for _, wrong := range []string{"sentry", "superpowers", "implementer"} {
		if strings.Contains(view, wrong) {
			t.Errorf("%q is not part of this setup, got:\n%s", wrong, view)
		}
	}

	m.savedConfigErr = errors.New("bad json")
	if view := m.View(); !strings.Contains(view, "bad json") {
		t.Errorf("an unreadable setup must show its error, got:\n%s", view)
	}
}

func TestTeamStatus_DoesNotChangeTheWizardState(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := cli.RunInit([]string{"--methodology=tdd", "--plugins=code-review"}, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	m := modelOn(t, screenMenu)
	before := strings.Join(m.buildInitArgs(), " ")
	m.cursor = menuCursorFor(t, "team-status")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if after := strings.Join(m.buildInitArgs(), " "); after != before {
		t.Errorf("looking at the status changed the next setup from %q to %q", before, after)
	}
}

func TestAuditLog_EmptyLogIsNotLoading(t *testing.T) {
	t.Chdir(t.TempDir())
	m := modelOn(t, screenAudit)
	if !strings.Contains(m.View(), "Loading") {
		t.Fatal("the log is loading until the first result arrives")
	}
	m, _ = press(t, m, m.loadAuditCmd()())
	if view := m.View(); strings.Contains(view, "Loading") || !strings.Contains(view, "No events recorded yet") {
		t.Errorf("an empty log must say so, got:\n%s", view)
	}
}

func TestRemoveConfirm_EnterDoesNotRemove(t *testing.T) {
	m := modelOn(t, screenRemoveConfirm)
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.screen != screenRemoveConfirm || cmd != nil {
		t.Errorf("enter opens this screen, so it must not confirm it, got screen %d", m.screen)
	}
	view := m.View()
	if strings.Contains(view, "Enter") {
		t.Error("the key hints must not offer enter")
	}
	if strings.Contains(view, "cannot be undone") {
		t.Error("a backup is made, so the screen must not say it cannot be undone")
	}
}

func TestRemovePreview_ListsWhatRemoveDeletes(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := cli.RunInit(nil, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	preview := buildRemovePreview()
	if !strings.Contains(preview, ".squadai") {
		t.Errorf("remove deletes the setup folder, so the preview must list it, got:\n%s", preview)
	}

	m := modelOn(t, screenRemoveConfirm)
	_, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd == nil {
		t.Fatal("y must start the removal")
	}
	if res := cmd().(commandResult); res.err != nil {
		t.Fatal(res.err)
	}
	if _, err := os.Stat(filepath.Join(project, ".squadai")); !os.IsNotExist(err) {
		t.Errorf("y must remove the setup (stat: %v)", err)
	}
}

func TestSkillInstall_EnterDoesNotRunIt(t *testing.T) {
	m := modelOn(t, screenSkillInstallConfirm)
	m.pendingSkillCmd = "npx skills add -y owner/repo@skill"
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.screen != screenSkillInstallConfirm || cmd != nil {
		t.Errorf("enter opens this screen, so it must not run the install, got screen %d", m.screen)
	}
}

func TestDriftBadge_StatesOnlyWhatIsKnown(t *testing.T) {
	cases := map[string]struct {
		msg  driftBadgeMsg
		want string
	}{
		"nothing tracked": {driftBadgeMsg{}, "no tracked files"},
		"in sync":         {driftBadgeMsg{tracked: 3}, "✓"},
		"drifted":         {driftBadgeMsg{tracked: 3, count: 1}, "1 file(s) drifted"},
		"unreadable":      {driftBadgeMsg{err: errors.New("bad json")}, "bad json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m, _ := press(t, modelOn(t, screenMenu), tc.msg)
			badge := m.renderDriftBadge()
			if !strings.Contains(badge, tc.want) {
				t.Errorf("want %q, got %q", tc.want, badge)
			}
			if tc.want != "✓" && strings.Contains(badge, "✓") {
				t.Errorf("must not claim that all is well, got %q", badge)
			}
		})
	}
}

func TestDriftBadge_CountsTheTrackedFiles(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	m := modelOn(t, screenMenu)
	if msg := m.runDriftBadgeCmd()().(driftBadgeMsg); msg.tracked != 0 || msg.err != nil {
		t.Fatalf("a new project tracks nothing, got %+v", msg)
	}
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".squadai", "managed.json"), []byte(`{"created_files":["gone.md"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := m.runDriftBadgeCmd()().(driftBadgeMsg); msg.tracked != 1 || msg.count != 1 {
		t.Errorf("want one tracked and one drifted file, got %+v", msg)
	}
}

func TestWatch_PromisesOnlyWhatItDoes(t *testing.T) {
	m := modelOn(t, screenWatch)
	m, _ = press(t, m, watchDriftMsg{})
	view := m.View()
	if strings.Contains(view, "audit.log") {
		t.Error("this screen does not write to the audit log")
	}
	if strings.Contains(view, "intact") {
		t.Errorf("nothing is tracked, so nothing can be intact, got:\n%s", view)
	}
	m, _ = press(t, m, watchDriftMsg{err: errors.New("bad json")})
	if view := m.View(); !strings.Contains(view, "bad json") || strings.Contains(view, "not tracking") {
		t.Errorf("a failed check must show its error, got:\n%s", view)
	}
	m, _ = press(t, m, watchDriftMsg{results: []governance.DriftResult{{Path: "AGENTS.md"}}})
	if !strings.Contains(m.View(), "All 1 managed file(s) intact") {
		t.Error("tracked files without drift are intact")
	}
}
