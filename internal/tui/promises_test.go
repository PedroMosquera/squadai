package tui

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/doctor"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

// These tests compare what a screen says with what the files hold afterwards.

func (a *app) read(rel string) string {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.project, rel))
	if err != nil && !os.IsNotExist(err) {
		a.t.Fatal(err)
	}
	return string(data)
}

func (a *app) write(rel, content string) {
	a.t.Helper()
	path := filepath.Join(a.project, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *app) edit(change func(*domain.ProjectConfig)) {
	a.t.Helper()
	cfg := a.saved()
	change(cfg)
	if err := config.SaveProject(a.project, cfg); err != nil {
		a.t.Fatal(err)
	}
}

func (a *app) body() string { return plain(strings.Join(a.m.page().body, "\n")) }

// startAgain replaces the program with a new one, as after a restart.
func (a *app) startAgain() {
	a.t.Helper()
	width, height := a.m.width, a.m.height
	a.m = firstModel("1.0.0", a.home)
	a.m.width, a.m.height = width, height
	a.do(a.m.Init())
	a.wait("the home screen", func(m Model) bool { return m.home.loaded })
}

func (a *app) startAgentOfClaude() any {
	a.t.Helper()
	var doc map[string]any
	if raw := a.read(".claude/settings.json"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			a.t.Fatal(err)
		}
	}
	return doc["agent"]
}

func (a *app) through(last screen, answer func(m *Model)) {
	a.t.Helper()
	for range 20 {
		if a.m.screen == last {
			return
		}
		answer(&a.m)
		a.press("enter")
	}
	a.t.Fatalf("did not reach screen %d, on:\n%s", last, a.view())
}

func TestReview_KeepingASettingStillAppliesTheRest(t *testing.T) {
	a := newApp(t)
	a.write(".mcp.json", `{"mcpServers":{"context7":{"command":"my-own"}}}`)
	a.write("opencode.json", `{"mcp":{"context7":{"type":"local","command":["my-own"]}}}`)
	if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--mcp=context7,squadai"}, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.shows("2 kept")
	a.press("y")
	a.wait("the result", on(screenResult))
	if a.m.err != nil {
		t.Fatalf("keeping a setting must not fail the apply: %v", a.m.err)
	}
	for _, file := range []string{".mcp.json", "opencode.json"} {
		if got := a.read(file); !strings.Contains(got, "my-own") || !strings.Contains(got, `"squadai"`) {
			t.Errorf("%s must keep the user's server and gain SquadAI's other one:\n%s", file, got)
		}
	}
	if a.read("AGENTS.md") == "" {
		t.Error("the other files must be written")
	}
}

func TestCoordinator_IsListedInTheReview(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	a.write(".claude/settings.json", `{"model":"x"}`)
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter")
	a.shows("Claude Code will start with the SquadAI coordinator")
	a.press("enter")
	a.wait("the review", on(screenReview))
	listed := false
	for _, e := range a.m.review.shown {
		listed = listed || strings.HasSuffix(e.TargetPath, ".claude/settings.json") && strings.Contains(e.Diff, `+  "agent": "orchestrator"`)
	}
	if !listed {
		t.Error("the review must show that Claude Code gets another start agent")
	}
	a.press("y")
	a.wait("the end of the setup", on(screenQuickDone))
	if got := a.startAgentOfClaude(); got != "orchestrator" {
		t.Errorf("Claude Code starts with %v", got)
	}
}

func TestCoordinator_LeavesTheUsersOwnAgentAlone(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	a.write(".claude/settings.json", `{"agent":"my-own-agent"}`)
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter")
	a.hides("will start with the SquadAI coordinator")
	a.shows("my-own-agent")
	a.finishSetup()
	if got := a.startAgentOfClaude(); got != "my-own-agent" {
		t.Errorf("Claude Code starts with %v", got)
	}
}

func TestCoordinator_FollowsTheSavedAnswer(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter", "enter")
	a.wait("the review", on(screenReview))
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.startAgain()
	a.applyAll()
	if got := a.startAgentOfClaude(); got != "orchestrator" {
		t.Errorf("the answer of a canceled setup is saved, but Claude Code starts with %v", got)
	}

	a.openMenu()
	a.press("3", "j", "enter")
	a.through(screenClaudeDefaultAgent, func(*Model) {})
	a.press("n")
	a.through(screenInitInstallSummary, func(*Model) {})
	a.finishSetup()
	if got := a.startAgentOfClaude(); got != nil {
		t.Errorf("after No, Claude Code still starts with %v", got)
	}
}

