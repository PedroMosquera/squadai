package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/doctor"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

// Ensure badgeDisabledStyle is used (it renders unchecked checkboxes).
var _ = badgeDisabledStyle

// allCanonicalAgents lists every supported agent in fixed display order.
var allCanonicalAgents = []domain.AgentID{
	domain.AgentOpenCode,
	domain.AgentClaudeCode,
	domain.AgentVSCodeCopilot,
	domain.AgentCursor,
	domain.AgentWindsurf,
	domain.AgentPi,
	domain.AgentCodex,
}

// screen tracks which screen is active.
type screen int

const (
	screenMenu screen = iota
	screenRunning
	screenResult
	screenInitMethodology
	screenTeamStatus
	screenInitMCP
	screenInitPlugins
	screenInitProjectMemory         // project-memory toggle
	screenInitProjectMemoryScaffold // conditional: prompt to scaffold when path missing
	screenInitModelTier
	screenInitAdapters       // agent selection checkboxes
	screenInitPreset         // setup preset radio (full-squad / lean / custom)
	screenInitInstallSummary // review and confirm before applying
	screenSkillBrowser
	screenSkillInstallConfirm // "Install skill X?" Y/N confirmation
	screenInitApplyPrompt     // "Apply now?" prompt after successful init
	screenRemoveConfirm       // "Remove SquadAI config" confirmation screen
	screenClaudeDefaultAgent  // "Set orchestrator as default Claude agent?" yes/no
	screenDoctor              // pre-flight diagnostics screen
	screenWatch               // live drift monitor
	screenAudit               // governance audit log
	screenQuickAgents         // quick track Q1: which AI tools do you use
	screenQuickStyle          // quick track Q2: how do you like to work
	screenQuickExtras         // quick track Q3: optional extras
	screenQuickSummary        // quick track Q4: ready to set up
	screenQuickDone           // quick track: post-apply success screen
)

// skillEntry is a single skill in the curated catalog.
type skillEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Install     string `json:"install"` // owner/repo@skill identifier passed to `npx skills add`
}

// skillCategory groups related skills.
type skillCategory struct {
	Name   string       `json:"name"`
	Skills []skillEntry `json:"skills"`
}

// skillCatalog is the top-level structure of skills/catalog.json.
type skillCatalog struct {
	Categories     []skillCategory `json:"categories"`
	InstallCommand string          `json:"install_command"`
	SearchCommand  string          `json:"search_command"`
	BrowseURL      string          `json:"browse_url"`
}

// loadSkillCatalog reads and parses the embedded skills/catalog.json.
func loadSkillCatalog() (skillCatalog, error) {
	raw, err := assets.Read("skills/catalog.json")
	if err != nil {
		return skillCatalog{}, fmt.Errorf("load skill catalog: %w", err)
	}
	var cat skillCatalog
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return skillCatalog{}, fmt.Errorf("parse skill catalog: %w", err)
	}
	// Sort categories and their skills deterministically.
	sort.Slice(cat.Categories, func(i, j int) bool {
		return cat.Categories[i].Name < cat.Categories[j].Name
	})
	for ci := range cat.Categories {
		sort.Slice(cat.Categories[ci].Skills, func(i, j int) bool {
			return cat.Categories[ci].Skills[i].Name < cat.Categories[ci].Skills[j].Name
		})
	}
	return cat, nil
}

// Model is the bubbletea model for the TUI.
type Model struct {
	version  string
	mode     domain.OperationalMode
	adapters []domain.Adapter
	homeDir  string

	width  int
	height int

	screen   screen
	cursor   int
	output   string
	err      error
	quitting bool

	// Init wizard state.
	methodology        domain.Methodology
	initCursor         int
	mcpSelections      map[string]bool
	pluginSelections   map[string]bool
	permissionsEnabled bool // security overlay: deny .env reads, confirm dangerous commands
	modelTier          domain.ModelTier

	// Agent selection and preset (new screens).
	agentSelections map[string]bool    // key=AgentID string, val=selected
	setupPreset     domain.SetupPreset // "full-squad", "lean", "custom"

	// Project memory wizard state.
	projectMemoryEnabled    bool // whether to enable the memory scaffold
	projectMemoryScaffold   bool // whether to scaffold the memory folder
	projectMemoryPathExists bool // whether docs/memory/ already exists

	// Skill browser state.
	skillCat         skillCatalog
	skillCatErr      error
	skillCatCursor   int // selected category index
	skillScrollIndex int // first visible skill within the current category

	// Skill install confirmation state.
	pendingSkillName string // skill name awaiting install confirmation
	pendingSkillCmd  string // full shell command that will be executed on confirm

	// Init apply-prompt state.
	initJustCompleted bool   // set before launching init; triggers apply-prompt on success
	initOutput        string // stores init output while on apply-prompt screen

	// Claude default agent prompt state.
	setClaudeDefaultAgent bool // whether to write .claude/settings.json "agent" field

	// Remove confirmation state.
	removePreview string // dry-run output shown on confirmation screen

	// Doctor screen state.
	doctorResults []doctor.CheckResult
	doctorFixMsg  string // message shown after auto-fix attempt

	// Apply-with-progress state.
	// applyProgressCh is the live event channel while apply runs; it is reset to
	// nil once the Exec-backed run returns, so no later listener can park on a
	// closed channel. Exec suspends the dashboard, so events are not rendered
	// live during the run; the last window is replayed on the result screen.
	applyProgressCh <-chan pipeline.Event // receives events while apply runs
	applyEvents     []pipeline.Event      // accumulated recent events
	applyTotal      int                   // total steps, set on EventPipelineStart

	// Drift badge shown on the menu screen.
	driftBadgeReady bool
	driftBadgeCount int // number of drifted files; 0 + ready = clean

	// Watch screen state.
	watchResults  []governance.DriftResult
	watchChecking bool
	watchLastAt   time.Time

	// Audit screen state.
	auditEvents []governance.Event
	auditErr    error
	auditScroll int

	// Quick-track state.
	quickExtras map[string]bool // extras selection keyed by quickExtraOptions key
	quickMerge  bool            // re-run from menu: pass --merge to init
	quickFlow   bool            // apply currently chained from quick setup
}

// NewModel creates a TUI model with the given state.
func NewModel(version string, mode domain.OperationalMode, adapters []domain.Adapter, homeDir string) Model {
	return Model{
		version:               version,
		mode:                  mode,
		adapters:              adapters,
		homeDir:               homeDir,
		screen:                screenMenu,
		cursor:                firstSelectableMenuRow(),
		modelTier:             domain.ModelTierBalanced,
		permissionsEnabled:    true, // security overlay is on by default
		projectMemoryEnabled:  true, // memory scaffold is on by default
		projectMemoryScaffold: true, // scaffold docs/memory unless the user declines
	}
}

// initialScreen decides which screen the TUI starts on. First run (no
// .squadai/project.json in the working directory) starts the quick setup
// track; an initialized project lands on the grouped menu.
func initialScreen(cwd string) screen {
	if cwd == "" {
		return screenQuickAgents
	}
	if _, err := os.Stat(filepath.Join(cwd, ".squadai", "project.json")); err == nil {
		return screenMenu
	}
	return screenQuickAgents
}

// commandResult carries the output of a CLI command execution.
type commandResult struct {
	output string
	err    error

	// fromApply marks a result produced by the Exec-backed apply run. Such a
	// result also carries the progress window captured during the run, replayed
	// onto the result screen because Exec suspends live rendering.
	fromApply   bool
	applyEvents []pipeline.Event
	applyTotal  int
}

// doctorCheckResult carries doctor check results from a tea.Cmd.
type doctorCheckResult struct {
	results []doctor.CheckResult
	err     error
}

// doctorFixDone carries the message to display after --fix attempt.
type doctorFixDone struct {
	msg string
}

// pipelineEventMsg wraps a single pipeline.Event received during apply.
type pipelineEventMsg struct {
	event pipeline.Event
}

// driftBadgeMsg carries the result of the background drift check for the menu badge.
type driftBadgeMsg struct {
	count int
	err   error
}

// watchDriftMsg carries a fresh drift check result for the watch screen.
type watchDriftMsg struct {
	results []governance.DriftResult
	at      time.Time
}

// watchTickMsg triggers the next drift poll on the watch screen.
type watchTickMsg struct{}

// auditLoadedMsg carries the audit log events loaded for the audit screen.
type auditLoadedMsg struct {
	events []governance.Event
	err    error
}

// toMenu transitions the model to the main menu and fires a background drift
// check so the badge is always fresh when the user lands on the menu.
func (m Model) toMenu() (Model, tea.Cmd) {
	m.screen = screenMenu
	if rows := menuRows(); m.cursor < 0 || m.cursor >= len(rows) || !rows[m.cursor].selectable() {
		m.cursor = firstSelectableMenuRow()
	}
	m.driftBadgeReady = false
	return m, m.runDriftBadgeCmd()
}

// listenForPipelineEvent returns a tea.Cmd that reads one event from ch and
// returns it as a pipelineEventMsg. When ch is closed the command returns nil.
func listenForPipelineEvent(ch <-chan pipeline.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return pipelineEventMsg{event: ev}
	}
}

