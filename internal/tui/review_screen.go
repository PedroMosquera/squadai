package tui

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// reviewDecision is the outcome of the pre-apply review screen.
type reviewDecision int

const (
	reviewPending reviewDecision = iota
	reviewConfirmed
	reviewCanceled
)

// reviewGroup holds the changes to the files of one tool. It may be empty.
type reviewGroup struct {
	branch  branch
	entries []int // indexes into reviewModel.shown
}

// reviewModel lets the user read every change before an apply. It writes
// nothing: its result is a decision and the settings the user agreed to
// overwrite. It runs as a program of its own for `squadai apply` and as a
// screen inside the TUI.
type reviewModel struct {
	entries     []domain.PreviewEntry
	shown       []domain.PreviewEntry // entries that change something
	groups      []reviewGroup
	group       int  // the branch under the cursor
	inFiles     bool // the cursor is in that branch's list of files
	file        int  // index into the group's entries
	detail      bool
	conflictIdx int
	scroll      int
	help        bool
	decision    reviewDecision
	width       int
	height      int
	projectDir  string
	homeDir     string

	// overrides records the user's own settings to overwrite. A setting that
	// is not in it is kept.
	overrides map[string]bool
}

func newReviewModel(entries []domain.PreviewEntry) reviewModel {
	home, _ := os.UserHomeDir()
	m := reviewModel{
		entries:    entries,
		overrides:  make(map[string]bool),
		projectDir: workingDir(),
		homeDir:    home,
	}
	for _, e := range entries {
		if e.Action != domain.ActionSkip || len(e.Conflicts) > 0 {
			m.shown = append(m.shown, e)
		}
		for _, c := range e.Conflicts {
			if c.Overwrite {
				m.overrides[overrideKey(e.TargetPath, c.Key)] = true
			}
		}
	}
	sort.SliceStable(m.shown, func(i, j int) bool {
		a, b := m.shown[i], m.shown[j]
		if (len(a.Conflicts) > 0) != (len(b.Conflicts) > 0) {
			return len(a.Conflicts) > 0
		}
		return a.TargetPath < b.TargetPath
	})
	return m.WithSelection(nil)
}

// WithSelection sets which tools the apply covers and builds the tree: every
// tool it covers, each tool it leaves out although it is here, and every place
// that changes.
func (m reviewModel) WithSelection(sel []cli.AdapterSelection) reviewModel {
	tools := make(map[domain.AgentID]cli.AdapterSelection)
	ids := owners()
	for _, s := range sel {
		id := domain.AgentID(s.Agent)
		tools[id] = s
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	same := make(map[domain.AgentID]int)
	for _, e := range m.entries {
		if e.Action == domain.ActionSkip && len(e.Conflicts) == 0 {
			same[ownerOf(m.path(e))]++
		}
	}
	m.groups, m.group = nil, -1
	for _, id := range ids {
		tool, known := tools[id]
		g := reviewGroup{branch: branch{owner: id, name: visible(ownerName(id))}}
		conflicts := false
		for i, e := range m.shown {
			if ownerOf(m.path(e)) == id {
				g.entries = append(g.entries, i)
				conflicts = conflicts || len(e.Conflicts) > 0
			}
		}
		if len(g.entries)+same[id] == 0 && (!known || !tool.Enabled && !tool.Detected && !tool.Requested) {
			continue
		}
		g.branch.mark, g.branch.state = m.groupState(g, same[id], tool)
		if m.group < 0 && len(g.entries) > 0 {
			m.group = len(m.groups)
		}
		m.groups = append(m.groups, g)
	}
	m.group = max(0, m.group)
	if all := m.conflicts(); len(all) > 0 {
		m.group = all[0].group
	}
	return m
}

// groupState says what happens on one branch, or why nothing does.
func (m reviewModel) groupState(g reviewGroup, same int, tool cli.AdapterSelection) (mark, string) {
	counts := make(map[domain.ActionType]int)
	yours := 0
	for _, i := range g.entries {
		counts[m.shown[i].Action]++
		yours += len(m.shown[i].Conflicts)
	}
	var parts []string
	for _, a := range []struct {
		action domain.ActionType
		name   string
	}{{domain.ActionCreate, "new"}, {domain.ActionUpdate, "changed"}, {domain.ActionDelete, "deleted"}} {
		if counts[a.action] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[a.action], a.name))
		}
	}
	if same > 0 {
		parts = append(parts, fmt.Sprintf("%d already right", same))
	}
	state := strings.Join(parts, ", ")
	switch {
	case yours > 0:
		return markWarn, strings.TrimPrefix(state+", "+count(yours, "setting", "settings")+" of yours", ", ")
	case len(g.entries) > 0:
		return markNone, state
	case tool.Unavailable:
		return markWarn, "not found on this machine"
	case tool.Skipped:
		return markWaiting, "left out by --agent"
	case tool.Agent != "" && !tool.Enabled && !tool.AutoIncluded:
		return markWaiting, "switched off in your setup"
	case same > 0:
		return markGood, state
	}
	return markGood, "reads the shared files"
}

