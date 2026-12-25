package tui

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// RunReviewPrompt shows the review as a program of its own and returns the
// user's decision. The caller decides whether to ask at all, for example not
// with --no-review or without a terminal.
func RunReviewPrompt(entries []domain.PreviewEntry, selection []cli.AdapterSelection) (domain.ReviewDecision, error) {
	model, show := reviewPromptModel(entries, selection)
	if !show {
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	final, err := tea.NewProgram(model, tea.WithAltScreen()).Run()
	if err != nil {
		return domain.ReviewDecision{}, fmt.Errorf("run review prompt: %w", err)
	}
	m, ok := final.(reviewModel)
	if !ok {
		return domain.ReviewDecision{}, nil
	}
	return m.outcome(), nil
}

// reviewPromptModel builds the review screen and reports whether there is
// anything to show; when there is not, the caller confirms without a screen.
func reviewPromptModel(entries []domain.PreviewEntry, selection []cli.AdapterSelection) (reviewModel, bool) {
	return newReviewModel(entries).WithSelection(selection), len(entries) > 0 || len(selection) > 0
}

// reviewRequestMsg asks the running program to show a review. reply takes
// exactly one decision and must not block.
type reviewRequestMsg struct {
	entries   []domain.PreviewEntry
	selection []cli.AdapterSelection
	reply     chan<- domain.ReviewDecision
}

// reviewInside returns a review hook that uses a screen of the running program.
// A second program would compete with the first one for key presses. The apply
// that calls the hook waits for the answer; closing quit answers no.
func reviewInside(send func(tea.Msg), quit <-chan struct{}) func([]domain.PreviewEntry, []cli.AdapterSelection) (domain.ReviewDecision, error) {
	return func(entries []domain.PreviewEntry, selection []cli.AdapterSelection) (domain.ReviewDecision, error) {
		reply := make(chan domain.ReviewDecision, 1)
		send(reviewRequestMsg{entries: entries, selection: selection, reply: reply})
		select {
		case d := <-reply:
			return d, nil
		case <-quit:
			return domain.ReviewDecision{}, nil
		}
	}
}

// IsTTY reports whether stdout is attached to a terminal. The review prompt
// is only useful in interactive sessions; callers should fall through to
// the non-interactive path (e.g., `--json`, CI) when this returns false.
func IsTTY() bool {
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
