package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func (a *app) saved() *domain.ProjectConfig {
	a.t.Helper()
	cfg, err := config.LoadProject(a.project)
	if err != nil {
		a.t.Fatal(err)
	}
	return cfg
}

func enabledTools(cfg *domain.ProjectConfig) []string {
	on := make(map[string]bool)
	for id, tool := range cfg.Adapters {
		on[id] = tool.Enabled
	}
	return selectedKeys(on)
}

func serversOn(cfg *domain.ProjectConfig) []string {
	on := make(map[string]bool)
	for name, server := range cfg.MCP {
		on[name] = server.Enabled
	}
	return selectedKeys(on)
}

// finishSetup saves the answers, waits for the review and accepts it.
func (a *app) finishSetup() {
	a.t.Helper()
	a.press("enter")
	a.wait("the review", on(screenReview))
	a.press("y")
	a.wait("the end of the setup", on(screenQuickDone))
	a.m.home = homeState{}
	a.press("enter")
	a.wait("the home screen", func(m Model) bool { return m.screen == screenMenu && m.home.loaded })
}

func (a *app) withAdapters(ids ...domain.AgentID) *app {
	a.m.adapters = nil
	for _, found := range cli.DetectAdapters(a.home) {
		if slices.Contains(ids, found.ID()) {
			a.m.adapters = append(a.m.adapters, found)
		}
	}
	return a
}

func TestQuickSetup_WritesTheAnswers(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode, domain.AgentClaudeCode)
	a.m = a.m.startQuickSetup(false)
	a.shows("S Q U A D A I", "Which AI coding tools do you use?", "├─ [✓] OpenCode", "├─ [✓] Claude Code", "└─ [ ] Codex")
	a.press("j", " ")
	a.shows("├─ [ ] Claude Code")
	a.press(" ", "enter")
	a.shows("How do you like to work?")
	a.press("down", "enter")
	a.shows("Anything extra?")
	for quickExtraOptions[a.m.listCursor].key != "sentry" {
		a.press("j")
		if a.m.listCursor == 0 {
			break
		}
	}
	a.press("enter")
	a.shows("Ready to set up", "OpenCode, Claude Code", quickStyleOptions[2].label)
	a.finishSetup()

	cfg := a.saved()
	if got := strings.Join(enabledTools(cfg), ","); got != "claude-code,opencode" {
		t.Errorf("tools: %s", got)
	}
	if style := quickStyleOptions[2]; cfg.Preset != style.preset || cfg.Methodology != style.methodology || cfg.ModelTier != style.tier {
		t.Errorf("got %s %s %s, want the choices of %q", cfg.Preset, cfg.Methodology, cfg.ModelTier, style.label)
	}
	a.shows("✓ All 2 tools match")
}

func TestQuickSetup_NeedsATool(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode)
	a.m = a.m.startQuickSetup(false)
	a.press(" ", "enter")
	if a.m.screen != screenQuickAgents {
		t.Fatal("a setup without tools must not go on")
	}
	a.shows("Switch on at least one tool")
	a.press("esc")
	if a.m.screen != screenMenu {
		t.Errorf("esc on the first question must go to the menu, got screen %d", a.m.screen)
	}
}

func TestQuickStyles_NameWhatTheirPresetSets(t *testing.T) {
	for _, style := range quickStyleOptions {
		a := newApp(t)
		if err := cli.RunInit([]string{"--preset=" + string(style.preset)}, &strings.Builder{}); err != nil {
			t.Fatal(err)
		}
		if cfg := a.saved(); cfg.Methodology != style.methodology || cfg.ModelTier != style.tier {
			t.Errorf("%s sets %s and %s, but the option says %s and %s", style.preset, cfg.Methodology, cfg.ModelTier, style.methodology, style.tier)
		}
	}
}

func TestChangeSetup_AC_6_SaysWhatStayedAndHowToUndo(t *testing.T) {
	for _, applies := range []bool{true, false} {
		a := newAppliedApp(t, "--agents=opencode,claude-code", "--mcp=context7,sentry")
		a.write("go.mod", "module example.com/found\n")
		cfg := a.saved()
		cfg.Meta.Name = "shop"
		if err := config.SaveProject(a.project, cfg); err != nil {
			t.Fatal(err)
		}
		a.openMenu()
		a.press("3")
		for a.m.screen != screenQuickSummary {
			if a.m.screen == screenQuickAgents {
				a.press("down", " ")
			}
			a.press("enter")
		}
		a.press("enter")
		a.wait("the review", on(screenReview))
		if applies {
			a.press("y")
			a.wait("the end of the setup", on(screenQuickDone))
		} else {
			a.press("esc")
			a.wait("the canceled screen", on(screenApplyCanceled))
		}
		a.shows("Good to know", `name "shop" (found "found")`)
		a.press("G")
		a.shows("squadai restore")
	}
}

