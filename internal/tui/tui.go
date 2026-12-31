// Package tui is SquadAI's terminal interface. Every screen returns a page,
// and the frame in frame.go draws it with a title, a scrolling body and the
// keys that work there.
package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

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
	screenReview
	screenApplyCanceled
	screenSetup
	screenCheck
	screenHistory
	screenRestoreConfirm
	screenRemoveConfirm
	screenCommands
	screenSkillBrowser
	screenSkillInstallConfirm
	screenQuickAgents
	screenQuickStyle
	screenQuickExtras
	screenQuickSummary
	screenQuickDone
	screenInitPreset
	screenInitAdapters
	screenClaudeDefaultAgent
	screenInitMethodology
	screenInitModelTier
	screenInitMCP
	screenInitPlugins
	screenInitProjectMemory
	screenInitProjectMemoryScaffold
	screenInitInstallSummary
	screenCount
)

// task names one piece of work while it runs and after it ended.
type task struct{ running, done, failed string }

var (
	taskSetup   = task{"Saving your setup", "Setup saved", "Could not save the setup"}
	taskApply   = task{"Applying your setup", "Applied", "Apply failed"}
	taskRemove  = task{"Removing SquadAI", "SquadAI's setup is removed", "Could not remove everything"}
	taskRestore = task{"Restoring the backup", "Backup restored", "Could not restore the backup"}
	taskSkill   = task{"Installing the skill", "Skill installed", "Could not install the skill"}
)

// Model is the bubbletea model for the TUI.
type Model struct {
	version  string
	adapters []domain.Adapter
	homeDir  string

	width  int
	height int

	screen     screen
	cursor     int // selected action on the home screen
	listCursor int // selected row on any other screen
	scroll     int // first visible line of a page without a cursor
	help       bool
	quitting   bool

	// home is what the home screen last learned about the project. homeVisit
	// tells the running refresh from the ones earlier visits left behind.
	home      homeState
	homeVisit int

	// The work in progress or just finished.
	task   task
	output string
	err    error

	// While files are written, ctrl+c waits for the end, because stopping
	// half way leaves a mix of old and new files.
	writing   bool
	quitAsked bool

	// Setup answers, shared by the quick and the full setup.
	methodology             domain.Methodology
	modelTier               domain.ModelTier
	setupPreset             domain.SetupPreset
	agentSelections         map[string]bool
	mcpSelections           map[string]bool // nil means not chosen yet
	pluginSelections        map[string]bool
	permissionsEnabled      bool
	projectMemoryEnabled    bool
	projectMemoryScaffold   bool
	projectMemoryPathExists bool
	startWithOrchestrator   bool                  // the role Claude Code opens with
	quickExtras             map[string]bool       // keyed by quickExtraOption.key
	before                  *domain.ProjectConfig // the setup being changed, nil for a new one
	setupFlow               bool                  // this apply follows a setup
	setupNotes              []string              // what that setup has to say

	// Review of the changes an apply wants to make. Apply waits on reviewReply.
	review      reviewModel
	reviewReply chan<- domain.ReviewDecision
	writes      int               // changes made
	applyBefore map[string]string // what the listed files held
	applyKept   map[int]bool      // indexes of the listed changes that were not made
	blocked     int               // files that the last apply could not set up

	applyProgressCh <-chan pipeline.Event
	applyDone       int
	applyTotal      int
	applyNow        string                 // the file being written
	applyWritten    map[domain.AgentID]int // changes made per branch
	applySeen       map[string]bool        // the changes counted there
	applyFailed     bool
	applyFailedOn   domain.AgentID

	check       *checkDoneMsg // nil while the checks run
	checkFixed  []string
	checkPasses bool

	history       *historyMsg // nil while it loads
	historyEvents bool
	restoring     backup.Manifest
	restoreNotes  []string

	removePlan  removePlan
	removeErr   error
	removeTyped string

	skillCat         skillCatalog
	skillCatErr      error
	skillCatCursor   int
	pendingSkillName string
	pendingSkillCmd  string
}

