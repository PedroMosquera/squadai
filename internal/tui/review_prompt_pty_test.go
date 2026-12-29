package tui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// The parent test launches this test binary again with the helper env var set
// and waits for the result file the helper writes after RunReviewPrompt
// returns. The env var keeps the helper from running as a normal test.
const (
	helperEnv = "SQUADAI_REVIEW_PROMPT_PTY_HELPER"
	resultEnv = "SQUADAI_REVIEW_PROMPT_PTY_RESULT"
)

// waitForOutput polls captured terminal output until one of wanted appears or
// the timeout passes. It returns everything seen so the caller can fail with
// the real output instead of an empty string.
func waitForOutput(mu *sync.Mutex, output *strings.Builder, wanted []string, timeout time.Duration) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mu.Lock()
		seen := output.String()
		mu.Unlock()
		for _, w := range wanted {
			if strings.Contains(seen, w) {
				return seen, true
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	return output.String(), false
}

// TestReviewPromptPTYHelper runs RunReviewPrompt inside the helper process
// started by TestReviewPromptInRealTerminal. It is skipped in every normal
// test run because the helper env var is not set.
func TestReviewPromptPTYHelper(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		t.Skip("helper process test; only runs when launched by TestReviewPromptInRealTerminal")
	}
	entries := []domain.PreviewEntry{{
		Component:  domain.ComponentMCP,
		Action:     domain.ActionUpdate,
		TargetPath: "opencode.json",
		Diff:       "@@ -1 +1 @@\n-old\n+new\n",
	}}
	decision, err := RunReviewPrompt(entries, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		t.Fatalf("RunReviewPrompt failed in the real terminal: %v", err)
	}
	resultPath := os.Getenv(resultEnv)
	if resultPath == "" {
		t.Fatalf("%s is not set; the parent test must point it at a result file", resultEnv)
	}
	if err := os.WriteFile(resultPath, []byte(fmt.Sprintf("%v", decision.Confirmed)), 0o600); err != nil {
		t.Fatalf("write the result file %q: %v", resultPath, err)
	}
}

// TestReviewPromptInRealTerminal drives RunReviewPrompt through a pty so the
// program setup, real key input and the final model type assertion are all
// covered, which driving the model directly cannot prove. It covers the two
// decisions from issue #21: y confirms, q cancels.
func TestReviewPromptInRealTerminal(t *testing.T) {
	// pty.Open is the cheapest way to ask whether the platform has a pty.
	// Windows returns ErrUnsupported there, so the test skips with a reason
	// and stays green on hosts without one.
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pty available on this platform: %v", err)
	}
	master.Close()
	slave.Close()

	cases := []struct {
		name          string
		key           string
		wantConfirmed bool
	}{
		{"y confirms", "y", true},
		{"q cancels", "q", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runReviewPromptInPTY(t, tc.key, tc.wantConfirmed)
		})
	}
}

// runReviewPromptInPTY starts the test binary itself in a pty, waits for the
// review page to render, sends the key, and checks the decision the helper
// process reported through the result file.
func runReviewPromptInPTY(t *testing.T, key string, wantConfirmed bool) {
	t.Helper()
	resultPath := filepath.Join(t.TempDir(), "confirmed")

	cmd := exec.Command(os.Args[0], "-test.run=^TestReviewPromptPTYHelper$", "-test.v")
	cmd.Env = append(os.Environ(),
		helperEnv+"=1",
		resultEnv+"="+resultPath,
		"TERM=xterm-256color",
	)
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Skipf("could not start the review prompt in a pty: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = ptmx.Close()
		_ = cmd.Wait()
	})

	// Drain the pty in the background so the child never blocks on output.
	var mu sync.Mutex
	var output strings.Builder
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				mu.Lock()
				output.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	// The review page renders this heading once it is up and waiting for a
	// key. "Review changes" is the page title, accepted as a fallback.
	wanted := []string{"Nothing is written until you press y.", "Review changes"}
	seen, ok := waitForOutput(&mu, &output, wanted, 15*time.Second)
	if !ok {
		t.Fatalf("the review page did not render within 15s; terminal output so far:\n%s", seen)
	}

	if _, err := ptmx.Write([]byte(key)); err != nil {
		t.Fatalf("write %q to the pty: %v", key, err)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case err := <-waitDone:
		if err != nil {
			mu.Lock()
			seen := output.String()
			mu.Unlock()
			t.Fatalf("the helper process failed: %v\nhelper terminal output:\n%s", err, seen)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the helper process did not exit within 15s")
	}
	<-readDone

	// The helper writes the decision here only after RunReviewPrompt returned,
	// so the file proves the whole path: pty setup, program run, key input and
	// the final model type assertion.
	data, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatalf("the helper did not write a result file: %v", err)
	}
	want := "false"
	if wantConfirmed {
		want = "true"
	}
	if got := strings.TrimSpace(string(data)); got != want {
		t.Fatalf("RunReviewPrompt returned Confirmed=%q for key %q, want %q", got, key, want)
	}
	// For the "q" case Confirmed is false, which is exactly the value the
	// caller's apply path checks (issue #21 criterion 2): when Confirmed is
	// false the apply writes nothing.
}
