package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/memory"
)

func TestMemoryPromote_AsTheSlashCommandRunsIt(t *testing.T) {
	for name, args := range map[string][]string{
		"after a space": {"docs/memory/_inbox/n.md", "--category", "auth"},
		"joined":        {"--category=auth", "docs/memory/_inbox/n.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeUserFile(t, filepath.Join("docs", "memory", "_inbox", "n.md"), "Tokens rotate nightly.\n")
			if err := RunMemoryPromote(args); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, filepath.Join("docs", "memory", "auth", "n.md")); !strings.Contains(got, "category: auth") {
				t.Errorf("note = %q", got)
			}
			project, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if found, err := memory.Search(project, "rotate"); err != nil || len(found) != 1 {
				t.Errorf("search finds %v, %v, want the promoted note", found, err)
			}
		})
	}
}

func TestMemoryPromote_RefusesWhatItCannotUse(t *testing.T) {
	t.Chdir(t.TempDir())
	note := filepath.Join("docs", "memory", "_inbox", "n.md")
	writeUserFile(t, note, "x\n")
	for _, args := range [][]string{
		{note, "--category=../../src"}, {note, "--category=_inbox"}, {note, "--category=.archive"}, {note, "--category="},
		{note, "--kind=auth"}, {note, "other.md", "--category=auth"}, {"--category=auth"}, {"", "--category=auth"},
	} {
		if err := RunMemoryPromote(args); err == nil {
			t.Errorf("promote %q: want it refused", args)
		}
		if _, err := os.Stat(note); err != nil {
			t.Fatalf("promote %q took the note: %v", args, err)
		}
	}
}