// NewModel creates a TUI model with the given state.
func NewModel(version string, adapters []domain.Adapter, homeDir string) Model {
	return Model{
		version:               version,
		adapters:              adapters,
		homeDir:               homeDir,
		screen:                screenMenu,
		modelTier:             domain.ModelTierBalanced,
		permissionsEnabled:    true,
		projectMemoryEnabled:  true,
		projectMemoryScaffold: true,
	}
}

// Run starts the TUI application.
func Run(version string) error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}
	p := tea.NewProgram(firstModel(version, homeDir), tea.WithAltScreen())
	quit := make(chan struct{})
	cli.ReviewPromptHook = reviewInside(p.Send, quit)
	_, err = p.Run()
	close(quit)
	return err
}

// firstModel opens on the home screen, or on the first setup question in a
// project without a setup.
func firstModel(version, homeDir string) Model {
	model := NewModel(version, cli.DetectAdapters(homeDir), homeDir)
	if !projectConfigured(workingDir()) {
		model = model.startQuickSetup(false)
	}
	return model
}

// commandResult carries the output of a finished task.
type commandResult struct {
	output  string
	err     error
	blocked int // files that the apply could not set up
}

// setupSavedMsg reports the end of the init run that starts every setup, so
// its output is not taken for that of the apply that follows.
type setupSavedMsg struct {
	output string
	notes  []string
	err    error
}

type pipelineEventMsg struct{ event pipeline.Event }

// show switches to a screen, with the cursor and the scrolling at the top.
func (m Model) show(s screen) Model {
	m.screen = s
	m.listCursor = 0
	m.scroll = 0
	return m
}

// run starts work in the background and shows its result when it ends.
func (m Model) run(t task, work func(out *bytes.Buffer) error) (Model, tea.Cmd) {
	m = m.begin(t)
	return m, func() tea.Msg {
		var buf bytes.Buffer
		err := work(&buf)
		return commandResult{output: buf.String(), err: err}
	}
}

func (m Model) begin(t task) Model {
	m = m.show(screenRunning)
	m.task = t
	m.output = ""
	m.err = nil
	m.applyDone, m.applyTotal, m.applyNow = 0, 0, ""
	m.applyWritten, m.applySeen = make(map[domain.AgentID]int), make(map[string]bool)
	m.applyFailed = false
	m.applyKept = nil
	m.writing = t != taskApply && t != taskSkill
	m.quitAsked = false
	return m
}

// startApply runs the apply pipeline and reads its progress. The pipeline asks
// for a review before it writes anything.
func (m Model) startApply() (Model, tea.Cmd) {
	m = m.begin(taskApply)
	m.writes = 0
	// The sink drops events when this is full, and the branches would then
	// never reach their totals.
	ch := make(chan pipeline.Event, 4096)
	m.applyProgressCh = ch

	sink := pipeline.NewChannelSink(ch, false)
	work := func() tea.Msg {
		var buf bytes.Buffer
		err := cli.RunApplyWithProgress(nil, &buf, sink)
		close(ch)
		result := commandResult{output: buf.String(), err: err}
		left := errors.Is(err, cli.ErrRulesLeftOut)
		if err == nil || left {
			result.blocked = len(loadHomeState(m.homeDir).blocked)
		}
		if left {
			result.blocked-- // the page names the file that waits for a yes by itself
		}
		return result
	}
	return m, tea.Batch(work, listenForPipelineEvent(ch))
}

// saveSetup writes the answers to project.json; the apply follows on success.
func (m Model) saveSetup() (Model, tea.Cmd) {
	m = m.begin(taskSetup)
	m.setupFlow = true
	args := m.buildInitArgs()
	switches := cli.SetupSwitches{
		Tools: m.agentSelections, Servers: m.mcpSelections, Plugins: m.pluginSelections, Memory: m.projectMemoryEnabled,
		Orchestrator: m.startWithOrchestrator, Before: m.before,
	}
	return m, func() tea.Msg {
		var buf bytes.Buffer
		notes, err := cli.ChangeSetup(args, &buf, switches)
		return setupSavedMsg{output: buf.String(), notes: notes, err: err}
	}
}

func listenForPipelineEvent(ch <-chan pipeline.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return pipelineEventMsg{event: ev}
	}
}

