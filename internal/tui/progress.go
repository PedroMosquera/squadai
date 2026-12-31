package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
)

func (m Model) runningPage() page {
	width := m.canvas().inner()
	p := page{title: m.task.running, side: projectName(), scrolls: true, keys: []keyHint{{"ctrl+c", "stop and quit"}}}
	if m.writing {
		p.keys[0].does = "quit when this is done"
	}
	if m.quitAsked {
		p.keys[0].does = "stop now"
		p.add(styled(warnStyle, wrap("SquadAI quits when this is done. Pressing ctrl+c again stops now and can leave files half updated.", width))...)
		p.add("")
	}
	if m.applyTotal == 0 {
		p.add("Working. This can take a moment.")
		return p
	}
	p.add(progressBar(m.applyDone, m.applyTotal, min(width-14, 60)), "")
	p.add(treeLines(m.applyBranches(), width)...)
	p.add("", mutedStyle.Render(m.applyNow))
	return p
}

// applyBranches shows how far the running apply is on every branch that the
// review listed changes for.
func (m Model) applyBranches() []branch {
	var out []branch
	for _, g := range m.review.groups {
		total := 0
		for _, i := range g.entries {
			if e := m.review.shown[i]; e.Action != domain.ActionSkip && !m.applyKept[i] {
				total++
			}
		}
		if total == 0 {
			continue
		}
		b := branch{owner: g.branch.owner, name: g.branch.name, mark: markWaiting}
		done := m.applyWritten[b.owner]
		switch {
		case m.applyFailed && b.owner == m.applyFailedOn:
			b.mark = markBad
		case done >= total:
			b.mark = markGood
		case done > 0:
			b.mark = markBusy
		}
		b.state = fmt.Sprintf("%d of %d", min(done, total), total)
		out = append(out, b)
	}
	return out
}

func progressBar(done, total, width int) string {
	done = min(done, total)
	filled := width * done / total
	return aquaStyle.Render(strings.Repeat("━", filled)) + ruleStyle.Render(strings.Repeat("━", width-filled)) +
		"  " + headingStyle.Render(fmt.Sprintf("%d%%", 100*done/total))
}

func (m Model) resultPage() page {
	width := m.canvas().inner()
	p := page{title: m.task.done, side: projectName(), scrolls: true, keys: []keyHint{{"enter", "menu"}, {"↑↓", "scroll"}}}
	if waiting := m.waitingRules(width); waiting != nil {
		p.add(successStyle.Bold(true).Render("✓ Applied all but what waits for your yes"))
		p.add(waiting...)
	} else if m.err != nil {
		p.title = m.task.failed
		p.add(styled(errorStyle, wrap("✗ "+visible(m.err.Error()), width))...)
	} else {
		p.add(successStyle.Bold(true).Render("✓ " + m.doneText()))
	}
	if m.task == taskApply && m.err == nil {
		p.add(styled(mutedStyle, wrap("Your AI tools read the new files when you start them again.", width))...)
		if done := m.applyBranches(); len(done) > 0 {
			p.add("")
			p.add(treeLines(done, width)...)
		}
	}
	if m.task == taskRemove && m.err == nil {
		p.add(m.whatStays(width)...)
		return p
	}
	if strings.TrimSpace(m.output) != "" {
		p.add("")
		p.add(styled(mutedStyle, outputLines(m.output, width))...)
	}
	return p
}

// waitingRules says which rules wait for a yes and what to do, or nothing.
func (m Model) waitingRules(width int) []string {
	var known *exitcode.AppError
	if !errors.Is(m.err, cli.ErrRulesLeftOut) || !errors.As(m.err, &known) {
		return nil
	}
	return append(append(styled(warnStyle, wrap("! "+visible(known.Msg), width)), ""), wrap(visible(known.Hint), width)...)
}

func (m Model) doneText() string {
	switch {
	case m.task != taskApply:
		return m.task.done
	case m.writes == 0:
		return "Nothing needed changing"
	}
	return "Applied " + count(m.writes, "change", "changes")
}

func (m Model) canceledOptions() []option {
	return []option{
		{label: "Review the changes again"},
		{label: "Change my choices"},
		{label: "Go to the menu"},
	}
}

func (m Model) handleCanceledKey(key string) (tea.Model, tea.Cmd) {
	if next, ok := moveCursor(key, m.listCursor, len(m.canceledOptions())); ok {
		m.listCursor = next
		return m, nil
	}
	switch key {
	case "enter":
		switch m.listCursor {
		case 0:
			return m.startApply()
		case 1:
			m.setupFlow = false
			m.home = homeState{}
			m.homeVisit++
			return m.show(screenSetup), m.loadHome()
		}
		return m.toMenu()
	case "esc", "q":
		return m.toMenu()
	}
	return m, nil
}

func (m Model) canceledPage() page {
	width := m.canvas().inner()
	p := page{title: "Nothing was applied", side: projectName()}
	p.add("You closed the review, so your AI tools have not changed.")
	if m.setupFlow {
		p.add(mutedStyle.Render("Your choices are saved in .squadai/project.json."))
		p.add(goodToKnow(m.setupNotes, width)...)
	}
	p.add("")
	p.list(optionList(m.canceledOptions(), m.listCursor, width))
	p.keys = []keyHint{{"↑↓", "move"}, {"enter", "choose"}, {"esc", "menu"}}
	return p
}
