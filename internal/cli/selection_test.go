package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func selectionByAgent(t *testing.T, sel []AdapterSelection, id string) AdapterSelection {
	t.Helper()
	for _, s := range sel {
		if s.Agent == id {
			return s
		}
	}
	t.Fatalf("selection has no entry for %q (got %d entries): %+v", id, len(sel), sel)
	return AdapterSelection{}
}

// isolatePATH hides agent binaries installed on the machine running the
// tests, because adapter detection also looks them up on PATH.
func isolatePATH(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
}

func mergedWith(adapters map[string]bool) *domain.MergedConfig {
	m := &domain.MergedConfig{Adapters: map[string]domain.AdapterConfig{}}
	for id, en := range adapters {
		m.Adapters[id] = domain.AdapterConfig{Enabled: en}
	}
	return m
}

func TestComputeSelection_C_4_AC_3_RequestedUndetectedIsUnavailableNotDropped(t *testing.T) {
	home := t.TempDir()
	isolatePATH(t)
	merged := mergedWith(map[string]bool{"opencode": true, "claude-code": true})

	sel := ComputeSelection(home, merged, []string{"claude-code"})

	c := selectionByAgent(t, sel, "claude-code")
	if !c.Requested || c.Detected || !c.Unavailable {
		t.Errorf("claude-code requested but not detected must be requested+unavailable, got %+v", c)
	}
	if strings.TrimSpace(c.Reason) == "" {
		t.Errorf("unavailable adapter needs a reason, got %+v", c)
	}
}

func TestComputeSelection_AC_3_OpenCodeAutoIncludedWithoutBeingRequested(t *testing.T) {
	home := t.TempDir()
	isolatePATH(t)
	merged := mergedWith(map[string]bool{"opencode": true})

	sel := ComputeSelection(home, merged, nil)

	o := selectionByAgent(t, sel, "opencode")
	if !o.AutoIncluded {
		t.Errorf("opencode must be marked auto-included when not requested, got %+v", o)
	}
	if o.Requested || o.Unavailable {
		t.Errorf("auto-included opencode is neither requested nor unavailable, got %+v", o)
	}
	c := selectionByAgent(t, sel, "claude-code")
	if c.AutoIncluded || c.Detected || c.Unavailable || c.Requested {
		t.Errorf("claude-code untouched and absent must have no flags set, got %+v", c)
	}
}

func TestComputeSelection_AC_3_DisabledAdapterIsDetectedNotEnabled(t *testing.T) {
	home := t.TempDir()
	isolatePATH(t)
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	merged := mergedWith(map[string]bool{"opencode": true, "cursor": false})

	sel := ComputeSelection(home, merged, nil)

	c := selectionByAgent(t, sel, "cursor")
	if !c.Detected || c.Enabled || c.Unavailable {
		t.Errorf("cursor present but disabled must be detected, not enabled, not unavailable, got %+v", c)
	}
}

func TestComputeSelection_AC_3_RequestedDetectedEnabledAdapter(t *testing.T) {
	home := t.TempDir()
	isolatePATH(t)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	merged := mergedWith(map[string]bool{"opencode": true, "claude-code": true})

	sel := ComputeSelection(home, merged, []string{"claude-code"})

	c := selectionByAgent(t, sel, "claude-code")
	if !c.Requested || !c.Detected || !c.Enabled || c.Unavailable || c.AutoIncluded {
		t.Errorf("claude-code requested+detected+enabled expected, got %+v", c)
	}
}

// selectionLine returns the output line naming the agent, or fails.
func selectionLine(t *testing.T, out, agent string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if slices.Contains(strings.Fields(l), agent) {
			return strings.ToLower(l)
		}
	}
	t.Fatalf("no selection line for %q in output:\n%s", agent, out)
	return ""
}

