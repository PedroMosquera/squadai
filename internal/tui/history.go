package tui

import (
	"bytes"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/governance"
)

type historyMsg struct {
	backups    []backup.Manifest
	backupsErr error
	events     []governance.Event
	eventsErr  error
}

// projectBackups lists the backups of a project, newest first, and those that name no
// project but hold files of this one. All projects share one backup folder.
func projectBackups(homeDir, projectDir string) (*backup.Store, []backup.Manifest, error) {
	dir := "~/.squadai/backups"
	if cfg, err := cli.LoadAndMerge(homeDir, projectDir); err == nil && cfg.Paths.BackupDir != "" {
		dir = cfg.Paths.BackupDir
	}
	store := backup.NewStore(backup.ResolveBackupDir(dir, homeDir))
	all, err := store.List()
	if err != nil {
		return nil, nil, err
	}
	return store, slices.DeleteFunc(all, func(b backup.Manifest) bool {
		if b.ProjectDir() != "" {
			return len(backup.Of([]backup.Manifest{b}, projectDir)) == 0
		}
		return !slices.ContainsFunc(b.AffectedFiles, func(f backup.FileSnapshot) bool {
			_, ok := within(f.Path, projectDir)
			return ok
		})
	}), nil
}

// restorable is projectBackups with all files that a restore of each one changes.
func restorable(homeDir, projectDir string) ([]backup.Manifest, error) {
	store, backups, err := projectBackups(homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	ofProject := backup.Of(backups, projectDir)
	out := make([]backup.Manifest, len(backups))
	for i, b := range backups {
		if out[i] = b; b.ProjectDir() != "" {
			out[i] = store.AsOf(b, backup.Since(b, ofProject))
		}
	}
	return out, nil
}

func (m Model) startHistory() (Model, tea.Cmd) {
	m = m.show(screenHistory)
	m.history = nil
	m.historyEvents = false
	return m, m.loadHistory()
}

func (m Model) loadHistory() tea.Cmd {
	homeDir := m.homeDir
	return func() tea.Msg {
		var h historyMsg
		dir := workingDir()
		h.backups, h.backupsErr = restorable(homeDir, dir)
		h.events, h.eventsErr = governance.OpenAuditLog(dir).Read(0, "")
		return h
	}
}

func (m Model) handleHistoryKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "tab", "left", "right", "h", "l":
		m.historyEvents = !m.historyEvents
		m.scroll = 0
		return m, nil
	case "esc", "q":
		return m.toMenu()
	}
	if m.historyEvents || m.history == nil {
		return m, nil
	}
	if next, ok := moveCursor(key, m.listCursor, len(m.history.backups)); ok {
		m.listCursor = next
		return m, nil
	}
	if key == "enter" && m.listCursor < len(m.history.backups) {
		m.restoring = m.history.backups[m.listCursor]
		m.scroll = 0
		m.screen = screenRestoreConfirm
	}
	return m, nil
}

func (m Model) historyPage() page {
	width := m.canvas().inner()
	current := 0
	if m.historyEvents {
		current = 1
	}
	p := page{title: "History", side: projectName()}
	p.add(tabs([]string{"Backups", "Events"}, current, width)...)
	p.add("")
	p.keys = []keyHint{{"tab", "backups or events"}, {"esc", "menu"}}

	switch {
	case m.history == nil:
		p.add(mutedStyle.Render("Reading the history"))
	case m.historyEvents:
		p.scrolls = true
		p.keys = append([]keyHint{{"↑↓", "scroll"}}, p.keys...)
		p.add(m.eventLines(width)...)
	case m.history.backupsErr != nil:
		p.add(errorStyle.Render("✗ Could not read the backups: " + visible(m.history.backupsErr.Error())))
	case len(m.history.backups) == 0:
		p.add("No backups for this project yet.")
		p.add(mutedStyle.Render("SquadAI makes one before every apply and before it removes anything."))
	default:
		now := time.Now()
		var options []option
		for _, b := range m.history.backups {
			back, gone, _, _ := restoreEffect(b, workingDir(), m.homeDir)
			desc := "before " + visible(b.Command) + ". Restoring writes " + count(len(back), "file", "files")
			if len(gone) > 0 {
				desc += " and deletes " + count(len(gone), "file", "files")
			}
			if b.Status == "restored" {
				desc += ". Restored once already"
			}
			options = append(options, option{label: ago(b.Timestamp, now), desc: desc})
		}
		p.list(optionList(options, m.listCursor, width))
		p.keys = append([]keyHint{{"↑↓", "move"}, {"enter", "look inside"}}, p.keys...)
	}
	return p
}

