package tui

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/pipeline"
)

// applyRunStub builds an ExecCommand whose pipeline run is replaced by fn so
// tests can exercise channel lifecycle and progress capture in isolation.
func applyRunStub(fn func(sink pipeline.EventSink) error) (*applyExecCommand, chan pipeline.Event) {
	ch := make(chan pipeline.Event, 64)
	cmd := &applyExecCommand{
		sink:   pipeline.NewChannelSink(ch, false),
		events: ch,
		run: func(args []string, out io.Writer, sink pipeline.EventSink) error {
			return fn(sink)
		},
	}
	return cmd, ch
}

// TestRunApplyWithProgress_UsesExec verifies apply is dispatched through
// tea.Exec. Exec releases the dashboard's terminal reader before the
// pre-apply review prompt (a second bubbletea program) runs. Without that
// hand-off both programs read the same terminal, so the review confirm key
// can land in the dashboard and be dropped — the intermittent apply hang
// reported in issue #22.
func TestRunApplyWithProgress_UsesExec(t *testing.T) {
	m := NewModel("dev", domain.ModePersonal, nil, t.TempDir())

	cmd := m.runApplyWithProgress()
	if cmd == nil {
		t.Fatal("runApplyWithProgress returned a nil command")
	}
	if m.applyProgressCh == nil {
		t.Error("apply progress channel should stay wired while the run is pending")
	}

	// The command must hand bubbletea an execMsg rather than run apply
	// inline; only Exec stops the dashboard reader first.
	msg := cmd()
	if msg == nil {
		t.Fatal("apply command should yield a message (an execMsg) immediately")
	}
	if got := fmt.Sprintf("%T", msg); !strings.HasSuffix(got, ".execMsg") {
		t.Fatalf("apply should be dispatched via tea.Exec (execMsg), got %s", got)
	}
}

// TestApplyExecCommand_ClosesChannelSoListenerExits covers the lifecycle bug:
// the previous version dropped the old close(ch), so a later listener on the
// channel would block forever. Run must close the channel before returning.
func TestApplyExecCommand_ClosesChannelSoListenerExits(t *testing.T) {
	cmd, ch := applyRunStub(func(sink pipeline.EventSink) error {
		sink.Send(pipeline.Event{Type: pipeline.EventStepStart, Component: "settings", Total: 2})
		return nil
	})

	if err := cmd.Run(); err != nil {
		t.Fatalf("Run must not surface the pipeline error via its return value, got %v", err)
	}

	// Reading after Run returns must observe the closed channel, not block.
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected the channel to be closed, but a value was still buffered")
		}
	case <-time.After(time.Second):
		t.Fatal("channel was not closed when Run returned; listeners would block forever")
	}

	// A real listener ranging over the channel must be able to exit.
	exited := make(chan struct{})
	go func() {
		for range ch {
		}
		close(exited)
	}()
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("listener did not exit after the apply channel was closed")
	}
}

// TestApplyExecCommand_CarriesErrorAndOutput proves a failed apply still
// reaches the result screen: Run returns nil (so bubbletea runs the callback)
// while the error and output travel on the command.
func TestApplyExecCommand_CarriesErrorAndOutput(t *testing.T) {
	wantErr := errors.New("apply failed")
	cmd, _ := applyRunStub(func(sink pipeline.EventSink) error {
		sink.Send(pipeline.Event{Type: pipeline.EventStepFailed, Component: "permissions", Err: wantErr})
		return wantErr
	})

	if err := cmd.Run(); err != nil {
		t.Fatalf("Run must swallow the pipeline error to keep the callback alive, got %v", err)
	}
	if cmd.err == nil || !errors.Is(cmd.err, wantErr) {
		t.Fatalf("expected the apply error to be carried on the command, got %v", cmd.err)
	}

	cmd.stdout.WriteString("partial apply output")
	res := cmd.result()
	if res.err == nil || !errors.Is(res.err, wantErr) {
		t.Fatalf("result should carry the apply error, got %v", res.err)
	}
	if !strings.Contains(res.output, "partial apply output") {
		t.Fatalf("result should carry the captured output, got %q", res.output)
	}
	if !res.fromApply {
		t.Fatal("result should be marked as coming from the apply run")
	}
}

