package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func numbered(n int) []string {
	var lines []string
	for i := 1; i <= n; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	return lines
}

func shownLines(out string) (first, last string) {
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "line ") {
			if first == "" {
				first = l
			}
			last = l
		}
	}
	return first, last
}

func TestFrame_KeepsTitleAndKeysAroundALongBody(t *testing.T) {
	c := canvas{width: 80, height: 24}
	p := page{title: "Long", body: numbered(100), scrolls: true, keys: []keyHint{{"esc", "menu"}}}
	for scroll, want := range map[int][2]string{
		0:                  {"line 1", "line 20"},
		5:                  {"line 6", "line 25"},
		c.maxScroll(p):     {"line 81", "line 100"},
		c.maxScroll(p) + 9: {"line 81", "line 100"},
	} {
		out := c.render(p, scroll)
		lines := strings.Split(out, "\n")
		if len(lines) != 24 {
			t.Fatalf("scroll %d: %d lines, want 24", scroll, len(lines))
		}
		if !strings.Contains(lines[0], "Long") || !strings.Contains(lines[23], "esc menu") {
			t.Errorf("scroll %d: the title and the keys must stay, got %q and %q", scroll, lines[0], lines[23])
		}
		if first, last := shownLines(out); first != want[0] || last != want[1] {
			t.Errorf("scroll %d: shows %s to %s, want %s to %s", scroll, first, last, want[0], want[1])
		}
	}
	for scroll, want := range map[int]string{0: "─ 1-20 of 100 ↓ ─", 5: "─ ↑ 6-25 of 100 ↓ ─", 80: "─ ↑ 81-100 of 100 ─"} {
		if out := c.render(p, scroll); !strings.Contains(out, want) {
			t.Errorf("a clipped page must say where it is, want %q in:\n%s", want, out)
		}
	}
	if out := c.render(page{title: "Short", body: numbered(3)}, 0); strings.Contains(out, " of ") {
		t.Errorf("a page that fits needs no position, got:\n%s", out)
	}
}

func TestFocus_ShowsTextAroundAList(t *testing.T) {
	// Ten lines of intro, a list of 40 and ten more lines, in a window of 20.
	const room, total = 20, 60
	for name, tc := range map[string]struct {
		focus focus
		want  int
	}{
		"first row shows the intro": {focus{from: 10, to: 10, first: true}, 0},
		"a middle row is centered":  {focus{from: 30, to: 30}, 20},
		"last row shows the end":    {focus{from: 49, to: 49, last: true}, 40},
		"first row below the fold":  {focus{from: 25, to: 26, first: true}, 7},
	} {
		if got := tc.focus.offset(room, total); got != tc.want {
			t.Errorf("%s: offset %d, want %d", name, got, tc.want)
		}
	}
}

func TestOptionList_MarksTheSelectionWithoutColor(t *testing.T) {
	options := []option{{label: "One", desc: "first"}, {mark: checkOn, label: "Two", desc: strings.Repeat("long words ", 20)}, {label: "Three"}}
	for _, width := range []int{36, 76} {
		lines, f := optionList(options, 1, width)
		if !strings.HasPrefix(lines[f.from], "› ") {
			t.Errorf("width %d: the selected row must start with a mark, got %q", width, lines[f.from])
		}
		marked := 0
		for i, l := range lines {
			if strings.HasPrefix(l, "› ") {
				marked++
			}
			if w := lipgloss.Width(l); w > width {
				t.Errorf("width %d: line %d is %d wide: %q", width, i, w, l)
			}
		}
		if marked != 1 {
			t.Errorf("width %d: %d rows are marked, want 1", width, marked)
		}
		if f.to <= f.from {
			t.Errorf("width %d: the focus must cover the wrapped description, got %+v", width, f)
		}
		column := strings.Index(lines[f.from+1], "long")
		if column < 5 {
			t.Errorf("width %d: a wrapped description must stay in its column, got %q", width, lines[f.from+1])
		}
	}
}

