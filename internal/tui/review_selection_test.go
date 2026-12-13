package tui

import (
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/cli"
)

func TestReviewModel_AC_3_ViewShowsEffectiveSelectionBeforeApply(t *testing.T) {
	sel := []cli.AdapterSelection{
		{Agent: "opencode", Enabled: true, AutoIncluded: true, Reason: "always included"},
		{Agent: "claude-code", Requested: true, Unavailable: true, Reason: "not detected"},
		{Agent: "cursor", Detected: true, Enabled: false, Reason: "disabled in config"},
	}
	view := newReviewModel(sampleEntries()).WithSelection(sel).View()

	lineFor := func(id string) string {
		for _, l := range strings.Split(view, "\n") {
			if strings.Contains(l, id) && !strings.Contains(l, "/") {
				return strings.ToLower(l)
			}
		}
		t.Fatalf("review view has no line for %q:\n%s", id, view)
		return ""
	}
	if l := lineFor("claude-code"); !strings.Contains(l, "requested") || !strings.Contains(l, "unavailable") {
		t.Errorf("claude-code line must say requested and unavailable, got %q", l)
	}
	if l := lineFor("opencode"); !strings.Contains(l, "auto-included") {
		t.Errorf("opencode line must say auto-included, got %q", l)
	}
	if l := lineFor("cursor"); !strings.Contains(l, "detected") || !strings.Contains(l, "disabled") {
		t.Errorf("cursor line must say detected and disabled, got %q", l)
	}
}

func TestReviewPrompt_AC_3_ZeroEntriesStillShowsSelectionBeforeApply(t *testing.T) {
	sel := []cli.AdapterSelection{
		{Agent: "claude-code", Requested: true, Enabled: true, Detected: true, Reason: "requested with --agent"},
		{Agent: "opencode", Enabled: true, Detected: true, Reason: "not in the --agent list"},
	}
	model, show := reviewPromptModel(nil, sel)
	if !show {
		t.Fatal("zero preview entries skipped the review screen, so the selection is never shown before apply")
	}
	view := model.View()
	for _, id := range []string{"claude-code", "opencode"} {
		if !strings.Contains(view, id) {
			t.Errorf("zero-entry review screen has no line for %q:\n%s", id, view)
		}
	}
}

func TestReviewPrompt_AC_3_NothingToShowSkipsScreen(t *testing.T) {
	if _, show := reviewPromptModel(nil, nil); show {
		t.Error("no entries and no selection must not open an empty review screen")
	}
}