// Init is the bubbletea init function. When starting directly on the menu
// (initialized project) it fires the background drift check for the badge.
func (m Model) Init() tea.Cmd {
	if m.screen == screenMenu {
		return m.runDriftBadgeCmd()
	}
	return nil
}

// Update handles messages and key presses.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case commandResult:
		m.output = msg.output
		m.err = msg.err
		if msg.fromApply {
			// The Exec-backed run has finished (and closed its channel). Drop
			// the live wiring so nothing can later listen on a closed channel,
			// then replay the captured progress window on the result screen.
			m.applyProgressCh = nil
			m.applyTotal = msg.applyTotal
			m.applyEvents = msg.applyEvents
		}
		if m.quickFlow {
			// Apply finished as part of the quick setup chain.
			m.quickFlow = false
			if msg.err == nil {
				m.screen = screenQuickDone
			} else {
				m.screen = screenResult
			}
			return m, nil
		}
		if m.initJustCompleted && msg.err == nil {
			// Init succeeded — offer the apply-now prompt.
			m.initOutput = msg.output
			m.initJustCompleted = false
			m.screen = screenInitApplyPrompt
		} else {
			m.initJustCompleted = false
			m.screen = screenResult
		}
		return m, nil
	case quickInitDoneMsg:
		if msg.err != nil {
			m.quickFlow = false
			m.output = msg.output
			m.err = msg.err
			m.screen = screenResult
			return m, nil
		}
		// Init succeeded — chain apply with live progress.
		m.initOutput = msg.output
		m.screen = screenRunning
		cmd := m.runApplyWithProgress()
		return m, cmd
	case doctorCheckResult:
		m.doctorResults = msg.results
		// Stay on screenDoctor (was already set when cmd was launched).
		return m, nil
	case doctorFixDone:
		m.doctorFixMsg = msg.msg
		return m, nil
	case driftBadgeMsg:
		m.driftBadgeReady = true
		m.driftBadgeCount = msg.count
		return m, nil
	case watchDriftMsg:
		if m.screen == screenWatch {
			m.watchResults = msg.results
			m.watchChecking = false
			m.watchLastAt = msg.at
			return m, tea.Tick(3*time.Second, func(time.Time) tea.Msg { return watchTickMsg{} })
		}
		return m, nil
	case watchTickMsg:
		if m.screen == screenWatch {
			m.watchChecking = true
			return m, m.runWatchDriftCmd()
		}
		return m, nil
	case auditLoadedMsg:
		m.auditEvents = msg.events
		m.auditErr = msg.err
		m.auditScroll = 0
		return m, nil
	case pipelineEventMsg:
		ev := msg.event
		if ev.Type == pipeline.EventPipelineStart {
			m.applyTotal = ev.Total
		}
		// Keep a rolling window of the last 8 events for display.
		m.applyEvents = append(m.applyEvents, ev)
		if len(m.applyEvents) > 8 {
			m.applyEvents = m.applyEvents[len(m.applyEvents)-8:]
		}
		// Schedule the next read from the channel. A nil channel means the
		// apply run is over and its channel was already closed; do not park a
		// listener on it.
		if m.applyProgressCh == nil {
			return m, nil
		}
		return m, listenForPipelineEvent(m.applyProgressCh)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Global quit shortcuts.
	if key == "ctrl+c" {
		m.quitting = true
		return m, tea.Quit
	}

	switch m.screen {
	case screenMenu:
		return m.handleMenuKey(key)

	case screenQuickAgents:
		return m.handleQuickAgentsKey(key)

	case screenQuickStyle:
		return m.handleQuickStyleKey(key)

	case screenQuickExtras:
		return m.handleQuickExtrasKey(key)

	case screenQuickSummary:
		return m.handleQuickSummaryKey(key)

	case screenQuickDone:
		// Any key returns to the menu.
		return m.toMenu()

	case screenResult:
		// Any key returns to menu.
		m.output = ""
		m.err = nil
		return m.toMenu()

	case screenRunning:
		// Ignore input while running.

	case screenInitMethodology:
		methodologies := []domain.Methodology{
			domain.MethodologyTDD,
			domain.MethodologySDD,
			domain.MethodologyConventional,
		}
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(methodologies)-1 {
				m.initCursor++
			}
		case "enter":
			m.methodology = methodologies[m.initCursor]
			m.initCursor = 0
			m.screen = screenInitModelTier
			return m, nil
		case "esc":
			m.initCursor = 0
			m.screen = screenInitAdapters
			return m, nil
		}

	case screenTeamStatus:
		switch key {
		case "esc", "enter", "q":
			return m.toMenu()
		}

	case screenDoctor:
		switch key {
		case "f":
			if len(m.doctorResults) > 0 {
				return m, m.runDoctorFixCmd()
			}
		case "esc", "q":
			m.doctorResults = nil
			m.doctorFixMsg = ""
			return m.toMenu()
		}

	case screenWatch:
		switch key {
		case "esc", "q":
			return m.toMenu()
		}

	case screenAudit:
		switch key {
		case "up", "k":
			if m.auditScroll > 0 {
				m.auditScroll--
			}
		case "down", "j":
			maxScroll := len(m.auditEvents) - 10
			if maxScroll < 0 {
				maxScroll = 0
			}
			if m.auditScroll < maxScroll {
				m.auditScroll++
			}
		case "esc", "q":
			return m.toMenu()
		}

	case screenInitMCP:
		catalog := domain.DefaultMCPCatalog()
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(catalog)-1 {
				m.initCursor++
			}
		case " ":
			if len(catalog) > 0 && m.mcpSelections != nil {
				name := catalog[m.initCursor].Name
				m.mcpSelections[name] = !m.mcpSelections[name]
			}
		case "enter":
			m.initCursor = 0
			if m.setupPreset == domain.PresetCustom {
				m.pluginSelections = make(map[string]bool)
				m.screen = screenInitPlugins
			} else {
				// Non-custom: skip plugins, go directly to project memory.
				if _, err := os.Stat("docs/memory"); err == nil {
					m.projectMemoryPathExists = true
				} else {
					m.projectMemoryPathExists = false
				}
				m.screen = screenInitProjectMemory
			}
			return m, nil
		case "esc":
			m.initCursor = 0
			if m.setupPreset == domain.PresetCustom {
				m.screen = screenInitModelTier
			} else {
				m.screen = screenInitAdapters
			}
			return m, nil
		}

	case screenInitPlugins:
		filtered := cli.FilterPlugins(cli.AvailablePlugins(), m.adapters, m.methodology)
		pluginNames := sortedKeys(filtered)
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(pluginNames)-1 {
				m.initCursor++
			}
		case " ":
			if len(pluginNames) > 0 && m.pluginSelections != nil {
				name := pluginNames[m.initCursor]
				m.pluginSelections[name] = !m.pluginSelections[name]
			}
		case "enter":
			m.initCursor = 0
			// Check if docs/memory/ already exists before showing the scaffold prompt.
			if _, err := os.Stat("docs/memory"); err == nil {
				m.projectMemoryPathExists = true
			} else {
				m.projectMemoryPathExists = false
			}
			m.screen = screenInitProjectMemory
			return m, nil
		case "esc":
			m.initCursor = 0
			m.screen = screenInitMCP
			return m, nil
		}

	case screenInitProjectMemory:
		switch key {
		case " ":
			m.projectMemoryEnabled = !m.projectMemoryEnabled
		case "enter":
			if m.projectMemoryEnabled && !m.projectMemoryPathExists {
				m.screen = screenInitProjectMemoryScaffold
			} else {
				m.screen = screenInitInstallSummary
			}
			return m, nil
		case "esc":
			m.initCursor = 0
			if m.setupPreset == domain.PresetCustom {
				m.screen = screenInitPlugins
			} else {
				m.screen = screenInitMCP
			}
			return m, nil
		}

	case screenInitProjectMemoryScaffold:
		switch key {
		case "y", "Y":
			m.projectMemoryScaffold = true
			m.screen = screenInitInstallSummary
			return m, nil
		case "n", "N":
			m.projectMemoryScaffold = false
			m.screen = screenInitInstallSummary
			return m, nil
		case "esc":
			m.screen = screenInitProjectMemory
			return m, nil
		}

	case screenInitModelTier:
		tiers := []domain.ModelTier{
			domain.ModelTierBalanced,
			domain.ModelTierPerformance,
			domain.ModelTierStarter,
			domain.ModelTierManual,
		}
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(tiers)-1 {
				m.initCursor++
			}
		case "enter":
			m.modelTier = tiers[m.initCursor]
			// Initialize MCP selections from catalog pre-checked defaults.
			m.mcpSelections = catalogPreCheckedSelections()
			m.initCursor = 0
			m.screen = screenInitMCP
			return m, nil
		case "esc":
			m.initCursor = 0
			m.screen = screenInitMethodology
			return m, nil
		}

	case screenInitAdapters:
		allAgents := allCanonicalAgents
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(allAgents)-1 {
				m.initCursor++
			}
		case " ":
			// Toggle selection.
			if m.initCursor < len(allAgents) {
				id := string(allAgents[m.initCursor])
				if m.agentSelections == nil {
					m.agentSelections = make(map[string]bool)
				}
				m.agentSelections[id] = !m.agentSelections[id]
			}
		case "enter":
			m.initCursor = 0
			// If Claude Code is selected, ask about default agent before proceeding.
			if m.agentSelections != nil && m.agentSelections[string(domain.AgentClaudeCode)] {
				m.setClaudeDefaultAgent = true // default: yes
				m.screen = screenClaudeDefaultAgent
			} else if m.setupPreset == domain.PresetCustom {
				m.screen = screenInitMethodology
			} else {
				// Non-custom presets: initialize MCP selections from catalog pre-checked defaults.
				m.mcpSelections = catalogPreCheckedSelections()
				m.screen = screenInitMCP
			}
			return m, nil
		case "esc":
			m.initCursor = 0
			m.screen = screenInitPreset
			return m, nil
		}

	case screenInitPreset:
		presets := []domain.SetupPreset{
			domain.PresetFullSquad,
			domain.PresetLean,
			domain.PresetCustom,
		}
		switch key {
		case "up", "k":
			if m.initCursor > 0 {
				m.initCursor--
			}
		case "down", "j":
			if m.initCursor < len(presets)-1 {
				m.initCursor++
			}
		case "enter":
			m.setupPreset = presets[m.initCursor]
			switch m.setupPreset {
			case domain.PresetFullSquad:
				m.methodology = domain.MethodologySDD
				m.modelTier = domain.ModelTierBalanced
			case domain.PresetLean:
				m.methodology = domain.MethodologyConventional
				m.modelTier = domain.ModelTierStarter
			}
			// All presets: initialize agentSelections from detected adapters (pre-checked).
			m.agentSelections = make(map[string]bool)
			for _, a := range m.adapters {
				m.agentSelections[string(a.ID())] = true
			}
			m.initCursor = 0
			m.screen = screenInitAdapters
			return m, nil
		case "esc":
			m.initCursor = 0
			return m.toMenu()
		}

	case screenInitInstallSummary:
		switch key {
		case "enter":
			// Guard: do not proceed if no agents are selected.
			var selectedAgents []string
			for id, selected := range m.agentSelections {
				if selected {
					selectedAgents = append(selectedAgents, id)
				}
			}
			if len(selectedAgents) == 0 {
				m.output = "No agents selected. Nothing to configure."
				m.screen = screenInitAdapters
				return m, nil
			}
			m.screen = screenRunning
			m.output = ""
			m.err = nil
			m.initJustCompleted = true
			args := m.buildInitArgs()
			return m, func() tea.Msg {
				var buf bytes.Buffer
				err := cli.RunInit(args, &buf)
				return commandResult{output: buf.String(), err: err}
			}
		case "esc":
			m.screen = screenInitProjectMemory
			return m, nil
		}

	case screenInitApplyPrompt:
		switch key {
		case "y", "enter":
			m.screen = screenRunning
			m.output = ""
			m.err = nil
			return m, m.runApplyWithProgress()
		case "n", "esc":
			// Show the stored init output on the result screen.
			m.output = m.initOutput
			m.initOutput = ""
			m.screen = screenResult
			return m, nil
		}

	case screenSkillBrowser:
		switch key {
		case "left", "h":
			if m.skillCatCursor > 0 {
				m.skillCatCursor--
				m.skillScrollIndex = 0
			}
		case "right", "l":
			if len(m.skillCat.Categories) > 0 && m.skillCatCursor < len(m.skillCat.Categories)-1 {
				m.skillCatCursor++
				m.skillScrollIndex = 0
			}
		case "tab":
			if len(m.skillCat.Categories) > 0 {
				m.skillCatCursor = (m.skillCatCursor + 1) % len(m.skillCat.Categories)
				m.skillScrollIndex = 0
			}
		case "up", "k":
			if m.skillScrollIndex > 0 {
				m.skillScrollIndex--
			}
		case "down", "j":
			if len(m.skillCat.Categories) > 0 && m.skillCatCursor < len(m.skillCat.Categories) {
				skills := m.skillCat.Categories[m.skillCatCursor].Skills
				if m.skillScrollIndex < len(skills)-1 {
					m.skillScrollIndex++
				}
			}
		case "enter":
			if len(m.skillCat.Categories) == 0 || m.skillCatCursor >= len(m.skillCat.Categories) {
				return m, nil
			}
			skills := m.skillCat.Categories[m.skillCatCursor].Skills
			if m.skillScrollIndex >= len(skills) {
				return m, nil
			}
			selected := skills[m.skillScrollIndex]
			if selected.Install == "" {
				return m, nil
			}
			installBase := strings.TrimSpace(m.skillCat.InstallCommand)
			if installBase == "" {
				installBase = "npx skills add -y"
			}
			m.pendingSkillName = selected.Name
			m.pendingSkillCmd = installBase + " " + selected.Install
			m.screen = screenSkillInstallConfirm
			return m, nil
		case "esc", "q":
			return m.toMenu()
		}

	case screenSkillInstallConfirm:
		switch key {
		case "y", "Y", "enter":
			cmdStr := m.pendingSkillCmd
			m.screen = screenRunning
			m.output = ""
			m.err = nil
			return m, func() tea.Msg {
				return runShellCommand(cmdStr)
			}
		case "n", "N", "esc", "q":
			m.pendingSkillName = ""
			m.pendingSkillCmd = ""
			m.screen = screenSkillBrowser
			return m, nil
		}

	case screenRemoveConfirm:
		switch key {
		case "y", "enter":
			m.screen = screenRunning
			m.output = ""
			m.err = nil
			return m, func() tea.Msg {
				var buf bytes.Buffer
				err := cli.RunRemove([]string{"--force"}, &buf)
				return commandResult{output: buf.String(), err: err}
			}
		case "n", "esc":
			return m.toMenu()
		}

	case screenClaudeDefaultAgent:
		switch key {
		case "y", "enter":
			m.setClaudeDefaultAgent = true
			m.initCursor = 0
			if m.setupPreset == domain.PresetCustom {
				m.screen = screenInitMethodology
			} else {
				m.mcpSelections = catalogPreCheckedSelections()
				m.screen = screenInitMCP
			}
			return m, nil
		case "n":
			m.setClaudeDefaultAgent = false
			m.initCursor = 0
			if m.setupPreset == domain.PresetCustom {
				m.screen = screenInitMethodology
			} else {
				m.mcpSelections = catalogPreCheckedSelections()
				m.screen = screenInitMCP
			}
			return m, nil
		case "esc":
			m.initCursor = 0
			m.screen = screenInitAdapters
			return m, nil
		}
	}

	return m, nil
}