func TestCoordinator_AnAbandonedSetupChangesNothing(t *testing.T) {
	a := newSetUpApp(t, "--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7")
	a.press("3", "j", "enter")
	a.through(screenClaudeDefaultAgent, func(*Model) {})
	a.press("esc", "esc", "esc")
	a.wait("the home screen", func(m Model) bool { return m.screen == screenMenu && m.home.loaded })
	a.applyAll()
	if got := a.startAgentOfClaude(); got != nil {
		t.Errorf("the setup was left, but Claude Code starts with %v", got)
	}
}

func TestChangeSetup_KeepsAWayOfWorkingThatNoPresetNames(t *testing.T) {
	a := newAppliedApp(t, "--preset=full-squad", "--agents=opencode,claude-code", "--mcp=context7")
	a.press("3", "j", "enter")
	a.through(screenInitInstallSummary, func(m *Model) {
		switch m.screen {
		case screenInitPreset:
			m.listCursor = choiceIndex(presetChoices, domain.PresetCustom)
		case screenInitMethodology:
			m.listCursor = choiceIndex(methodologyChoices, domain.MethodologyTDD)
		case screenInitModelTier:
			m.listCursor = choiceIndex(modelTierChoices, domain.ModelTierPerformance)
		}
	})
	a.finishSetup()
	if got := a.saved().Preset; got != domain.PresetCustom {
		t.Errorf("the answers left the preset, but it is still saved as %q", got)
	}

	// Older versions kept the name of a preset that no longer fits.
	a.edit(func(cfg *domain.ProjectConfig) {
		cfg.Preset = domain.PresetFullSquad
		cfg.Team["reviewer"] = domain.TeamRole{Description: "customized", Model: "standard"}
	})
	for name, start := range map[string][]string{"every choice": {"3", "j", "enter"}, "quick questions": {"3", "enter"}} {
		a.openMenu()
		a.press(start...)
		last := screenInitInstallSummary
		if name == "quick questions" {
			last = screenQuickSummary
		}
		a.through(last, func(*Model) {})
		if name == "quick questions" {
			a.shows("Test-driven", "Performance")
		}
		a.finishSetup()
		cfg := a.saved()
		if cfg.Methodology != domain.MethodologyTDD || cfg.ModelTier != domain.ModelTierPerformance || cfg.Team["reviewer"].Description != "customized" {
			t.Errorf("%s: pressing only enter saved %s, %s and reviewer %q", name, cfg.Methodology, cfg.ModelTier, cfg.Team["reviewer"].Description)
		}
	}
}

func TestChangeSetup_LeavesOutWhatTheUserDeleted(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7")
	a.edit(func(cfg *domain.ProjectConfig) {
		delete(cfg.Skills, "find-skills")
		delete(cfg.Components, "permissions")
		cfg.Components["mcp"] = domain.ComponentConfig{Enabled: false}
	})
	a.openMenu()
	a.press("3")
	if strings.Contains(a.body(), "context7") {
		t.Errorf("servers are switched off as a whole, so none is in use:\n%s", a.body())
	}
	a.press("enter")
	a.through(screenQuickExtras, func(*Model) {})
	a.shows("[ ] Live documentation lookup")
	for a.m.listCursor = 0; quickExtraOptions[a.m.listCursor].key != "github"; a.m.listCursor++ {
	}
	a.press(" ", "enter")
	a.finishSetup()
	cfg := a.saved()
	if _, back := cfg.Skills["find-skills"]; back {
		t.Error("a skill the user deleted came back")
	}
	if _, back := cfg.Components["permissions"]; back {
		t.Error("a component the user deleted came back")
	}
	if got := a.read(".mcp.json"); !strings.Contains(got, "github") || strings.Contains(got, "context7") {
		t.Errorf("GitHub was switched on and nothing else:\n%s", got)
	}
}

