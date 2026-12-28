package memory

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPromote_AC_3_TakesOnlyNotes(t *testing.T) {
	project := t.TempDir()
	for _, file := range []string{
		"src/a.go", "README.md", "docs/guide.md", "docs/memory-notes/n.md", "docs/memory/README.md", "docs/memory/_inbox/readme.md", "docs/memory/_inbox/data.json",
	} {
		path := filepath.Join(project, filepath.FromSlash(file))
		putFile(t, path, "mine\n")
		for _, given := range []string{file, path, "docs/memory/../../" + file} {
			if _, err := Promote(project, given, "decisions"); err == nil || !strings.Contains(err.Error(), "docs/memory") {
				t.Errorf("Promote(%q) = %v, want it refused with the reason", given, err)
			}
			if got := fileText(t, path); got != "mine\n" {
				t.Fatalf("%s = %q", given, got)
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(project, "docs", "memory", "decisions")); err == nil && len(entries) > 0 {
		t.Errorf("decisions has %v", entries)
	}
}

func TestPromote_AC_3_TakesANoteWhereverItIsInTheMemory(t *testing.T) {
	project := t.TempDir()
	linked := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(project, linked); err != nil {
		t.Fatal(err)
	}
	given := map[string]string{
		"docs/memory/_inbox/a.md":       "docs/memory/_inbox/a.md",
		"docs/memory/_inbox/deep/b.md":  "./docs/memory/_inbox/deep/b.md",
		"docs/memory/learnings/c.md":    "docs/memory/learnings/c.md",
		"docs/memory/_inbox/through.md": filepath.Join(linked, "docs", "memory", "_inbox", "through.md"),
	}
	if runtime.GOOS == "darwin" {
		given["docs/memory/_inbox/case.md"] = "Docs/Memory/_INBOX/case.md"
	}
	for file, path := range given {
		putFile(t, filepath.Join(project, filepath.FromSlash(file)), "text\n")
		if _, err := Promote(project, path, "decisions"); err != nil {
			t.Errorf("Promote(%q): %v", path, err)
			continue
		}
		if got := fileText(t, filepath.Join(project, "docs", "memory", "decisions", filepath.Base(file))); !strings.HasSuffix(got, "text\n") {
			t.Errorf("%s = %q", file, got)
		}
	}
}

func TestPromote_AC_3_TakesANoteThroughALinkedFolder(t *testing.T) {
	project := t.TempDir()
	note := filepath.Join(project, "notes", "a.md")
	putFile(t, note, "text\n")
	putFile(t, filepath.Join(project, "docs", "memory", "README.md"), "x\n")
	if err := os.Symlink(filepath.Join("..", "..", "notes"), filepath.Join(project, "docs", "memory", "_inbox")); err != nil {
		t.Fatal(err)
	}
	if _, err := Promote(project, "docs/memory/_inbox/a.md", "decisions"); err != nil {
		t.Fatal(err)
	}
	if got := fileText(t, filepath.Join(project, "docs", "memory", "decisions", "a.md")); !strings.HasSuffix(got, "text\n") {
		t.Errorf("the note = %q", got)
	}
	putFile(t, note, "text\n")
	if _, err := Promote(project, filepath.Join(project, "docs")+"/memory/_inbox/../../../notes/a.md", "learnings"); err == nil {
		t.Error("a path that leaves the memory again is no note")
	}
}

func TestGC_AC_4_ReplacesNothingInTheArchive(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "docs", "memory")
	archive := filepath.Join(dir, ".archive", "learnings")
	putFile(t, filepath.Join(archive, "n.md"), "first\n")
	for _, text := range []string{"second\n", "third\n"} {
		note := filepath.Join(dir, "learnings", "n.md")
		putFile(t, note, text)
		old := time.Now().Add(-400 * 24 * time.Hour)
		if err := os.Chtimes(note, old, old); err != nil {
			t.Fatal(err)
		}
		result, err := GC(project, 24*time.Hour, false)
		if err != nil {
			t.Fatal(err)
		}
		name := map[string]string{"second\n": "n-2.md", "third\n": "n-3.md"}[text]
		if got, want := result.Renamed[filepath.Join("docs", "memory", "learnings", "n.md")], filepath.Join("docs", "memory", ".archive", "learnings", name); got != want {
			t.Errorf("Renamed = %q, want %q", got, want)
		}
	}
	for name, want := range map[string]string{"n.md": "first\n", "n-2.md": "second\n", "n-3.md": "third\n"} {
		if got := fileText(t, filepath.Join(archive, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}
