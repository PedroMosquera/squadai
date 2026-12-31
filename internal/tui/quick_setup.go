package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/domain"
)

type quickStyleOption struct {
	label       string
	desc        string
	preset      domain.SetupPreset
	methodology domain.Methodology
	tier        domain.ModelTier
}

// quickStyleOptions maps plain-language working styles to canonical CLI
// presets — the preset names stay the single vocabulary.
var quickStyleOptions = []quickStyleOption{
	{
		label:  "Keep it simple",
		desc:   "A light setup: sensible rules, low cost, no extra process.",
		preset: domain.PresetSoloMinimal, methodology: domain.MethodologyConventional, tier: domain.ModelTierStarter,
	},
	{
		label:  "Balanced",
		desc:   "Your AI tools write tests as they go and use a mix of fast and powerful models. Recommended.",
		preset: domain.PresetSoloPower, methodology: domain.MethodologyTDD, tier: domain.ModelTierBalanced,
	},
	{
		label:  "Full team of specialists",
		desc:   "AI roles such as planner, builder and reviewer work from written specs. The most thorough, and it uses more tokens.",
		preset: domain.PresetFullSquad, methodology: domain.MethodologySDD, tier: domain.ModelTierBalanced,
	},
}

// quickExtraOption is one optional extra on the quick track. Extras map to
// either the project-memory component or a curated MCP server. The community
// knowledge-graph server ("memory") is intentionally NOT offered here — it
// overlaps with Project Memory and stays an advanced-track choice.
type quickExtraOption struct {
	key        string // "project-memory" or a curated MCP server name
	label      string
	desc       string
	isMemory   bool // true for the project-memory component toggle
	preChecked bool
}

var quickExtraOptions = []quickExtraOption{
	{
		key:        "project-memory",
		label:      "Project memory",
		desc:       "A shared project notebook your AI tools read and keep up to date.",
		isMemory:   true,
		preChecked: true,
	},
	{
		key:        "squadai",
		label:      "SquadAI in your agent",
		desc:       "Lets your AI tools run SquadAI themselves: check status, sync config, and use project memory.",
		preChecked: true,
	},
	{
		key:        "context7",
		label:      "Live documentation lookup",
		desc:       "Lets your tools read up-to-date docs for the libraries you use.",
		preChecked: true,
	},
	{
		key:   "github",
		label: "GitHub access",
		desc:  "Lets your tools read issues and pull requests on GitHub.",
	},
	{
		key:   "sentry",
		label: "Error tracking (Sentry)",
		desc:  "Lets your tools look up production errors and stack traces.",
	},
	{
		key:   "sequential-thinking",
		label: "Step-by-step reasoning helper",
		desc:  "Helps your tools think through tricky problems in explicit steps.",
	},
}

// startQuickSetup opens the short setup, from the project's current answers
// when change is set.
func (m Model) startQuickSetup(change bool) Model {
	m = m.withAnswers(change).show(screenQuickAgents)
	m.quickExtras = make(map[string]bool, len(quickExtraOptions))
	for _, e := range quickExtraOptions {
		switch {
		case m.before == nil:
			m.quickExtras[e.key] = e.preChecked
		case e.isMemory:
			m.quickExtras[e.key] = m.projectMemoryEnabled
		default:
			m.quickExtras[e.key] = m.mcpSelections[e.key]
		}
	}
	return m
}

var quickSteps = []screen{screenQuickAgents, screenQuickStyle, screenQuickExtras, screenQuickSummary}

func (m Model) quickIndex() int {
	for i, s := range quickSteps {
		if s == m.screen {
			return i
		}
	}
	return 0
}

func (m Model) showQuick(s screen) Model {
	m = m.show(s)
	if s == screenQuickStyle {
		m.listCursor = m.quickStyleIndex()
	}
	return m
}

