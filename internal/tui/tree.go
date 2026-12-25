package tui

import (
	"slices"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// branch is one tool in the tree that every screen about SquadAI's files shows:
// one setup, and a branch for each place it is written to.
type branch struct {
	owner domain.AgentID // "" is the files several tools read
	name  string
	mark  mark
	state string
}

type mark int

const (
	markNone mark = iota
	markGood
	markWarn
	markBad
	markBusy
	markWaiting
)

func (k mark) symbol() (string, lipgloss.Style) {
	switch k {
	case markGood:
		return "✓", successStyle
	case markWarn:
		return "!", warnStyle
	case markBad:
		return "✗", errorStyle
	case markBusy:
		return "›", aquaStyle
	case markWaiting:
		return "·", mutedStyle
	}
	return " ", mutedStyle
}

// owners lists the branches in the one order all screens use.
func owners() []domain.AgentID {
	return append(slices.Clone(allCanonicalAgents), "")
}

const treeRoot = "Your setup"

// treeGlyph joins row i of n to the trunk.
func treeGlyph(i, n int) string {
	if i == n-1 {
		return "└─ "
	}
	return "├─ "
}

// treeLines draws the branches under their root, cut to width.
func treeLines(branches []branch, width int) []string { return treeOpenAt(branches, -1, width) }

// treeOpenAt is treeLines for a screen that shows the files of one branch.
func treeOpenAt(branches []branch, open, width int) []string {
	lines := []string{headingStyle.Render(treeRoot)}
	for i := range branches {
		row := treeRow(branches, i, false)
		if i == open {
			row = brandStyle.Render(treeRow(branches, i, true) + "  ▾")
		}
		lines = append(lines, ansi.Truncate(row, width, "…"))
	}
	return lines
}

// treeList is treeLines with a cursor on one branch.
func treeList(branches []branch, cursor, width int) []string {
	lines := []string{"  " + headingStyle.Render(treeRoot)}
	for i := range branches {
		if i == cursor {
			row := ansi.Truncate("› "+treeRow(branches, i, true), width, "…")
			lines = append(lines, selectedStyle.Render(pad(row, width)))
			continue
		}
		lines = append(lines, ansi.Truncate("  "+treeRow(branches, i, false), width, "…"))
	}
	return lines
}

// treeRow renders one branch, without colors when plain is set so that the
// selection bar covers it evenly.
func treeRow(branches []branch, i int, plain bool) string {
	nameWidth := 0
	for _, b := range branches {
		nameWidth = max(nameWidth, lipgloss.Width(b.name))
	}
	b := branches[i]
	symbol, style := b.mark.symbol()
	glyph, state := treeGlyph(i, len(branches)), b.state
	if !plain {
		glyph, symbol, state = ruleStyle.Render(glyph), style.Render(symbol), mutedStyle.Render(state)
	}
	return glyph + pad(b.name, nameWidth) + "  " + symbol + " " + state
}
