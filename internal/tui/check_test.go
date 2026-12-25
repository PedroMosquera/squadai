package tui

import (
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/doctor"
	"github.com/PedroMosquera/squadai/internal/governance"
)

func TestCheck_AC_4_ProblemsComeFirstAndOnce(t *testing.T) {
	a := newAppliedApp(t)
	a.remove(".mcp.json")
	a.press("2")
	a.shows("Checking your files")
	a.hides("No problems")
	a.wait("the checks", func(m Model) bool { return m.check != nil })
	a.shows("to fix", "checks passed", "✗ .mcp.json: file deleted", "Apply puts this right.", "node and npx are not installed, so context7 cannot start", "a apply")

	body := plain(strings.Join(a.m.checkPage().body, "\n"))
	if n := strings.Count(body, ".mcp.json"); n != 1 {
		t.Errorf("one missing file is one problem, but it is listed %d times:\n%s", n, body)
	}
	if n := strings.Count(body, "npx"); n != 1 {
		t.Errorf("one missing program is one problem, but it is listed %d times:\n%s", n, body)
	}
	problems, notes := strings.Index(body, "Problems"), strings.Index(body, "Good to know")
	if problems < 0 || notes < problems {
		t.Errorf("problems must come before notes:\n%s", body)
	}
	if strings.Contains(body, "Passed") {
		t.Errorf("passed checks must wait for p:\n%s", body)
	}

	a.press("p")
	body = plain(strings.Join(a.m.checkPage().body, "\n"))
	if passed := strings.Index(body, "Passed"); passed < notes {
		t.Errorf("p must list the passed checks last:\n%s", body)
	}

	a.press("a")
	a.wait("the review", on(screenReview))
	a.shows("1 change", ".mcp.json")
}

func TestCheckPage_SaysWhatItKnows(t *testing.T) {
	a := newSetUpApp(t)
	a.m = a.m.show(screenCheck)
	for name, tc := range map[string]struct {
		findings  []finding
		want, not string
	}{
		"all passed":    {[]finding{{status: doctor.CheckPass, text: "x"}}, "✓ No problems found", "to fix"},
		"only warnings": {[]finding{{status: doctor.CheckWarn, text: "old node"}}, "! No problems, 1 thing to know", "✓ No problems"},
		"a failure":     {[]finding{{status: doctor.CheckFail, text: "bad"}, {status: doctor.CheckWarn, text: "w"}}, "✗ 1 problem to fix", "a apply"},
		"skipped":       {[]finding{{status: doctor.CheckPass}, {status: doctor.CheckSkip}}, "1 check passed, 1 did not apply.", "to fix"},
	} {
		a.m.check = &checkDoneMsg{findings: tc.findings}
		if v := a.view(); !strings.Contains(v, tc.want) || strings.Contains(v, tc.not) {
			t.Errorf("%s: want %q and not %q in:\n%s", name, tc.want, tc.not, v)
		}
	}
}

func TestJoinByFile_KeepsProblemsAboutOtherFiles(t *testing.T) {
	a := newApp(t)
	in := []finding{
		{status: doctor.CheckFail, text: "file not found: " + a.project + "/.mcp.json"},
		{status: doctor.CheckFail, text: "deleted (.mcp.json)"},
		{status: doctor.CheckFail, text: "file not found: docs/.mcp.json"},
		{status: doctor.CheckPass, text: ".mcp.json is JSON"},
		{status: doctor.CheckFail, text: "AGENTS.md has no team section"},
		{status: doctor.CheckFail, text: "Claude Code not detected"},
	}
	got := joinByFile(in, []governance.DriftResult{{Path: ".mcp.json", Detail: "file deleted"}}, []string{".mcp.json", "AGENTS.md"}, nil)
	var texts []string
	for _, f := range got {
		texts = append(texts, f.text)
	}
	want := ".mcp.json: file deleted|file not found: docs/.mcp.json|.mcp.json is JSON|AGENTS.md has no team section|Claude Code not detected"
	if strings.Join(texts, "|") != want {
		t.Errorf("got %q, want %q", strings.Join(texts, "|"), want)
	}
	for i, f := range got {
		if want := i == 0 || i == 3; (f.fix == applyFix) != want {
			t.Errorf("%q: Apply as the remedy is %v, want %v", f.text, !want, want)
		}
	}
}

func TestJoinByProgram_LeavesOtherFindingsAlone(t *testing.T) {
	in := []finding{
		{status: doctor.CheckWarn, text: "npx not found in PATH (required)", fix: "Install Node.js"},
		{status: doctor.CheckWarn, text: "git not found in PATH", fix: "Install git"},
		{status: doctor.CheckFail, text: "sentry: npx not found in PATH"},
		{status: doctor.CheckFail, text: "mine: uvx not found in PATH", fix: "Install uvx to run this MCP server"},
		{status: doctor.CheckPass, text: "all good"},
	}
	got := joinByProgram(in)
	want := []finding{
		{doctor.CheckFail, "npx is not installed, so sentry cannot start", "Install Node.js"},
		{doctor.CheckWarn, "git is not installed", "Install git"},
		{doctor.CheckFail, "mine: uvx not found in PATH", "Install uvx to run this MCP server"},
		{doctor.CheckPass, "all good", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}
