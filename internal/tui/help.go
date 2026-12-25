package tui

import "strings"

// helpPage explains the keys of the page it covers.
func helpPage(of page) page {
	p := page{title: "Keys", side: of.title, keys: []keyHint{{"any key", "close"}}}
	row := func(k keyHint) { p.add("  " + aquaStyle.Render(pad(k.key, 14)) + k.does) }
	p.add(headingStyle.Render("On this screen"))
	for _, k := range of.keys {
		if k.key != "?" {
			row(k)
		}
	}
	p.add("", headingStyle.Render("Everywhere"))
	for _, k := range []keyHint{
		{"↑ ↓ or j k", "move or scroll one line"},
		{"pgup pgdn", "move or scroll one page"},
		{"g G", "first or last line"},
		{"esc", "go back"},
		{"ctrl+c", "quit, after files that are being written"},
	} {
		row(k)
	}
	return p
}

const commandList = `Every day
squadai plan  Show what apply would do
squadai diff  Show it line by line
squadai apply  Write your setup, after a review
squadai apply --no-review  The same without questions
squadai verify  Check the written files
squadai verify --ci  Check committed files in CI
squadai watch  Record changes to the files as they happen
Setup
squadai init  Create or change the setup
squadai doctor --fix  Find problems and fix what it can
squadai models list  Show the known models and prices
squadai update  Look for a newer SquadAI
Safety
squadai backup list  Show every backup
squadai restore <id>  Put a backup back
squadai scan  Look for risky hooks, servers and skills
squadai audit  Show recorded changes
squadai remove --dry-run  Show what remove would delete
Knowledge
squadai memory search <words>  Search the project memory
squadai token-usage  Show the tokens your tools used
`

func (m Model) commandsPage() page {
	const commandWidth = 30
	width := m.canvas().inner()
	p := page{title: "Commands", side: projectName(), scrolls: true, keys: []keyHint{{"↑↓", "scroll"}, {"esc", "menu"}}}
	p.add(wrap("Everything here also works from the command line, in scripts and in CI.", width)...)
	for _, l := range strings.Split(strings.TrimSpace(commandList), "\n") {
		command, does, found := strings.Cut(l, "  ")
		switch {
		case !found:
			p.add("", headingStyle.Render(l))
		case width < sideBySide:
			p.add("  " + command)
			p.add(indent(styled(mutedStyle, wrap(does, width-4)), "    ")...)
		default:
			text := wrap(does, width-commandWidth-4)
			p.add("  " + pad(command, commandWidth) + "  " + mutedStyle.Render(text[0]))
			p.add(indent(styled(mutedStyle, text[1:]), strings.Repeat(" ", commandWidth+4))...)
		}
	}
	p.add("", mutedStyle.Render("Run squadai --help for all commands."))
	return p
}
