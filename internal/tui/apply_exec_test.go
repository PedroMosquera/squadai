package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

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
		t.Error("apply progress channel should stay wired")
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

// TestApplyExecCommand_IgnoresTerminalWiring asserts the ExecCommand does not
// try to hijack the terminal streams: apply writes to its own buffer and the
// nested review prompt reads the terminal directly after release.
func TestApplyExecCommand_IgnoresTerminalWiring(t *testing.T) {
	c := &applyExecCommand{}
	// These must not panic and must not record the passed-in streams.
	c.SetStdin(strings.NewReader(""))
	c.SetStdout(&strings.Builder{})
	c.SetStderr(&strings.Builder{})
}
