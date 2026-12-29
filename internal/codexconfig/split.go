package codexconfig

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/PedroMosquera/squadai/internal/marker"
)

// file is a config.toml cut into its tables. Lines keep their line break, so
// that joining them gives the text back.
type file struct {
	lines []string
	// open and close are the lines of the markers, len(lines) without a block.
	open, close int
	tables      []table
	// strayMarker says that a marker had lost its other half, as when Codex deletes
	// a server with the comment above it.
	strayMarker bool
}

// table is one table of the file with the comments right above it. The text
// before the first table is one without a path.
type table struct {
	path               []string
	first, header, end int
	keys               []key
	inBlock            bool
}

type key struct {
	name string
	line int
}

// server returns the name of the server that t is about, or "".
func (t table) server() string {
	if len(t.path) < 2 || t.path[0] != RootKey {
		return ""
	}
	return t.path[1]
}

// isServer reports whether t is the main table of a server.
func (t table) isServer() bool { return len(t.path) == 2 && t.path[0] == RootKey }

func split(doc string) (*file, error) {
	f := &file{lines: strings.SplitAfter(doc, "\n")}
	if f.lines[len(f.lines)-1] == "" {
		f.lines = f.lines[:len(f.lines)-1]
	}
	f.open, f.close = len(f.lines), len(f.lines)

	text := []byte(blankBOM(doc))
	starts := make([]int, len(f.lines))
	for i := 1; i < len(f.lines); i++ {
		starts[i] = starts[i-1] + len(f.lines[i-1])
	}
	f.tables = []table{{header: -1}}
	var p unstable.Parser
	p.Reset(text)
	for p.NextExpression() {
		e := p.Expression()
		var path []string
		line := -1
		for it := e.Key(); it.Next(); {
			node := it.Node()
			if line < 0 {
				line = sort.SearchInts(starts, int(node.Raw.Offset)+1) - 1
			}
			path = append(path, string(node.Data))
		}
		last := &f.tables[len(f.tables)-1]
		if e.Kind == unstable.KeyValue {
			last.keys = append(last.keys, key{name: path[0], line: line})
			continue
		}
		first := line
		for first > 0 && isComment(f.lines[first-1]) && !isMarker(f.lines[first-1]) {
			first--
		}
		last.end = first
		f.tables = append(f.tables, table{path: path, first: first, header: line})
	}
	if p.Error() != nil {
		_, err := read(doc)
		if err == nil {
			err = p.Error()
		}
		return nil, err
	}
	f.tables[len(f.tables)-1].end = len(f.lines)

	was := slices.Clone(f.lines)
	if f.strayMarker = f.findBlock(); f.strayMarker {
		for _, t := range f.tables {
			// Table by table, because a table that is there twice is for the caller to judge.
			from := max(t.header, 0)
			had, err := read(strings.Join(was[from:t.end], ""))
			if err != nil {
				if _, whole := read(doc); whole != nil {
					err = whole
				}
				return nil, err
			}
			if has, err := read(strings.Join(f.lines[from:t.end], "")); err != nil || !reflect.DeepEqual(has, had) {
				return nil, fmt.Errorf("one of its texts has a line like %q, SquadAI's marker for its own part", marker.HashOpenTag(sectionID))
			}
		}
	}
	for i := range f.tables {
		f.tables[i].inBlock = f.tables[i].header > f.open && f.tables[i].header < f.close
	}
	return f, nil
}

// findBlock looks for the markers. Without exactly one start with an end after it
// nobody can say what is SquadAI's, so there is no block. Other markers go, and
// it reports whether there were any.
func (f *file) findBlock() bool {
	var starts, ends, stray []int
	start := -1
	for i, line := range f.lines {
		switch line = strings.TrimSpace(line); {
		case line == marker.HashOpenTag(sectionID):
			if start >= 0 {
				stray = append(stray, start)
			}
			start = i
		case line == marker.HashCloseTag(sectionID) && start >= 0:
			starts, ends, start = append(starts, start), append(ends, i), -1
		case line == marker.HashCloseTag(sectionID):
			stray = append(stray, i)
		}
	}
	if start >= 0 {
		stray = append(stray, start)
	}
	if len(starts) == 1 {
		f.open, f.close = starts[0], ends[0]
	} else {
		stray = slices.Concat(stray, starts, ends)
	}
	for _, i := range stray {
		f.lines[i] = ""
	}
	return len(stray) > 0
}

// hasBlock reports whether there is a block with at least one table in it.
func (f *file) hasBlock() bool {
	return slices.ContainsFunc(f.tables, func(t table) bool { return t.inBlock })
}

func isComment(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "#") }

func isMarker(line string) bool {
	line = strings.TrimSpace(line)
	return line == marker.HashOpenTag(sectionID) || line == marker.HashCloseTag(sectionID)
}