// Init starts looking at the project when the program opens on the home screen.
func (m Model) Init() tea.Cmd {
	if m.screen == screenMenu {
		return m.loadHome()
	}
	return nil
}

// Update handles messages and key presses.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.review.width, m.review.height = msg.Width, msg.Height
	case tea.KeyMsg:
		return m.handleKey(msg)
	case homeStateMsg:
		if msg.visit != m.homeVisit {
			return m, nil
		}
		m.home = msg.state
		return m, tea.Tick(homeRefresh, func(time.Time) tea.Msg { return homeTickMsg{visit: msg.visit} })
	case homeTickMsg:
		if msg.visit == m.homeVisit && m.screen == screenMenu {
			return m, m.loadHome()
		}
	case reviewRequestMsg:
		m = m.show(screenReview)
		m.review = newReviewModel(msg.entries).WithSelection(msg.selection)
		m.review.width, m.review.height = m.width, m.height
		m.reviewReply = msg.reply
	case pipelineEventMsg:
		return m.addEvent(msg.event), listenForPipelineEvent(m.applyProgressCh)
	case setupSavedMsg:
		if msg.err != nil {
			m.setupFlow = false
			m = m.show(screenResult)
			m.output, m.err, m.writing = msg.output, msg.err, false
			return m, nil
		}
		if m.quitAsked {
			return m.quit()
		}
		m.setupNotes = msg.notes
		return m.startApply()
	case commandResult:
		m.output, m.err, m.blocked, m.writing = msg.output, msg.err, msg.blocked, false
		if m.quitAsked && msg.err == nil {
			return m.quit()
		}
		if m.task == taskApply {
			for ev := range m.applyProgressCh { // closed when the apply ended
				m = m.addEvent(ev)
			}
			if msg.err == nil || errors.Is(msg.err, cli.ErrRulesLeftOut) {
				m = m.forgetUnchanged()
			}
		}
		switch {
		case errors.Is(msg.err, cli.ErrApplyCanceled):
			return m.show(screenApplyCanceled), nil
		case m.setupFlow && (msg.err == nil || errors.Is(msg.err, cli.ErrRulesLeftOut)):
			m = m.show(screenQuickDone)
		default:
			m = m.show(screenResult)
		}
		m.setupFlow = false
	case checkDoneMsg:
		m.check = &msg
	case doctorFixDone:
		if m.screen != screenCheck {
			return m, nil
		}
		fixed := msg.lines
		next, cmd := m.startCheck()
		next.checkFixed = fixed
		return next, cmd
	case historyMsg:
		m.history = &msg
	}
	return m, nil
}

func (m Model) addEvent(ev pipeline.Event) Model {
	path := visible(showPath(ev.Path, workingDir(), m.homeDir))
	switch ev.Type {
	case pipeline.EventPipelineStart:
		m.applyTotal = ev.Total
	case pipeline.EventStepStart:
		m.applyNow = path
	case pipeline.EventStepSkipped:
		m.applyDone++
	case pipeline.EventStepDone:
		m.applyDone++
		// A shared file is written once for every tool that reads it.
		if change := ev.Component + " " + ev.Path; !m.applySeen[change] {
			m.applySeen[change] = true
			m.applyWritten[ownerOf(path)]++
		}
	case pipeline.EventStepFailed:
		m.applyDone++
		m.applyFailed, m.applyFailedOn = true, ownerOf(path)
	}
	return m
}

// forgetUnchanged takes the changes out of the result that wait for a yes, and
// those of files in which the user kept everything.
func (m Model) forgetUnchanged() Model {
	m.applyKept = make(map[int]bool)
	for i, e := range m.review.shown {
		before, listed := m.applyBefore[e.TargetPath]
		if waitsForYes(e) && errors.Is(m.err, cli.ErrRulesLeftOut) || listed && before == contentOf(e.TargetPath) {
			m.applyKept[i] = true
			m.writes--
		}
	}
	m.applyBefore = nil
	return m
}

