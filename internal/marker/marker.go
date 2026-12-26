package marker

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	prefix        = "squadai"
	byteOrderMark = "\uFEFF"
)

// OpenTag returns the opening marker for a section.
//
//	<!-- squadai:SECTION_ID -->
func OpenTag(sectionID string) string {
	return fmt.Sprintf("<!-- %s:%s -->", prefix, sectionID)
}

// CloseTag returns the closing marker for a section.
//
//	<!-- /squadai:SECTION_ID -->
func CloseTag(sectionID string) string {
	return fmt.Sprintf("<!-- /%s:%s -->", prefix, sectionID)
}

// HashOpenTag returns the opening hash-comment marker for a section. Used in
// files where HTML comments are not valid syntax (e.g. TOML configs).
//
//	# squadai:SECTION_ID:start
func HashOpenTag(sectionID string) string {
	return fmt.Sprintf("# %s:%s:start", prefix, sectionID)
}

// HashCloseTag returns the closing hash-comment marker for a section.
//
//	# squadai:SECTION_ID:end
func HashCloseTag(sectionID string) string {
	return fmt.Sprintf("# %s:%s:end", prefix, sectionID)
}

// ids are all sections that a version of SquadAI has written. "ID:agent" is one
// of them for a single agent. Markers with another ID are text of the user.
var ids = []string{
	"agents-md", "brand", "copilot-instructions", "efficiency", "mcp",
	"memory", "memory-protocol", "refinement", "team", "team-standards",
}

// Known reports whether SquadAI writes sections with this ID.
func Known(sectionID string) bool {
	base, _, _ := strings.Cut(sectionID, ":")
	return slices.Contains(ids, base)
}

// InjectSection inserts, replaces or, with empty content, removes a section.
//
// Only an opening marker followed by its own closing marker, each alone on its
// line, is a section. Of pairs inside each other none is. Every other marker is
// text of the user and stays, like all text outside the section. When the
// document has several sections of this ID, the first is used and the rest are
// removed. A new section goes at the end; removing it gives the bytes back that
// were there before.
func InjectSection(document, sectionID, content string) string {
	return inject(document, false, sectionID, content)
}

// InjectHashSection is InjectSection for hash-comment markers (TOML/shell-style
// files where HTML comments are invalid syntax).
func InjectHashSection(document, sectionID, content string) string {
	return inject(document, true, sectionID, content)
}

type section struct {
	id         string
	hash       bool
	start, end int // the markers and what is between them, without the last line end
	body       string
}

var markerLine = regexp.MustCompile(`^(?:<!-- (/?)squadai:(\S+) -->|# squadai:(\S+):(start|end))[ \t]*\r?$`)

// parseMarker returns the marker in line. SquadAI's are those with a known ID,
// or with own.
func parseMarker(line, own string) (id string, hash, closes, ok bool) {
	m := markerLine.FindStringSubmatch(line)
	if m == nil || m[2]+m[3] != own && !Known(m[2]+m[3]) {
		return "", false, false, false
	}
	return m[2] + m[3], m[3] != "", m[1] != "" || m[4] == "end", true
}

// sections finds the sections of both marker styles, in document order. own is
// an ID that counts although Known does not have it.
func sections(document, own string) []section {
	type opening struct {
		section
		bodyStart int
		holds     bool // another marker follows it
	}
	var found []section
	var open []opening
	for at := 0; at < len(document); {
		next := len(document)
		if i := strings.IndexByte(document[at:], '\n'); i >= 0 {
			next = at + i + 1
		}
		start := at
		if at == 0 && strings.HasPrefix(document, byteOrderMark) {
			start = len(byteOrderMark)
		}
		line := strings.TrimSuffix(document[start:next], "\n")
		if id, hash, closes, ok := parseMarker(line, own); ok {
			last := len(open) - 1
			for closes && last >= 0 && (open[last].id != id || open[last].hash != hash) {
				last--
			}
			switch {
			case !closes:
				open = append(open, opening{section{id: id, hash: hash, start: start}, next, false})
			case last < 0:
				for i := range open {
					open[i].holds = true
				}
			default:
				s := open[last]
				if s.holds || last < len(open)-1 {
					found = slices.DeleteFunc(found, func(inner section) bool { return inner.start > s.start })
				} else {
					s.body = document[s.bodyStart:at]
					s.end = start + len(strings.TrimSuffix(line, "\r"))
					found = append(found, s.section)
				}
				open = open[:last]
				for i := range open {
					open[i].holds = true
				}
			}
		}
		at = next
	}
	return found
}

func find(document string, hash bool, sectionID string) []section {
	return slices.DeleteFunc(sections(document, sectionID), func(s section) bool { return s.id != sectionID || s.hash != hash })
}