func TestChangeSetup_StartsFromTheAnswersAndStoresEveryChange(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code,codex", "--mcp=context7,sentry")
	cfg := a.saved()
	cfg.MCP["my-own"] = domain.MCPServerDef{Type: "local", Command: []string{"mine"}, Enabled: true}
	cfg.Team["reviewer"] = domain.TeamRole{Description: "customized", Model: "standard"}
	if err := config.SaveProject(a.project, cfg); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.press("3")
	a.shows("Your setup now", "context7", "sentry", "my-own")
	a.press("enter")
	a.shows("[✓] Claude Code", "[✓] Codex", "[ ] Grok Build (Cursor)")
	a.press("enter")
	if style := quickStyleOptions[a.m.listCursor]; style.preset != domain.PresetSoloPower {
		t.Errorf("the cursor must be on the current way of working, got %s", style.label)
	}

	a.press("enter", "enter")
	a.finishSetup()
	same := a.saved()
	if same.Team["reviewer"].Description != "customized" {
		t.Error("answers that did not change must keep the customized team")
	}
	if got := strings.Join(serversOn(same), ","); got != "context7,my-own,sentry" {
		t.Errorf("servers after no change: %s", got)
	}

	a.press("3", "enter", "G", " ", "enter", "enter")
	for a.m.listCursor = 0; quickExtraOptions[a.m.listCursor].key != "context7"; a.m.listCursor++ {
	}
	a.press(" ")
	for a.m.listCursor = 0; !quickExtraOptions[a.m.listCursor].isMemory; a.m.listCursor++ {
	}
	a.press(" ", "enter")
	a.finishSetup()
	got := a.saved()
	if tools := strings.Join(enabledTools(got), ","); tools != "claude-code,opencode" {
		t.Errorf("Codex was switched off, tools: %s", tools)
	}
	if servers := strings.Join(serversOn(got), ","); servers != "my-own,sentry" {
		t.Errorf("context7 was switched off, servers: %s", servers)
	}
	if got.Components["memory"].Enabled {
		t.Error("memory was switched off")
	}
	a.shows("✓ All 2 tools match")
}

func TestWizard_ChangesAnExistingSetup(t *testing.T) {
	a := newAppliedApp(t, "--preset=solo-power", "--agents=opencode,claude-code", "--mcp=context7")
	a.press("3", "j", "enter")
	if a.m.screen != screenInitPreset {
		t.Fatalf("got screen %d", a.m.screen)
	}
	for presetChoices[a.m.listCursor].value != domain.PresetLean {
		a.press("j")
	}
	for range 20 {
		if a.m.screen == screenInitInstallSummary {
			break
		}
		a.press("enter")
	}
	a.finishSetup()
	if cfg := a.saved(); cfg.Preset != domain.PresetLean || cfg.Methodology != domain.MethodologyConventional || cfg.ModelTier != domain.ModelTierStarter {
		t.Errorf("got %s %s %s, want what the lean preset sets", cfg.Preset, cfg.Methodology, cfg.ModelTier)
	}
}

func TestWizard_GoesThereAndBack(t *testing.T) {
	a := newApp(t).withAdapters(domain.AgentOpenCode)
	a.m = a.m.startWizard()
	a.m.listCursor = choiceIndex(presetChoices, domain.PresetCustom)
	var there []screen
	for range 20 {
		there = append(there, a.m.screen)
		if a.m.screen == screenInitInstallSummary {
			break
		}
		a.press("enter")
	}
	if !slices.Contains(there, screenInitMethodology) || !slices.Contains(there, screenInitPlugins) || there[len(there)-1] != screenInitInstallSummary {
		t.Fatalf("a custom setup asks everything, got %v", there)
	}
	for i := len(there) - 2; i >= 0; i-- {
		a.press("esc")
		if a.m.screen != there[i] {
			t.Fatalf("esc went to screen %d, want %d", a.m.screen, there[i])
		}
	}
	a.press("esc")
	if a.m.screen != screenMenu {
		t.Errorf("esc on the first question must go to the menu, got screen %d", a.m.screen)
	}
}