func TestMoveCursor(t *testing.T) {
	for _, tc := range []struct {
		key         string
		cursor, n   int
		want        int
		wantHandled bool
	}{
		{"down", 0, 3, 1, true}, {"j", 2, 3, 0, true}, {"up", 0, 3, 2, true}, {"k", 2, 3, 1, true},
		{"G", 0, 30, 29, true}, {"end", 0, 30, 29, true}, {"g", 9, 30, 0, true}, {"home", 9, 30, 0, true},
		{"pgdown", 0, 30, 10, true}, {"pgdown", 25, 30, 29, true}, {"pgup", 5, 30, 0, true},
		{"x", 1, 3, 1, false}, {"down", 0, 0, 0, false},
	} {
		got, handled := moveCursor(tc.key, tc.cursor, tc.n)
		if got != tc.want || handled != tc.wantHandled {
			t.Errorf("%q from %d of %d: got %d %v, want %d %v", tc.key, tc.cursor, tc.n, got, handled, tc.want, tc.wantHandled)
		}
	}
}

func TestMoveScroll(t *testing.T) {
	for _, tc := range []struct {
		key    string
		scroll int
		want   int
		ok     bool
	}{
		{"down", 0, 1, true}, {"j", 50, 50, true}, {"up", 0, 0, true}, {"k", 9, 8, true},
		{"pgdown", 0, 20, true}, {" ", 45, 50, true}, {"pgup", 30, 10, true},
		{"G", 0, 50, true}, {"g", 30, 0, true}, {"y", 3, 3, false},
	} {
		if got, ok := moveScroll(tc.key, tc.scroll, 20, 50); got != tc.want || ok != tc.ok {
			t.Errorf("%q from %d: got %d %v, want %d %v", tc.key, tc.scroll, got, ok, tc.want, tc.ok)
		}
	}
}

func TestVisible_ShowsCharactersThatCouldHideText(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb":            "a    b",
		"one\r\ntwo":      "one\ntwo",
		"rm\x1b[2K\rsafe": "rm\uFFFD[2K\uFFFDsafe",
		"abc\u202Ecod":    "abc\uFFFDcod",
		"señor ✓ ok":      "señor ✓ ok",
	} {
		if got := visible(in); got != want {
			t.Errorf("visible(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOutputLines_KeepsIndentation(t *testing.T) {
	got := outputLines("\n\x1b[32mtitle\x1b[0m\n    - a long item that has to be wrapped here\n", 24)
	if got[0] != "title" {
		t.Errorf("colors must go, got %q", got[0])
	}
	for _, l := range got[1:] {
		if !strings.HasPrefix(l, "    ") || lipgloss.Width(l) > 24 {
			t.Errorf("a wrapped line must keep its indentation, got %q", l)
		}
	}
}

func TestShowPath(t *testing.T) {
	for in, want := range map[string]string{
		"/home/me/app/.mcp.json":      ".mcp.json",
		"/home/me/.squadai/user.json": "~/.squadai/user.json",
		"/home/me/app2/x":             "~/app2/x",
		"/etc/hosts":                  "/etc/hosts",
		".claude/agents/a.md":         ".claude/agents/a.md",
	} {
		if got := showPath(in, "/home/me/app", "/home/me"); got != want {
			t.Errorf("showPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOwnerOf(t *testing.T) {
	for path, want := range map[string]domain.AgentID{
		".claude/agents/a.md": domain.AgentClaudeCode, "CLAUDE.md": domain.AgentClaudeCode, ".mcp.json": domain.AgentClaudeCode,
		"~/.codex/config.toml": domain.AgentCodex, "opencode.json": domain.AgentOpenCode, "~/.config/opencode/x.json": domain.AgentOpenCode,
		".cursor/mcp.json": domain.AgentCursor, ".windsurf/rules/a.md": domain.AgentWindsurf, ".pi/mcp.json": domain.AgentPi,
		".vscode/settings.json": domain.AgentVSCodeCopilot, ".github/copilot-instructions.md": "",
		"AGENTS.md": "", ".agents/skills/a/SKILL.md": "", "docs/CLAUDE.md": "", ".claudette/x": "",
	} {
		if got := ownerOf(path); got != want {
			t.Errorf("ownerOf(%q) = %q, want %q", path, got, want)
		}
	}
}