// keyEnd returns the line after key i of t, without the blank lines and
// comments that follow it.
func (f *file) keyEnd(t table, i int) int {
	end := t.end
	if i+1 < len(t.keys) {
		end = t.keys[i+1].line
	}
	for end > t.keys[i].line+1 && (isComment(f.lines[end-1]) || strings.TrimSpace(f.lines[end-1]) == "") {
		end--
	}
	return end
}

// lastLine returns the line after the last key of t.
func (f *file) lastLine(t table) int {
	if len(t.keys) == 0 {
		return t.header + 1
	}
	return f.keyEnd(t, len(t.keys)-1)
}

// inside returns the line after t, or the end of the block when only blank lines
// and comments of t come after that.
func (f *file) inside(t table) int {
	return max(f.lastLine(t), min(t.end, f.close))
}

// text returns t without the blank lines and comments after it.
func (f *file) text(t table) string {
	return strings.TrimRight(f.between(t.first, f.lastLine(t)), "\r\n")
}

// isRemains reports whether t is what is left of an older block of SquadAI's that
// lost a marker: the same server as in, the one in the block, with nothing added.
func (f *file) isRemains(t, in table) bool {
	if !f.strayMarker || t.inBlock || !t.isServer() || !in.inBlock {
		return false
	}
	more := slices.ContainsFunc(f.tables, func(o table) bool {
		return !o.inBlock && o.server() == t.server() && len(o.path) > 2 && o.path[2] != "tools"
	})
	return !more && reflect.DeepEqual(serverIn(f.text(t)), serverIn(f.text(in)))
}

// serverText returns the server name with main as its main table, which may be
// nil, and all tables below that.
func (f *file) serverText(name string, main *table) string {
	var parts []string
	if main != nil {
		parts = append(parts, f.text(*main))
	}
	for _, t := range f.tables {
		if t.server() == name && len(t.path) > 2 {
			parts = append(parts, f.text(t))
		}
	}
	return strings.Join(parts, "\n")
}

// between returns the lines from one to before another, without the markers.
func (f *file) between(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		if !isMarker(f.lines[i]) {
			b.WriteString(f.lines[i])
		}
	}
	return b.String()
}

// textWithout returns the file with the tables that skip names left blank, so
// that the other lines keep their number.
func (f *file) textWithout(skip func(table) bool) string {
	lines := slices.Clone(f.lines)
	for _, t := range f.tables {
		if !skip(t) {
			continue
		}
		for i := t.header; i < f.lastLine(t); i++ {
			lines[i] = "\n"
		}
	}
	for i, line := range lines {
		if line == "" {
			lines[i] = "\n"
		}
	}
	return strings.Join(lines, "")
}

// mark marks the lines of t up to end, and the blank lines after them.
func (f *file) mark(t table, end int, lines []bool) {
	for end < t.end && end != f.close && strings.TrimSpace(f.lines[end]) == "" {
		end++
	}
	for i := t.first; i < end; i++ {
		lines[i] = true
	}
}

// join returns the file without the lines in drop, with block between the
// markers, or without the markers when it is empty, and with foreign behind.
func (f *file) join(drop []bool, block string, foreign []string) string {
	first := f.close
	for _, t := range slices.Backward(f.tables) {
		if t.inBlock {
			first = t.first
		}
	}
	var before, after strings.Builder
	for i, line := range f.lines {
		switch {
		case drop[i] || i == f.open || i == f.close:
		case i < f.open:
			before.WriteString(line)
		case i > f.close:
			after.WriteString(line)
		case i < first && strings.TrimSpace(line) != "":
			// Keys before the first table of the block belong to the table before it.
			before.WriteString(line)
		}
	}
	head, tail := before.String(), after.String()
	open, end := marker.HashOpenTag(sectionID)+"\n", marker.HashCloseTag(sectionID)+"\n"
	hadBlock := f.open < len(f.lines)
	if hadBlock {
		open, end = f.lines[f.open], f.lines[f.close]
	}

	switch {
	case block == "" && !hadBlock:
	case block == "":
		text := strings.TrimRight(head, "\r\n")
		lineBreak := head[len(text):]
		if i := strings.IndexByte(lineBreak, '\n'); i >= 0 {
			lineBreak = lineBreak[:i+1]
		}
		if text == "" {
			lineBreak = ""
			tail = strings.TrimLeft(tail, "\r\n")
		}
		head = text + lineBreak
	case hadBlock:
		head += open + block + "\n" + end
	default:
		if head != "" && !strings.HasSuffix(head, "\n") {
			head += "\n"
		}
		if text := strings.TrimRight(head, "\r\n"); text != "" && strings.Count(head[len(text):], "\n") < 2 {
			head += "\n"
		}
		head += open + block + "\n" + end
	}
	if len(foreign) == 0 {
		return head + tail
	}
	if head != "" && !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	if head != "" {
		head += "\n"
	}
	if line, _, _ := strings.Cut(tail, "\n"); strings.TrimSpace(line) != "" {
		tail = "\n" + tail
	}
	return head + strings.Join(foreign, "\n\n") + "\n" + tail
}