func TestHomeReviewAndApply_UseTheSamePlan(t *testing.T) {
	for _, profile := range []string{"feature", "debug", "docs", "review", "incident", "cheap"} {
		t.Run(profile, func(t *testing.T) {
			a := newAppliedApp(t)
			a.edit(func(cfg *domain.ProjectConfig) { cfg.Context.DefaultProfile = profile })
			a.openMenu()
			waiting := len(a.m.home.pending)
			before := a.files()
			a.press("1")
			a.wait("the review", on(screenReview))
			listed := make(map[string]bool)
			for _, e := range a.m.review.shown {
				listed[showPath(e.TargetPath, a.project, a.home)] = true
			}
			a.press("y")
			a.wait("the result", on(screenResult))
			if a.m.err != nil {
				t.Fatal(a.m.err)
			}
			written := make(map[string]bool)
			after := a.files()
			for path := range before {
				if after[path] != before[path] && !strings.Contains(path, "/.squadai/") {
					written[showPath(path, a.project, a.home)] = true
				}
			}
			for path := range after {
				if _, had := before[path]; !had && !strings.Contains(path, "/.squadai/") {
					written[showPath(path, a.project, a.home)] = true
				}
			}
			if want := strings.Join(sortedKeys(written), "\n"); strings.Join(sortedKeys(listed), "\n") != want || waiting != len(written) {
				t.Errorf("home counted %d files, the review listed\n%s\nand apply wrote\n%s", waiting, strings.Join(sortedKeys(listed), "\n"), want)
			}
			a.openMenu()
			a.shows("tools match", "Nothing to apply")
		})
	}
}

func TestReview_C_3_LeavingItWritesNothingWithATokenLimit(t *testing.T) {
	a := newSetUpApp(t)
	a.edit(func(cfg *domain.ProjectConfig) {
		limited := cfg.Context.Profiles["cheap"]
		limited.MaxApproxTokens = 300
		cfg.Context.Profiles["cheap"], cfg.Context.DefaultProfile = limited, "cheap"
	})
	before := a.files()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.sameFiles(before)
}

func TestReview_OnlyYApplies(t *testing.T) {
	a := newSetUpApp(t)
	before := a.files()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("a", "enter", "a", "enter", "a")
	if a.m.screen != screenReview {
		t.Fatalf("only y may apply, got screen %d", a.m.screen)
	}
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.sameFiles(before)
}

func TestRemove_SaysWhatStays(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code,codex", "--mcp=context7")
	a.edit(func(cfg *domain.ProjectConfig) { cfg.Adapters["claude-code"] = domain.AdapterConfig{Enabled: false} })
	a.openMenu()
	a.applyAll()
	a.write(".agents/skills/testing/SKILL.md", "my own way to test\n")
	a.write("AGENTS.md", "# My rules\n\n"+a.read("AGENTS.md"))
	a.openMenu()
	a.press("7")
	before := a.body()
	a.hides("your own text")
	a.typeText("demo-app")
	a.press("enter")
	a.wait("the removal", on(screenResult))
	if a.m.err != nil {
		t.Fatal(a.m.err)
	}
	after := a.body()
	stay := 0
	for path := range a.files() {
		if rel, inside := strings.CutPrefix(path, a.project+"/"); inside && !strings.HasPrefix(rel, "docs/memory/") {
			stay++
			if !strings.Contains(before, rel) || !strings.Contains(after, rel) {
				t.Errorf("%s stays: listed before %v, after %v", rel, strings.Contains(before, rel), strings.Contains(after, rel))
			}
		}
	}
	if stay != 2 {
		t.Errorf("%d files stay, want the two that hold the user's text", stay)
	}
	if strings.Contains(after, "SquadAI is removed") {
		t.Errorf("files stay, so it must not claim to be gone:\n%s", after)
	}
}

func TestHome_ShowsNoControlCodesFromFiles(t *testing.T) {
	const evil = "a\x1b]0;PWNED\x07b\x1b[2J"
	a := newAppliedApp(t)
	var doc map[string]any
	if err := json.Unmarshal([]byte(a.read(".squadai/managed.json")), &doc); err != nil {
		t.Fatal(err)
	}
	doc["created_files"] = append(doc["created_files"].([]any), evil, evil+"2")
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	a.write(".squadai/managed.json", string(raw))
	for _, key := range []string{"", "2", "7"} {
		a.openMenu()
		if key != "" {
			a.press(key)
			a.wait("the screen", func(m Model) bool { return m.screen != screenCheck || m.check != nil })
		}
		if view := a.m.View(); strings.Contains(view, "\x1b]0;") || strings.Contains(view, "\x1b[2J") {
			t.Errorf("after %q the terminal gets a control code from a file name", key)
		}
	}
}

