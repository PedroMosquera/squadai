package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/doctor"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
)

// finding is one result on the Check screen, from verify or doctor.
type finding struct {
	status doctor.CheckStatus
	text   string
	fix    string
}

const applyFix = "Apply puts this right."

type checkDoneMsg struct {
	findings []finding
	doctor   []doctor.CheckResult // what runDoctorFix needs
	err      error
}

type doctorFixDone struct{ lines []string }

func (m Model) startCheck() (Model, tea.Cmd) {
	m = m.show(screenCheck)
	m.check = nil
	m.checkFixed = nil
	m.checkPasses = false
	return m, m.runChecks()
}

// runChecks joins `verify`, which looks at the written files, and `doctor`,
// which looks at the machine and the setup.
func (m Model) runChecks() tea.Cmd {
	homeDir, adapters := m.homeDir, m.adapters
	return func() tea.Msg {
		var out checkDoneMsg
		files, err := verifyFindings()
		if err != nil {
			out.findings = append(out.findings, finding{status: doctor.CheckFail, text: "Could not check the written files: " + err.Error()})
		}
		out.findings = append(out.findings, files...)

		d := doctor.New(homeDir, workingDir(), adapters, enabledServers(homeDir))
		out.doctor, out.err = d.Run(context.Background(), doctor.Options{})
		for _, r := range out.doctor {
			out.findings = append(out.findings, finding{status: r.Status, text: strings.ReplaceAll(r.Message, " \u2014 ", ": "), fix: r.FixHint})
		}
		home := loadHomeState(homeDir)
		putBack, _ := home.changed()
		out.findings = joinByFile(joinByProgram(out.findings), putBack, home.pending, home.kept)
		return out
	}
}

var notInstalled = regexp.MustCompile(`^(?:(.+): )?(\S+) not found in PATH`)

// joinByProgram replaces the findings about programs that one installation
// brings, and about the servers that need them, by a single one.
func joinByProgram(findings []finding) []finding {
	remedy := make(map[string]string)
	for _, f := range findings {
		if m := notInstalled.FindStringSubmatch(f.text); m != nil && m[1] == "" {
			remedy[m[2]] = f.fix
		}
	}
	type cause struct {
		at             int
		programs, uses []string
	}
	causes := make(map[string]*cause)
	var out []finding
	for _, f := range findings {
		m := notInstalled.FindStringSubmatch(f.text)
		if m == nil || remedy[m[2]] == "" {
			out = append(out, f)
			continue
		}
		fix := remedy[m[2]]
		c := causes[fix]
		if c == nil {
			c = &cause{at: len(out)}
			causes[fix] = c
			out = append(out, finding{status: f.status, fix: fix})
		}
		if !slices.Contains(c.programs, m[2]) {
			c.programs = append(c.programs, m[2])
		}
		if m[1] != "" {
			c.uses = append(c.uses, m[1])
		}
		if f.status == doctor.CheckFail {
			out[c.at].status = doctor.CheckFail
		}
	}
	for _, c := range causes {
		slices.Sort(c.programs)
		text := strings.Join(c.programs, " and ") + " " + plural(len(c.programs), "is", "are") + " not installed"
		if len(c.uses) > 0 {
			text += ", so " + strings.Join(c.uses, " and ") + " cannot start"
		}
		out[c.at].text = text
	}
	return out
}