func (m Model) handleQuickKey(key string) (tea.Model, tea.Cmd) {
	if next, ok := moveCursor(key, m.listCursor, len(m.quickOptions())); ok {
		m.listCursor = next
		return m, nil
	}
	switch key {
	case " ":
		return m.toggle(), nil
	case "enter":
		switch m.screen {
		case screenQuickAgents:
			if countSelected(m.agentSelections) == 0 {
				return m, nil
			}
		case screenQuickStyle:
			style := m.quickStyles()[m.listCursor]
			if style.methodology != m.methodology || style.tier != m.modelTier {
				m.setupPreset, m.methodology, m.modelTier = style.preset, style.methodology, style.tier
			}
		case screenQuickSummary:
			return m.applyQuickSelections().saveSetup()
		}
		return m.showQuick(quickSteps[m.quickIndex()+1]), nil
	case "c":
		if m.screen == screenQuickSummary {
			m = m.applyQuickSelections()
			m.setupPreset = domain.PresetCustom
			return m.showStep(screenInitAdapters), nil
		}
	case "esc":
		if m.screen == screenQuickAgents {
			return m.toMenu()
		}
		return m.showQuick(quickSteps[m.quickIndex()-1]), nil
	}
	return m, nil
}

// applyQuickSelections turns the answers into the ones the full setup uses.
func (m Model) applyQuickSelections() Model {
	if m.before == nil {
		m.mcpSelections = make(map[string]bool)
	}
	for _, e := range quickExtraOptions {
		if !e.isMemory {
			m.mcpSelections[e.key] = m.quickExtras[e.key]
		}
	}
	m.projectMemoryEnabled = m.quickExtras["project-memory"]
	return m
}

// quickStyles lists the ways of working to choose from. One that the project
// has and no other row describes comes first, so that enter keeps it.
func (m Model) quickStyles() []quickStyleOption {
	if m.before == nil || m.before.Methodology == "" {
		return quickStyleOptions
	}
	now := quickStyleOption{preset: m.before.Preset, methodology: m.before.Methodology, tier: m.before.ModelTier}
	if !presetFits(now.preset, now.methodology, now.tier) {
		now.preset = domain.PresetCustom
	}
	for _, o := range quickStyleOptions {
		if o.methodology == now.methodology && o.tier == now.tier {
			return quickStyleOptions
		}
	}
	now.label = "As it is now"
	now.desc = choiceLabel(methodologyChoices, now.methodology)
	if now.tier != "" {
		now.desc += ", with models set to " + choiceLabel(modelTierChoices, now.tier)
	}
	now.desc = visible(now.desc) + "."
	return append([]quickStyleOption{now}, quickStyleOptions...)
}

// quickStyleIndex returns the row of the current way of working, or the
// recommended one when nothing is chosen yet.
func (m Model) quickStyleIndex() int {
	styles := m.quickStyles()
	for _, same := range []func(quickStyleOption) bool{
		func(o quickStyleOption) bool { return o.methodology == m.methodology && o.tier == m.modelTier },
		func(o quickStyleOption) bool { return o.preset == domain.PresetSoloPower },
	} {
		if i := slices.IndexFunc(styles, same); i >= 0 {
			return i
		}
	}
	return 0
}

func countSelected(sel map[string]bool) int { return len(selectedKeys(sel)) }

func (m Model) quickOptions() []option {
	var out []option
	switch m.screen {
	case screenQuickAgents:
		return m.agentOptions()
	case screenQuickStyle:
		for _, o := range m.quickStyles() {
			out = append(out, option{label: o.label, desc: o.desc})
		}
	case screenQuickExtras:
		for _, o := range quickExtraOptions {
			out = append(out, option{mark: checkMark(m.quickExtras[o.key]), label: o.label, desc: o.desc})
		}
	}
	return out
}

func (m Model) quickPage() page {
	width := m.canvas().inner()
	p := page{
		title: "Set up", side: fmt.Sprintf("step %d of %d", m.quickIndex()+1, len(quickSteps)),
		keys: []keyHint{{"↑↓", "move"}, {"space", "on or off"}, {"enter", "continue"}, {"esc", "back"}},
	}
	switch m.screen {
	case screenQuickAgents:
		if m.before == nil {
			p.header = m.banner()
		}
		p.add(headingStyle.Render("Which AI coding tools do you use?"), m.agentsNote())
		p.keys[3].does = "menu"
	case screenQuickStyle:
		p.add(headingStyle.Render("How do you like to work?"))
		p.keys = []keyHint{{"↑↓", "move"}, {"enter", "choose"}, {"esc", "back"}}
	case screenQuickExtras:
		p.add(headingStyle.Render("Anything extra?"), mutedStyle.Render("You can change these at any time."))
	case screenQuickSummary:
		return m.quickSummary(p, width)
	}
	p.add("")
	p.list(optionList(m.quickOptions(), m.listCursor, width))
	return p
}