func TestSetup_SaysWhatIsWrittenBeforeTheReview(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	before := a.files()
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter")
	summary := a.view()
	a.press("enter")
	a.wait("the review", on(screenReview))
	for path := range a.files() {
		if _, had := before[path]; had {
			continue
		}
		top, _, _ := strings.Cut(strings.TrimPrefix(showPath(path, a.project, a.home), "~/"), "/")
		if !strings.Contains(summary, top+"/") {
			t.Errorf("%s is written before the review, but the summary does not name %s/:\n%s", path, top, summary)
		}
	}
}

func TestCanceledSetup_ShowsTheNewAnswers(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7")
	a.press("3", "enter", "enter", "down", "enter", "enter", "enter")
	a.wait("the review", on(screenReview))
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.press("j", "enter")
	a.wait("the setup", func(m Model) bool { return !strings.Contains(m.View(), "Reading it") && m.home.loaded })
	if a.m.screen != screenSetup || !strings.Contains(a.body(), "Spec-driven") {
		t.Errorf("the saved way of working is spec-driven, got:\n%s", a.body())
	}
}

func TestApply_CtrlCWaitsForTheWritesToEnd(t *testing.T) {
	a := newSetUpApp(t)
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("y", "ctrl+c")
	if a.m.quitting {
		t.Fatal("quitting now would leave half of the files written")
	}
	a.shows("again")
	a.wait("the end", func(m Model) bool { return m.quitting })
	if a.read("CLAUDE.md") == "" || a.read("AGENTS.md") == "" || a.read(".codex/hooks.json") == "" {
		t.Error("the apply must be complete before the program ends")
	}

	b := newSetUpApp(t)
	b.press("1")
	b.wait("the review", on(screenReview))
	b.press("y", "ctrl+c", "ctrl+c")
	if !b.m.quitting {
		t.Error("the second ctrl+c must quit at once")
	}
	b.wait("the writes to end, before the folder is deleted", func(m Model) bool { return !m.writing })
}

func TestCheck_ALateFixDoesNotCloseTheReview(t *testing.T) {
	a := newSetUpApp(t)
	a.press("1")
	a.wait("the review", on(screenReview))
	a.send(doctorFixDone{lines: []string{"x"}})
	if a.m.screen != screenReview {
		t.Errorf("the apply waits for an answer, so the review must stay open, got screen %d", a.m.screen)
	}
}

func TestHome_AFailedApplyIsNotTheLastApply(t *testing.T) {
	a := newSetUpApp(t)
	folder := filepath.Join(a.project, ".claude", "agents")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("y")
	a.wait("the result", on(screenResult))
	if a.m.err == nil {
		t.Fatal("the apply had to fail")
	}
	a.openMenu()
	if !a.m.home.lastApply.IsZero() {
		t.Error("an apply that was rolled back must not count")
	}
}

func TestCheck_BrokenFileGetsARemedyThatWorks(t *testing.T) {
	a := newAppliedApp(t)
	a.write(".mcp.json", `{"mcpServers": {`)
	a.openMenu()
	a.press("2")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	if text := a.body(); strings.Contains(text, "to regenerate") || strings.Contains(text, "not found: "+filepath.Join(a.project, ".mcp.json")) {
		t.Errorf("apply cannot repair this file, and the file is there:\n%s", text)
	}
}

func TestApply_CountsOnlyWhatChanged(t *testing.T) {
	a := newApp(t)
	a.write(".mcp.json", `{"mcpServers":{"context7":{"command":"my-own"}}}`)
	if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--mcp=context7"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.applyAll()
	a.openMenu()
	a.applyAll()
	if got := a.read(".mcp.json"); !strings.Contains(got, "my-own") {
		t.Fatalf("the user's server must stay:\n%s", got)
	}
	a.shows("Nothing needed changing")

	b := newSetUpApp(t)
	b.press("1")
	b.wait("the review", on(screenReview))
	listed := len(b.m.review.shown)
	b.press("y")
	b.wait("the result", on(screenResult))
	b.shows("Applied " + count(listed, "change", "changes"))
}