func initProjectForSelection(t *testing.T, agents string) (home, project string) {
	t.Helper()
	home = t.TempDir()
	project = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	isolatePATH(t)
	t.Chdir(project)
	var out bytes.Buffer
	if err := RunInit([]string{"--agents=" + agents, "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	return home, project
}

func TestRunApply_AC_3_DryRunShowsRequestedUndetectedAndDroppedAdapter(t *testing.T) {
	initProjectForSelection(t, "opencode")

	var out bytes.Buffer
	if err := RunApply([]string{"--dry-run", "--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	claude := selectionLine(t, out.String(), "claude-code")
	if !strings.Contains(claude, "requested") || !strings.Contains(claude, "unavailable") {
		t.Errorf("claude-code line must say requested and unavailable, got %q\nfull output:\n%s", claude, out.String())
	}
	oc := selectionLine(t, out.String(), "opencode")
	for _, claim := range []string{"auto-included", "always included", "will be applied"} {
		if strings.Contains(oc, claim) {
			t.Errorf("opencode is dropped by --agent and must not claim %q, got %q\nfull output:\n%s", claim, oc, out.String())
		}
	}
}

func TestRunApply_AC_3_AdapterDroppedByAgentFilterIsTaggedSkipped(t *testing.T) {
	initProjectForSelection(t, "opencode")

	var out bytes.Buffer
	if err := RunApply([]string{"--dry-run", "--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	if oc := selectionLine(t, out.String(), "opencode"); !strings.Contains(oc, "skipped") {
		t.Errorf("opencode is enabled but dropped by --agent, so its line must say skipped, got %q", oc)
	}
	if claude := selectionLine(t, out.String(), "claude-code"); strings.Contains(claude, "skipped") {
		t.Errorf("claude-code was requested and must not be tagged skipped, got %q", claude)
	}
}

func TestRunApply_AC_3_DryRunShowsDisabledDetectedAdapter(t *testing.T) {
	home, project := initProjectForSelection(t, "opencode,cursor")
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	editProjectJSON(t, project, func(proj map[string]any) {
		proj["adapters"].(map[string]any)["cursor"] = map[string]any{"enabled": false}
	})

	var out bytes.Buffer
	if err := RunApply([]string{"--dry-run"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	cur := selectionLine(t, out.String(), "cursor")
	if !strings.Contains(cur, "detected") || !strings.Contains(cur, "disabled") {
		t.Errorf("cursor line must say detected and disabled, got %q\nfull output:\n%s", cur, out.String())
	}
}

// The selection is text-only: dry-run --json stays a bare array of actions
// so existing consumers keep parsing it.
func TestRunApply_AC_3_DryRunJSONStaysBareActionArray(t *testing.T) {
	initProjectForSelection(t, "opencode")

	var out bytes.Buffer
	if err := RunApply([]string{"--dry-run", "--json", "--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	var actions []domain.PlannedAction
	if err := json.Unmarshal(out.Bytes(), &actions); err != nil {
		t.Fatalf("dry-run --json must be a bare JSON array of actions: %v\n%s", err, out.String())
	}
	if len(actions) == 0 {
		t.Fatalf("expected at least one planned action:\n%s", out.String())
	}
}

// projectSnapshot maps every project file to its content, so a writer hook can
// tell whether apply has touched disk yet.
func projectSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		rel, _ := filepath.Rel(root, p)
		snap[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func changedPaths(before, after map[string]string) []string {
	var out []string
	for p, c := range after {
		if old, ok := before[p]; !ok || old != c {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// snapshotOnMarker records the project state at the moment stdout first
// receives marker, which Execute cannot influence.
type snapshotOnMarker struct {
	t      *testing.T
	root   string
	marker string
	buf    bytes.Buffer
	taken  bool
	snap   map[string]string
}

func (w *snapshotOnMarker) Write(p []byte) (int, error) {
	if !w.taken && strings.Contains(string(p), w.marker) {
		w.taken = true
		w.snap = projectSnapshot(w.t, w.root)
	}
	return w.buf.Write(p)
}

func TestRunApply_AC_3_NonDryRunSelectionIsOnStdoutBeforeAnyFileIsWritten(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	before := projectSnapshot(t, project)

	w := &snapshotOnMarker{t: t, root: project, marker: "Agent selection:"}
	if err := RunApply([]string{"--no-review"}, w); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, w.buf.String())
	}
	after := projectSnapshot(t, project)

	if len(changedPaths(before, after)) == 0 {
		t.Fatalf("fixture must make apply write project files, nothing changed:\n%s", w.buf.String())
	}
	if !w.taken {
		t.Fatalf("apply output has no selection block:\n%s", w.buf.String())
	}
	if written := changedPaths(before, w.snap); len(written) > 0 {
		t.Errorf("selection reached stdout after apply had already written %v", written)
	}
}

func TestRunApply_AC_3_NonDryRunPrintsSelectionBeforeWriting(t *testing.T) {
	initProjectForSelection(t, "opencode")

	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	claude := selectionLine(t, out.String(), "claude-code")
	if !strings.Contains(claude, "unavailable") {
		t.Errorf("plain apply must print claude-code as unavailable, got %q\nfull output:\n%s", claude, out.String())
	}

	text := out.String()
	sel := strings.Index(text, "Agent selection:")
	if sel < 0 {
		t.Fatalf("apply output has no selection block:\n%s", text)
	}
	for _, afterWrite := range []string{"Backup:", "Apply complete"} {
		i := strings.Index(text, afterWrite)
		if i < 0 {
			t.Fatalf("apply output has no %q marker, so ordering cannot be checked:\n%s", afterWrite, text)
		}
		if sel > i {
			t.Errorf("selection must print before any write: %q appears at %d, before the selection at %d\nfull output:\n%s", afterWrite, i, sel, text)
		}
	}
}

// With a review hook and a TTY but nothing to preview, the selection must
// already be on stdout before apply writes.
func TestRunApply_AC_3_ZeroPreviewEntriesStillPrintsSelectionBeforeWriting(t *testing.T) {
	initProjectForSelection(t, "opencode")
	var seed bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &seed); err != nil {
		t.Fatalf("seed apply: %v\n%s", err, seed.String())
	}

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	ReviewPromptHook = func([]domain.PreviewEntry, []AdapterSelection) (domain.ReviewDecision, error) {
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	IsTTYHook = func() bool { return true }

	var out bytes.Buffer
	if err := RunApply([]string{"--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	text := out.String()
	sel := strings.Index(text, "Agent selection:")
	if sel < 0 {
		t.Fatalf("zero-preview apply must still show the selection:\n%s", text)
	}
	for _, afterWrite := range []string{"Backup:", "Apply complete"} {
		if i := strings.Index(text, afterWrite); i >= 0 && sel > i {
			t.Errorf("selection printed after %q:\n%s", afterWrite, text)
		}
	}
}

func TestRunApply_AC_3_ZeroPreviewEntriesStillHandsSelectionToReviewScreen(t *testing.T) {
	initProjectForSelection(t, "opencode")
	var seed bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &seed); err != nil {
		t.Fatalf("seed apply: %v\n%s", err, seed.String())
	}

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	called := false
	var gotEntries []domain.PreviewEntry
	var gotSel []AdapterSelection
	ReviewPromptHook = func(entries []domain.PreviewEntry, sel []AdapterSelection) (domain.ReviewDecision, error) {
		called, gotEntries, gotSel = true, entries, sel
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	IsTTYHook = func() bool { return true }

	var out bytes.Buffer
	if err := RunApply([]string{"--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	if !called {
		t.Fatalf("zero-preview apply skipped the review screen, so a TUI caller never sees the selection before writing\n%s", out.String())
	}
	if len(gotEntries) != 0 {
		t.Fatalf("fixture must reach review with zero preview entries, got %d", len(gotEntries))
	}
	if len(gotSel) == 0 {
		t.Error("review screen got no agent selection to show")
	}
}

func TestRunApply_AC_3_UnknownRequestedAgentIsListedUnavailableWithReason(t *testing.T) {
	initProjectForSelection(t, "opencode")

	var out bytes.Buffer
	if err := RunApply([]string{"--dry-run", "--agent=nonexistent-agent"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	line := selectionLine(t, out.String(), "nonexistent-agent")
	if !strings.Contains(line, "requested") || !strings.Contains(line, "unavailable") || !strings.Contains(line, "unknown agent") {
		t.Errorf("unknown requested agent must show requested, unavailable and a reason, got %q\nfull output:\n%s", line, out.String())
	}
}

func TestComputeSelection_AC_3_UnknownRequestedAgentIsUnavailableWithReasonAndListedOnce(t *testing.T) {
	isolatePATH(t)
	sel := ComputeSelection(t.TempDir(), mergedWith(map[string]bool{"opencode": true}), []string{"nonexistent-agent", " nonexistent-agent ", ""})

	n := 0
	for _, s := range sel {
		if s.Agent == "nonexistent-agent" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("unknown agent must appear exactly once, got %d in %+v", n, sel)
	}
	u := selectionByAgent(t, sel, "nonexistent-agent")
	if !u.Requested || !u.Unavailable || strings.TrimSpace(u.Reason) == "" {
		t.Errorf("unknown agent must be requested+unavailable with a reason, got %+v", u)
	}
}

func TestRunInit_C_4_RequestedUndetectedAgentIsReportedUnavailable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	isolatePATH(t)
	t.Chdir(t.TempDir())

	var out bytes.Buffer
	if err := RunInit([]string{"--agents=opencode,claude-code"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}

	claude := selectionLine(t, out.String(), "claude-code")
	if !strings.Contains(claude, "unavailable") {
		t.Errorf("init must report requested claude-code as unavailable, got %q\nfull output:\n%s", claude, out.String())
	}
}

// The review screen says "(nothing to apply)" when it has zero entries, so an
// apply that then writes a file is lying: the preview must list every file
// apply writes.
func TestRunApply_AC_3_ReviewPreviewListsEveryFileApplyWrites(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	var seed bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &seed); err != nil {
		t.Fatalf("seed apply: %v\n%s", err, seed.String())
	}
	copilot := filepath.Join(project, ".github", "copilot-instructions.md")
	if err := os.Remove(copilot); err != nil {
		t.Fatalf("seed apply must have created %s: %v", copilot, err)
	}

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	var shown []domain.PreviewEntry
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		shown = entries
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	IsTTYHook = func() bool { return true }

	before := projectSnapshot(t, project)
	var out bytes.Buffer
	if err := RunApply([]string{"--agent=claude-code"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	written := changedPaths(before, projectSnapshot(t, project))

	listed := map[string]bool{}
	for _, e := range shown {
		rel, err := filepath.Rel(project, e.TargetPath)
		if err != nil {
			rel = e.TargetPath
		}
		listed[rel] = true
	}
	for _, w := range written {
		if strings.HasPrefix(w, ".squadai"+string(filepath.Separator)) {
			continue
		}
		if !listed[w] {
			t.Errorf("apply wrote %s but the review preview (%d entries) did not list it", w, len(shown))
		}
	}
}

func TestRunApply_AC_3_ReviewPreviewLabelsEveryEntryWithItsComponent(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	var seed bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &seed); err != nil {
		t.Fatalf("seed apply: %v\n%s", err, seed.String())
	}
	copilot := filepath.Join(project, ".github", "copilot-instructions.md")
	if err := os.Remove(copilot); err != nil {
		t.Fatalf("seed apply must have created %s: %v", copilot, err)
	}

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	var shown []domain.PreviewEntry
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		shown = entries
		return domain.ReviewDecision{Confirmed: false}, nil
	}
	IsTTYHook = func() bool { return true }

	var out bytes.Buffer
	_ = RunApply([]string{}, &out)

	sawCopilot := false
	for _, e := range shown {
		if e.TargetPath == copilot {
			sawCopilot = true
			if e.Component != "copilot-instructions" {
				t.Errorf("review row for %s has component label %q; want the copilot component name", e.TargetPath, e.Component)
			}
		}
		if e.Component == "" {
			t.Errorf("review row for %s has a blank component label", e.TargetPath)
		}
	}
	if !sawCopilot {
		t.Fatalf("precondition: review must list %s; got %d entries\n%s", copilot, len(shown), out.String())
	}
}