func inject(document string, hash bool, sectionID, content string) string {
	open, close := OpenTag(sectionID), CloseTag(sectionID)
	if hash {
		open, close = HashOpenTag(sectionID), HashCloseTag(sectionID)
	}
	block := open + "\n" + escape(content) + "\n" + close
	if content != "" {
		// 0.11 and older did not escape the content.
		document = strings.Replace(document, open+"\n"+content+"\n"+close, block, 1)
	}

	found := find(document, hash, sectionID)
	for i, s := range slices.Backward(found) {
		if i == 0 && content != "" {
			return document[:s.start] + block + document[s.end:]
		}
		document = remove(document, s)
	}
	switch {
	case content == "":
		return document
	case document == "":
		return block + "\n"
	case strings.HasSuffix(document, "\n"):
		return document + "\n" + block + "\n"
	default:
		// No line end after the block tells remove that there was none before it.
		return document + "\n\n" + block
	}
}

// remove takes out a section and the blank line that inject put before it.
func remove(document string, s section) string {
	before, after := document[:s.start], document[s.end:]
	rest, ended := strings.CutPrefix(strings.TrimPrefix(after, "\r"), "\n")
	switch {
	case !ended:
		before = cutLastSuffix(before, "\r\n\r\n", "\n\n")
	case strings.HasSuffix(before, "\n\r\n"):
		before = strings.TrimSuffix(before, "\r\n")
	case strings.HasSuffix(before, "\n\n"), before == "\n":
		before = strings.TrimSuffix(before, "\n")
	}
	if strings.TrimSpace(strings.TrimPrefix(before+rest, byteOrderMark)) == "" {
		return ""
	}
	return before + rest
}

func cutLastSuffix(s string, suffixes ...string) string {
	for _, suffix := range suffixes {
		if cut, ok := strings.CutSuffix(s, suffix); ok {
			return cut
		}
	}
	return s
}

// escape indents the marker lines in content by one space, so that they do not
// end the section. unescape is its exact opposite.
func escape(content string) string {
	return mapMarkerLines(content, func(line string) string { return " " + line })
}

func unescape(content string) string {
	return mapMarkerLines(content, func(line string) string { return strings.TrimPrefix(line, " ") })
}

func mapMarkerLines(content string, f func(line string) string) string {
	if !strings.Contains(content, prefix+":") {
		return content
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if _, _, _, ok := parseMarker(strings.TrimLeft(line, " "), ""); ok {
			lines[i] = f(line)
		}
	}
	return strings.Join(lines, "\n")
}

// ExtractSection returns the content between markers, or empty string if not found.
func ExtractSection(document, sectionID string) string {
	return extract(document, false, sectionID)
}

// ExtractHashSection is ExtractSection for hash-comment markers.
func ExtractHashSection(document, sectionID string) string {
	return extract(document, true, sectionID)
}

func extract(document string, hash bool, sectionID string) string {
	found := find(document, hash, sectionID)
	if len(found) == 0 {
		return ""
	}
	return found[0].content()
}

// ExtractSections returns the content of every section of this ID.
func ExtractSections(document, sectionID string) []string {
	var out []string
	for _, s := range find(document, false, sectionID) {
		out = append(out, s.content())
	}
	return out
}

func (s section) content() string { return unescape(strings.TrimRight(s.body, "\n")) }

// HasSection reports whether a document contains the section exactly once.
// Several sections of one ID need InjectSection to become one again.
func HasSection(document, sectionID string) bool {
	return len(find(document, false, sectionID)) == 1
}

// HasHashSection is HasSection for hash-comment markers.
func HasHashSection(document, sectionID string) bool {
	return len(find(document, true, sectionID)) == 1
}

// SectionIDs returns the IDs of the HTML-comment sections in document, each
// once, in order of first appearance.
func SectionIDs(document string) []string {
	return sectionIDs(document, false)
}

func sectionIDs(document string, hash bool) []string {
	var out []string
	for _, s := range sections(document, "") {
		if s.hash == hash && !slices.Contains(out, s.id) {
			out = append(out, s.id)
		}
	}
	return out
}

// StripAll removes all squadai marker blocks from document.
// Returns the stripped content and true if any blocks were found.
// Returns the original content and false if no blocks were found.
func StripAll(document string) (string, bool) {
	return StripAllExcept(document)
}

// StripAllExcept is StripAll leaving the keep sections in place. The bool
// reports whether anything was removed.
func StripAllExcept(document string, keep ...string) (string, bool) {
	found := false
	for _, s := range slices.Backward(sections(document, "")) {
		if !slices.Contains(keep, s.id) {
			document, found = remove(document, s), true
		}
	}
	return document, found
}

// StripScoped removes every adapter-scoped variant of base ("base:<agent>"),
// left behind when each adapter wrote its own copy of a shared block.
func StripScoped(document, base string) string {
	for _, id := range SectionIDs(document) {
		if strings.HasPrefix(id, base+":") {
			document = InjectSection(document, id, "")
		}
	}
	return document
}
