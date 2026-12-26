package fileutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadInside(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	for path, body := range map[string]string{
		"secret": "outside", "project-two/a.md": "outside", "project/docs/a.md": "inside", "project/.squadai/b.md": "inside",
		"project/.git/config": "outside", "project/sub/.GIT/config": "outside", "project/.github/c.md": "inside",
	} {
		full := filepath.Join(parent, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{
		"out": filepath.Join(parent, "secret"), "rel-out": "../../secret", "folder-out": "../../project-two", "git": "../.git",
		"in": "../docs/a.md", "twice": "in", "circle": "circle", "nowhere": "../../nothing",
	} {
		if err := os.Symlink(target, filepath.Join(root, ".squadai", name)); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}
	linked := filepath.Join(parent, "linked-project")
	if err := os.Symlink(root, linked); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{root, linked} {
		for _, path := range []string{".squadai/b.md", ".squadai/../docs/a.md", ".squadai/in", ".squadai/twice", ".github/c.md"} {
			if data, err := ReadInside(from, path); err != nil || string(data) != "inside" {
				t.Errorf("%s from %s: %q, %v", path, from, data, err)
			}
		}
		for _, path := range []string{
			"../secret", ".squadai/../../secret", "../project-two/a.md", ".squadai/out", ".squadai/rel-out", ".squadai/folder-out/a.md", ".squadai/circle", ".squadai/nowhere",
			".git/config", "sub/.GIT/config", ".squadai/git/config", "docs", ".", "", "missing",
		} {
			if data, err := ReadInside(from, path); !errors.Is(err, ErrNotInside) || err.Error() != ErrNotInside.Error() || data != nil {
				t.Errorf("%s from %s: %q, %v, want ErrNotInside", path, from, data, err)
			}
		}
	}
}