func (m Model) eventLines(width int) []string {
	switch {
	case m.history.eventsErr != nil:
		return []string{errorStyle.Render("✗ Could not read the events: " + visible(m.history.eventsErr.Error()))}
	case len(m.history.events) == 0:
		return append([]string{"No events recorded yet."},
			styled(mutedStyle, wrap("Run 'squadai watch' in a terminal to record changes to SquadAI's files.", width))...)
	}
	var lines []string
	for _, e := range m.history.events {
		kind := string(e.Kind)
		style := successStyle
		switch {
		case strings.HasPrefix(kind, "drift:"):
			style = warnStyle
		case e.Kind == governance.KindVerifyFail:
			style = errorStyle
		}
		text := strings.TrimSpace(visible(e.Path + "  " + e.Detail))
		when := mutedStyle.Render(e.Timestamp.Local().Format("02 Jan 15:04")) + "  " + style.Render(pad(kind, 24))
		if width < sideBySide {
			lines = append(lines, when)
			lines = append(lines, indent(wrap(text, width-2), "  ")...)
			continue
		}
		const textColumn = 40
		wrapped := wrap(text, width-textColumn)
		lines = append(lines, when+"  "+wrapped[0])
		lines = append(lines, indent(wrapped[1:], strings.Repeat(" ", textColumn))...)
	}
	return lines
}

// restoreEffect splits a backup into the files a restore writes back and the
// ones it deletes, with those of which it changes only the part of this project, and
// reports how many of them are outside the project.
func restoreEffect(b backup.Manifest, projectDir, homeDir string) (back, gone, part []string, outside int) {
	for _, f := range b.AffectedFiles {
		if _, ok := within(f.Path, projectDir); !ok {
			outside++
		}
		shown := visible(showPath(f.Path, projectDir, homeDir))
		switch {
		case f.Part:
			part = append(part, shown)
		case f.ExistedBefore:
			back = append(back, shown)
		default:
			gone = append(gone, shown)
		}
	}
	return back, gone, part, outside
}

func (m Model) handleRestoreKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "y":
		id := m.restoring.ID
		return m.run(taskRestore, func(out *bytes.Buffer) error {
			return cli.RunRestore([]string{id}, out)
		})
	case "n", "esc", "q":
		m.scroll = 0
		m.screen = screenHistory
	}
	return m, nil
}

func (m Model) restorePage() page {
	width := m.canvas().inner()
	b := m.restoring
	back, gone, part, outside := restoreEffect(b, workingDir(), m.homeDir)
	p := page{title: "Restore a backup", side: projectName(), scrolls: true}
	p.add(facts(width,
		[2]string{"Made", b.Timestamp.Local().Format("2 Jan 2006 15:04") + ", before " + visible(b.Command)},
		[2]string{"Backup", visible(b.ID)},
	)...)
	p.add("")
	p.add(styled(warnStyle, wrap("! This replaces the current files. A backup of them is made first.", width))...)
	if outside > 0 {
		p.add(styled(warnStyle, wrap("! "+count(outside, "file is", "files are")+" outside this project.", width))...)
	}
	for _, f := range b.AffectedFiles {
		if f.Whole != "" {
			p.add(styled(warnStyle, wrap("! All of "+visible(showPath(f.Path, workingDir(), m.homeDir))+" goes back, also what other projects have there, because "+visible(f.Whole)+".", width))...)
		}
	}
	section := func(title string, paths []string, mark string) {
		if len(paths) == 0 {
			return
		}
		p.add("", headingStyle.Render(title))
		for _, path := range paths {
			p.add("  " + mark + " " + path)
		}
	}
	section("Written back: "+count(len(back), "file", "files"), back, successStyle.Render("+"))
	section("Only the part of this project goes back: "+count(len(part), "file", "files"), part, successStyle.Render("+"))
	section("Deleted, because the backup was made before they existed: "+count(len(gone), "file", "files"), gone, errorStyle.Render("-"))
	p.keys = []keyHint{{"y", "restore"}, {"↑↓", "scroll"}, {"esc", "back"}}
	return p
}