// buildInitArgs assembles the `squadai init` argument list from the model's
// wizard state. Shared by the advanced install summary and the quick track.
func (m Model) buildInitArgs() []string {
	var args []string
	if m.methodology != "" {
		args = append(args, "--methodology="+string(m.methodology))
	}
	if m.modelTier != "" {
		args = append(args, "--model-tier="+string(m.modelTier))
	}
	// Add MCP selections. A non-nil selection map with nothing checked means
	// the user explicitly wants no MCP servers (--mcp=none); omitting the flag
	// would enable all recommended servers.
	if m.mcpSelections != nil {
		var mcpKeys []string
		for k, selected := range m.mcpSelections {
			if selected {
				mcpKeys = append(mcpKeys, k)
			}
		}
		if len(mcpKeys) > 0 {
			sort.Strings(mcpKeys)
			args = append(args, "--mcp="+strings.Join(mcpKeys, ","))
		} else {
			args = append(args, "--mcp=none")
		}
	}
	// Add plugin selections.
	var pluginKeys []string
	for k, selected := range m.pluginSelections {
		if selected {
			pluginKeys = append(pluginKeys, k)
		}
	}
	if len(pluginKeys) > 0 {
		sort.Strings(pluginKeys)
		args = append(args, "--plugins="+strings.Join(pluginKeys, ","))
	}
	// Add preset (when not custom).
	if m.setupPreset != "" && m.setupPreset != domain.PresetCustom {
		args = append(args, "--preset="+string(m.setupPreset))
	}
	// Add agent filter only when user deselected at least one agent.
	if m.agentSelections != nil {
		var selectedIDs []string
		for id, sel := range m.agentSelections {
			if sel {
				selectedIDs = append(selectedIDs, id)
			}
		}
		// Check if all canonical agents are selected; if not, pass --agents=.
		selectedSet := make(map[string]bool, len(selectedIDs))
		for _, id := range selectedIDs {
			selectedSet[id] = true
		}
		allSelected := true
		for _, id := range allCanonicalAgents {
			if !selectedSet[string(id)] {
				allSelected = false
				break
			}
		}
		if !allSelected && len(selectedIDs) > 0 {
			sort.Strings(selectedIDs)
			args = append(args, "--agents="+strings.Join(selectedIDs, ","))
		}
	}
	// Pass claude default agent flag when opted in.
	if m.setClaudeDefaultAgent {
		args = append(args, "--set-claude-default-agent")
	}
	// Pass permissions flag.
	if !m.permissionsEnabled {
		args = append(args, "--no-permissions")
	}
	// Pass memory flags: disabled entirely, or enabled without the scaffold.
	if !m.projectMemoryEnabled {
		args = append(args, "--without-memory")
	} else if !m.projectMemoryScaffold {
		args = append(args, "--no-memory-scaffold")
	}
	if m.quickMerge {
		args = append(args, "--merge")
	}
	return args
}

