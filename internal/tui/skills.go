package tui

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/assets"
)

type skillEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Install     string `json:"install"` // owner/repo@skill identifier passed to `npx skills add`
}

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

// loadSkillCatalog reads the embedded catalog, sorted by name.
func loadSkillCatalog() (skillCatalog, error) {
	raw, err := assets.Read("skills/catalog.json")
	if err != nil {
		return skillCatalog{}, fmt.Errorf("load skill catalog: %w", err)
	}
	var cat skillCatalog
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return skillCatalog{}, fmt.Errorf("parse skill catalog: %w", err)
	}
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

func (c skillCatalog) installBase() string {
	if base := strings.TrimSpace(c.InstallCommand); base != "" {
		return base
	}
	return defaultSkillInstallCmd
}

// skills returns the skills of the open category.
func (m Model) skills() []skillEntry {
	if m.skillCatCursor >= len(m.skillCat.Categories) {
		return nil
	}
	return m.skillCat.Categories[m.skillCatCursor].Skills
}

func (m Model) handleSkillsKey(key string) (tea.Model, tea.Cmd) {
	categories, skills := len(m.skillCat.Categories), m.skills()
	if next, ok := moveCursor(key, m.listCursor, len(skills)); ok {
		m.listCursor = next
		return m, nil
	}
	switch key {
	case "tab", "right", "l", "shift+tab", "left", "h":
		if categories == 0 {
			return m, nil
		}
		step := 1
		if key == "shift+tab" || key == "left" || key == "h" {
			step = categories - 1
		}
		m.skillCatCursor = (m.skillCatCursor + step) % categories
		m.listCursor = 0
	case "enter":
		if m.listCursor < len(skills) && skills[m.listCursor].Install != "" {
			m.pendingSkillName = skills[m.listCursor].Name
			m.pendingSkillCmd = m.skillCat.installBase() + " " + skills[m.listCursor].Install
			m.screen = screenSkillInstallConfirm
		}
	case "esc", "q":
		return m.toMenu()
	}
	return m, nil
}

func (m Model) skillsPage() page {
	width := m.canvas().inner()
	p := page{title: "Skills", side: projectName(), keys: []keyHint{{"esc", "menu"}}}
	switch {
	case m.skillCatErr != nil:
		p.add(errorStyle.Render("✗ Could not load the catalog: " + visible(m.skillCatErr.Error())))
		return p
	case len(m.skillCat.Categories) == 0:
		p.add("The catalog has no skills.")
		return p
	}

	var names []string
	for _, c := range m.skillCat.Categories {
		names = append(names, c.Name)
	}
	p.add(tabs(names, m.skillCatCursor, width)...)
	p.add("")
	var options []option
	for _, s := range m.skills() {
		options = append(options, option{label: s.Name, desc: s.Description})
	}
	p.list(optionList(options, m.listCursor, width))
	if m.skillCat.BrowseURL != "" {
		p.add("", mutedStyle.Render("More skills: "+m.skillCat.BrowseURL))
	}
	p.keys = []keyHint{{"←→", "category"}, {"↑↓", "skill"}, {"enter", "install"}, {"esc", "menu"}}
	return p
}

func npxMissing() bool {
	_, err := exec.LookPath("npx")
	return err != nil
}

func (m Model) handleSkillConfirmKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "y", "Y":
		if npxMissing() {
			return m, nil
		}
		m = m.begin(taskSkill)
		cmdLine := m.pendingSkillCmd
		return m, func() tea.Msg { return runShellCommand(cmdLine) }
	case "n", "N", "esc", "q":
		m.pendingSkillName, m.pendingSkillCmd = "", ""
		m.screen = screenSkillBrowser
	}
	return m, nil
}

func (m Model) skillConfirmPage() page {
	width := m.canvas().inner()
	p := page{title: "Install a skill", side: projectName()}
	p.add(facts(width, [2]string{"Skill", m.pendingSkillName}, [2]string{"Runs", m.pendingSkillCmd})...)
	p.add("")
	if npxMissing() {
		p.add(errorStyle.Render("✗ npx is not installed, so skills cannot be added yet."))
		p.add(mutedStyle.Render("It comes with Node.js: https://nodejs.org"))
		p.keys = []keyHint{{"esc", "back"}}
		return p
	}
	p.add(styled(mutedStyle, wrap("The skill is written by its community author. The command downloads it into this project.", width))...)
	p.keys = []keyHint{{"y", "install"}, {"esc", "back"}}
	return p
}

// runShellCommand runs a skill-install command from the embedded catalog and
// refuses any other command line.
func runShellCommand(cmdLine string) commandResult {
	parts, err := validateSkillInstallCmd(cmdLine)
	if err != nil {
		return commandResult{err: err}
	}
	cmd := exec.Command(parts[0], parts[1:]...) //nolint:gosec // parts passed validateSkillInstallCmd
	out, err := cmd.CombinedOutput()
	return commandResult{output: string(out), err: err}
}
