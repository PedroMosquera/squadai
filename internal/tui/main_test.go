package tui

import (
	"fmt"
	"os"
	"testing"
)

// TestMain isolates HOME because the setup and removal tests write settings,
// state and backups there.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "squadai-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