func TestBuildInitArgs(t *testing.T) {
	base := func() Model {
		m := NewModel("1.0.0", nil, t.TempDir())
		m.setupPreset, m.methodology, m.modelTier = domain.PresetSoloPower, domain.MethodologyTDD, domain.ModelTierBalanced
		m.agentSelections = map[string]bool{"opencode": true, "pi": true, "codex": false}
		m.mcpSelections = map[string]bool{"context7": true, "sentry": false}
		return m
	}
	all := "--methodology=tdd --model-tier=balanced --preset=solo-power --mcp=context7 --agents=opencode,pi"
	for name, tc := range map[string]struct {
		change func(*Model)
		want   string
	}{
		"new setup":       {func(*Model) {}, all},
		"no servers":      {func(m *Model) { m.mcpSelections = map[string]bool{"context7": false} }, strings.Replace(all, "context7", "none", 1)},
		"custom preset":   {func(m *Model) { m.setupPreset = domain.PresetCustom }, strings.Replace(all, " --preset=solo-power", "", 1)},
		"no memory":       {func(m *Model) { m.projectMemoryEnabled = false }, all + " --without-memory"},
		"no memory files": {func(m *Model) { m.projectMemoryScaffold = false }, all + " --no-memory-scaffold"},
		"no permissions":  {func(m *Model) { m.permissionsEnabled = false }, all + " --no-permissions"},
		"plugins": {func(m *Model) {
			m.pluginSelections = map[string]bool{"code-review": true, "my-own": true, "off": false}
		},
			strings.Replace(all, " --agents", " --plugins=code-review --agents", 1)},
		"nothing changed": {func(m *Model) {
			m.before = &domain.ProjectConfig{Preset: m.setupPreset, Methodology: m.methodology, ModelTier: m.modelTier}
		}, "--merge --mcp=context7 --agents=opencode,pi"},
		"only the way of working changed": {func(m *Model) {
			m.before = &domain.ProjectConfig{Preset: m.setupPreset, Methodology: domain.MethodologySDD, ModelTier: m.modelTier}
		}, "--merge --methodology=tdd --mcp=context7 --agents=opencode,pi"},
	} {
		m := base()
		tc.change(&m)
		if got := strings.Join(m.buildInitArgs(), " "); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want)
		}
	}
}

func TestSetupPage_ShowsTheSavedSetup(t *testing.T) {
	a := newSetUpApp(t, "--methodology=sdd", "--agents=opencode", "--mcp=context7", "--plugins=code-review")
	before := strings.Join(a.m.buildInitArgs(), " ")
	a.press("3")
	a.shows("Your setup now", "spec-writer", "context7", "code-review")
	a.hides("sentry", "superpowers")
	if after := strings.Join(a.m.buildInitArgs(), " "); after != before {
		t.Errorf("looking at the setup changed the next one from %q to %q", before, after)
	}
}

func TestSkills_Browse(t *testing.T) {
	a := newSetUpApp(t)
	a.press("4")
	first := a.m.skillCat.Categories[0]
	a.shows(first.Name, "› "+first.Skills[0].Name)
	for range a.m.skillCat.Categories {
		a.press("tab")
	}
	if a.m.skillCatCursor != 0 {
		t.Errorf("tab goes around the categories, got %d", a.m.skillCatCursor)
	}
	a.press("shift+tab")
	last := a.m.skillCat.Categories[len(a.m.skillCat.Categories)-1]
	a.shows("› " + last.Skills[0].Name)

	t.Setenv("PATH", t.TempDir())
	a.press("enter")
	a.shows("npx is not installed")
	a.press("y")
	if a.m.screen != screenSkillInstallConfirm {
		t.Error("without npx nothing can be installed")
	}
}

func TestInitialScreen_AsksOnlyWithoutASetup(t *testing.T) {
	a := newApp(t)
	if m := firstModel("1.0.0", a.home); m.screen != screenQuickAgents || !m.agentSelections["claude-code"] || m.agentSelections["pi"] {
		t.Errorf("a new project starts with the questions and the tools found here, got screen %d with %v", m.screen, m.agentSelections)
	}
	if err := cli.RunInit(nil, &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	m := firstModel("1.0.0", a.home)
	if m.screen != screenMenu || m.Init() == nil {
		t.Errorf("a project with a setup starts at home and looks at its files, got screen %d", m.screen)
	}
}
