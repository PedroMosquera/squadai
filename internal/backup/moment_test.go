package backup

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// moment is a project of which each test makes several backups.
type moment struct {
	t       *testing.T
	store   *Store
	project string
}

func newMoment(t *testing.T) *moment {
	return &moment{t: t, store: NewStore(t.TempDir()), project: t.TempDir()}
}

func (m *moment) path(name string) string { return filepath.Join(m.project, filepath.FromSlash(name)) }

func (m *moment) write(name, body string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.path(name)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.path(name), []byte(body), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *moment) link(to, name string) {
	m.t.Helper()
	if err := os.RemoveAll(m.path(name)); err != nil {
		m.t.Fatal(err)
	}
	if err := os.Symlink(to, m.path(name)); err != nil {
		m.t.Skipf("no symbolic links here: %v", err)
	}
}

func (m *moment) backup(names ...string) Manifest {
	m.t.Helper()
	var paths []string
	for _, name := range names {
		paths = append(paths, m.path(name))
	}
	made, err := m.store.SnapshotFiles(m.project, paths, "apply")
	if err != nil {
		m.t.Fatal(err)
	}
	return *made
}

// restore brings the project back to the moment of b.
func (m *moment) restore(b Manifest) {
	m.t.Helper()
	all, err := m.store.List()
	if err != nil {
		m.t.Fatal(err)
	}
	if err := m.store.Restore(m.store.AsOf(b, Since(b, Of(all, b.ProjectDir())))); err != nil {
		m.t.Fatal(err)
	}
}

func (m *moment) want(name, body string) {
	m.t.Helper()
	if got, err := os.ReadFile(m.path(name)); err != nil && body != "" || string(got) != body {
		m.t.Errorf("%s holds %q (%v), want %q", name, got, err, body)
	}
}

func TestAsOf_C_1_TakesTheOldestSnapshotOfEachFile(t *testing.T) {
	m := newMoment(t)
	m.write("a", "a0")
	m.write("b", "b0")
	m.write("mine", "mine0")
	before := m.backup("mine")
	m.write("mine", "mine1")
	first := m.backup("a")
	m.write("a", "a1")
	m.backup("a", "b", "new")
	m.write("a", "a2")
	m.write("b", "b1")
	m.write("new", "new1")
	m.backup("b", "new")
	m.write("b", "b2")
	m.write("new", "new2")

	m.restore(first)
	m.want("a", "a0")
	m.want("b", "b0")
	m.want("new", "")
	m.want("mine", "mine1")
	if got, err := m.store.Get(first.ID); err != nil || got.Status != "restored" || len(got.AffectedFiles) != 1 {
		t.Errorf("the backup itself must keep its own files: %+v %v", got, err)
	}
	m.restore(before)
	m.want("mine", "mine0")
}

