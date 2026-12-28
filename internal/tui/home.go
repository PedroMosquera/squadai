package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
)

// homeRefresh is how often the home screen looks at the files again.
const homeRefresh = 5 * time.Second

// homeState is what the home screen knows about the project.
type homeState struct {
	loaded    bool
	config    *domain.MergedConfig
	err       error
	files     []governance.DriftResult // files SquadAI wrote, changed or not
	pending   []string                 // files the next apply would write or delete
	kept      []string                 // files with values of the user that apply leaves alone
	blocked   []string                 // files that lack a part apply cannot write
	tools     []cli.AdapterSelection
	lastApply time.Time
}

type homeStateMsg struct {
	visit int
	state homeState
}

type homeTickMsg struct{ visit int }

// projectConfigured reports whether dir holds a SquadAI setup.
func projectConfigured(dir string) bool {
	if dir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ".squadai", "project.json"))
	return err == nil
}

// loadHomeState reads the setup, its files and the plan. It writes nothing.
func loadHomeState(homeDir string) homeState {
	s := homeState{loaded: true}
	projectDir := workingDir()
	if s.config, s.err = cli.LoadAndMerge(homeDir, projectDir); s.err != nil {
		return s
	}
	if s.files, s.err = governance.CheckDrift(projectDir); s.err != nil {
		return s
	}
	plan, err := cli.PlanFiles(homeDir, projectDir)
	if err != nil {
		s.err = err
		return s
	}
	shown := func(paths []string) []string {
		out := make([]string, len(paths))
		for i, path := range paths {
			out[i] = showPath(path, projectDir, homeDir)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	s.pending, s.kept, s.blocked = shown(plan.Pending), shown(plan.Kept), shown(plan.Blocked)
	s.tools = cli.ComputeSelection(homeDir, s.config, nil)
	if _, backups, err := projectBackups(homeDir, projectDir); err == nil {
		for _, b := range backups {
			if b.Command == "apply" && b.Status == "complete" {
				s.lastApply = b.Timestamp
				break
			}
		}
	}
	return s
}

// changed lists the written files that lost something since the last apply.
// Apply can put back the first group; the second belongs to a part that is no
// longer in the setup.
func (s homeState) changed() (fixable, leftover []governance.DriftResult) {
	planned := make(map[string]bool)
	for _, path := range s.pending {
		planned[path] = true
	}
	for _, f := range s.files {
		switch {
		case !f.Drifted():
		case planned[f.Path]:
			fixable = append(fixable, f)
		default:
			leftover = append(leftover, f)
		}
	}
	return fixable, leftover
}

func (m Model) loadHome() tea.Cmd {
	visit, homeDir := m.homeVisit, m.homeDir
	return func() tea.Msg {
		return homeStateMsg{visit: visit, state: loadHomeState(homeDir)}
	}
}

// toMenu opens the home screen and starts looking at the project's files.
func (m Model) toMenu() (Model, tea.Cmd) {
	m = m.show(screenMenu)
	m.setupFlow = false
	m.homeVisit++
	if !projectConfigured(workingDir()) {
		m.cursor = actionIndex("setup")
	}
	return m, m.loadHome()
}

// action is one row of the home menu. Its number never changes, so it can be
// learned.
type action struct{ name, label, desc string }

func (m Model) actions() []action {
	setup := action{"setup", "Change setup", "See or edit your tools, roles, models and servers."}
	if !projectConfigured(workingDir()) {
		setup.label, setup.desc = "Set up", "Answer a few questions and start."
	}
	return []action{
		{"apply", "Apply", m.applyHint()},
		{"check", "Check", "Look for problems in your files, tools and servers."},
		setup,
		{"skills", "Skills", "Add skills from the community."},
		{"history", "History", "Restore a backup, or see what changed and when."},
		{"commands", "Commands", "Do the same things from the command line."},
		{"remove", "Remove SquadAI", "Take SquadAI's files out of this project. A backup is made first."},
	}
}

func actionIndex(name string) int {
	for i, a := range (Model{}).actions() {
		if a.name == name {
			return i
		}
	}
	return 0
}

func (m Model) applyHint() string {
	const reviewFirst = " You see every change before it is written."
	changed, _ := m.home.changed()
	pending := len(m.home.pending)
	switch {
	case !projectConfigured(workingDir()):
		return "Write a setup to your tools. This folder needs one first."
	case len(changed) == 1 && pending == 1:
		return "Put back " + visible(changed[0].Path) + "." + reviewFirst
	case len(changed) > 0 && pending == len(changed):
		return "Put back " + count(len(changed), "file", "files") + "." + reviewFirst
	case pending > 0:
		return "Write " + count(pending, "file", "files") + "." + reviewFirst
	case !m.home.loaded || m.home.err != nil:
		return "Write your setup to every tool." + reviewFirst
	}
	return "Preview what would change. Nothing needs it right now."
}

func (m Model) handleMenuKey(key string) (tea.Model, tea.Cmd) {
	actions := m.actions()
	if next, ok := moveCursor(key, m.cursor, len(actions)); ok {
		m.cursor = next
		return m, nil
	}
	if key == "q" {
		m.quitting = true
		return m, tea.Quit
	}
	if len(key) == 1 && key >= "1" && key <= fmt.Sprint(len(actions)) {
		m.cursor = int(key[0] - '1')
		key = "enter"
	}
	if key != "enter" {
		return m, nil
	}
	switch actions[m.cursor].name {
	case "apply":
		return m.startApply()
	case "check":
		return m.startCheck()
	case "setup":
		if !projectConfigured(workingDir()) {
			return m.startQuickSetup(false), nil
		}
		return m.show(screenSetup), nil
	case "skills":
		m.skillCat, m.skillCatErr = loadSkillCatalog()
		m.skillCatCursor = 0
		return m.show(screenSkillBrowser), nil
	case "history":
		return m.startHistory()
	case "commands":
		return m.show(screenCommands), nil
	case "remove":
		m.removePlan, m.removeErr = planRemove()
		m.removeTyped = ""
		return m.show(screenRemoveConfirm), nil
	}
	return m, nil
}

// sideBySide is the page width from which the tree and the menu share rows.
const sideBySide = 72

func (m Model) homePage() page {
	c := m.canvas()
	width := c.inner()
	p := page{
		title: projectName(),
		side:  formatVersion(m.version),
		keys: []keyHint{
			{"↑↓", "move"}, {"enter", "open"}, {"1-7", "open"}, {"q", "quit"},
		},
	}
	headline, detail := m.homeHeadline()
	p.add(headline)
	p.add(styled(mutedStyle, wrap(detail, width))...)
	p.add("")

	menu := m.menuLines()
	about := append([]string{""}, wrap(m.actions()[m.cursor].desc, width)...)
	branches := m.homeBranches()
	top := len(p.body)
	if width >= sideBySide && len(branches) > 0 {
		p.add(m.columns(treeLines(branches, width), menu, width)...)
		top++
	} else {
		room := c.room(p) - len(p.body) - len(menu) - len(about)
		for _, tree := range [][]branch{branches, collapse(branches)} {
			if len(tree) > 0 && (c.height <= 0 || len(tree)+2 <= room) {
				p.add(treeLines(tree, width)...)
				p.add("")
				break
			}
		}
		top = len(p.body)
		p.add(menu...)
	}
	p.add(about...)
	last := len(p.body) - 1
	p.focus = focus{from: top + m.cursor, to: last, first: c.room(p) > last-top}
	return p
}

// menuLines draws the numbered actions, all of the same width.
func (m Model) menuLines() []string {
	actions := m.actions()
	labelWidth := 0
	for _, a := range actions {
		labelWidth = max(labelWidth, lipgloss.Width(a.label))
	}
	var rows []string
	for i, a := range actions {
		number, label := fmt.Sprintf("%d  ", i+1), pad(a.label, labelWidth)
		if i == m.cursor {
			rows = append(rows, selectedStyle.Render("› "+number+label+" "))
			continue
		}
		rows = append(rows, "  "+mutedStyle.Render(number)+label+" ")
	}
	return rows
}

// columns puts the menu to the right of the tree.
func (m Model) columns(tree, menu []string, width int) []string {
	const gap, usualTree = 4, 45
	menu = append([]string{"  " + headingStyle.Render("What next")}, menu...)
	menuWidth := lipgloss.Width(menu[len(menu)-1])
	treeWidth := usualTree
	for _, l := range tree {
		treeWidth = max(treeWidth, lipgloss.Width(l))
	}
	treeWidth = min(treeWidth, width-menuWidth-gap)

	var lines []string
	for i := range max(len(tree), len(menu)) {
		left, right := "", ""
		if i < len(tree) {
			left = ansi.Truncate(tree[i], treeWidth, "…")
		}
		if i < len(menu) {
			right = menu[i]
		}
		lines = append(lines, pad(left, treeWidth+gap)+right)
	}
	return lines
}

// homeHeadline answers whether the setup is fine and what to do next.
func (m Model) homeHeadline() (headline, detail string) {
	s := m.home
	bold := func(style lipgloss.Style, text string) string { return style.Bold(true).Render(text) }
	changed, leftover := s.changed()
	switch {
	case !projectConfigured(workingDir()):
		return bold(brandStyle, "This folder has no setup yet"),
			"Set it up once and all your AI tools follow the same rules here."
	case !s.loaded:
		return bold(mutedStyle, "Looking at your files"), "One moment."
	case s.err != nil:
		return bold(errorStyle, "✗ Could not read this project's setup"), visible(s.err.Error())
	case len(s.files) == 0 && len(s.pending) > 0:
		return bold(warnStyle, "! Setup saved, nothing applied yet"),
			"Apply writes it to your tools. You see every file first."
	case len(changed) == 1:
		return bold(warnStyle, "! 1 file changed since the last apply"),
			visible(changed[0].Path+": "+changed[0].Detail) + "."
	case len(changed) > 1:
		return bold(warnStyle, fmt.Sprintf("! %d files changed since the last apply", len(changed))),
			"First one: " + visible(changed[0].Path+", "+changed[0].Detail) + "."
	case len(s.pending) > 0:
		return bold(warnStyle, "! "+count(len(s.pending), "file does", "files do")+" not match your setup"),
			"Apply shows the differences before it writes them."
	case len(s.blocked) > 0:
		return bold(warnStyle, "! "+count(len(s.blocked), "file", "files")+" could not be set up"),
			"First one: " + visible(s.blocked[0]) + ". Check says why."
	case len(leftover) > 0:
		return bold(warnStyle, "! "+count(len(leftover), "file", "files")+" gone that your setup no longer needs"),
			"First one: " + visible(leftover[0].Path) + ". Nothing to do, unless you want that part back."
	}
	headline = "✓ Everything matches your setup"
	if n := s.toolsInUse(); n > 1 {
		headline = fmt.Sprintf("✓ All %d tools match", n)
	}
	detail = count(len(s.files), "file", "files") + " checked"
	if !s.lastApply.IsZero() {
		detail += ", last apply " + ago(s.lastApply, time.Now())
	}
	detail += ". Nothing to apply."
	if n := len(s.kept); n > 0 {
		detail += " " + count(n, "file keeps", "files keep") + " something of yours."
	}
	return bold(successStyle, headline), detail
}

// toolsInUse counts the tools of the setup that are on this machine.
func (s homeState) toolsInUse() int {
	n := 0
	for _, t := range s.tools {
		if t.Enabled && !t.Unavailable {
			n++
		}
	}
	return n
}

// homeBranches lists every tool of the setup with the state of its files.
func (m Model) homeBranches() []branch {
	s := m.home
	if !projectConfigured(workingDir()) || !s.loaded || s.err != nil {
		return nil
	}
	written, missing, edited, unwritten, blocked := make(map[domain.AgentID]int), make(map[domain.AgentID]int), make(map[domain.AgentID]int), make(map[domain.AgentID]int), make(map[domain.AgentID]int)
	tracked := make(map[string]bool)
	for _, f := range s.files {
		id := ownerOf(f.Path)
		written[id]++
		if f.Drifted() {
			tracked[f.Path] = true
		}
		switch f.Kind {
		case "":
		case governance.KindDriftDeleted:
			missing[id]++
		default:
			edited[id]++
		}
	}
	for _, path := range s.pending {
		if !tracked[path] {
			unwritten[ownerOf(path)]++
		}
	}
	for _, path := range s.blocked {
		blocked[ownerOf(path)]++
	}
	tools := make(map[domain.AgentID]cli.AdapterSelection)
	for _, t := range s.tools {
		tools[domain.AgentID(t.Agent)] = t
	}

	var out []branch
	for _, id := range owners() {
		tool := tools[id]
		if !tool.Enabled && written[id]+unwritten[id] == 0 {
			continue
		}
		b := branch{owner: id, name: ownerName(id), mark: markGood}
		parts := []string{count(written[id], "file", "files")}
		if written[id] == 0 {
			parts = nil
		}
		for _, part := range []struct {
			n    int
			what string
		}{{missing[id], "missing"}, {edited[id], "edited"}, {unwritten[id], "to write"}, {blocked[id], "not set up"}} {
			if part.n > 0 {
				b.mark = markWarn
				parts = append(parts, fmt.Sprintf("%d %s", part.n, part.what))
			}
		}
		switch {
		case tool.Unavailable:
			b.mark, parts = markWaiting, []string{"not found on this machine"}
		case id != "" && !tool.Enabled:
			b.mark, parts = markWaiting, []string{count(written[id], "file", "files") + ", not in your setup"}
		case len(parts) == 0:
			parts = []string{"reads the shared files"}
		}
		b.state = strings.Join(parts, ", ")
		out = append(out, b)
	}
	return out
}

// collapse replaces the branches that are fine by one, for small terminals.
func collapse(branches []branch) []branch {
	var out []branch
	fine := 0
	for _, b := range branches {
		if b.mark == markGood {
			fine++
		} else {
			out = append(out, b)
		}
	}
	if fine > 0 {
		out = append(out, branch{name: count(fine, "place", "places"), mark: markGood, state: "matches your setup"})
		if fine > 1 {
			out[len(out)-1].state = "match your setup"
		}
	}
	return out
}

// ago renders how long before now a moment was.
func ago(then, now time.Time) string {
	d := now.Sub(then)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return count(int(d.Minutes()), "minute", "minutes") + " ago"
	case d < 24*time.Hour:
		return count(int(d.Hours()), "hour", "hours") + " ago"
	case d < 30*24*time.Hour:
		return count(int(d.Hours()/24), "day", "days") + " ago"
	}
	return "on " + then.Local().Format("2 Jan 2006")
}

func styled(style lipgloss.Style, lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = style.Render(l)
	}
	return out
}

// formatVersion adds a "v" to a release number and leaves other builds as is.
func formatVersion(v string) string {
	if v == "" || v == "dev" {
		return "dev"
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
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

func selectedKeys(m map[string]bool) []string {
	var keys []string
	for _, k := range sortedKeys(m) {
		if m[k] {
			keys = append(keys, k)
		}
	}
	return keys
}

// joinOr joins names, or returns none when there are no names.
func joinOr(names []string, none string) string {
	if len(names) == 0 {
		return none
	}
	return strings.Join(names, ", ")
}