func TestApply_EventsThatArriveAfterTheResultStillCount(t *testing.T) {
	a := newSetUpApp(t)
	m := a.m.begin(taskApply)
	ch := make(chan pipeline.Event, 4)
	ch <- pipeline.Event{Type: pipeline.EventPipelineStart, Total: 1}
	ch <- pipeline.Event{Type: pipeline.EventStepDone, Total: 1}
	close(ch)
	m.applyProgressCh = ch
	next, _ := m.Update(commandResult{})
	if got := next.(Model); got.applyDone != 1 || got.applyTotal != 1 {
		t.Errorf("%d of %d steps are shown as done, want 1 of 1", got.applyDone, got.applyTotal)
	}
}

func TestCheck_ApplyIsOfferedOnlyWhereItHelps(t *testing.T) {
	a := newAppliedApp(t)
	a.press("2")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	a.m.check.findings = []finding{{status: doctor.CheckFail, text: "something else", fix: "Install a program"}}
	a.press("a")
	if a.m.screen != screenCheck {
		t.Error("apply does not solve this problem, so a must do nothing")
	}
	a.m.check.findings[0].fix = applyFix
	a.press("a")
	if a.m.screen == screenCheck {
		t.Error("apply solves this problem, so a must start it")
	}
	// An apply that outlives the test may write into its folder during cleanup.
	a.wait("the review", on(screenReview))
	a.press("esc")
	a.wait("the end of the apply", on(screenApplyCanceled))
}

