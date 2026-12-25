package tui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	maxFrameWidth     = 116
	minFrameWidth     = 40
	defaultFrameWidth = 80
	frameMargin       = 2
)

type keyHint struct{ key, does string }

var helpKey = keyHint{"?", "help"}

// focus is the run of body lines the cursor is on, last one included. On the
// first or last row the page shows as much as fits above or below it, so text
// around a list can always be reached.
type focus struct {
	from, to    int
	first, last bool
}

// offset returns the first body line to show in a window of room lines.
func (f focus) offset(room, total int) int {
	first := (f.from+f.to+1)/2 - room/2
	switch {
	case f.first:
		first = f.to - room + 1
	case f.last:
		first = f.from
	}
	return max(0, min(first, total-room))
}

// page is what one screen puts inside the shared frame.
type page struct {
	title  string
	side   string   // right end of the title bar
	header []string // replaces the title bar when set
	body   []string
	focus  focus // kept in view, unless scrolls is set
	// scrolls marks a page without a cursor: the arrow keys move its body.
	scrolls bool
	keys    []keyHint
}

// canvas is the terminal size. A zero height means unknown and clips nothing.
type canvas struct{ width, height int }

// inner is the number of columns a page may use.
func (c canvas) inner() int {
	w := c.width
	if w <= 0 {
		w = defaultFrameWidth
	}
	return max(minFrameWidth, min(w, maxFrameWidth)) - 2*frameMargin
}

// add appends lines to the body.
func (p *page) add(lines ...string) { p.body = append(p.body, lines...) }

// list appends rows to the body and moves the page's focus to theirs.
func (p *page) list(rows []string, f focus) {
	f.from += len(p.body)
	f.to += len(p.body)
	p.focus = f
	p.add(rows...)
}

func (c canvas) head(p page) []string {
	if len(p.header) > 0 {
		return append(append([]string{}, p.header...), c.rule(""))
	}
	left := brandStyle.Render("▞▚ SquadAI") + "  " + headingStyle.Render(p.title)
	return []string{spread(left, mutedStyle.Render(p.side), c.inner()), c.rule("")}
}

func (c canvas) foot(p page, position string) []string {
	var lines []string
	line := ""
	for _, k := range p.keys {
		hint := aquaStyle.Render(k.key) + " " + mutedStyle.Render(k.does)
		if line != "" && lipgloss.Width(line)+3+lipgloss.Width(hint) > c.inner() {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += "   "
		}
		line += hint
	}
	return append([]string{c.rule(position)}, append(lines, line)...)
}

func (c canvas) rule(label string) string {
	if label == "" {
		return ruleStyle.Render(strings.Repeat("─", c.inner()))
	}
	dashes := max(0, c.inner()-lipgloss.Width(label)-4)
	return ruleStyle.Render(strings.Repeat("─", dashes)) + " " + mutedStyle.Render(label) + " " + ruleStyle.Render("──")
}

// room is the number of body lines that fit, or 0 when the height is unknown.
func (c canvas) room(p page) int {
	if c.height <= 0 {
		return 0
	}
	return max(3, c.height-len(c.head(p))-len(c.foot(p, "")))
}

func (c canvas) maxScroll(p page) int {
	room := c.room(p)
	if room == 0 {
		return 0
	}
	return max(0, len(p.body)-room)
}

func (c canvas) render(p page, scroll int) string {
	body, room, position := p.body, c.room(p), ""
	switch {
	case room == 0:
		body = append([]string{""}, body...)
	case len(body) > room:
		first := max(0, min(scroll, len(body)-room))
		if !p.scrolls {
			first = p.focus.offset(room, len(body))
		}
		position = fmt.Sprintf("%d-%d of %d", first+1, first+room, len(body))
		if first > 0 {
			position = "↑ " + position
		}
		if first+room < len(body) {
			position += " ↓"
		}
		body = body[first : first+room]
	default:
		if len(body) < room {
			body = append([]string{""}, body...)
		}
		body = append(append([]string{}, body...), make([]string, room-len(body))...)
	}

	lines := append(append(c.head(p), body...), c.foot(p, position)...)
	margin := strings.Repeat(" ", frameMargin)
	for i, l := range lines {
		lines[i] = strings.TrimRight(margin+ansi.Truncate(l, c.inner(), "…"), " ")
	}
	return strings.Join(lines, "\n")
}

// spread puts right at the far end of a line of the given width.
func spread(left, right string, width int) string {
	gap := width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

// wrap breaks text into lines of at most width columns, each after the first
// one starting under the first.
func wrap(s string, width int) []string {
	return strings.Split(ansi.Wrap(s, max(8, width), "/"), "\n")
}

func indent(lines []string, by string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = by + l
	}
	return out
}

// option is one row of a list the user moves through.
type option struct {
	branch string // joins the row to a tree, or empty
	mark   string // checkOn, checkOff or empty
	label  string
	desc   string
}

const (
	checkOn  = "[✓]"
	checkOff = "[ ]"
)

func checkMark(on bool) string {
	if on {
		return checkOn
	}
	return checkOff
}