func (m reviewModel) path(e domain.PreviewEntry) string {
	return visible(showPath(e.TargetPath, m.projectDir, m.homeDir))
}

// current returns the change under the cursor.
func (m reviewModel) current() (domain.PreviewEntry, bool) {
	if !m.inFiles || m.group >= len(m.groups) || m.file >= len(m.groups[m.group].entries) {
		return domain.PreviewEntry{}, false
	}
	return m.shown[m.groups[m.group].entries[m.file]], true
}

// conflictAt is the place of one of the user's own settings.
type conflictAt struct{ group, file, conflict int }

func (m reviewModel) conflicts() []conflictAt {
	var all []conflictAt
	for g, group := range m.groups {
		for f, i := range group.entries {
			for c := range m.shown[i].Conflicts {
				all = append(all, conflictAt{g, f, c})
			}
		}
	}
	return all
}

// nextConflict opens the next of the user's own settings, or the one before
// when by is -1, going around at the end.
func (m reviewModel) nextConflict(by int) reviewModel {
	all := m.conflicts()
	if len(all) == 0 {
		return m
	}
	here := conflictAt{m.group, -1, -1}
	if m.inFiles {
		here.file = m.file
	}
	if m.detail {
		here.conflict = m.conflictIdx
	}
	at, found := slices.BinarySearchFunc(all, here, func(a, b conflictAt) int {
		return cmp.Or(a.group-b.group, a.file-b.file, a.conflict-b.conflict)
	})
	if by < 0 || found {
		at += by
	}
	next := all[(at+len(all))%len(all)]
	m.group, m.file, m.conflictIdx = next.group, next.file, next.conflict
	m.inFiles, m.detail = true, true
	entry, _ := m.current()
	_, line := m.conflictLines(entry, m.canvas().inner())
	m.scroll = min(line, m.canvas().maxScroll(m.page()))
	return m
}

func overrideKey(targetPath, conflictKey string) string {
	return targetPath + "::" + conflictKey
}

// Policy turns the settings to overwrite into what the pipeline expects.
func (m reviewModel) Policy() domain.ApplyPolicy {
	out := make(map[string]map[string]bool)
	for _, e := range m.entries {
		for _, c := range e.Conflicts {
			if !m.overrides[overrideKey(e.TargetPath, c.Key)] {
				continue
			}
			if out[e.TargetPath] == nil {
				out[e.TargetPath] = make(map[string]bool)
			}
			out[e.TargetPath][c.Key] = true
		}
	}
	return domain.ApplyPolicy{Overrides: out}
}

func (m reviewModel) outcome() domain.ReviewDecision {
	return domain.ReviewDecision{Confirmed: m.decision == reviewConfirmed, Policy: m.Policy()}
}

func (m reviewModel) canvas() canvas { return canvas{width: m.width, height: m.height} }

func (m reviewModel) Init() tea.Cmd { return nil }