func (m Model) quickSummary(p page, width int) page {
	var extras []string
	for _, o := range quickExtraOptions {
		if m.quickExtras[o.key] {
			extras = append(extras, o.label)
		}
	}
	p.add(headingStyle.Render("Ready to set up"), "")
	p.add(facts(width,
		[2]string{"Tools", joinOr(agentNames(m.agentSelections), "none")},
		[2]string{"Style", m.styleName()},
		[2]string{"Extras", joinOr(extras, "none")},
	)...)
	p.add("")
	if note := m.startAgentNote(); note != "" {
		p.add(wrap(note, width)...)
	}
	p.add(m.afterSetup(width)...)
	p.scrolls = true
	p.keys = []keyHint{{"enter", "see the changes"}, {"c", "choose more yourself"}, {"esc", "back"}}
	return p
}

// styleName names the chosen way of working. One without a name of its own is
// described.
func (m Model) styleName() string {
	style := m.quickStyles()[m.quickStyleIndex()]
	if style.label == "As it is now" {
		return strings.TrimSuffix(style.desc, ".")
	}
	return style.label
}

func (m Model) quickDonePage() page {
	width := m.canvas().inner()
	p := page{title: "Setup done", side: projectName(), scrolls: true, keys: []keyHint{{"enter", "menu"}}}
	waiting := m.waitingRules(width)
	if waiting != nil {
		p.add(warnStyle.Bold(true).Render("! Set up, except for SquadAI's permission rules"))
		p.add(append(waiting, "")...)
	}
	if m.blocked > 0 {
		p.add(warnStyle.Bold(true).Render("! Set up, except for " + count(m.blocked, "file", "files")))
	} else if waiting == nil {
		p.add(successStyle.Bold(true).Render("✓ You're all set"))
	}
	p.add(wrap("Open your AI tool in this folder and start working. SquadAI made "+count(m.writes, "change", "changes")+" and a backup.", width)...)
	if done := m.applyBranches(); len(done) > 0 {
		p.add("")
		p.add(treeLines(done, width)...)
	}
	if notes := authNotes(m.mcpSelections, width); len(notes) > 0 {
		p.add("")
		p.add(notes...)
	}
	p.add(goodToKnow(append(slices.Clone(m.setupNotes), m.applyNotes()), width)...)
	return p
}

func goodToKnow(notes []string, width int) []string {
	text := strings.TrimSpace(strings.Join(notes, "\n"))
	if text == "" {
		return nil
	}
	return append([]string{"", headingStyle.Render("Good to know")}, outputLines(text, width)...)
}

// applyNotes returns the notes in the output of the last apply, with short paths.
func (m Model) applyNotes() string {
	var notes []string
	for _, l := range strings.Split(m.output, "\n") {
		if note, starts := strings.CutPrefix(l, "Note: "); starts {
			notes = append(notes, note)
		} else if len(notes) > 0 && strings.HasPrefix(l, "  ") {
			notes[len(notes)-1] += "\n" + l
		}
	}
	short := strings.NewReplacer(workingDir()+string(filepath.Separator), "", m.homeDir+string(filepath.Separator), "~/")
	return short.Replace(strings.Join(notes, "\n\n"))
}

// banner is the squad drawing for the first screen, or nil when the terminal
// is too small to hold it and the question.
func (m Model) banner() []string {
	const drawingWidth, robotFrom, nameFrom = 56, 24, 31
	if m.canvas().inner() < drawingWidth || m.height > 0 && m.height < 24 {
		return nil
	}
	art, err := assets.Read("brand/banner-squadai.txt")
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(strings.Trim(art, "\n"), "\n") {
		runes := []rune(pad(l, drawingWidth))
		lines = append(lines, brandStyle.Render(string(runes[:robotFrom]))+
			aquaStyle.Render(string(runes[robotFrom:nameFrom]))+
			headingStyle.Render(string(runes[nameFrom:])))
	}
	return lines
}