// TestApplyExecCommand_CarriesExecReleaseError proves the Exec callback keeps
// the error bubbletea passes it. When bubbletea cannot release the terminal it
// reports the error to the callback and never calls Run, so without this the
// result screen would be empty and silent about the failure.
func TestApplyExecCommand_CarriesExecReleaseError(t *testing.T) {
	cmd, _ := applyRunStub(func(sink pipeline.EventSink) error { return nil })
	releaseErr := errors.New("could not release terminal")

	msg := cmd.finish(releaseErr)

	if cmd.err == nil || !errors.Is(cmd.err, releaseErr) {
		t.Fatalf("expected the exec error to be carried on the command, got %v", cmd.err)
	}
	res, ok := msg.(commandResult)
	if !ok {
		t.Fatalf("finish should yield a commandResult, got %T", msg)
	}
	if res.err == nil || !errors.Is(res.err, releaseErr) {
		t.Fatalf("result should carry the exec error, got %v", res.err)
	}
}

// TestApplyExecCommand_KeepsApplyErrorOverExecError proves a real apply error
// already on the command is not overwritten by an error the callback receives.
func TestApplyExecCommand_KeepsApplyErrorOverExecError(t *testing.T) {
	applyErr := errors.New("apply failed")
	cmd, _ := applyRunStub(func(sink pipeline.EventSink) error { return applyErr })
	if err := cmd.Run(); err != nil {
		t.Fatalf("Run must not surface the pipeline error, got %v", err)
	}

	msg := cmd.finish(errors.New("release failed"))
	res, ok := msg.(commandResult)
	if !ok {
		t.Fatalf("finish should yield a commandResult, got %T", msg)
	}
	if !errors.Is(res.err, applyErr) {
		t.Fatalf("expected the apply error to win over the exec error, got %v", res.err)
	}
}

// TestApplyExecCommand_CollectsProgressWindow proves the Exec callback has a
// progress window to replay on the result screen (Exec suspends live
// rendering, so without this the summary would be empty).
func TestApplyExecCommand_CollectsProgressWindow(t *testing.T) {
	const sent = 12
	cmd, _ := applyRunStub(func(sink pipeline.EventSink) error {
		sink.Send(pipeline.Event{Type: pipeline.EventPipelineStart, Total: 20})
		for i := 0; i < sent; i++ {
			sink.Send(pipeline.Event{Type: pipeline.EventStepDone, Component: fmt.Sprintf("step-%02d", i)})
		}
		return nil
	})

	if err := cmd.Run(); err != nil {
		t.Fatalf("Run returned an error: %v", err)
	}

	res := cmd.result()
	if res.applyTotal != 20 {
		t.Fatalf("expected the pipeline total to be captured, got %d", res.applyTotal)
	}
	if len(res.applyEvents) != applyProgressWindow {
		t.Fatalf("expected the trailing %d events, got %d", applyProgressWindow, len(res.applyEvents))
	}
	if got := res.applyEvents[len(res.applyEvents)-1].Component; got != "step-11" {
		t.Fatalf("expected the newest event to survive the rolling window, got %q", got)
	}
}

// TestApplyResultReplaysProgressOnResultScreen proves the captured window lands
// in the model and is rendered on the result screen, and that the live channel
// handle is cleared so it can never be reused after being closed.
func TestApplyResultReplaysProgressOnResultScreen(t *testing.T) {
	m := NewModel("dev", domain.ModePersonal, nil, t.TempDir())
	m.screen = screenRunning
	m.applyProgressCh = make(chan pipeline.Event)

	events := []pipeline.Event{
		{Type: pipeline.EventStepDone, Component: "memory", Action: "create"},
		{Type: pipeline.EventStepFailed, Component: "permissions", Err: errors.New("denied")},
	}
	raw, _ := m.Update(commandResult{
		output:      "apply output",
		fromApply:   true,
		applyEvents: events,
		applyTotal:  3,
	})
	updated := raw.(Model)

	if updated.applyProgressCh != nil {
		t.Fatal("apply progress channel should be cleared once the Exec-backed run finished")
	}
	if updated.applyTotal != 3 {
		t.Fatalf("expected total 3 replayed, got %d", updated.applyTotal)
	}
	if len(updated.applyEvents) != len(events) {
		t.Fatalf("expected %d replayed events, got %d", len(events), len(updated.applyEvents))
	}

	view := updated.viewResult()
	for _, want := range []string{"Apply progress:", "memory", "permissions", "denied"} {
		if !strings.Contains(view, want) {
			t.Fatalf("result screen should show the progress summary, missing %q in:\n%s", want, view)
		}
	}
}