func (m reviewModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		m = m.handleKey(msg.String())
		if m.decision != reviewPending {
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m reviewModel) View() string { return m.canvas().render(m.page(), m.scroll) }

func (m reviewModel) handleKey(key string) reviewModel {
	if key == "ctrl+c" {
		m.decision = reviewCanceled
		return m
	}
	if m.help {
		m.help = false
		return m
	}
	switch key {
	case "?":
		m.help = true
		return m
	case "y":
		m.decision = reviewConfirmed
		return m
	case "n", "q":
		m.decision = reviewCanceled
		return m
	case "]", "tab":
		return m.nextConflict(1)
	case "[", "shift+tab":
		return m.nextConflict(-1)
	}
	if m.detail {
		return m.handleDetailKey(key)
	}
	return m.handleListKey(key)
}

func (m reviewModel) handleListKey(key string) reviewModel {
	if len(m.shown) == 0 {
		switch key {
		case "enter":
			m.decision = reviewConfirmed
		case "esc":
			m.decision = reviewCanceled
		}
		return m
	}
	files := len(m.groups[m.group].entries)
	if !m.inFiles {
		if next, ok := moveCursor(key, m.group, len(m.groups)); ok {
			m.group = next
			return m
		}
		switch key {
		case "enter", "right", "l", " ":
			m.inFiles, m.file = files > 0, 0
		case "esc":
			m.decision = reviewCanceled
		}
		return m
	}
	if next, ok := moveCursor(key, m.file, files); ok {
		m.file = next
		return m
	}
	switch key {
	case "enter", "right", "l", " ":
		m.detail, m.scroll, m.conflictIdx = true, 0, 0
	case "esc", "left", "h", "backspace":
		m.inFiles = false
	}
	return m
}

func (m reviewModel) handleDetailKey(key string) reviewModel {
	c, p := m.canvas(), m.page()
	if next, ok := moveScroll(key, m.scroll, c.room(p), c.maxScroll(p)); ok {
		m.scroll = next
		return m
	}
	entry, _ := m.current()
	switch key {
	case "esc", "backspace", "left", "h":
		m.detail = false
		m.scroll = 0
	case "o":
		if m.conflictIdx < len(entry.Conflicts) {
			overrides := make(map[string]bool, len(m.overrides)+1)
			for k := range m.overrides {
				overrides[k] = true
			}
			k := overrideKey(entry.TargetPath, entry.Conflicts[m.conflictIdx].Key)
			if overrides[k] {
				delete(overrides, k)
			} else {
				overrides[k] = true
			}
			m.overrides = overrides
		}
	}
	return m
}

func (m reviewModel) page() page {
	p := m.listPage()
	if m.detail {
		p = m.detailPage()
	}
	p.keys = append(p.keys, helpKey)
	if m.help {
		return helpPage(p)
	}
	return p
}

func (m reviewModel) listPage() page {
	width := m.canvas().inner()
	p := page{title: "Review changes", side: count(len(m.shown), "change", "changes")}
	if len(m.shown) == 0 {
		p.add(successStyle.Bold(true).Render("✓ Nothing to change"))
		p.add(mutedStyle.Render("There is nothing left to write."))
		if len(m.groups) > 0 {
			p.add("")
			p.add(treeLines(m.branches(), width)...)
		}
		p.scrolls = true
		p.keys = []keyHint{{"enter", "finish"}, {"esc", "cancel"}}
		return p
	}

	p.add(headingStyle.Render("Nothing is written until you press y."))
	kept := 0
	for _, e := range m.shown {
		kept += len(e.Conflicts) - m.overridden(e)
	}
	if all := len(m.conflicts()); all > 0 {
		text := fmt.Sprintf("! %s of yours: %d kept, %d overwritten. Press ] to go through them.", count(all, "setting", "settings"), kept, all-kept)
		p.add(styled(warnStyle, wrap(text, width))...)
	}
	p.add("")

	const leastFiles = 5
	tree, group := m.tree(width), m.groups[m.group]
	p.keys = []keyHint{{"y", "apply all"}, {"↑↓", "move"}, {"enter", "files"}, {"esc", "cancel"}}
	if m.inFiles {
		p.keys = []keyHint{{"y", "apply all"}, {"↑↓", "move"}, {"enter", "compare"}, {"esc", "tools"}}
	}
	if kept > 0 {
		p.keys = append(p.keys, keyHint{"]", "next setting of yours"})
	}
	withHelp := p
	withHelp.keys = append(slices.Clone(p.keys), helpKey)
	room := m.canvas().room(withHelp)
	left := room - len(p.body) - len(tree) - 2
	switch {
	case room == 0:
		left = max(len(group.entries), 1)
	case left < leastFiles && !m.inFiles:
		p.list(tree, focus{from: m.group + 1, to: m.group + 1, first: m.group == 0, last: m.group == len(m.groups)-1})
		return p
	case left < leastFiles:
		tree = nil
		left = max(1, room-len(p.body)-1)
	}
	if tree != nil {
		p.add(tree...)
		p.add("")
	}
	p.add(m.fileLines(group, left, width)...)
	return p
}

func (m reviewModel) branches() []branch {
	out := make([]branch, len(m.groups))
	for i, g := range m.groups {
		out[i] = g.branch
	}
	return out
}

func (m reviewModel) tree(width int) []string {
	if m.inFiles {
		return indent(treeOpenAt(m.branches(), m.group, width-2), "  ")
	}
	return treeList(m.branches(), m.group, width)
}

// fileLines lists the files of a group in room lines under a heading.
func (m reviewModel) fileLines(g reviewGroup, room, width int) []string {
	if len(g.entries) == 0 {
		return []string{"  " + headingStyle.Render(g.branch.name), "  " + mutedStyle.Render("Nothing changes here.")}
	}
	first := 0
	if m.inFiles {
		first = max(0, min(m.file-room/2, len(g.entries)-room))
	}
	last := min(len(g.entries), first+room)
	heading := "  " + headingStyle.Render(g.branch.name)
	if last-first < len(g.entries) {
		heading += "  " + mutedStyle.Render(fmt.Sprintf("%d-%d of %d files", first+1, last, len(g.entries)))
	}
	lines := []string{heading}
	pathWidth := 0
	for _, i := range g.entries[first:last] {
		pathWidth = max(pathWidth, lipgloss.Width(m.path(m.shown[i])))
	}
	pathWidth = min(pathWidth, max(20, width-24))
	for f := first; f < last; f++ {
		text := m.fileRow(m.shown[g.entries[f]], pathWidth, m.inFiles && f == m.file)
		if m.inFiles && f == m.file {
			text = selectedStyle.Render(pad(ansi.Truncate("› "+text, width, "…"), width))
		} else {
			text = "  " + text
		}
		lines = append(lines, text)
	}
	return lines
}

// fileRow renders one change, without colors when plain is set so that the
// selection bar covers it evenly.
func (m reviewModel) fileRow(e domain.PreviewEntry, pathWidth int, plain bool) string {
	paint := func(style lipgloss.Style, s string) string {
		if plain {
			return s
		}
		return style.Render(s)
	}
	mark, style := actionMark(e.Action)
	text := paint(style, mark) + " " + pad(m.path(e), pathWidth) + "  " + paint(mutedStyle, string(e.Component))
	if n := len(e.Conflicts); n > 0 {
		text += "  " + paint(warnStyle, fmt.Sprintf("! %d of yours", n))
		if over := m.overridden(e); over > 0 {
			text += paint(errorStyle, fmt.Sprintf(", %d to overwrite", over))
		}
	}
	return text
}

func (m reviewModel) overridden(e domain.PreviewEntry) int {
	n := 0
	for _, c := range e.Conflicts {
		if m.overrides[overrideKey(e.TargetPath, c.Key)] {
			n++
		}
	}
	return n
}

// conflictLines renders the user's own settings that differ from SquadAI's,
// and returns the line the selected one starts on.
func (m reviewModel) conflictLines(e domain.PreviewEntry, width int) (lines []string, at int) {
	if len(e.Conflicts) == 0 {
		return nil, 0
	}
	differ := " of yours differs from SquadAI's"
	if len(e.Conflicts) > 1 {
		differ = " of yours differ from SquadAI's"
	}
	lines = append(lines, warnStyle.Render("! "+count(len(e.Conflicts), "setting", "settings")+differ))
	for i, c := range e.Conflicts {
		choice := "keep mine"
		if m.overrides[overrideKey(e.TargetPath, c.Key)] {
			choice = "overwrite"
		}
		title := visible(c.Key) + "  [" + choice + "]"
		if i == m.conflictIdx {
			at = len(lines)
			lines = append(lines, selectedStyle.Render("› "+title+" "))
		} else {
			lines = append(lines, "  "+title)
		}
		lines = append(lines, indent(facts(width-4,
			[2]string{"yours", visible(c.UserValue)},
			[2]string{"SquadAI's", visible(c.IncomingValue)},
		), "    ")...)
	}
	return append(lines, ""), at
}

func (m reviewModel) detailPage() page {
	width := m.canvas().inner()
	e, ok := m.current()
	p := page{title: "Review changes", scrolls: true}
	if !ok {
		return p
	}
	p.side = string(e.Component)
	mark, style := actionMark(e.Action)
	p.title = m.path(e)
	p.keys = []keyHint{{"y", "apply all"}, {"↑↓", "scroll"}, {"esc", "files"}}
	conflicts, _ := m.conflictLines(e, width)
	if len(conflicts) > 0 {
		p.keys = []keyHint{{"y", "apply all"}, {"o", "keep or overwrite"}, {"]", "next"}, {"↑↓", "scroll"}, {"esc", "files"}}
	}
	p.add(conflicts...)

	diff := strings.TrimRight(visible(e.Diff), "\n")
	switch {
	case diff == "" && len(conflicts) > 0:
		p.add(mutedStyle.Render("Nothing else changes in this file."))
		return p
	case diff == "":
		p.add(style.Render(mark) + mutedStyle.Render(" No text to compare."))
		return p
	case waitsForYes(e):
		p.add(mutedStyle.Render("This changes only with SquadAI's rules:"))
	case len(conflicts) > 0:
		p.add(mutedStyle.Render("Everything else in this file:"))
	}
	lines := strings.Split(diff, "\n")
	if len(lines) > 1 && strings.HasPrefix(lines[0], "--- ") && strings.HasPrefix(lines[1], "+++ ") {
		lines = lines[2:]
	}
	for _, line := range lines {
		p.add(diffLines(line, width)...)
	}
	return p
}

// waitsForYes reports whether all of e is left out without a yes to SquadAI's rules.
func waitsForYes(e domain.PreviewEntry) bool {
	return slices.ContainsFunc(e.Conflicts, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
}

// diffLines colors one line of a diff and breaks it when it is too long, with
// the rest under the text and not under the + or - sign.
func diffLines(line string, width int) []string {
	style := lipgloss.NewStyle()
	switch {
	case strings.HasPrefix(line, "@@"):
		style = mutedStyle
	case strings.HasPrefix(line, "+"):
		style = successStyle
	case strings.HasPrefix(line, "-"):
		style = errorStyle
	}
	var out []string
	runes := []rune(line)
	sign := " "
	if len(runes) > 0 && strings.ContainsRune("+- ", runes[0]) {
		sign, runes = string(runes[0]), runes[1:]
	}
	for first := true; first || len(runes) > 0; first = false {
		n, w := 0, 0
		for n < len(runes) && w+lipgloss.Width(string(runes[n])) <= width-2 {
			w += lipgloss.Width(string(runes[n]))
			n++
		}
		if n == 0 && len(runes) > 0 {
			n = 1
		}
		out = append(out, style.Render(sign+" "+string(runes[:n])))
		runes, sign = runes[n:], " "
	}
	return out
}

func actionMark(a domain.ActionType) (string, lipgloss.Style) {
	switch a {
	case domain.ActionCreate:
		return "+", successStyle
	case domain.ActionUpdate:
		return "~", brandStyle
	case domain.ActionDelete:
		return "-", errorStyle
	}
	return "·", mutedStyle
}
