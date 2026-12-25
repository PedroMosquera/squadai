package tui

import (
	"errors"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

func TestApply_EveryBranchReachesItsTotal(t *testing.T) {
	a := newSetUpApp(t)
	a.applyAll()
	if n := len(a.m.applyBranches()); n < 3 {
		t.Fatalf("want a branch per tool, got %d", n)
	}
	// The last event may still be on its way when the result arrives.
	a.wait("all branches", func(m Model) bool {
		for _, b := range m.applyBranches() {
			if b.mark != markGood {
				return false
			}
		}
		return true
	})
	a.shows("Applied", "Your AI tools read the new files", "✓")
}

func TestApply_ABranchIsDoneOnlyWhenAllItsFilesAreWritten(t *testing.T) {
	a := newSetUpApp(t)
	a.m = a.m.begin(taskApply)
	a.m.review = newReviewModel([]domain.PreviewEntry{
		change("AGENTS.md", domain.ActionCreate), change("docs/b.md", domain.ActionCreate), change("docs/c.md", domain.ActionCreate),
		change(".claude/settings.json", domain.ActionSkip, "model"), change("CLAUDE.md", domain.ActionUpdate),
	})
	event := func(kind pipeline.EventType, path string) {
		a.send(pipelineEventMsg{event: pipeline.Event{Type: kind, Component: "mcp", Path: a.project + "/" + path, Err: errors.New("x")}})
	}
	check := func(when string, shared, claude mark) {
		t.Helper()
		got := make(map[domain.AgentID]mark)
		for _, b := range a.m.applyBranches() {
			got[b.owner] = b.mark
		}
		if got[""] != shared || got[domain.AgentClaudeCode] != claude {
			t.Errorf("%s: shared files %d, Claude Code %d, want %d and %d", when, got[""], got[domain.AgentClaudeCode], shared, claude)
		}
	}
	a.send(pipelineEventMsg{event: pipeline.Event{Type: pipeline.EventPipelineStart, Total: 6}})
	event(pipeline.EventStepStart, "AGENTS.md")
	a.shows("0%", "AGENTS.md")
	check("before the first write", markWaiting, markWaiting)
	for range 4 { // once for every tool that reads it
		event(pipeline.EventStepDone, "AGENTS.md")
	}
	check("after one of three files", markBusy, markWaiting)
	event(pipeline.EventStepDone, "docs/b.md")
	event(pipeline.EventStepDone, "docs/c.md")
	check("after all three", markGood, markWaiting)
	event(pipeline.EventStepFailed, "CLAUDE.md")
	check("after a failure", markGood, markBad)
}
