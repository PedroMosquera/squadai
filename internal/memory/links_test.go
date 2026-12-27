package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newLinkedProject returns a project in which name is a link to a folder of the
// user's with note.md in it, or to that file when name ends in .md.
func newLinkedProject(t *testing.T, name string) (project, outside string) {
	t.Helper()
	root := t.TempDir()
	project, outside = filepath.Join(root, "project"), filepath.Join(root, "outside")
	write(t, filepath.Join(outside, "note.md"), "mine\n")
	path, target := filepath.Join(project, filepath.FromSlash(name)), outside
	if filepath.Ext(name) == ".md" {
		target = filepath.Join(outside, "note.md")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	return project, outside
}

func wantUntouched(t *testing.T, outside string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "leads out of the project") {
		t.Errorf("want a refusal that says why, got %v", err)
	}
	entries, _ := os.ReadDir(outside)
	if body, _ := os.ReadFile(filepath.Join(outside, "note.md")); string(body) != "mine\n" || len(entries) != 1 {
		t.Errorf("the folder outside changed: %v, note.md holds %q", entries, body)
	}
}

func TestPromote_NeverLeavesTheProject(t *testing.T) {
	for _, name := range []string{"docs/memory/decisions/note.md", "docs/memory/decisions"} {
		t.Run(name, func(t *testing.T) {
			project, outside := newLinkedProject(t, name)
			note := filepath.Join(project, "docs", "memory", "_inbox", "note.md")
			write(t, note, "new\n")
			_, err := Promote(project, "docs/memory/_inbox/note.md", "decisions")
			wantUntouched(t, outside, err)
			if _, err := os.Stat(note); err != nil {
				t.Errorf("the note must stay in the inbox: %v", err)
			}
		})
	}
	t.Run("from the inbox", func(t *testing.T) {
		project, outside := newLinkedProject(t, "docs/memory/_inbox")
		_, err := Promote(project, "docs/memory/_inbox/note.md", "decisions")
		wantUntouched(t, outside, err)
		if _, err := os.Stat(filepath.Join(project, "docs", "memory", "decisions", "note.md")); err == nil {
			t.Error("a file from outside was copied into the project")
		}
	})
}

func TestAddInbox_NeverLeavesTheProject(t *testing.T) {
	for _, name := range []string{"docs/memory/_inbox", "docs/memory", "docs"} {
		t.Run(name, func(t *testing.T) {
			project, outside := newLinkedProject(t, name)
			_, err := AddInbox(project, "note")
			wantUntouched(t, outside, err)
		})
	}
}

func TestGC_NeverLeavesTheProject(t *testing.T) {
	old := time.Now().Add(-1000 * 24 * time.Hour)
	t.Run("archive", func(t *testing.T) {
		project, outside := newLinkedProject(t, "docs/memory/.archive")
		note := filepath.Join(project, "docs", "memory", "learnings", "old.md")
		write(t, note, "old\n")
		if err := os.Chtimes(note, old, old); err != nil {
			t.Fatal(err)
		}
		_, err := GC(project, 24*time.Hour, false)
		wantUntouched(t, outside, err)
	})
	t.Run("notes", func(t *testing.T) {
		project, outside := newLinkedProject(t, "docs")
		note := filepath.Join(outside, "memory", "learnings", "old.md")
		write(t, note, "old\n")
		if err := os.Chtimes(note, old, old); err != nil {
			t.Fatal(err)
		}
		if _, err := GC(project, 24*time.Hour, false); err == nil {
			t.Error("want a refusal")
		}
		if _, err := os.Stat(note); err != nil {
			t.Errorf("a note outside the project moved: %v", err)
		}
	})
}

func TestIndexes_NeverReadOutsideTheProject(t *testing.T) {
	for _, name := range []string{"docs/memory/decisions/note.md", "docs"} {
		t.Run(name, func(t *testing.T) {
			project, outside := newLinkedProject(t, name)
			write(t, filepath.Join(outside, "memory", "decisions", "deep.md"), "mine too\n")
			if name != "docs" {
				write(t, filepath.Join(project, "docs", "memory", "decisions", "ours.md"), "ours\n")
			}
			if _, err := Reindex(project); err != nil {
				t.Fatal(err)
			}
			if _, err := ReindexTFIDF(project); err != nil {
				t.Fatal(err)
			}
			for _, index := range []string{"memory-index.json", "memory-tfidf.json"} {
				data, err := os.ReadFile(filepath.Join(project, ".squadai", index))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), "mine") {
					t.Errorf("%s holds text from outside the project: %s", index, data)
				}
				if name != "docs" && !strings.Contains(string(data), "ours") {
					t.Errorf("%s lacks the project's own note: %s", index, data)
				}
			}
			for query, want := range map[string]int{"mine": 0, "ours": 1} {
				results, err := Search(project, query)
				if err != nil || name != "docs" && len(results) != want {
					t.Errorf("search for %q finds %v, %v", query, results, err)
				}
			}
		})
	}
}

func TestPromote_LeavesTheFileBehindALinkedNote(t *testing.T) {
	project := t.TempDir()
	doc, note := filepath.Join(project, "shared.md"), filepath.Join(project, "docs", "memory", "_inbox", "n.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("team doc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../shared.md", note); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := Promote(project, note, "decisions"); err == nil {
		t.Error("want a refusal")
	}
	if data, err := os.ReadFile(doc); err != nil || string(data) != "team doc\n" {
		t.Errorf("the file behind the link = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(project, "docs", "memory", "decisions", "n.md")); !os.IsNotExist(err) {
		t.Errorf("a copy was made: %v", err)
	}
}

func TestSearch_UsesNoIndexBehindALinkOutOfTheProject(t *testing.T) {
	note := func(project, text string) {
		t.Helper()
		path := filepath.Join(project, "docs", "memory", "decisions", "plan.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# "+text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other, project := t.TempDir(), t.TempDir()
	note(other, "PRIVATE acquisition of a company")
	note(project, "own acquisition")
	for _, dir := range []string{other, project} {
		if _, err := Reindex(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := ReindexTFIDF(dir); err != nil {
			t.Fatal(err)
		}
	}
	if found, err := Search(other, "acquisition"); err != nil || !strings.Contains(strings.ToLower(fmt.Sprintf("%+v", found)), "private") {
		t.Fatalf("precondition: the search shows the note: %+v, %v", found, err)
	}
	for _, file := range []string{indexPath, tfidfPath} {
		own := filepath.Join(project, file)
		if err := os.Remove(own); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, file), own); err != nil {
			t.Skip("no links here: ", err)
		}
	}
	for name, search := range map[string]func() (any, error){
		"words":   func() (any, error) { return Search(project, "acquisition") },
		"ranked":  func() (any, error) { return SearchTFIDF(project, "acquisition") },
		"listing": func() (any, error) { return LoadIndex(project) },
	} {
		found, err := search()
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if text := strings.ToLower(fmt.Sprintf("%+v", found)); strings.Contains(text, "private") {
			t.Errorf("%s shows the notes of another project: %+v", name, found)
		}
	}
}
