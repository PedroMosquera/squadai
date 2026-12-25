package tui

import (
	"fmt"
	"os"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// choice is one answer to a question that takes exactly one.
type choice[T any] struct {
	value       T
	label, desc string
}

var presetChoices = []choice[domain.SetupPreset]{
	{domain.PresetFullSquad, "Full squad", "Spec-driven with 8 roles, balanced models and every component."},
	{domain.PresetLean, "Lean", "Conventional with 4 roles and low-cost models. Rules, memory and standards only."},
	{domain.PresetCustom, "Custom", "Choose the way of working, models, servers and plugins yourself."},
}

var methodologyChoices = []choice[domain.Methodology]{
	{domain.MethodologyTDD, "Test-driven", "Tests come before the code."},
	{domain.MethodologySDD, "Spec-driven", "A written spec comes before the code."},
	{domain.MethodologyConventional, "Conventional", "Plan, build and review, without extra process."},
}

var modelTierChoices = []choice[domain.ModelTier]{
	{domain.ModelTierBalanced, "Balanced", "Mid-tier models, with stronger ones for architecture and hard debugging. Recommended."},
	{domain.ModelTierPerformance, "Performance", "The most capable model everywhere. Costs the most."},
	{domain.ModelTierStarter, "Starter", "The cheapest model that can do the task."},
	{domain.ModelTierManual, "Manual", "No advice about models. You choose them in each tool."},
}

func choiceOptions[T any](choices []choice[T]) []option {
	var out []option
	for _, c := range choices {
		out = append(out, option{label: c.label, desc: c.desc})
	}
	return out
}

func choiceIndex[T comparable](choices []choice[T], value T) int {
	for i, c := range choices {
		if c.value == value {
			return i
		}
	}
	return 0
}

func choiceLabel[T comparable](choices []choice[T], value T) string {
	for _, c := range choices {
		if c.value == value {
			return c.label
		}
	}
	return fmt.Sprint(value)
}

// ─── change setup ────────────────────────────────────────────────────────────

var setupOptions = []option{
	{label: "Quick questions", desc: "Tools, way of working and extras."},
	{label: "Every choice", desc: "Also roles, models, all servers, plugins and memory."},
}

func (m Model) handleSetupKey(key string) (tea.Model, tea.Cmd) {
	if next, ok := moveCursor(key, m.listCursor, len(setupOptions)); ok {
		m.listCursor = next
		return m, nil
	}
	switch key {
	case "enter":
		if m.listCursor == 0 {
			return m.startQuickSetup(true), nil
		}
		return m.startWizard(), nil
	case "esc", "q":
		return m.toMenu()
	}
	return m, nil
}

// setupPage shows the setup the project has and offers the ways to change it.
func (m Model) setupPage() page {
	width := m.canvas().inner()
	p := page{title: "Change setup", side: projectName(), keys: []keyHint{{"↑↓", "move"}, {"enter", "start"}, {"esc", "menu"}}}
	p.add(headingStyle.Render("What do you want to change?"), mutedStyle.Render("Both start from the answers you have now."), "")
	p.list(optionList(setupOptions, m.listCursor, width))
	p.add("", headingStyle.Render("Your setup now"))
	cfg := m.home.config
	switch {
	case m.home.err != nil:
		p.add(styled(errorStyle, wrap("✗ Could not read it: "+visible(m.home.err.Error()), width))...)
		return p
	case cfg == nil:
		p.add(mutedStyle.Render("Reading it"))
		return p
	}

	tools := make(map[string]bool)
	for _, t := range m.home.tools {
		tools[t.Agent] = t.Enabled
	}
	var servers, plugins []string
	for _, name := range sortedKeys(cfg.MCP) {
		if cfg.Components[string(domain.ComponentMCP)].Enabled && cfg.MCP[name].Enabled {
			servers = append(servers, name)
		}
	}
	for _, name := range sortedKeys(cfg.Plugins) {
		if cfg.Components[string(domain.ComponentPlugins)].Enabled && cfg.Plugins[name].Enabled {
			plugins = append(plugins, name)
		}
	}
	working, roles := "not chosen", "none"
	if cfg.Methodology != "" {
		working = choiceLabel(methodologyChoices, cfg.Methodology)
		team := cfg.Team
		if len(team) == 0 {
			team = domain.DefaultTeam(cfg.Methodology)
		}
		roles = joinOr(sortedKeys(team), "none")
	}
	models := "not chosen"
	if cfg.ModelTier != "" {
		models = choiceLabel(modelTierChoices, cfg.ModelTier)
	}
	p.add(facts(width,
		[2]string{"Tools", joinOr(agentNames(tools), "none")},
		[2]string{"Way of working", visible(working)},
		[2]string{"Roles", visible(roles)},
		[2]string{"Models", visible(models)},
		[2]string{"Servers", visible(joinOr(servers, "none"))},
		[2]string{"Plugins", visible(joinOr(plugins, "none"))},
		[2]string{"Settings from", string(cfg.Mode) + " configuration"},
	)...)
	return p
}

// ─── full setup ──────────────────────────────────────────────────────────────

// startWizard opens the full setup. In a project that has a setup it starts
// from the answers there.
func (m Model) startWizard() Model {
	m = m.withAnswers(projectConfigured(workingDir()))
	if m.before != nil && !slices.ContainsFunc(presetChoices, func(c choice[domain.SetupPreset]) bool { return c.value == m.setupPreset }) {
		m.setupPreset = domain.PresetCustom
	}
	return m.showStep(screenInitPreset)
}

// withAnswers fills the setup answers: with those of the project's setup when
// change is set, and with the defaults for a new one otherwise.
func (m Model) withAnswers(change bool) Model {
	m.setupFlow = false
	m.before = nil
	m.setupPreset, m.methodology, m.modelTier = "", "", ""
	m.agentSelections = detectedSelections(m.adapters)
	m.mcpSelections = catalogPreCheckedSelections()
	m.pluginSelections = make(map[string]bool)
	m.projectMemoryEnabled = true
	m.projectMemoryScaffold = true
	m.startWithOrchestrator = m.agentSelections[string(domain.AgentClaudeCode)]
	if !change {
		return m
	}
	cfg, err := config.LoadProject(workingDir())
	if err != nil {
		return m
	}
	m.before = cfg
	m.setupPreset, m.methodology, m.modelTier = cfg.Preset, cfg.Methodology, cfg.ModelTier
	if !presetFits(cfg.Preset, cfg.Methodology, cfg.ModelTier) {
		m.setupPreset = domain.PresetCustom
	}
	for _, id := range allCanonicalAgents {
		m.agentSelections[string(id)] = cfg.Adapters[string(id)].Enabled
	}
	for name := range m.mcpSelections {
		m.mcpSelections[name] = cfg.Components[string(domain.ComponentMCP)].Enabled && cfg.MCP[name].Enabled
	}
	for name, plugin := range cfg.Plugins {
		m.pluginSelections[name] = cfg.Components[string(domain.ComponentPlugins)].Enabled && plugin.Enabled
	}
	if answer := cfg.Claude.StartWithOrchestrator; answer != nil {
		m.startWithOrchestrator = *answer
	} else if cfg.Adapters[string(domain.AgentClaudeCode)].Enabled {
		m.startWithOrchestrator = cli.ClaudeStartAgent(workingDir()) == "orchestrator"
	}
	m.projectMemoryEnabled = cfg.Components[string(domain.ComponentMemory)].Enabled
	return m
}

// presetFits reports whether the answers are still the ones the preset stands
// for. Custom fits everything.
func presetFits(preset domain.SetupPreset, methodology domain.Methodology, tier domain.ModelTier) bool {
	m, t, known := preset.Defaults()
	return !known || m == methodology && t == tier
}

func detectedSelections(adapters []domain.Adapter) map[string]bool {
	sel := make(map[string]bool)
	for _, a := range adapters {
		sel[string(a.ID())] = true
	}
	return sel
}

// wizardSteps lists the screens of the full setup for the answers so far.
func (m Model) wizardSteps() []screen {
	custom := m.setupPreset == domain.PresetCustom
	steps := []screen{screenInitPreset, screenInitAdapters}
	if m.agentSelections[string(domain.AgentClaudeCode)] {
		steps = append(steps, screenClaudeDefaultAgent)
	}
	if custom {
		steps = append(steps, screenInitMethodology, screenInitModelTier)
	}
	steps = append(steps, screenInitMCP)
	if custom {
		steps = append(steps, screenInitPlugins)
	}
	steps = append(steps, screenInitProjectMemory)
	if m.projectMemoryEnabled && !m.projectMemoryPathExists {
		steps = append(steps, screenInitProjectMemoryScaffold)
	}
	return append(steps, screenInitInstallSummary)
}

func (m Model) wizardIndex() int {
	for i, s := range m.wizardSteps() {
		if s == m.screen {
			return i
		}
	}
	return 0
}

// moveStep goes to the next or the previous screen of the full setup.
func (m Model) moveStep(by int) (Model, tea.Cmd) {
	steps := m.wizardSteps()
	next := m.wizardIndex() + by
	if next < 0 {
		return m.toMenu()
	}
	return m.showStep(steps[min(next, len(steps)-1)]), nil
}

// showStep opens a screen of the full setup with the cursor on its answer.
func (m Model) showStep(s screen) Model {
	m = m.show(s)
	switch s {
	case screenInitPreset:
		m.listCursor = choiceIndex(presetChoices, m.setupPreset)
	case screenClaudeDefaultAgent:
		m.listCursor = noIndex(m.startWithOrchestrator)
	case screenInitMethodology:
		m.listCursor = choiceIndex(methodologyChoices, m.methodology)
	case screenInitModelTier:
		m.listCursor = choiceIndex(modelTierChoices, m.modelTier)
	case screenInitProjectMemory:
		_, err := os.Stat("docs/memory")
		m.projectMemoryPathExists = err == nil
		m.listCursor = noIndex(m.projectMemoryEnabled)
	case screenInitProjectMemoryScaffold:
		m.listCursor = noIndex(m.projectMemoryScaffold)
	}
	return m
}

// noIndex is the row of a yes or no answer: yes comes first.
func noIndex(yes bool) int {
	if yes {
		return 0
	}
	return 1
}

// wizardQuestion describes the current screen of the full setup.
type wizardQuestion struct {
	title, intro string
	options      []option
	multi        bool // space switches rows on and off
}

func (m Model) wizardPlugins() []string {
	return sortedKeys(cli.FilterPlugins(cli.AvailablePlugins(), m.adapters, m.methodology))
}

func (m Model) question() wizardQuestion {
	switch m.screen {
	case screenInitPreset:
		return wizardQuestion{title: "Where do you want to start?", options: choiceOptions(presetChoices)}
	case screenInitAdapters:
		return wizardQuestion{
			title:   "Which AI coding tools do you use?",
			options: m.agentOptions(),
			multi:   true,
		}
	case screenClaudeDefaultAgent:
		return wizardQuestion{
			title: "Should Claude Code start with the coordinator?",
			intro: "The coordinator plans the work and hands it to the other roles. Without this you start it with 'claude --agent orchestrator'.",
			options: []option{
				{label: "Yes", desc: "Every 'claude' session in this project starts with it."},
				{label: "No", desc: "Claude Code starts as usual."},
			},
		}
	case screenInitMethodology:
		options := choiceOptions(methodologyChoices)
		for i, c := range methodologyChoices {
			options[i].desc += " Roles: " + strings.Join(sortedKeys(domain.DefaultTeam(c.value)), ", ") + "."
		}
		return wizardQuestion{title: "How should your tools work?", options: options}
	case screenInitModelTier:
		return wizardQuestion{
			title:   "Which models should they use?",
			intro:   "SquadAI writes this as advice into your tools' instructions.",
			options: choiceOptions(modelTierChoices),
		}
	case screenInitMCP:
		q := wizardQuestion{title: "Which MCP servers do you want?", multi: true}
		for _, s := range domain.DefaultMCPCatalog() {
			desc := s.Description
			if s.RequiresAuth {
				desc += " (needs " + strings.Join(s.AuthEnvVars, ", ") + ")"
			}
			q.options = append(q.options, option{mark: checkMark(m.mcpSelections[s.Name]), label: s.Display(), desc: desc})
		}
		if m.mcpSelections["memory"] && m.projectMemoryEnabled {
			q.intro = "The memory server and SquadAI's project memory do not share data. Most projects need one of them."
		}
		return q
	case screenInitPlugins:
		q := wizardQuestion{title: "Which plugins do you want?", multi: true}
		all := cli.AvailablePlugins()
		for _, name := range m.wizardPlugins() {
			desc := all[name].Description
			if agents := all[name].SupportedAgents; len(agents) > 0 {
				desc += ". For " + strings.Join(agents, ", ")
			}
			q.options = append(q.options, option{mark: checkMark(m.pluginSelections[name]), label: name, desc: desc})
		}
		if len(q.options) == 0 {
			q.intro = "There are no plugins for the tools and the way of working you chose."
		} else if m.methodology == domain.MethodologyTDD {
			q.intro = "The superpowers plugin has its own test-driven process, so it is not offered here."
		}
		return q
	case screenInitProjectMemory:
		return wizardQuestion{
			title: "Should your tools keep a project memory?",
			intro: "It is a folder of notes about decisions and fixes, docs/memory/ in this project. Your tools read it before they start and suggest new notes when they finish.",
			options: []option{
				{label: "Yes", desc: "Your tools read it and add to it."},
				{label: "No", desc: "SquadAI does not create or fill it. Some role files still say how to use one."},
			},
		}
	case screenInitProjectMemoryScaffold:
		return wizardQuestion{
			title: "Create docs/memory/ for you?",
			intro: "It does not exist yet. SquadAI can create it with a README, an index and an inbox for drafts.",
			options: []option{
				{label: "Yes", desc: "Created as soon as you save this setup."},
				{label: "No", desc: "The memory stays empty until you create files there."},
			},
		}
	}
	return wizardQuestion{}
}

func (m Model) agentOptions() []option {
	found := detectedSelections(m.adapters)
	var out []option
	for i, id := range allCanonicalAgents {
		o := option{
			branch: treeGlyph(i, len(allCanonicalAgents)),
			mark:   checkMark(m.agentSelections[string(id)]),
			label:  agentDisplayName(id),
		}
		if !found[string(id)] {
			o.desc = "not found on this machine"
		}
		out = append(out, o)
	}
	return out
}

func (m Model) handleWizardKey(key string) (tea.Model, tea.Cmd) {
	if m.screen == screenInitInstallSummary {
		switch key {
		case "enter":
			if countSelected(m.agentSelections) == 0 {
				return m.showStep(screenInitAdapters), nil
			}
			return m.saveSetup()
		case "esc":
			return m.moveStep(-1)
		}
		return m, nil
	}

	q := m.question()
	if next, ok := moveCursor(key, m.listCursor, len(q.options)); ok {
		m.listCursor = next
		return m, nil
	}
	switch key {
	case " ":
		if q.multi {
			return m.toggle(), nil
		}
	case "y", "Y", "n", "N":
		if len(q.options) == 2 && q.options[0].label == "Yes" {
			m.listCursor = noIndex(key == "y" || key == "Y")
			return m.answer()
		}
	case "enter":
		return m.answer()
	case "esc":
		return m.moveStep(-1)
	}
	return m, nil
}

// toggle switches the row under the cursor on or off.
func (m Model) toggle() Model {
	flip := func(sel map[string]bool, key string) map[string]bool {
		out := make(map[string]bool, len(sel)+1)
		for k, v := range sel {
			out[k] = v
		}
		out[key] = !out[key]
		return out
	}
	switch m.screen {
	case screenInitAdapters, screenQuickAgents:
		m.agentSelections = flip(m.agentSelections, string(allCanonicalAgents[m.listCursor]))
	case screenInitMCP:
		m.mcpSelections = flip(m.mcpSelections, domain.DefaultMCPCatalog()[m.listCursor].Name)
	case screenInitPlugins:
		if names := m.wizardPlugins(); m.listCursor < len(names) {
			m.pluginSelections = flip(m.pluginSelections, names[m.listCursor])
		}
	case screenQuickExtras:
		m.quickExtras = flip(m.quickExtras, quickExtraOptions[m.listCursor].key)
	}
	return m
}

// answer takes the current answer and goes to the next screen.
func (m Model) answer() (Model, tea.Cmd) {
	yes := m.listCursor == 0
	switch m.screen {
	case screenInitPreset:
		m.setupPreset = presetChoices[m.listCursor].value
		if methodology, tier, ok := m.setupPreset.Defaults(); ok {
			m.methodology, m.modelTier = methodology, tier
		}
	case screenInitAdapters:
		if countSelected(m.agentSelections) == 0 {
			return m, nil
		}
	case screenClaudeDefaultAgent:
		m.startWithOrchestrator = yes
	case screenInitMethodology:
		m.methodology = methodologyChoices[m.listCursor].value
	case screenInitModelTier:
		m.modelTier = modelTierChoices[m.listCursor].value
	case screenInitProjectMemory:
		m.projectMemoryEnabled = yes
	case screenInitProjectMemoryScaffold:
		m.projectMemoryScaffold = yes
	}
	return m.moveStep(1)
}

func (m Model) wizardPage() page {
	width := m.canvas().inner()
	p := page{title: "Set up", side: fmt.Sprintf("step %d of %d", m.wizardIndex()+1, len(m.wizardSteps()))}
	if m.screen == screenInitInstallSummary {
		return m.wizardSummary(p, width)
	}
	if m.screen == screenInitPreset {
		p.side = "step 1"
	}

	q := m.question()
	p.add(headingStyle.Render(q.title))
	if q.intro != "" {
		p.add(styled(mutedStyle, wrap(q.intro, width))...)
	}
	if m.screen == screenInitAdapters {
		p.add(m.agentsNote())
	}
	p.add("")
	if len(q.options) > 0 {
		p.list(optionList(q.options, m.listCursor, width))
	}
	p.keys = []keyHint{{"↑↓", "move"}, {"enter", "choose"}, {"esc", "back"}}
	if q.multi {
		p.keys = []keyHint{{"↑↓", "move"}, {"space", "on or off"}, {"enter", "continue"}, {"esc", "back"}}
	}
	return p
}

func (m Model) agentsNote() string {
	if countSelected(m.agentSelections) == 0 {
		return warnStyle.Render("! Switch on at least one tool to continue.")
	}
	if m.before != nil {
		return mutedStyle.Render("The ones in your setup are switched on.")
	}
	return mutedStyle.Render("The ones found on this machine are switched on.")
}

func (m Model) wizardSummary(p page, width int) page {
	presetName := choiceLabel(presetChoices, m.setupPreset)
	if m.setupPreset == "" {
		presetName = "Custom"
	}
	memory := "off"
	if m.projectMemoryEnabled {
		memory = "on, in docs/memory/"
	}
	pairs := [][2]string{
		{"Tools", joinOr(agentNames(m.agentSelections), "none")},
		{"Start from", presetName},
	}
	if m.methodology != "" {
		pairs = append(pairs, [2]string{"Way of working", fmt.Sprintf("%s, %d roles",
			choiceLabel(methodologyChoices, m.methodology), len(domain.DefaultTeam(m.methodology)))})
	}
	pairs = append(pairs,
		[2]string{"Models", choiceLabel(modelTierChoices, m.modelTier)},
		[2]string{"Servers", joinOr(selectedKeys(m.mcpSelections), "none")},
		[2]string{"Plugins", joinOr(selectedKeys(m.pluginSelections), "none")},
		[2]string{"Memory", memory},
	)
	p.add(headingStyle.Render("Ready to set up"), "")
	p.add(facts(width, pairs...)...)
	p.add("")
	if note := m.startAgentNote(); note != "" {
		p.add(wrap(note, width)...)
	}
	p.add(m.afterSetup(width)...)
	p.scrolls = true
	p.keys = []keyHint{{"enter", "see the changes"}, {"esc", "back"}}
	return p
}

// afterSetup says what enter does on the last screen of a setup.
func (m Model) afterSetup(width int) []string {
	saved := "Your answers are saved in .squadai/ first"
	if _, err := os.Stat("docs/memory"); err != nil && m.projectMemoryEnabled && m.projectMemoryScaffold {
		saved += ", and docs/memory/ is created"
	}
	return styled(mutedStyle, wrap(saved+". Then you see every change to the files of your tools. They are written when you say yes, after a backup.", width))
}

// startAgentNote says how Claude Code starts with these answers, or nothing
// when it is not in the setup.
func (m Model) startAgentNote() string {
	own := cli.ClaudeStartAgent(workingDir())
	switch {
	case !m.agentSelections[string(domain.AgentClaudeCode)]:
		return ""
	case own != "" && own != "orchestrator":
		return "Claude Code keeps starting with your own agent, " + visible(own) + "."
	case m.startWithOrchestrator:
		return "Claude Code will start with the SquadAI coordinator, which hands work to the other roles."
	}
	return "Claude Code starts as usual, without the SquadAI coordinator."
}

// catalogPreCheckedSelections builds the initial mcpSelections map from the
// curated catalog, pre-selecting all entries that have PreChecked == true.
func catalogPreCheckedSelections() map[string]bool {
	sel := make(map[string]bool)
	for _, s := range domain.DefaultMCPCatalog() {
		sel[s.Name] = s.PreChecked
	}
	return sel
}

// buildInitArgs turns the answers that changed into arguments for `squadai init`.
func (m Model) buildInitArgs() []string {
	var args []string
	before := domain.ProjectConfig{}
	if m.before != nil {
		before = *m.before
		args = append(args, "--merge")
	}
	if m.methodology != before.Methodology {
		args = append(args, "--methodology="+string(m.methodology))
	}
	if m.modelTier != before.ModelTier {
		args = append(args, "--model-tier="+string(m.modelTier))
	}
	if preset := m.presetToSave(before.Preset); preset != before.Preset {
		args = append(args, "--preset="+string(preset))
	}
	if m.mcpSelections != nil {
		// Without the flag init adds every recommended server.
		servers := selectedKeys(m.mcpSelections)
		if len(servers) == 0 {
			servers = []string{"none"}
		}
		args = append(args, "--mcp="+strings.Join(servers, ","))
	}
	var plugins []string
	known := cli.AvailablePlugins()
	for _, name := range selectedKeys(m.pluginSelections) {
		if _, ok := known[name]; ok {
			plugins = append(plugins, name)
		}
	}
	if len(plugins) > 0 {
		args = append(args, "--plugins="+strings.Join(plugins, ","))
	}
	if tools := selectedKeys(m.agentSelections); len(tools) > 0 && len(tools) < len(allCanonicalAgents) {
		args = append(args, "--agents="+strings.Join(tools, ","))
	}
	if !m.permissionsEnabled {
		args = append(args, "--no-permissions")
	}
	if !m.projectMemoryEnabled {
		args = append(args, "--without-memory")
	} else if !m.projectMemoryScaffold {
		args = append(args, "--no-memory-scaffold")
	}
	return args
}

// presetToSave keeps the saved name while its answers did not change, because
// the full setup calls every preset that it does not offer "custom".
func (m Model) presetToSave(saved domain.SetupPreset) domain.SetupPreset {
	custom := m.setupPreset == domain.PresetCustom
	if custom && (saved == "" || presetFits(saved, m.methodology, m.modelTier)) {
		return saved
	}
	return m.setupPreset
}

// authNotes explains what the selected servers need before they work.
func authNotes(mcpSelections map[string]bool, width int) []string {
	var lines []string
	for _, s := range domain.DefaultMCPCatalog() {
		if !s.RequiresAuth || !mcpSelections[s.Name] {
			continue
		}
		if len(lines) == 0 {
			lines = append(lines, headingStyle.Render("Before these servers work"))
		}
		lines = append(lines, "  "+s.Display())
		pairs := [][2]string{{"Set", strings.Join(s.AuthEnvVars, ", ")}}
		if s.SetupURL != "" {
			pairs = append(pairs, [2]string{"Get it at", s.SetupURL})
		}
		if s.SetupHint != "" {
			pairs = append(pairs, [2]string{"Hint", s.SetupHint})
		}
		lines = append(lines, indent(facts(width-4, pairs...), "    ")...)
	}
	return lines
}
