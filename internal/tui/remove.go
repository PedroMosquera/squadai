package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
)

var typeableName = regexp.MustCompile(`^[ -~]{1,40}$`)

// removeWord is what the user types to confirm: the project's folder name, or
// "remove" when that name is hard to type.
func removeWord() string {
	name := filepath.Base(workingDir())
	if !typeableName.MatchString(name) || name == "." || name == "/" {
		return "remove"
	}
	return name
}

// removePlan is what `squadai remove --force` would do here, taken from that
// command's own dry run.
type removePlan struct {
	Deleted, Stripped, Kept, Instructions []string
}

func planRemove() (removePlan, error) {
	var plan removePlan
	var out bytes.Buffer
	if err := cli.RunRemove([]string{"--dry-run", "--json"}, &out); err != nil {
		return plan, err
	}
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		return plan, fmt.Errorf("read the removal plan: %w", err)
	}
	return plan, nil
}

func (m Model) nothingToRemove() bool {
	return m.removeErr == nil && len(m.removePlan.Deleted)+len(m.removePlan.Stripped)+len(m.removePlan.Kept) == 0
}

func (m Model) handleRemoveKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	c, p := m.canvas(), m.removePage()
	switch msg.Type {
	case tea.KeyEsc:
		return m.toMenu()
	case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
		m.scroll, _ = moveScroll(msg.String(), m.scroll, c.room(p), c.maxScroll(p))
		return m, nil
	}
	if m.removeErr != nil || m.nothingToRemove() {
		if msg.Type == tea.KeyEnter {
			return m.toMenu()
		}
		return m, nil
	}
	switch msg.Type {
	case tea.KeyEnter:
		if m.removeTyped != removeWord() {
			return m, nil
		}
		return m.run(taskRemove, func(out *bytes.Buffer) error {
			return cli.RunRemove([]string{"--force"}, out)
		})
	case tea.KeyBackspace:
		if r := []rune(m.removeTyped); len(r) > 0 {
			m.removeTyped = string(r[:len(r)-1])
		}
	case tea.KeyCtrlU:
		m.removeTyped = ""
	case tea.KeyRunes, tea.KeySpace:
		if len(m.removeTyped) < 80 {
			m.removeTyped += visible(string(msg.Runes))
		}
	}
	m.scroll = 0
	return m, nil
}

func (m Model) removePage() page {
	width := m.canvas().inner()
	p := page{title: "Remove SquadAI", side: projectName(), scrolls: true, keys: []keyHint{{"esc", "menu"}}}
	switch {
	case m.removeErr != nil:
		p.add(styled(errorStyle, wrap("✗ Could not work out what to remove: "+visible(m.removeErr.Error()), width))...)
		return p
	case m.nothingToRemove():
		p.add("There is nothing to remove. SquadAI has not written any files in this project.")
		return p
	}

	deleted, cleaned := m.removePlan.Deleted, m.removePlan.Stripped
	p.add(count(len(deleted), "file or folder", "files and folders") + " will be deleted.")
	if len(cleaned) > 0 {
		p.add(wrap(count(len(cleaned), "file stays, without its marked SquadAI section.", "files stay, without their marked SquadAI sections."), width)...)
	}
	if n := len(m.removePlan.Kept); n > 0 {
		p.add(wrap(count(n, "file stays as it is: you changed it, SquadAI cannot tell its part from yours, or a link leads out of the project to it.", "files stay as they are: you changed them, SquadAI cannot tell its part from yours, or a link leads out of the project to them."), width)...)
	}
	if n := len(m.removePlan.Instructions); n > 0 {
		p.add(wrap(count(n, "file holds", "files hold")+" project instructions from /squadai-init. They go too.", width)...)
	}
	p.add("A backup will be in History.", "")
	p.add(treeLines(m.removeBranches(), width)...)
	word := removeWord()
	p.add("", "Type "+headingStyle.Render(word)+" to confirm:  "+brandStyle.Render(m.removeTyped)+"▏")
	p.add(m.removeGroup("Deleted", deleted, errorStyle.Render("-"))...)
	p.add(m.removeGroup(staysCleaned, cleaned, warnStyle.Render("~"))...)
	p.add(m.removeGroup(staysKept, m.removePlan.Kept, mutedStyle.Render("="))...)

	p.keys = []keyHint{{"↑↓", "see all files"}, {"esc", "cancel"}}
	if m.removeTyped == word {
		p.keys = append([]keyHint{{"enter", "remove SquadAI"}}, p.keys...)
	}
	return p
}

const (
	staysCleaned = "Stay, without the marked SquadAI sections"
	staysKept    = "Stay as they are"
)

// whatStays lists the files that are left after the removal.
func (m Model) whatStays(width int) []string {
	left := func(paths []string) (out []string) {
		for _, path := range paths {
			if _, err := os.Stat(path); err == nil {
				out = append(out, path)
			}
		}
		return out
	}
	cleaned, kept := left(m.removePlan.Stripped), left(m.removePlan.Kept)
	lines := styled(mutedStyle, wrap("The backup is in History.", width))
	if n := len(cleaned) + len(kept); n > 0 {
		lines = append(lines, "")
		lines = append(lines, wrap(count(n, "file stays", "files stay")+" in this project. They can hold your own text, text from SquadAI, or both. Delete the ones you do not need.", width)...)
	}
	lines = append(lines, m.removeGroup(staysCleaned, cleaned, warnStyle.Render("~"))...)
	return append(lines, m.removeGroup(staysKept, kept, mutedStyle.Render("="))...)
}

func (m Model) byOwner(paths []string) map[domain.AgentID][]string {
	out := make(map[domain.AgentID][]string)
	for _, path := range paths {
		shown := visible(showPath(path, workingDir(), m.homeDir))
		out[ownerOf(shown)] = append(out[ownerOf(shown)], shown)
	}
	return out
}

// removeBranches says what leaves on every branch.
func (m Model) removeBranches() []branch {
	deleted, stay := m.byOwner(m.removePlan.Deleted), m.byOwner(slices.Concat(m.removePlan.Stripped, m.removePlan.Kept))
	var out []branch
	for _, id := range owners() {
		var parts []string
		if n := len(deleted[id]); n > 0 {
			parts = append(parts, fmt.Sprintf("%d deleted", n))
		}
		if n := len(stay[id]); n > 0 {
			parts = append(parts, fmt.Sprintf("%d stay", n))
		}
		if len(parts) > 0 {
			out = append(out, branch{owner: id, name: ownerName(id), state: strings.Join(parts, ", ")})
		}
	}
	return out
}

// removeGroup lists files under a heading, in the order of the tree.
func (m Model) removeGroup(title string, paths []string, mark string) []string {
	if len(paths) == 0 {
		return nil
	}
	lines := []string{"", headingStyle.Render(title)}
	files := m.byOwner(paths)
	for _, id := range owners() {
		for _, path := range files[id] {
			lines = append(lines, "  "+mark+" "+path)
		}
	}
	return lines
}