func (m Model) runCommand(command string) tea.Cmd {
	return func() tea.Msg {
		var buf bytes.Buffer
		var err error

		switch command {
		case "plan":
			err = cli.RunPlan([]string{"--dry-run"}, &buf)
		case "apply":
			applyArgs := []string{}
			if m.setClaudeDefaultAgent {
				applyArgs = append(applyArgs, "--set-claude-default-agent")
			}
			err = cli.RunApply(applyArgs, &buf)
		case "verify":
			err = cli.RunVerify(nil, &buf)
		}

		return commandResult{output: buf.String(), err: err}
	}
}

// applyProgressWindow is how many trailing step events are replayed on the
// result screen after an Exec-backed apply run.
const applyProgressWindow = 8

// runApplyWithProgress starts the apply pipeline through tea.Exec so bubbletea
// releases the terminal — cancelling the dashboard's input reader — for the
// duration of the run.
//
// The release is the fix for the intermittent "confirm key ignored" hang: the
// pre-apply review prompt is a second bubbletea program started inside apply
// (cli.RunApplyWithProgress → ReviewPromptHook). If the dashboard keeps reading
// the same terminal while that program runs, the confirm key can land in the
// dashboard's input loop and be dropped, so the review screen waits forever
// for the key to be pressed again. tea.Exec stops the dashboard reader first, so
// only one program reads the terminal at a time.
//
// Progress is intentionally not rendered live during Exec: bubbletea is
// suspended, so no tea.Cmd drains the event channel. To keep the progress
// visible anyway, applyExecCommand.Run drains the channel in a goroutine,
// keeps the trailing window, and closes the channel when the run returns; the
// Exec callback then replays that window onto the result screen. The Model's
// applyProgressCh field is cleared when that result is handled.
func (m *Model) runApplyWithProgress() tea.Cmd {
	ch := make(chan pipeline.Event, 64)
	m.applyProgressCh = ch
	m.applyEvents = nil
	m.applyTotal = 0

	applyArgs := []string{}
	if m.setClaudeDefaultAgent {
		applyArgs = append(applyArgs, "--set-claude-default-agent")
	}

	sink := pipeline.NewChannelSink(ch, false) // channel drained by Run; drops only if the drain lags

	cmd := &applyExecCommand{args: applyArgs, sink: sink, events: ch}
	return tea.Exec(cmd, cmd.finish)
}

// applyExecCommand adapts the apply pipeline to tea.ExecCommand so bubbletea can
// release the terminal before apply runs. SetStdin/Stdout/Stderr are no-ops on
// purpose: apply writes to its own buffer, and the nested review prompt reads
// the terminal directly once the dashboard has released it.
type applyExecCommand struct {
	args   []string
	sink   pipeline.EventSink
	events chan pipeline.Event
	stdout bytes.Buffer
	err    error

	// run executes the pipeline; overridable in tests.
	run func(args []string, out io.Writer, sink pipeline.EventSink) error

	// progress holds the trailing window of events seen during Run, and total
	// the step count announced by the pipeline-start event.
	progress []pipeline.Event
	total    int
}

// Run executes apply, draining the event channel in parallel so the
// non-blocking sink keeps its events, and closes the channel before returning
// so any listener can terminate.
//
// The pipeline error is carried on c.err and surfaced through the Exec callback
// (finish) rather than Run's return value, so the result screen always has both
// the error and the captured output. Bubbletea v1.3.10 calls the callback even
// when Run returns a non-nil error, so an error bubbletea itself reports (for
// example, failing to release the terminal, in which case Run never runs) is
// folded in there too.
func (c *applyExecCommand) Run() error {
	runner := c.run
	if runner == nil {
		runner = cli.RunApplyWithProgress
	}

	var drained sync.WaitGroup
	if c.events != nil {
		drained.Add(1)
		go func() {
			defer drained.Done()
			for ev := range c.events {
				c.observe(ev)
			}
		}()
	}

	c.err = runner(c.args, &c.stdout, c.sink)

	if c.events != nil {
		// Close after the pipeline finished sending so the drain goroutine
		// exits, then wait for it before the callback reads c.progress.
		close(c.events)
		drained.Wait()
	}
	return nil
}

// observe records one event into the trailing progress window.
func (c *applyExecCommand) observe(ev pipeline.Event) {
	if ev.Type == pipeline.EventPipelineStart {
		c.total = ev.Total
	}
	c.progress = append(c.progress, ev)
	if len(c.progress) > applyProgressWindow {
		c.progress = c.progress[len(c.progress)-applyProgressWindow:]
	}
}

// finish is the tea.Exec callback: it folds in any error bubbletea reports while
// handing the terminal back (Run may not have run, so c.err can still be nil),
// then builds the result message for the dashboard.
func (c *applyExecCommand) finish(execErr error) tea.Msg {
	if execErr != nil && c.err == nil {
		c.err = execErr
	}
	return c.result()
}

// result builds the message handed back to the dashboard once Exec returns.
func (c *applyExecCommand) result() commandResult {
	events := make([]pipeline.Event, len(c.progress))
	copy(events, c.progress)
	return commandResult{
		output:      c.stdout.String(),
		err:         c.err,
		fromApply:   true,
		applyEvents: events,
		applyTotal:  c.total,
	}
}

func (c *applyExecCommand) SetStdin(io.Reader)  {}
func (c *applyExecCommand) SetStdout(io.Writer) {}
func (c *applyExecCommand) SetStderr(io.Writer) {}

// panelWidth returns the width for panel content, accounting for border and padding.
// Falls back to 78 when terminal size is unknown (tests, no TTY).
func (m Model) panelWidth() int {
	if m.width <= 0 {
		return 78 // default 80 - 2 for border
	}
	w := m.width - 2 // subtract border characters
	if w < 40 {
		return 40
	}
	if w > 120 {
		return 120 // cap for readability on ultra-wide terminals
	}
	return w
}

// renderPanel wraps content in the panel style at the current terminal width.
func (m Model) renderPanel(content string) string {
	return panelStyle.Width(m.panelWidth()).Render(content)
}

// renderHeader renders the persistent wizard header — small ASCII logo on the
// left, product title + tagline on the right, dark-blue rounded border.
// Shown on every screen for consistent branding.
func (m Model) renderHeader() string {
	logo := logoStyle.Render("▞▀▚\n▚▄▞")
	title := headerTitleStyle.Render("SquadAI " + formatVersion(m.version))
	tagline := headerTaglineStyle.Render("One config. Every AI agent. Zero drift.")
	right := lipgloss.JoinVertical(lipgloss.Left, title, tagline)
	body := lipgloss.JoinHorizontal(lipgloss.Center, logo, right)
	return headerPanelStyle.Width(m.panelWidth()).Render(body)
}

