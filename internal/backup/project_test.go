package backup

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrune_AC_2_KnowsAProjectByAnotherName(t *testing.T) {
	store, project := NewStore(t.TempDir()), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	older := func(m *Manifest) {
		m.Project = ""
		if err := store.writeManifest(m.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	for i, dir := range []string{project, alias, project, project} {
		m, err := store.SnapshotFiles(dir, []string{filepath.Join(dir, ".squadai", "managed.json")}, "apply")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			older(m)
		}
	}
	if deleted, err := store.Prune(alias, 1); err != nil || deleted != 3 {
		t.Errorf("deleted %d of the 3 older backups of one project (%v)", deleted, err)
	}
}

func TestPrune_AC_1_DeletesTheFolderAndNotWhatTheManifestSays(t *testing.T) {
	base := t.TempDir()
	store, project := NewStore(filepath.Join(base, "backups")), t.TempDir()
	mine := filepath.Join(base, "mine")
	if err := os.MkdirAll(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		m, err := store.SnapshotFiles(project, []string{filepath.Join(project, "x")}, "apply")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			id := m.ID
			m.ID = "../mine"
			if err := store.writeManifest(id, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	if deleted, err := store.Prune(project, 1); err != nil || deleted != 1 {
		t.Errorf("deleted %d (%v)", deleted, err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a folder outside of the backups is gone: %v", err)
	}
	if left, _ := store.List(); len(left) != 1 {
		t.Errorf("%d backups left, want 1", len(left))
	}
}
