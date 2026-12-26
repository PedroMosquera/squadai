package cli

import (
	"fmt"
	"os"
	"testing"
)

// TestMain isolates HOME because apply, remove and backup prune write to and
// delete from ~/.squadai, which must never be the developer's. In a GitHub
// workflow verify --ci prints each problem twice, so the tests hide that too.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "squadai-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Unsetenv("GITHUB_ACTIONS")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