// optionList renders options as two columns, or stacked when the terminal is
// narrow, and reports the lines of the selected one.
func optionList(options []option, cursor, width int) ([]string, focus) {
	labelWidth := 0
	for _, o := range options {
		labelWidth = max(labelWidth, lipgloss.Width(o.plainLabel()))
	}
	descWidth := width - labelWidth - 6
	stacked := descWidth < 30

	var lines []string
	var f focus
	for i, o := range options {
		from := len(lines)
		selected := i == cursor
		cell := "  " + pad(o.plainLabel(), labelWidth) + " "
		switch {
		case selected:
			cell = selectedStyle.Render("› " + pad(o.plainLabel(), labelWidth) + " ")
		case o.mark != "":
			markStyle, labelStyle := successStyle, lipgloss.NewStyle()
			if o.mark == checkOff {
				markStyle, labelStyle = mutedStyle, mutedStyle
			}
			room := labelWidth - lipgloss.Width(o.branch+o.mark)
			cell = "  " + ruleStyle.Render(o.branch) + markStyle.Render(o.mark) + labelStyle.Render(pad(" "+o.label, room)) + " "
		}
		style := mutedStyle
		if selected {
			style = lipgloss.NewStyle()
		}
		var desc []string
		if o.desc != "" {
			w := descWidth
			if stacked {
				w = width - 6
			}
			for _, l := range wrap(o.desc, w) {
				desc = append(desc, style.Render(l))
			}
		}
		if stacked || len(desc) == 0 {
			lines = append(lines, cell)
			lines = append(lines, indent(desc, "      ")...)
		} else {
			lines = append(lines, cell+"  "+desc[0])
			lines = append(lines, indent(desc[1:], strings.Repeat(" ", labelWidth+5))...)
		}
		if selected {
			f = focus{from: from, to: len(lines) - 1, first: i == 0, last: i == len(options)-1}
		}
	}
	return lines, f
}

func (o option) plainLabel() string {
	if o.mark == "" {
		return o.label
	}
	return o.branch + o.mark + " " + o.label
}

// facts renders name and value pairs in two columns.
func facts(width int, pairs ...[2]string) []string {
	nameWidth := 0
	for _, p := range pairs {
		nameWidth = max(nameWidth, lipgloss.Width(p[0]))
	}
	var lines []string
	for _, p := range pairs {
		value := wrap(p[1], width-nameWidth-2)
		lines = append(lines, mutedStyle.Render(pad(p[0], nameWidth))+"  "+value[0])
		lines = append(lines, indent(value[1:], strings.Repeat(" ", nameWidth+2))...)
	}
	return lines
}

// moveCursor applies a list key to a cursor over n rows. Single steps wrap
// around; ok is false for any other key.
func moveCursor(key string, cursor, n int) (next int, ok bool) {
	if n == 0 {
		return 0, false
	}
	switch key {
	case "up", "k":
		return (cursor - 1 + n) % n, true
	case "down", "j":
		return (cursor + 1) % n, true
	case "pgup", "ctrl+u":
		return max(0, cursor-10), true
	case "pgdown", "ctrl+d":
		return min(n-1, cursor+10), true
	case "home", "g":
		return 0, true
	case "end", "G":
		return n - 1, true
	}
	return cursor, false
}

// moveScroll applies a scrolling key to an offset between 0 and last; ok is
// false for any other key.
func moveScroll(key string, scroll, room, last int) (next int, ok bool) {
	switch key {
	case "up", "k":
		scroll--
	case "down", "j":
		scroll++
	case "pgup", "ctrl+u":
		scroll -= room
	case "pgdown", "ctrl+d", " ":
		scroll += room
	case "home", "g":
		scroll = 0
	case "end", "G":
		scroll = last
	default:
		return scroll, false
	}
	return max(0, min(scroll, last)), true
}

// tabs renders names side by side with the current one highlighted, on as many
// lines as they need.
func tabs(names []string, current, width int) []string {
	var lines []string
	line := ""
	for i, name := range names {
		cell := " " + name + " "
		if line != "" && lipgloss.Width(line)+1+lipgloss.Width(cell) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		if i == current {
			line += selectedStyle.Render(cell)
		} else {
			line += mutedStyle.Render(cell)
		}
	}
	return append(lines, line)
}

// visible makes text from files safe to draw: tabs become spaces, and control
// or text-direction characters, which could hide or reorder what follows them,
// become a replacement mark.
func visible(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '\uFFFD'
		}
		return r
	}, s)
}

// outputLines prepares what a command printed for a page body.
func outputLines(s string, width int) []string {
	var lines []string
	for _, l := range strings.Split(strings.Trim(visible(ansi.Strip(s)), "\n"), "\n") {
		text := strings.TrimLeft(l, " ")
		lead := l[:len(l)-len(text)]
		lines = append(lines, indent(wrap(text, width-len(lead)), lead)...)
	}
	return lines
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return singular
	}
	return pluralForm
}

// count renders a number with its noun: "1 file", "3 files".
func count(n int, singular, pluralForm string) string {
	return fmt.Sprintf("%d %s", n, plural(n, singular, pluralForm))
}