// joinByFile replaces all the problems that name one changed file by a single
// one, because one Apply solves them all. It names Apply as the remedy only for
// files in pending, the ones the next apply writes. A file in kept differs
// because the user wanted it to.
func joinByFile(findings []finding, changed []governance.DriftResult, pending, kept []string) []finding {
	var out []finding
	for _, path := range kept {
		out = append(out, finding{status: doctor.CheckWarn, text: path + ": keeps something of yours", fix: "Fine if you want it so. For SquadAI's value of a setting, open Apply, go to it with ] and press o. For SquadAI's version of a role, skill, command or workflow, delete the file and apply again. If SquadAI wrote the file first, verify --ci fails until then."})
	}
	for _, f := range changed {
		out = append(out, finding{status: doctor.CheckFail, text: f.Path + ": " + f.Detail, fix: applyFix})
	}
	for _, f := range findings {
		isKept := slices.ContainsFunc(kept, func(path string) bool { return namesFile(f.text, path) })
		if isKept && strings.Contains(f.text, mcp.CheckDiffers) {
			continue
		}
		if f.status == doctor.CheckFail {
			if slices.ContainsFunc(changed, func(c governance.DriftResult) bool { return namesFile(f.text, c.Path) }) {
				continue
			}
			if isKept {
				continue
			}
			if slices.ContainsFunc(pending, func(path string) bool { return namesFile(f.text, path) }) {
				f.fix = applyFix
			}
			if slices.Contains(out, f) { // two tools can share the file
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

// namesFile reports whether text names the project file at path, on its own or
// as the end of a longer path to the same project.
func namesFile(text, path string) bool {
	full := filepath.Join(workingDir(), path)
	for _, word := range strings.Fields(text) {
		word = strings.Trim(word, ",:;()'\"")
		if word == path || word == full {
			return true
		}
	}
	return false
}

func verifyFindings() ([]finding, error) {
	var buf bytes.Buffer
	runErr := cli.RunVerify([]string{"--json"}, &buf)
	var report domain.VerifyReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("read verify report: %w", err)
	}
	var out []finding
	for _, r := range report.Results {
		f := finding{status: doctor.CheckPass, text: r.Check}
		switch {
		case r.Severity == domain.SeverityWarning:
			f.status = doctor.CheckWarn
		case !r.Passed:
			f.status = doctor.CheckFail
		}
		if r.Component != "" {
			f.text = r.Component + ": " + f.text
		}
		if r.Message != "" {
			f.text += ", " + r.Message
		}
		out = append(out, f)
	}
	return out, nil
}

// enabledServers returns the curated MCP servers this project uses, so nobody
// is told to fix a server they did not choose.
func enabledServers(homeDir string) []domain.CuratedMCPServer {
	cfg, err := cli.LoadAndMerge(homeDir, workingDir())
	if err != nil {
		return nil
	}
	var out []domain.CuratedMCPServer
	for _, s := range domain.DefaultMCPCatalog() {
		if cfg.MCP[s.Name].Enabled {
			out = append(out, s)
		}
	}
	return out
}

func fixable(results []doctor.CheckResult) int {
	n := 0
	for _, r := range results {
		if r.AutoFixable && r.Status == doctor.CheckFail {
			n++
		}
	}
	return n
}

func (m Model) runDoctorFix() tea.Cmd {
	homeDir, adapters, results := m.homeDir, m.adapters, m.check.doctor
	return func() tea.Msg {
		d := doctor.New(homeDir, workingDir(), adapters, enabledServers(homeDir))
		var done doctorFixDone
		for _, r := range d.Fix(context.Background(), results) {
			if r.Err != nil {
				done.lines = append(done.lines, errorStyle.Render("✗ ")+visible(r.CheckResult.Name+": "+r.Err.Error()))
			} else {
				done.lines = append(done.lines, successStyle.Render("✓ ")+"Fixed "+visible(r.CheckResult.Name))
			}
		}
		return done
	}
}

// applyHelps reports whether Apply solves at least one of the problems shown.
func (m Model) applyHelps() bool {
	return slices.ContainsFunc(m.check.findings, func(f finding) bool {
		return f.status == doctor.CheckFail && f.fix == applyFix
	})
}

func (m Model) handleCheckKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "p":
		m.checkPasses = !m.checkPasses
		m.scroll = 0
	case "a":
		if m.check != nil && m.applyHelps() {
			return m.startApply()
		}
	case "f":
		if m.check != nil && fixable(m.check.doctor) > 0 {
			return m, m.runDoctorFix()
		}
	case "r":
		return m.startCheck()
	case "enter", "esc", "q":
		return m.toMenu()
	}
	return m, nil
}

func (m Model) checkPage() page {
	width := m.canvas().inner()
	p := page{title: "Check", side: projectName(), scrolls: true}
	if m.check == nil {
		p.add(mutedStyle.Render("Checking your files, tools and setup"))
		p.keys = []keyHint{{"esc", "menu"}}
		return p
	}

	byStatus := make(map[doctor.CheckStatus][]finding)
	for _, f := range m.check.findings {
		byStatus[f.status] = append(byStatus[f.status], f)
	}
	fails, warns, passes := byStatus[doctor.CheckFail], byStatus[doctor.CheckWarn], byStatus[doctor.CheckPass]

	switch {
	case m.check.err != nil:
		p.add(errorStyle.Render("✗ The checks did not finish: " + visible(m.check.err.Error())))
	case len(fails) > 0:
		p.add(errorStyle.Bold(true).Render("✗ " + count(len(fails), "problem", "problems") + " to fix"))
	case len(warns) > 0:
		p.add(warnStyle.Bold(true).Render("! No problems, " + count(len(warns), "thing", "things") + " to know"))
	default:
		p.add(successStyle.Bold(true).Render("✓ No problems found"))
	}
	summary := count(len(passes), "check", "checks") + " passed"
	if n := len(byStatus[doctor.CheckSkip]); n > 0 {
		summary += fmt.Sprintf(", %d did not apply", n)
	}
	p.add(mutedStyle.Render(summary + "."))
	if len(m.checkFixed) > 0 {
		p.add("")
		p.add(m.checkFixed...)
	}

	section := func(title string, items []finding) {
		if len(items) == 0 {
			return
		}
		p.add("", headingStyle.Render(title))
		for _, f := range items {
			lines := wrap(visible(f.text), width-4)
			p.add("  " + doctorStatusIcon(f.status) + " " + lines[0])
			p.add(indent(lines[1:], "    ")...)
			if f.fix != "" {
				p.add(indent(styled(mutedStyle, wrap(visible(f.fix), width-4)), "    ")...)
			}
		}
	}
	section("Problems", fails)
	section("Good to know", warns)
	passHint := keyHint{"p", "show passed"}
	if m.checkPasses {
		section("Passed", passes)
		passHint.does = "hide passed"
	}

	p.keys = []keyHint{{"↑↓", "scroll"}, passHint}
	if m.applyHelps() {
		p.keys = append([]keyHint{{"a", "apply"}}, p.keys...)
	}
	if n := fixable(m.check.doctor); n > 0 {
		p.keys = append(p.keys, keyHint{"f", fmt.Sprintf("fix %d for me", n)})
	}
	p.keys = append(p.keys, keyHint{"r", "check again"}, keyHint{"esc", "menu"})
	return p
}

func doctorStatusIcon(s doctor.CheckStatus) string {
	switch s {
	case doctor.CheckPass:
		return successStyle.Render("✓")
	case doctor.CheckWarn:
		return warnStyle.Render("!")
	case doctor.CheckFail:
		return errorStyle.Render("✗")
	default:
		return mutedStyle.Render("·")
	}
}