func TestHome_OtherBackupsAreNotTheLastApply(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7")
	applied := a.m.home.lastApply
	if applied.IsZero() {
		t.Fatal("this setup was applied")
	}
	time.Sleep(time.Millisecond)
	for _, run := range []func([]string, io.Writer) error{cli.RunRemove, cli.RunInit} {
		args := []string{"--force"}
		if err := run(args, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	a.startAgain()
	if got := a.m.home.lastApply; !got.Equal(applied) {
		t.Errorf("last apply was at %v, the home screen says %v", applied, got)
	}
}

func TestHome_ARoleTheUserChangedIsNotWaiting(t *testing.T) {
	const role = ".claude/agents/orchestrator.md"
	a := newApp(t)
	if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--methodology=tdd"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.applyAll()
	a.write(role, "my own orchestrator\n")
	a.openMenu()
	a.shows("tools match", "1 file keeps")
	if len(a.m.home.pending) != 0 {
		t.Errorf("apply would change nothing, but these files are waiting: %v", a.m.home.pending)
	}
	a.press("2")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	var about []finding
	for _, f := range a.m.check.findings {
		if f.status != doctor.CheckPass && strings.Contains(f.text, "orchestrator") {
			about = append(about, f)
		}
	}
	if len(about) != 1 || about[0].status != doctor.CheckWarn || !strings.Contains(about[0].fix, "delete the file") {
		t.Errorf("want one line about the role with a way back, got %+v", about)
	}
}

func TestHome_AKeptSettingIsNotWaiting(t *testing.T) {
	a := newApp(t)
	a.write(".mcp.json", `{"mcpServers":{"context7":{"command":"my-own"}}}`)
	if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--mcp=context7,squadai"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	if !slices.Contains(a.m.home.pending, ".mcp.json") {
		t.Error("SquadAI's other server is missing in .mcp.json, so the file is waiting")
	}
	a.applyAll()
	a.openMenu()
	a.shows("tools match", "1 file keeps")
	if len(a.m.home.pending) != 0 {
		t.Errorf("apply would change nothing, but these files are waiting: %v", a.m.home.pending)
	}
	a.press("1")
	a.wait("the review", on(screenReview))
	a.shows("1 kept")
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.openMenu()
	a.press("2")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	about := 0
	for _, f := range a.m.check.findings {
		if f.status != doctor.CheckPass && strings.Contains(f.text, ".mcp.json") {
			about++
			if f.status != doctor.CheckWarn || !strings.Contains(f.fix, "press o") {
				t.Errorf("a kept setting is a choice with a way back, got %+v", f)
			}
		}
		if f.status == doctor.CheckFail && strings.Contains(f.text, "expected state") {
			t.Errorf("this does not say which file: %q", f.text)
		}
	}
	if about != 1 {
		t.Errorf("the kept file is mentioned %d times, want once", about)
	}
}

func TestReview_AnswersForAPluginAreFollowed(t *testing.T) {
	const plugin = `"superpowers@claude-plugins-official": `
	for _, answer := range []string{"keep mine", "overwrite"} {
		t.Run(answer, func(t *testing.T) {
			a := newApp(t)
			a.write(".claude/settings.json", "{\n  \"enabledPlugins\": {\n    "+plugin+"false\n  }\n}\n")
			if err := cli.RunInit([]string{"--methodology=sdd", "--agents=opencode,claude-code", "--mcp=none", "--plugins=superpowers"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			a.openMenu()
			a.press("1")
			a.wait("the review", on(screenReview))
			a.press("]")
			a.shows("[keep mine]", "Nothing else changes in this file.")
			want := plugin + "false"
			if answer == "overwrite" {
				a.press("o")
				a.shows("[overwrite]")
				want = plugin + "true"
			}
			a.press("y")
			a.wait("the result", on(screenResult))
			if a.m.err != nil {
				t.Fatalf("apply: %v", a.m.err)
			}
			if got := a.read(".claude/settings.json"); !strings.Contains(got, want) {
				t.Errorf("want %s in:\n%s", want, got)
			}
			if a.read("AGENTS.md") == "" {
				t.Error("the other files must be written")
			}
		})
	}
}

func TestResult_AC_12_AnotherErrorIsAFailure(t *testing.T) {
	a := newApp(t)
	a.m.screen, a.m.task, a.m.err = screenResult, taskApply, exitcode.New(exitcode.Unexpected, "E-999", "the disk is full", "make room")
	a.shows("✗ E-999: the disk is full")
	a.hides("Applied all but")
}

func TestQuickSetup_AC_12_SaysWhatIsLeftToDoWhenTheRulesWait(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	t.Setenv("XDG_CONFIG_HOME", "")
	global := filepath.Join(a.m.homeDir, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`{"permission": {"bash": "deny"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a.write(".claude/settings.json", "{\n  // mine\n  \"model\": \"opus\"\n}\n")
	a.m = a.m.startQuickSetup(false)
	a.press("enter", "enter", "enter", "enter")
	a.wait("the review", on(screenReview))
	listed := len(a.m.review.shown)
	a.m.mcpSelections["github"] = true
	a.m.setupNotes = []string{"a note of the setup"}
	a.press("y")
	a.wait("the last page", on(screenQuickDone))
	shown := strings.Join(strings.Fields(a.body()), " ")
	for _, want := range []string{"! Set up, except for SquadAI's permission rules", "! Set up, except for 1 file", "left SquadAI's permission rules out", "To go without SquadAI's permission rules", "GITHUB_PERSONAL_ACCESS_TOKEN", "a note of the setup", "SquadAI made " + count(listed-1, "change", "changes")} {
		if !strings.Contains(shown, want) {
			t.Errorf("missing %q in:\n%s", want, a.body())
		}
	}
	a.hides("You're all set", "›")
}

func TestReview_AC_12_AsksBeforeItWeakensTheGlobalOpenCodeFile(t *testing.T) {
	for _, answer := range []string{"keep mine", "overwrite"} {
		t.Run(answer, func(t *testing.T) {
			a := newApp(t)
			t.Setenv("XDG_CONFIG_HOME", "")
			global := filepath.Join(a.m.homeDir, ".config", "opencode", "opencode.json")
			if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(global, []byte(`{"permission": {"bash": "deny"}}`), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := cli.RunInit([]string{"--agents=opencode", "--mcp=none"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			a.openMenu()
			a.press("1")
			a.wait("the review", on(screenReview))
			a.press("]")
			a.shows("1 setting of yours differs from SquadAI's", "permission rules  [keep mine]", `what your files deny, such as bash "*" in `+filepath.Join("~", ".config", "opencode"), "OpenCode 1 allows", "git push --force*", "This changes only with SquadAI's rules:")
			if answer == "overwrite" {
				a.press("o")
				a.shows("[overwrite]")
			}
			a.press("y")
			a.wait("the result", on(screenResult))
			if answer == "keep mine" {
				shown := strings.Join(strings.Fields(a.view()), " ")
				for _, want := range []string{"✓ Applied all but what waits for your yes", "left SquadAI's permission rules out", "To go without SquadAI's permission rules"} {
					if !strings.Contains(shown, want) {
						t.Errorf("missing %q in:\n%s", want, a.view())
					}
				}
				a.hides("Apply failed", "✗")
			} else if a.m.err != nil {
				t.Errorf("apply returned %v", a.m.err)
			}
			if got := a.read("opencode.json"); strings.Contains(got, "git push") != (answer == "overwrite") {
				t.Errorf("wrote:\n%s", got)
			}
		})
	}
}

func TestReview_C_1_ShowsTheSettingsThatWaitWithTheRules(t *testing.T) {
	a := newApp(t)
	t.Setenv("XDG_CONFIG_HOME", "")
	global := filepath.Join(a.m.homeDir, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`{"permission": {"bash": "ask"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cli.RunInit([]string{"--agents=opencode", "--mcp=none"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	setup := a.read(".squadai/project.json")
	for _, settings := range []string{`{"permission": {"bash": {"*": "ask"}}}`, `{"share": "disabled"}`} {
		var cfg map[string]any
		if err := json.Unmarshal([]byte(setup), &cfg); err != nil {
			t.Fatal(err)
		}
		cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
		cfg["adapters"].(map[string]any)["opencode"].(map[string]any)["settings"] = json.RawMessage(settings)
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		a.write(".squadai/project.json", string(data))
		if strings.Contains(settings, "permission") {
			if err := cli.RunApply([]string{"--no-review"}, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.openMenu()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("]")
	a.shows("permission rules  [keep mine]", "This changes only with SquadAI's rules:", `-       "*": "ask"`)
	a.hides("Nothing else changes")
	a.press("y")
	a.wait("the result", on(screenResult))
	a.shows("✓ Applied all but what waits for your yes", "left the settings and rules in")
	if got := a.read("opencode.json"); strings.Contains(got, "share") {
		t.Errorf("wrote:\n%s", got)
	}
}

func TestReview_ComparesTheRestOfAFileWithAKeptSetting(t *testing.T) {
	a := newApp(t)
	a.write(".mcp.json", `{"mcpServers":{"context7":{"command":"my-own"}}}`)
	if err := cli.RunInit([]string{"--agents=opencode,claude-code", "--mcp=context7,squadai"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("]")
	a.shows("[keep mine]", "Everything else in this file:")
}

func TestReview_CanStartFromOverwrite(t *testing.T) {
	m := newReviewModel([]domain.PreviewEntry{{TargetPath: "/p/a.json", Action: domain.ActionUpdate, Conflicts: []domain.Conflict{
		{Key: "one", Overwrite: true}, {Key: "two"},
	}}})
	m.width, m.height = 80, 24
	if view := plain(m.View()); !strings.Contains(view, "1 kept, 1 overwritten") {
		t.Errorf("the answers it starts with are not shown:\n%s", view)
	}
	if got := m.Policy().Overrides["/p/a.json"]; !got["one"] || got["two"] {
		t.Errorf("answers = %v", got)
	}
}

func TestChangeSetup_OtherModelsKeepTheUsersTeam(t *testing.T) {
	a := newAppliedApp(t, "--methodology=tdd", "--model-tier=performance", "--agents=opencode,claude-code", "--mcp=context7")
	a.edit(func(cfg *domain.ProjectConfig) {
		cfg.Team["my-role"] = domain.TeamRole{Description: "customized", Mode: "subagent"}
		cfg.Commands["my-command"] = domain.CommandDef{Description: "customized"}
	})
	a.openMenu()
	a.press("3", "enter")
	a.through(screenQuickSummary, func(m *Model) {
		if m.screen == screenQuickStyle {
			for m.listCursor = 0; m.quickStyles()[m.listCursor].preset != domain.PresetSoloPower; m.listCursor++ {
			}
		}
	})
	a.finishSetup()
	cfg := a.saved()
	if cfg.ModelTier != domain.ModelTierBalanced {
		t.Errorf("the models are still %s", cfg.ModelTier)
	}
	if cfg.Team["my-role"].Description != "customized" || cfg.Commands["my-command"].Description != "customized" {
		t.Errorf("only the models changed, but the user's role or command is gone: %v %v", cfg.Team["my-role"], cfg.Commands["my-command"])
	}
}

func TestChangeSetup_AnotherWayOfWorkingBringsItsTeam(t *testing.T) {
	a := newAppliedApp(t, "--methodology=tdd", "--agents=opencode,claude-code", "--mcp=context7")
	a.edit(func(cfg *domain.ProjectConfig) {
		delete(cfg.Components, "agents")
		delete(cfg.Components, "commands")
		delete(cfg.Components, "permissions")
	})
	a.openMenu()
	a.press("3", "j", "enter")
	a.through(screenInitInstallSummary, func(m *Model) {
		if m.screen == screenInitMethodology {
			m.listCursor = choiceIndex(methodologyChoices, domain.MethodologySDD)
		}
	})
	a.finishSetup()
	cfg := a.saved()
	if cfg.Methodology != domain.MethodologySDD || !cfg.Components["agents"].Enabled || !cfg.Components["commands"].Enabled {
		t.Errorf("%s needs its agents and commands, got %v", cfg.Methodology, cfg.Components)
	}
	if _, back := cfg.Components["permissions"]; back {
		t.Error("a component the user deleted came back")
	}
}

func TestCtrlC_WaitsForEveryKindOfWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		start func(a *app)
		done  func(a *app) bool
	}{
		"setup": {
			start: func(a *app) {
				a.edit(func(cfg *domain.ProjectConfig) { delete(cfg.MCP, "context7") })
				a.openMenu()
				a.press("3", "enter")
				a.through(screenQuickSummary, func(*Model) {})
				if err := os.Remove(filepath.Join(a.project, "AGENTS.md")); err != nil {
					a.t.Fatal(err)
				}
				a.press("enter")
			},
			done: func(a *app) bool { return a.saved().Claude.StartWithOrchestrator != nil && a.read("AGENTS.md") == "" },
		},
		"remove": {
			start: func(a *app) {
				a.press("7")
				a.typeText(removeWord())
				a.press("enter")
			},
			done: func(a *app) bool { return a.read(".squadai/project.json") == "" && a.read(".mcp.json") == "" },
		},
		"restore": {
			start: func(a *app) {
				a.write("AGENTS.md", "changed since")
				a.applyAll()
				a.write("AGENTS.md", "changed again")
				a.openMenu()
				a.press("5")
				a.wait("the backups", func(m Model) bool { return m.history != nil })
				a.press("enter", "y")
			},
			done: func(a *app) bool { return a.read("AGENTS.md") == "changed since" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppliedApp(t)
			tc.start(a)
			if a.m.screen != screenRunning {
				t.Fatalf("not running, on:\n%s", a.view())
			}
			a.press("ctrl+c")
			if a.m.quitting {
				t.Fatal("quitting now would leave half of the files written")
			}
			a.wait("the end", func(m Model) bool { return m.quitting })
			if !tc.done(a) {
				t.Error("the work was not complete, or something else ran after it")
			}
		})
	}
}

func TestApply_AFailureIsShownAlsoAfterCtrlC(t *testing.T) {
	a := newSetUpApp(t)
	folder := filepath.Join(a.project, ".claude", "agents")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("y", "ctrl+c")
	a.wait("the end", func(m Model) bool { return !m.writing })
	if a.m.quitting || a.m.screen != screenResult || a.m.err == nil {
		t.Errorf("the program must stay open to show why the apply failed (quitting: %v)", a.m.quitting)
	}
	a.press("ctrl+c")
	if !a.m.quitting {
		t.Error("ctrl+c must quit once the failure was shown")
	}
}

func TestChangeSetup_KeepsTheProjectDetails(t *testing.T) {
	mine := domain.ProjectMeta{Name: "shop", Language: "Go", TestCommand: "make test-all"}
	for name, tc := range map[string]struct {
		saved domain.ProjectMeta
		want  string
	}{
		"edited by the user": {mine, "make test-all"},
		"not known yet":      {domain.ProjectMeta{}, "go test ./..."},
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t)
			a.write("go.mod", "module demo\n")
			if err := cli.RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			a.edit(func(cfg *domain.ProjectConfig) { cfg.Meta = tc.saved })
			a.openMenu()
			a.press("3", "enter")
			a.through(screenQuickSummary, func(*Model) {})
			a.finishSetup()
			if got := a.saved().Meta; got.TestCommand != tc.want {
				t.Errorf("project details = %+v, want the test command %q", got, tc.want)
			}
		})
	}
}