// formatVersion normalizes the version string for display: tagged releases
// (e.g. "0.1.1") get a "v" prefix, dev/snapshot builds are shown verbatim.
func formatVersion(v string) string {
	if v == "" || v == "dev" {
		return "dev"
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

// View renders the TUI.
func (m Model) View() string {
	if m.quitting {
		return ""
	}

	body := m.viewBody()
	if body == "" {
		return ""
	}
	return m.renderHeader() + "\n\n" + body
}

// viewBody dispatches to the screen-specific view function.
func (m Model) viewBody() string {
	switch m.screen {
	case screenMenu:
		return m.viewMenu()
	case screenRunning:
		return m.viewRunning()
	case screenResult:
		return m.viewResult()
	case screenInitMethodology:
		return m.viewInitMethodology()
	case screenQuickAgents:
		return m.viewQuickAgents()
	case screenQuickStyle:
		return m.viewQuickStyle()
	case screenQuickExtras:
		return m.viewQuickExtras()
	case screenQuickSummary:
		return m.viewQuickSummary()
	case screenQuickDone:
		return m.viewQuickDone()
	case screenTeamStatus:
		return m.viewTeamStatus()
	case screenInitMCP:
		return m.viewInitMCP()
	case screenInitPlugins:
		return m.viewInitPlugins()
	case screenInitProjectMemory:
		return m.viewInitProjectMemory()
	case screenInitProjectMemoryScaffold:
		return m.viewInitProjectMemoryScaffold()
	case screenInitModelTier:
		return m.viewInitModelTier()
	case screenInitAdapters:
		return m.viewInitAdapters()
	case screenInitPreset:
		return m.viewInitPreset()
	case screenInitInstallSummary:
		return m.viewInitInstallSummary()
	case screenSkillBrowser:
		return m.viewSkillBrowser()
	case screenSkillInstallConfirm:
		return m.viewSkillInstallConfirm()
	case screenInitApplyPrompt:
		return m.viewInitApplyPrompt()
	case screenRemoveConfirm:
		return m.viewRemoveConfirm()
	case screenClaudeDefaultAgent:
		return m.viewClaudeDefaultAgent()
	case screenDoctor:
		return m.viewDoctor()
	case screenWatch:
		return m.viewWatch()
	case screenAudit:
		return m.viewAudit()
	}
	return ""
}

func (m Model) viewRunning() string {
	if len(m.applyEvents) > 0 {
		return m.viewApplyProgress()
	}
	return mutedStyle.Render("Running...") + "\n"
}

// viewApplyProgress renders live progress events for the apply command.
func (m Model) viewApplyProgress() string {
	var content strings.Builder

	// Counter header.
	var done int
	for _, ev := range m.applyEvents {
		if ev.Type == pipeline.EventStepDone || ev.Type == pipeline.EventStepSkipped || ev.Type == pipeline.EventStepFailed {
			done++
		}
	}
	total := m.applyTotal
	if total > 0 {
		content.WriteString(headingStyle.Render(fmt.Sprintf("Applying… [%d/%d]", done, total)))
	} else {
		content.WriteString(headingStyle.Render("Applying…"))
	}
	content.WriteString("\n\n")

	for _, line := range m.progressSummaryLines() {
		content.WriteString(line + "\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	return b.String()
}

// progressSummaryLines renders the accumulated apply events as compact display
// lines. It is shared by the live progress screen and the result screen, where
// the events captured during an Exec-backed run are replayed.
func (m Model) progressSummaryLines() []string {
	lines := make([]string, 0, len(m.applyEvents))
	for _, ev := range m.applyEvents {
		switch ev.Type {
		case pipeline.EventStepStart:
			lines = append(lines, mutedStyle.Render("  → "+shortEventLine(ev)))
		case pipeline.EventStepDone:
			lines = append(lines, successStyle.Render("  ✓ "+shortEventLine(ev)))
		case pipeline.EventStepSkipped:
			lines = append(lines, mutedStyle.Render("  · "+shortEventLine(ev)))
		case pipeline.EventStepFailed:
			lines = append(lines, errorStyle.Render("  ✗ "+shortEventLine(ev)))
		}
	}
	return lines
}

// shortEventLine returns a compact single-line description for a step event.
func shortEventLine(ev pipeline.Event) string {
	base := string(ev.Component)
	if ev.Adapter != "" {
		base += " · " + ev.Adapter
	}
	if ev.Action != "" && ev.Type == pipeline.EventStepStart {
		base += " · " + ev.Action
	}
	if ev.Type == pipeline.EventStepFailed && ev.Err != nil {
		base += " — " + ev.Err.Error()
	}
	return base
}

func (m Model) viewResult() string {
	var resultContent strings.Builder

	if m.output != "" {
		resultContent.WriteString(m.output)
		if !strings.HasSuffix(m.output, "\n") {
			resultContent.WriteString("\n")
		}
	}
	if len(m.applyEvents) > 0 {
		// Replay the progress captured during the Exec-backed run: bubbletea is
		// suspended inside Exec, so this is the first chance to show it.
		resultContent.WriteString("\n")
		resultContent.WriteString(mutedStyle.Render("Apply progress:") + "\n")
		for _, line := range m.progressSummaryLines() {
			resultContent.WriteString(line + "\n")
		}
	}
	if m.err != nil {
		resultContent.WriteString("\n")
		resultContent.WriteString(errorStyle.Render("Error: " + m.err.Error()))
		resultContent.WriteString("\n")
	} else if m.output != "" {
		resultContent.WriteString(successStyle.Render("Done."))
		resultContent.WriteString("\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(resultContent.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("Press any key to return to menu."))
	return b.String()
}

// viewInitMethodology renders the methodology selection screen.
func (m Model) viewInitMethodology() string {
	methodologies := []struct {
		value domain.Methodology
		label string
		desc  string
	}{
		{domain.MethodologyTDD, "TDD", "Test-Driven Development"},
		{domain.MethodologySDD, "SDD", "Spec-Driven Development"},
		{domain.MethodologyConventional, "Conventional", "Standard development workflow"},
	}

	var content strings.Builder
	content.WriteString(headingStyle.Render("Select Development Methodology") + "\n\n")

	for i, m2 := range methodologies {
		// Build the role pipeline line from DefaultTeam
		team := domain.DefaultTeam(m2.value)
		roleNames := sortedKeys(team)

		if i == m.initCursor {
			content.WriteString(activeStyle.Render("> "+m2.label+" — "+m2.desc) + "\n")
		} else {
			content.WriteString("  " + m2.label + " — " + m2.desc + "\n")
		}
		if len(roleNames) > 0 {
			content.WriteString(mutedStyle.Render("    "+strings.Join(roleNames, " → ")) + "\n")
		}
		content.WriteString("\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate  enter: select  esc: back"))
	return b.String()
}

// viewTeamStatus renders the team status screen showing the configured team composition.
func (m Model) viewTeamStatus() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Team Status") + "\n\n")

	if m.methodology == "" {
		content.WriteString("No methodology selected.\nRun Init to configure your team.\n")
	} else {
		content.WriteString("Methodology: ")
		content.WriteString(methodologyBadgeStyle.Render(string(m.methodology)))
		content.WriteString("\n\n")

		content.WriteString(headingStyle.Render("Team Roles") + "\n")
		team := domain.DefaultTeam(m.methodology)
		names := sortedKeys(team)
		for _, name := range names {
			role := team[name]
			tier := role.Model
			if tier == "" {
				tier = "standard"
			}
			content.WriteString(fmt.Sprintf("  %-14s %s  %s\n",
				name+":", role.Description,
				mutedStyle.Render("· "+tier)))
		}

		// MCP Servers section
		content.WriteString("\n")
		content.WriteString(headingStyle.Render("MCP Servers") + "\n")
		if len(m.mcpSelections) == 0 {
			content.WriteString(mutedStyle.Render("  (not configured)") + "\n")
		} else {
			for _, name := range sortedKeys(m.mcpSelections) {
				if m.mcpSelections[name] {
					content.WriteString("  " + badgeActiveStyle.Render("●") + " " + name + "  " + badgeActiveStyle.Render("active") + "\n")
				}
			}
			allInactive := true
			for _, v := range m.mcpSelections {
				if v {
					allInactive = false
					break
				}
			}
			if allInactive {
				content.WriteString(mutedStyle.Render("  (not configured)") + "\n")
			}
		}

		// Plugins section
		content.WriteString("\n")
		content.WriteString(headingStyle.Render("Plugins") + "\n")
		if len(m.pluginSelections) == 0 {
			content.WriteString(mutedStyle.Render("  (none enabled)") + "\n")
		} else {
			hasEnabled := false
			for _, name := range sortedKeys(m.pluginSelections) {
				if m.pluginSelections[name] {
					content.WriteString("  " + badgeActiveStyle.Render(name) + "\n")
					hasEnabled = true
				}
			}
			if !hasEnabled {
				content.WriteString(mutedStyle.Render("  (none enabled)") + "\n")
			}
		}
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("Press any key to return to menu."))
	return b.String()
}

// sortedKeys returns the sorted keys of any map[string]V.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// agentDisplayName returns the proper display name for an agent ID.
func agentDisplayName(id domain.AgentID) string {
	switch id {
	case domain.AgentOpenCode:
		return "OpenCode"
	case domain.AgentClaudeCode:
		return "Claude Code"
	case domain.AgentVSCodeCopilot:
		return "VS Code Copilot"
	case domain.AgentCursor:
		return "Cursor"
	case domain.AgentWindsurf:
		return "Windsurf"
	case domain.AgentPi:
		return "Pi"
	case domain.AgentCodex:
		return "Codex"
	default:
		return string(id)
	}
}

// cliHelpText returns the CLI commands reference text.
func cliHelpText() string {
	return `CLI Commands Reference
═══════════════════════════════════════════════════

  squadai init             Configure agents, MCP, and methodology
  squadai init --json      Output init result as JSON
  squadai init --with-policy  Also create policy.json

  squadai plan             Preview planned changes (dry-run)
  squadai plan --json      Output plan as JSON

  squadai apply            Write all config files to disk (idempotent — re-run to sync)
  squadai apply --json     Output result as JSON

  squadai verify           Check generated files match config
  squadai verify --json    Output result as JSON

  squadai diff             Show unified diff of pending changes

  squadai team-status      Show agent roles and configuration
  squadai team-status --json

  squadai remove --force   Remove all managed files + .squadai/
  squadai remove --dry-run Preview what would be removed

  squadai restore <id>     Restore from a backup
  squadai backup list      List available backups

  squadai validate-policy  Validate .squadai/policy.json

Run 'squadai <command> --help' for detailed usage.`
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

// viewInitMCP renders the MCP server configuration screen.
func (m Model) viewInitMCP() string {
	catalog := domain.DefaultMCPCatalog()

	var content strings.Builder
	content.WriteString(headingStyle.Render("MCP Servers") + "\n\n")

	for i, server := range catalog {
		var checked string
		if m.mcpSelections != nil && m.mcpSelections[server.Name] {
			checked = badgeActiveStyle.Render("[x]")
		} else {
			checked = badgeDisabledStyle.Render("[ ]")
		}

		var nameStr string
		if i == m.initCursor {
			nameStr = activeStyle.Render(server.Display())
		} else {
			nameStr = server.Display()
		}

		content.WriteString(fmt.Sprintf("  %s %s\n", checked, nameStr))
		desc := server.Description
		if server.RequiresAuth {
			desc += "  " + authBadgeStyle.Render("(requires setup)")
		}
		content.WriteString(mutedStyle.Render("      "+desc) + "\n")
		content.WriteString("\n")
	}

	// Conflict note: the community knowledge-graph server overlaps with
	// SquadAI Project Memory. Warn when both would end up enabled.
	if m.mcpSelections != nil && m.mcpSelections["memory"] && m.projectMemoryEnabled {
		content.WriteString(authBadgeStyle.Render("note: both memory systems enabled — they don't share data") + "\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate  space: toggle  enter: next  esc: back"))
	return b.String()
}

// viewInitPlugins renders the plugin selection screen.
func (m Model) viewInitPlugins() string {
	filtered := cli.FilterPlugins(cli.AvailablePlugins(), m.adapters, m.methodology)
	names := sortedKeys(filtered)

	var content strings.Builder
	content.WriteString(headingStyle.Render("Optional Plugins") + "\n\n")

	if len(names) == 0 {
		content.WriteString("No plugins available for current configuration.\n")
	} else {
		for i, name := range names {
			plugin := filtered[name]
			var checked string
			if m.pluginSelections != nil && m.pluginSelections[name] {
				checked = badgeActiveStyle.Render("[x]")
			} else {
				checked = badgeDisabledStyle.Render("[ ]")
			}

			var nameStr string
			if i == m.initCursor {
				nameStr = activeStyle.Render(name)
			} else {
				nameStr = name
			}

			content.WriteString(fmt.Sprintf("  %s %s\n", checked, nameStr))
			content.WriteString(fmt.Sprintf("      %s\n", plugin.Description))
			if len(plugin.SupportedAgents) > 0 {
				content.WriteString(mutedStyle.Render("      Supports: "+strings.Join(plugin.SupportedAgents, ", ")) + "\n")
			}
			content.WriteString("\n")
		}
	}

	if m.methodology == domain.MethodologyTDD {
		content.WriteString(errorStyle.Render("⚠ Superpowers plugin is not available with TDD methodology.") + "\n\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate  space: toggle  enter: next  esc: back"))
	return b.String()
}

// viewInitModelTier renders the model tier selection screen.
func (m Model) viewInitModelTier() string {
	tiers := []struct {
		value      domain.ModelTier
		label      string
		desc       string
		detailLine string
	}{
		{
			domain.ModelTierBalanced,
			"Balanced",
			"Best cost/quality ratio (recommended)",
			"Sonnet 4 for complex tasks, fast models for simple ones",
		},
		{
			domain.ModelTierPerformance,
			"Performance",
			"Always flagship models — maximum quality, higher cost",
			"Sonnet 4.5 / GPT-4.1 for everything",
		},
		{
			domain.ModelTierStarter,
			"Starter",
			"Capable models at lowest cost — great for learning",
			"Haiku 3.5 / GPT-4.1-mini for everything",
		},
		{
			domain.ModelTierManual,
			"Manual",
			"Configure models yourself — no defaults applied",
			"",
		},
	}

	var content strings.Builder
	content.WriteString(headingStyle.Render("Model Configuration") + "\n\n")
	content.WriteString("Choose a model tier for your AI agents:\n\n")

	for i, tier := range tiers {
		if i == m.initCursor {
			content.WriteString(activeStyle.Render("> "+tier.label) + "  ")
			content.WriteString(activeStyle.Render(tier.desc) + "\n")
		} else {
			content.WriteString("  " + tier.label + "  " + tier.desc + "\n")
		}
		if tier.detailLine != "" {
			content.WriteString(mutedStyle.Render("    "+tier.detailLine) + "\n")
		}
		content.WriteString("\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate   enter: select   esc: back"))
	return b.String()
}

// viewInitAdapters renders the agent selection checkbox screen.
func (m Model) viewInitAdapters() string {
	allAgents := allCanonicalAgents

	// Build a set of detected agent IDs for quick lookup.
	detectedSet := make(map[string]bool, len(m.adapters))
	for _, a := range m.adapters {
		detectedSet[string(a.ID())] = true
	}

	var content strings.Builder
	content.WriteString(headingStyle.Render("Select Agents to Configure") + "\n\n")

	for i, agentID := range allAgents {
		id := string(agentID)
		isDetected := detectedSet[id]

		// Determine checked state.
		checked := m.agentSelections != nil && m.agentSelections[id]

		var checkStr string
		if checked {
			checkStr = badgeActiveStyle.Render("[x]")
		} else {
			checkStr = badgeDisabledStyle.Render("[ ]")
		}

		// Build name and suffix.
		name := agentDisplayName(agentID)
		var nameStr, suffix string
		if i == m.initCursor {
			nameStr = activeStyle.Render(name)
		} else {
			nameStr = name
		}

		if !isDetected {
			suffix = mutedStyle.Render("(not detected)")
		}

		line := fmt.Sprintf("  %s %-20s %s", checkStr, nameStr, suffix)
		content.WriteString(line + "\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate  space: toggle  enter: next  esc: back"))
	return b.String()
}

// viewInitPreset renders the setup preset selection screen.
func (m Model) viewInitPreset() string {
	presets := []struct {
		value domain.SetupPreset
		title string
		line1 string
		line2 string
	}{
		{
			domain.PresetFullSquad,
			"Full Squad",
			"SDD methodology (8 roles), balanced models, all",
			"components enabled",
		},
		{
			domain.PresetLean,
			"Lean",
			"Conventional (4 roles), starter models, core only",
			"Rules, memory, standards — minimal footprint",
		},
		{
			domain.PresetCustom,
			"Custom",
			"Pick methodology, model tier, and components",
			"Opens the full setup wizard",
		},
	}

	var content strings.Builder
	content.WriteString(headingStyle.Render("Setup Preset") + "\n\n")
	content.WriteString("Choose a setup preset:\n\n")

	for i, p := range presets {
		if i == m.initCursor {
			content.WriteString(activeStyle.Render("> "+p.title) + "  " + activeStyle.Render(p.line1) + "\n")
			content.WriteString("  " + mutedStyle.Render("                    "+p.line2) + "\n")
		} else {
			content.WriteString("  " + p.title + "  " + p.line1 + "\n")
			content.WriteString(mutedStyle.Render("                    "+p.line2) + "\n")
		}
		content.WriteString("\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: navigate   enter: select   esc: back"))
	return b.String()
}

// viewInitInstallSummary renders the review and confirm screen before applying.
func (m Model) viewInitInstallSummary() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Review and Confirm") + "\n\n")

	// Preset name.
	presetName := string(m.setupPreset)
	switch m.setupPreset {
	case domain.PresetFullSquad:
		presetName = "Full Squad"
	case domain.PresetLean:
		presetName = "Lean"
	case domain.PresetCustom:
		presetName = "Custom"
	case "":
		presetName = "Custom"
	}

	// Methodology display.
	methodDesc := string(m.methodology)
	if m.methodology != "" {
		team := domain.DefaultTeam(m.methodology)
		methodDesc = fmt.Sprintf("%s (%d roles)", m.methodology, len(team))
	}

	// Model tier display.
	tierName := string(m.modelTier)
	if tierName == "" {
		tierName = string(domain.ModelTierBalanced)
	}

	content.WriteString(fmt.Sprintf("  %-16s %s\n", "Preset", presetName))
	if m.methodology != "" {
		content.WriteString(fmt.Sprintf("  %-16s %s\n", "Methodology", methodDesc))
	}
	content.WriteString(fmt.Sprintf("  %-16s %s\n", "Model tier", tierName))
	permStr := "enabled"
	if !m.permissionsEnabled {
		permStr = "disabled"
	}
	content.WriteString(fmt.Sprintf("  %-16s %s\n", "Permissions", permStr))

	content.WriteString("\n")
	content.WriteString(headingStyle.Render("Agents") + "\n")

	// List all canonical agents; show only selected ones.
	allAgents := allCanonicalAgents

	hasAny := false
	for _, agentID := range allAgents {
		id := string(agentID)
		selected := m.agentSelections != nil && m.agentSelections[id]
		if !selected {
			continue
		}
		hasAny = true
		content.WriteString(fmt.Sprintf("  %s\n", agentDisplayName(agentID)))
	}
	if !hasAny {
		content.WriteString(mutedStyle.Render("  (none selected)") + "\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("enter: install   esc: back"))
	return b.String()
}

// renderPostInstallAuthPanel builds a panel listing auth-requiring MCP servers
// that were selected. Returns an empty string when no auth is needed.
func renderPostInstallAuthPanel(mcpSelections map[string]bool) string {
	catalog := domain.DefaultMCPCatalog()

	var authServers []domain.CuratedMCPServer
	for _, s := range catalog {
		if s.RequiresAuth && mcpSelections[s.Name] {
			authServers = append(authServers, s)
		}
	}
	if len(authServers) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString(headingStyle.Render("Post-install setup") + "\n")
	b.WriteString("Some MCPs need credentials before they will work:\n\n")
	for _, s := range authServers {
		b.WriteString(authBadgeStyle.Render("• "+s.Name) + "\n")
		for _, env := range s.AuthEnvVars {
			b.WriteString("  Set:  " + env + "\n")
		}
		if s.SetupURL != "" {
			b.WriteString("  Get:  " + s.SetupURL + "\n")
		}
		if s.SetupHint != "" {
			b.WriteString("  Hint: " + s.SetupHint + "\n")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// viewInitApplyPrompt renders the "Apply now?" confirmation prompt shown after
// a successful init run.
func (m Model) viewInitApplyPrompt() string {
	var content strings.Builder
	content.WriteString(successStyle.Render("✓ Init completed successfully!") + "\n\n")
	content.WriteString("Apply now to install configuration files? [y/n]\n")

	// Show post-install auth guidance when any selected MCPs require credentials.
	if panel := renderPostInstallAuthPanel(m.mcpSelections); panel != "" {
		content.WriteString("\n")
		content.WriteString(panel)
		content.WriteString("\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("Press y or Enter to apply, n or Esc to view init output."))
	return b.String()
}

// viewSkillBrowser renders the community skill browser screen.
func (m Model) viewSkillBrowser() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Community Skills (skills.sh)") + "\n\n")

	if m.skillCatErr != nil {
		content.WriteString(errorStyle.Render("Could not load catalog: "+m.skillCatErr.Error()) + "\n")
		var b strings.Builder
		b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
		b.WriteString("\n\n")
		b.WriteString(mutedStyle.Render("esc/q: back to menu"))
		return b.String()
	}

	if len(m.skillCat.Categories) == 0 {
		content.WriteString(mutedStyle.Render("No skills found in catalog.") + "\n")
		var b strings.Builder
		b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
		b.WriteString("\n\n")
		b.WriteString(mutedStyle.Render("esc/q: back to menu"))
		return b.String()
	}

	// Category tab bar.
	for i, cat := range m.skillCat.Categories {
		if i > 0 {
			content.WriteString("  ")
		}
		if i == m.skillCatCursor {
			content.WriteString(activeStyle.Render("[" + cat.Name + "]"))
		} else {
			content.WriteString(mutedStyle.Render(" " + cat.Name + " "))
		}
	}
	content.WriteString("\n\n")

	// Skills list for the selected category.
	currentCat := m.skillCat.Categories[m.skillCatCursor]
	for si, skill := range currentCat.Skills {
		if si == m.skillScrollIndex {
			content.WriteString(activeStyle.Render("> "+skill.Name) + "\n")
		} else {
			content.WriteString("  " + skill.Name + "\n")
		}
		content.WriteString(mutedStyle.Render("    "+skill.Description) + "\n")
	}

	// Install hint footer.
	content.WriteString("\n")
	installCmd := m.skillCat.InstallCommand
	if installCmd == "" {
		installCmd = "npx skills add -y"
	}
	browseURL := m.skillCat.BrowseURL
	if browseURL == "" {
		browseURL = "https://skills.sh"
	}
	selectedInstall := ""
	if len(currentCat.Skills) > 0 && m.skillScrollIndex < len(currentCat.Skills) {
		selectedInstall = " " + currentCat.Skills[m.skillScrollIndex].Install
	}
	content.WriteString(mutedStyle.Render(
		"Install: "+installCmd+selectedInstall+"  |  Browse more: "+browseURL,
	) + "\n")

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("tab/←/→: category  ↑/↓: skill  enter: install  esc/q: back"))
	return b.String()
}

// Run starts the TUI application.
func Run(version string) error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	// Load config to determine mode.
	merged, err := cli.LoadAndMerge(homeDir, "")
	if err != nil {
		// If config loading fails, use defaults.
		merged = &domain.MergedConfig{
			Mode: domain.ModePersonal,
		}
	}

	adapters := cli.DetectAdapters(homeDir)

	model := NewModel(version, merged.Mode, adapters, homeDir)

	// First run (no project config in cwd) starts on the quick setup track;
	// an initialized project lands on the grouped menu.
	cwd, _ := os.Getwd()
	if initialScreen(cwd) == screenQuickAgents {
		model = model.startQuickSetup(false)
	}

	p := tea.NewProgram(model, tea.WithAltScreen())
	_, err = p.Run()
	return err
}

// buildRemovePreview runs a dry-run of Remove and returns a human-readable
// summary to show on the confirmation screen.
func buildRemovePreview(homeDir string) string {
	projectDir, err := os.Getwd()
	if err != nil {
		return "Could not determine project directory."
	}

	report, err := cli.Remove(cli.RemoveOptions{DryRun: true, ProjectDir: projectDir})
	if err != nil {
		return fmt.Sprintf("Preview unavailable: %v", err)
	}

	if len(report.RemovedFiles) == 0 && len(report.CleanedFiles) == 0 {
		return "No SquadAI-managed files found in this project."
	}

	var b strings.Builder
	if len(report.RemovedFiles) > 0 {
		b.WriteString(fmt.Sprintf("Files to delete (%d):\n", len(report.RemovedFiles)))
		for _, f := range report.RemovedFiles {
			rel, relErr := filepath.Rel(projectDir, f)
			if relErr != nil {
				rel = f
			}
			b.WriteString("  " + rel + "\n")
		}
	}
	if len(report.CleanedFiles) > 0 {
		b.WriteString(fmt.Sprintf("Files to strip markers from (%d):\n", len(report.CleanedFiles)))
		for _, f := range report.CleanedFiles {
			rel, relErr := filepath.Rel(projectDir, f)
			if relErr != nil {
				rel = f
			}
			b.WriteString("  " + rel + " (user content preserved)\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// viewRemoveConfirm renders the remove confirmation screen.
func (m Model) viewRemoveConfirm() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Remove SquadAI Config") + "\n\n")
	content.WriteString("This will remove all SquadAI-managed configuration from this project.\n\n")

	if m.removePreview != "" {
		content.WriteString(m.removePreview + "\n\n")
	}

	content.WriteString(errorStyle.Render("⚠ This action cannot be undone (a backup is created automatically).") + "\n\n")
	content.WriteString("Confirm removal? [y/n]\n")

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("y/Enter: confirm   n/Esc: cancel"))
	return b.String()
}

// viewClaudeDefaultAgent renders the yes/no prompt for setting the orchestrator
// as the default Claude Code agent via .claude/settings.json.
func (m Model) viewClaudeDefaultAgent() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Claude Code — Default Agent") + "\n\n")
	content.WriteString("Set orchestrator as the default Claude Code agent?\n\n")
	content.WriteString("This writes .claude/settings.json with:\n")
	content.WriteString(mutedStyle.Render(`  { "agent": "orchestrator" }`) + "\n\n")
	content.WriteString("When set, running `claude` will automatically start the orchestrator\n")
	content.WriteString("without needing `--agent orchestrator` every time.\n\n")

	if m.setClaudeDefaultAgent {
		content.WriteString(activeStyle.Render("> Yes") + "  No\n")
	} else {
		content.WriteString("  Yes  " + activeStyle.Render("> No") + "\n")
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("y/Enter: yes   n: no   esc: back"))
	return b.String()
}

// runDoctorCmd returns a tea.Cmd that runs all doctor checks and returns results.
func (m Model) runDoctorCmd() tea.Cmd {
	homeDir := m.homeDir
	adapters := m.adapters
	return func() tea.Msg {
		projectDir, err := os.Getwd()
		if err != nil {
			return doctorCheckResult{err: fmt.Errorf("resolve working directory: %w", err)}
		}
		d := doctor.New(homeDir, projectDir, adapters, domain.DefaultMCPCatalog())
		results, err := d.Run(context.Background(), doctor.Options{})
		return doctorCheckResult{results: results, err: err}
	}
}

// runDoctorFixCmd returns a tea.Cmd that runs fixers for all auto-fixable failures.
func (m Model) runDoctorFixCmd() tea.Cmd {
	homeDir := m.homeDir
	adapters := m.adapters
	results := m.doctorResults
	return func() tea.Msg {
		projectDir, err := os.Getwd()
		if err != nil {
			return doctorFixDone{msg: fmt.Sprintf("Error: %v", err)}
		}
		d := doctor.New(homeDir, projectDir, adapters, domain.DefaultMCPCatalog())
		fixResults := d.Fix(context.Background(), results)

		var fixable int
		for _, r := range results {
			if r.AutoFixable && r.Status == doctor.CheckFail {
				fixable++
			}
		}
		if fixable == 0 {
			return doctorFixDone{msg: "No auto-fixable issues."}
		}

		var sb strings.Builder
		for _, fr := range fixResults {
			if fr.Err != nil {
				sb.WriteString(fmt.Sprintf("✗ %s — %v\n", fr.CheckResult.Name, fr.Err))
			} else {
				sb.WriteString(fmt.Sprintf("✓ %s — fixed\n", fr.CheckResult.Name))
			}
		}
		return doctorFixDone{msg: strings.TrimRight(sb.String(), "\n")}
	}
}

// viewDoctor renders the doctor screen with check results grouped by category.
func (m Model) viewDoctor() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("SquadAI Doctor") + "\n\n")

	if m.doctorResults == nil {
		content.WriteString(mutedStyle.Render("Running checks...") + "\n")
	} else if len(m.doctorResults) == 0 {
		content.WriteString(mutedStyle.Render("No checks returned.") + "\n")
	} else {
		// Group by category.
		catOrder := []string{
			"Environment",
			"AI Agents",
			"Project Configuration",
			"MCP Servers",
			"Filesystem",
			"Config Drift",
		}
		grouped := make(map[string][]doctor.CheckResult)
		for _, r := range m.doctorResults {
			grouped[r.Category] = append(grouped[r.Category], r)
		}

		for _, catName := range catOrder {
			items, ok := grouped[catName]
			if !ok {
				continue
			}
			content.WriteString(headingStyle.Render(catName) + "\n")
			for _, r := range items {
				icon := doctorStatusIcon(r.Status)
				content.WriteString(fmt.Sprintf("  %s  %s\n", icon, r.Message))
			}
			content.WriteString("\n")
		}

		// Summary.
		var pass, warns, fails, skips int
		var hasFixable bool
		for _, r := range m.doctorResults {
			switch r.Status {
			case doctor.CheckPass:
				pass++
			case doctor.CheckWarn:
				warns++
			case doctor.CheckFail:
				fails++
				if r.AutoFixable {
					hasFixable = true
				}
			case doctor.CheckSkip:
				skips++
			}
		}
		summary := fmt.Sprintf("pass: %d  warn: %d  fail: %d  skip: %d", pass, warns, fails, skips)
		if fails > 0 {
			content.WriteString(errorStyle.Render(summary) + "\n")
		} else if warns > 0 {
			content.WriteString(authBadgeStyle.Render(summary) + "\n")
		} else {
			content.WriteString(successStyle.Render(summary) + "\n")
		}

		if m.doctorFixMsg != "" {
			content.WriteString("\n")
			content.WriteString(mutedStyle.Render(m.doctorFixMsg) + "\n")
		} else if hasFixable {
			content.WriteString("\n")
			content.WriteString(mutedStyle.Render("Press f to auto-fix fixable issues.") + "\n")
		}
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("f: auto-fix   esc: back to menu"))
	return b.String()
}

// doctorStatusIcon returns a lipgloss-styled status icon string for a CheckStatus.
func doctorStatusIcon(s doctor.CheckStatus) string {
	switch s {
	case doctor.CheckPass:
		return successStyle.Render("✓")
	case doctor.CheckWarn:
		return authBadgeStyle.Render("⚠")
	case doctor.CheckFail:
		return errorStyle.Render("✗")
	default:
		return mutedStyle.Render("──")
	}
}

// viewSkillInstallConfirm renders the install confirmation prompt for a
// community skill selected in the browser.
func (m Model) viewSkillInstallConfirm() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Install community skill") + "\n\n")
	content.WriteString("Skill:   " + activeStyle.Render(m.pendingSkillName) + "\n")
	content.WriteString("Command: " + mutedStyle.Render(m.pendingSkillCmd) + "\n\n")

	if _, err := exec.LookPath("npx"); err != nil {
		content.WriteString(errorStyle.Render("npx not found on PATH.") + "\n")
		content.WriteString(mutedStyle.Render("Install Node.js (https://nodejs.org) and try again.") + "\n\n")
		content.WriteString(mutedStyle.Render("esc: back"))
	} else {
		content.WriteString(mutedStyle.Render("This will run the command above in the current directory.") + "\n\n")
		content.WriteString(mutedStyle.Render("y: install   n/esc: cancel"))
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	return b.String()
}

// runShellCommand executes a shell command line and returns the combined
// output as a commandResult, suitable for dispatch into the result screen.
func runShellCommand(cmdLine string) commandResult {
	parts := strings.Fields(cmdLine)
	if len(parts) == 0 {
		return commandResult{err: fmt.Errorf("empty command")}
	}
	cmd := exec.Command(parts[0], parts[1:]...) //nolint:gosec // command is built from a curated catalog + skill name
	out, err := cmd.CombinedOutput()
	return commandResult{output: string(out), err: err}
}

// ─── governance helpers ──────────────────────────────────────────────────────

// runDriftBadgeCmd runs CheckDrift in the background and returns a driftBadgeMsg.
func (m Model) runDriftBadgeCmd() tea.Cmd {
	return func() tea.Msg {
		projectDir, err := os.Getwd()
		if err != nil {
			return driftBadgeMsg{err: err}
		}
		results, err := governance.CheckDrift(projectDir)
		if err != nil {
			return driftBadgeMsg{err: err}
		}
		var count int
		for _, r := range results {
			if r.Drifted() {
				count++
			}
		}
		return driftBadgeMsg{count: count}
	}
}

// runWatchDriftCmd runs CheckDrift for the watch screen.
func (m Model) runWatchDriftCmd() tea.Cmd {
	return func() tea.Msg {
		projectDir, err := os.Getwd()
		if err != nil {
			return watchDriftMsg{at: time.Now()}
		}
		results, _ := governance.CheckDrift(projectDir)
		return watchDriftMsg{results: results, at: time.Now()}
	}
}

// loadAuditCmd reads the audit log for the audit screen.
func (m Model) loadAuditCmd() tea.Cmd {
	return func() tea.Msg {
		projectDir, err := os.Getwd()
		if err != nil {
			return auditLoadedMsg{err: err}
		}
		log := governance.OpenAuditLog(projectDir)
		events, err := log.Read(0, "")
		return auditLoadedMsg{events: events, err: err}
	}
}

// ─── watch screen ────────────────────────────────────────────────────────────

func (m Model) viewWatch() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Drift Monitor") + "\n\n")

	if len(m.watchResults) == 0 {
		if m.watchChecking {
			content.WriteString(mutedStyle.Render("Checking managed files…") + "\n")
		} else {
			content.WriteString(successStyle.Render("✓ All managed files are intact.") + "\n")
		}
	} else {
		var drifted, intact int
		for _, r := range m.watchResults {
			if r.Drifted() {
				drifted++
			} else {
				intact++
			}
		}

		if drifted > 0 {
			content.WriteString(authBadgeStyle.Render(fmt.Sprintf("⚠ %d file(s) drifted, %d intact", drifted, intact)) + "\n\n")
			for _, r := range m.watchResults {
				if !r.Drifted() {
					continue
				}
				content.WriteString(fmt.Sprintf("  %s  %s\n",
					errorStyle.Render("✗"),
					r.Path))
				content.WriteString(fmt.Sprintf("     %s  %s\n",
					mutedStyle.Render(string(r.Kind)),
					mutedStyle.Render(r.Detail)))
			}
		} else {
			content.WriteString(successStyle.Render(fmt.Sprintf("✓ All %d managed file(s) intact.", intact)) + "\n")
		}
	}

	if !m.watchLastAt.IsZero() {
		ts := m.watchLastAt.Format("15:04:05")
		indicator := mutedStyle.Render("·")
		if m.watchChecking {
			indicator = authBadgeStyle.Render("○")
		}
		content.WriteString("\n" + mutedStyle.Render(fmt.Sprintf("Last check: %s  %s", ts, indicator)) + "\n")
	}
	content.WriteString(mutedStyle.Render("Refreshes every 3 s. Events are written to .squadai/audit.log.") + "\n")

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("esc: back to menu"))
	return b.String()
}

// ─── audit screen ────────────────────────────────────────────────────────────

func (m Model) viewAudit() string {
	var content strings.Builder
	content.WriteString(headingStyle.Render("Audit Log") + "\n\n")

	if m.auditErr != nil {
		content.WriteString(errorStyle.Render(fmt.Sprintf("Error: %v", m.auditErr)) + "\n")
	} else if m.auditEvents == nil {
		content.WriteString(mutedStyle.Render("Loading…") + "\n")
	} else if len(m.auditEvents) == 0 {
		content.WriteString(mutedStyle.Render("No events recorded yet.") + "\n")
		content.WriteString(mutedStyle.Render("Run 'squadai watch' or 'squadai apply' to generate events.") + "\n")
	} else {
		visible := m.auditEvents
		if m.auditScroll < len(visible) {
			visible = visible[m.auditScroll:]
		}
		maxRows := 15
		if len(visible) > maxRows {
			visible = visible[:maxRows]
		}

		for _, e := range visible {
			ts := e.Timestamp.Format("01-02 15:04:05")
			kindStr := string(e.Kind)
			var kindStyled string
			switch {
			case strings.HasPrefix(kindStr, "drift:"):
				kindStyled = authBadgeStyle.Render(kindStr)
			case strings.HasPrefix(kindStr, "verify:fail"), strings.HasPrefix(kindStr, "apply:"):
				kindStyled = errorStyle.Render(kindStr)
			default:
				kindStyled = successStyle.Render(kindStr)
			}
			detail := e.Path
			if e.Detail != "" {
				detail += "  " + e.Detail
			}
			content.WriteString(fmt.Sprintf("  %s  %-28s  %s\n",
				mutedStyle.Render(ts), kindStyled, mutedStyle.Render(detail)))
		}

		total := len(m.auditEvents)
		shown := m.auditScroll + len(visible)
		content.WriteString(fmt.Sprintf("\n%s\n",
			mutedStyle.Render(fmt.Sprintf("%d/%d events  (scroll ↑/↓)", shown, total))))
	}

	var b strings.Builder
	b.WriteString(m.renderPanel(strings.TrimRight(content.String(), "\n")))
	b.WriteString("\n\n")
	b.WriteString(mutedStyle.Render("↑/↓: scroll   esc: back"))
	return b.String()
}