func TestAsOf_C_1_LeavesOtherProjectsAndUnknownBackupsOut(t *testing.T) {
	m := newMoment(t)
	m.write("a", "a0")
	m.write("b", "b0")
	first := m.backup("a")
	if _, err := m.store.SnapshotFiles("", []string{m.path("b")}, "apply"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.store.SnapshotFiles(t.TempDir(), []string{m.path("b")}, "apply"); err != nil {
		t.Fatal(err)
	}
	m.write("b", "b1")
	m.restore(first)
	m.want("b", "b1")
}

func TestAsOf_C_2_TakesBackWhatWentThroughALaterLink(t *testing.T) {
	m := newMoment(t)
	m.write("AGENTS.md", "old")
	first := m.backup("AGENTS.md")
	m.write("docs/A.md", "mine")
	m.link("docs/A.md", "AGENTS.md")
	m.backup("AGENTS.md")
	m.write("docs/A.md", "mine and SquadAI's")

	m.restore(first)
	m.want("AGENTS.md", "old")
	m.want("docs/A.md", "mine")
	if isLink(m.path("AGENTS.md")) {
		t.Error("the file is still a link")
	}
}

func TestAsOf_C_2_KnowsAFileByTheLinkThatLeadsToIt(t *testing.T) {
	m := newMoment(t)
	m.write("AGENTS.md", "old")
	m.link("AGENTS.md", "CLAUDE.md")
	first := m.backup("AGENTS.md")
	m.write("AGENTS.md", "first run")
	m.backup("CLAUDE.md")
	m.write("AGENTS.md", "second run")

	m.restore(first)
	m.want("AGENTS.md", "old")
	m.want("CLAUDE.md", "old")
	if !isLink(m.path("CLAUDE.md")) {
		t.Error("the link is gone")
	}
}

func TestAsOf_C_2_KnowsAProjectByAnotherName(t *testing.T) {
	m := newMoment(t)
	m.write("a", "a0")
	first := m.backup("a")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(m.project, alias); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	m.write("a", "a1")
	if _, err := m.store.SnapshotFiles(alias, []string{filepath.Join(alias, "a"), filepath.Join(alias, "b")}, "apply"); err != nil {
		t.Fatal(err)
	}
	m.write("a", "a2")
	m.write("b", "b1")
	all, err := m.store.List()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range m.store.AsOf(first, Since(first, Of(all, m.project))).AffectedFiles {
		paths = append(paths, f.Path)
	}
	if want := []string{m.path("a"), m.path("b")}; !slices.Equal(paths, want) {
		t.Errorf("a restore changes %v, want %v", paths, want)
	}
	m.restore(first)
	m.want("a", "a0")
	m.want("b", "")
}

func TestRollback_AC_7_NotesWhatItLeft(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := newMoment(t)
	config := filepath.Join(home, ".codex", "config.toml")
	made, err := m.store.SnapshotFiles(m.project, []string{config}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.store.Rollback(made.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := m.store.Get(made.ID); err != nil || got.AffectedFiles[0].Left != noFile {
		t.Errorf("the note says %+v, %v", got, err)
	}
}

func TestAsOf_C_1_TakesNoOtherFilesFromALaterBackup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := newMoment(t)
	m.write("a", "a0")
	first := m.backup("a")
	m.write("a", "a1")
	later := m.backup("a")
	outside := filepath.Join(filepath.Dir(m.project), filepath.Base(m.project)+"-outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(outside, "mine")
	if err := os.WriteFile(mine, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	up, err := filepath.Rel(filepath.Join(m.store.baseDir, later.ID), mine)
	if err != nil {
		t.Fatal(err)
	}
	copied := later.AffectedFiles[0].BackupFile
	later.AffectedFiles = append(later.AffectedFiles,
		FileSnapshot{Path: mine},
		FileSnapshot{Path: m.project + "/../" + filepath.Base(outside) + "/mine"},
		FileSnapshot{Path: "../" + filepath.Base(outside) + "/mine"},
		FileSnapshot{Path: m.path("a"), Link: mine, Target: mine},
		FileSnapshot{Path: m.path("link"), Link: mine, Target: mine, ExistedBefore: true, BackupFile: copied},
		FileSnapshot{Path: m.path("leak"), ExistedBefore: true, BackupFile: filepath.ToSlash(up)},
	)
	if err := m.store.writeManifest(later.ID, &later); err != nil {
		t.Fatal(err)
	}
	all, err := m.store.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range m.store.AsOf(first, Since(first, Of(all, m.project))).AffectedFiles {
		if f.Path != m.path("a") && f.Path != m.path("link") {
			t.Errorf("a restore would change %s", f.Path)
		}
	}
	_ = m.store.Restore(m.store.AsOf(first, Since(first, Of(all, m.project))))
	m.want("a", "a0")
	m.want("leak", "")
	if got, err := os.ReadFile(mine); err != nil || string(got) != "mine" {
		t.Errorf("the file outside holds %q, %v", got, err)
	}
}