// contentOf returns the content of a file, or "" when it cannot be read.
func contentOf(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func (m Model) quit() (Model, tea.Cmd) {
	m.quitting = true
	return m, tea.Quit
}

func (m Model) canvas() canvas { return canvas{width: m.width, height: m.height} }

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		if m.writing && !m.quitAsked {
			m.quitAsked = true
			return m, nil
		}
		return m.quit()
	}
	if m.help {
		m.help = false
		return m, nil
	}
	switch m.screen {
	case screenRemoveConfirm:
		return m.handleRemoveKey(msg)
	case screenReview:
		return m.handleReviewKey(key)
	}
	if key == "?" {
		m.help = true
		return m, nil
	}
	if p := m.page(); p.scrolls {
		c := m.canvas()
		if next, ok := moveScroll(key, m.scroll, c.room(p), c.maxScroll(p)); ok {
			m.scroll = next
			return m, nil
		}
	}

	switch m.screen {
	case screenMenu:
		return m.handleMenuKey(key)
	case screenSetup:
		return m.handleSetupKey(key)
	case screenCheck:
		return m.handleCheckKey(key)
	case screenHistory:
		return m.handleHistoryKey(key)
	case screenRestoreConfirm:
		return m.handleRestoreKey(key)
	case screenApplyCanceled:
		return m.handleCanceledKey(key)
	case screenSkillBrowser:
		return m.handleSkillsKey(key)
	case screenSkillInstallConfirm:
		return m.handleSkillConfirmKey(key)
	case screenQuickAgents, screenQuickStyle, screenQuickExtras, screenQuickSummary:
		return m.handleQuickKey(key)
	case screenResult, screenQuickDone, screenCommands:
		if key == "enter" || key == "esc" || key == "q" {
			return m.toMenu()
		}
	case screenRunning:
	default:
		return m.handleWizardKey(key)
	}
	return m, nil
}

// handleReviewKey hands the key to the review. Its answer goes to the apply
// that waits for it.
func (m Model) handleReviewKey(key string) (tea.Model, tea.Cmd) {
	m.review = m.review.handleKey(key)
	if m.review.decision == reviewPending {
		return m, nil
	}
	m.writes = len(m.review.shown)
	m.applyBefore = make(map[string]string)
	for _, e := range m.review.shown {
		m.applyBefore[e.TargetPath] = contentOf(e.TargetPath)
	}
	m.reviewReply <- m.review.outcome() // the apply writes from here on
	m.reviewReply = nil
	m.writing = m.review.decision == reviewConfirmed
	return m.show(screenRunning), nil
}

// View renders the TUI.
func (m Model) View() string {
	if m.quitting {
		return ""
	}
	p := m.page()
	if m.help {
		return m.canvas().render(helpPage(p), 0)
	}
	if m.screen != screenRemoveConfirm && m.screen != screenReview {
		p.keys = append(p.keys, keyHint{"?", "help"})
	}
	return m.canvas().render(p, m.scroll)
}

func (m Model) page() page {
	switch m.screen {
	case screenMenu:
		return m.homePage()
	case screenRunning:
		return m.runningPage()
	case screenResult:
		return m.resultPage()
	case screenReview:
		return m.review.page()
	case screenApplyCanceled:
		return m.canceledPage()
	case screenSetup:
		return m.setupPage()
	case screenCheck:
		return m.checkPage()
	case screenHistory:
		return m.historyPage()
	case screenRestoreConfirm:
		return m.restorePage()
	case screenRemoveConfirm:
		return m.removePage()
	case screenCommands:
		return m.commandsPage()
	case screenSkillBrowser:
		return m.skillsPage()
	case screenSkillInstallConfirm:
		return m.skillConfirmPage()
	case screenQuickDone:
		return m.quickDonePage()
	case screenQuickAgents, screenQuickStyle, screenQuickExtras, screenQuickSummary:
		return m.quickPage()
	}
	return m.wizardPage()
}

// agentNames returns the display names of the selected agents.
func agentNames(selected map[string]bool) []string {
	var names []string
	for _, id := range allCanonicalAgents {
		if selected[string(id)] {
			names = append(names, agentDisplayName(id))
		}
	}
	return names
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
		return "Grok Build (Cursor)"
	case domain.AgentWindsurf:
		return "Devin Desktop (Windsurf)"
	case domain.AgentPi:
		return "Pi"
	case domain.AgentCodex:
		return "Codex"
	default:
		return string(id)
	}
}
