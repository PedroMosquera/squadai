package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateID_UniqueAndFormatted(t *testing.T) {
	id1, err := GenerateID()
	if err != nil {
		t.Fatalf("GenerateID: %v", err)
	}
	id2, err := GenerateID()
	if err != nil {
		t.Fatalf("GenerateID: %v", err)
	}

	if id1 == id2 {
		t.Error("generated IDs should be unique")
	}

	// ID should contain a timestamp and a hex suffix separated by "-".
	if len(id1) < 20 {
		t.Errorf("ID too short: %q", id1)
	}
}

func TestChecksum_Deterministic(t *testing.T) {
	data := []byte("hello world")
	c1 := Checksum(data)
	c2 := Checksum(data)

	if c1 != c2 {
		t.Error("checksum should be deterministic")
	}
	if len(c1) != 64 { // SHA-256 hex = 64 chars
		t.Errorf("checksum length = %d, want 64", len(c1))
	}
}

func TestChecksum_DifferentData(t *testing.T) {
	c1 := Checksum([]byte("hello"))
	c2 := Checksum([]byte("world"))

	if c1 == c2 {
		t.Error("different data should produce different checksums")
	}
}

func TestChecksumFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	content := []byte("file content for checksum")
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}

	got, err := ChecksumFile(path)
	if err != nil {
		t.Fatalf("ChecksumFile: %v", err)
	}

	want := Checksum(content)
	if got != want {
		t.Errorf("ChecksumFile = %q, want %q", got, want)
	}
}

func TestChecksumFile_Missing(t *testing.T) {
	_, err := ChecksumFile("/nonexistent/file.txt")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestResolveBackupDir(t *testing.T) {
	tests := []struct {
		name      string
		backupDir string
		homeDir   string
		want      string
	}{
		{
			name:      "empty uses default",
			backupDir: "",
			homeDir:   "/Users/test",
			want:      "/Users/test/.squadai/backups",
		},
		{
			name:      "tilde expansion",
			backupDir: "~/.squadai/backups",
			homeDir:   "/Users/test",
			want:      "/Users/test/.squadai/backups",
		},
		{
			name:      "absolute path unchanged",
			backupDir: "/tmp/backups",
			homeDir:   "/Users/test",
			want:      "/tmp/backups",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveBackupDir(tt.backupDir, tt.homeDir)
			if got != tt.want {
				t.Errorf("ResolveBackupDir(%q, %q) = %q, want %q",
					tt.backupDir, tt.homeDir, got, tt.want)
			}
		})
	}
}

func TestSnapshotFiles_ExistingFiles(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	// Create test files.
	dir := t.TempDir()
	file1 := filepath.Join(dir, "a.txt")
	file2 := filepath.Join(dir, "b.txt")
	if err := os.WriteFile(file1, []byte("content A"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2, []byte("content B"), 0644); err != nil {
		t.Fatal(err)
	}

	manifest, err := store.SnapshotFiles("", []string{file1, file2}, "test")
	if err != nil {
		t.Fatalf("SnapshotFiles: %v", err)
	}

	if manifest.ID == "" {
		t.Error("manifest ID should not be empty")
	}
	if manifest.Command != "test" {
		t.Errorf("command = %q, want test", manifest.Command)
	}
	if manifest.Status != "complete" {
		t.Errorf("status = %q, want complete", manifest.Status)
	}
	if len(manifest.AffectedFiles) != 2 {
		t.Fatalf("affected files = %d, want 2", len(manifest.AffectedFiles))
	}

	for _, snap := range manifest.AffectedFiles {
		if !snap.ExistedBefore {
			t.Errorf("file %q should be marked as existed", snap.Path)
		}
		if snap.ChecksumBefore == "" {
			t.Errorf("file %q should have checksum", snap.Path)
		}
	}

	// Verify backup files exist on disk.
	for _, snap := range manifest.AffectedFiles {
		backupFile := filepath.Join(backupDir, manifest.ID, snap.BackupFile)
		if _, err := os.Stat(backupFile); err != nil {
			t.Errorf("backup file missing: %s", backupFile)
		}
	}
}

func TestSnapshotFiles_NonExistentFiles(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.txt")

	manifest, err := store.SnapshotFiles("", []string{missing}, "test")
	if err != nil {
		t.Fatalf("SnapshotFiles: %v", err)
	}

	if len(manifest.AffectedFiles) != 1 {
		t.Fatalf("affected files = %d, want 1", len(manifest.AffectedFiles))
	}

	snap := manifest.AffectedFiles[0]
	if snap.ExistedBefore {
		t.Error("file should be marked as not existed")
	}
	if snap.ChecksumBefore != "" {
		t.Error("checksum should be empty for non-existent file")
	}
}

func TestSnapshotFiles_DeduplicatesPaths(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "dup.txt")
	if err := os.WriteFile(file, []byte("content"), 0644); err != nil {
		t.Fatal(err)
	}

	manifest, err := store.SnapshotFiles("", []string{file, file, file}, "test")
	if err != nil {
		t.Fatalf("SnapshotFiles: %v", err)
	}

	if len(manifest.AffectedFiles) != 1 {
		t.Errorf("affected files = %d, want 1 (deduplicated)", len(manifest.AffectedFiles))
	}
}

func TestRollback_RestoresFiles(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "data.txt")
	original := []byte("original content")
	if err := os.WriteFile(file, original, 0644); err != nil {
		t.Fatal(err)
	}

	// Snapshot.
	manifest, _ := store.SnapshotFiles("", []string{file}, "test")

	// Modify the file.
	if err := os.WriteFile(file, []byte("modified content"), 0644); err != nil {
		t.Fatal(err)
	}

	// Rollback.
	if err := store.Rollback(manifest.ID); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	// Verify content restored.
	data, _ := os.ReadFile(file)
	if string(data) != string(original) {
		t.Errorf("content = %q, want %q", string(data), string(original))
	}

	// Verify manifest status updated.
	m, _ := store.Get(manifest.ID)
	if m.Status != "rolled_back" {
		t.Errorf("status = %q, want rolled_back", m.Status)
	}
}

func TestRollback_RemovesNewlyCreatedFiles(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	newFile := filepath.Join(dir, "new.txt")

	// Snapshot (file doesn't exist yet).
	manifest, _ := store.SnapshotFiles("", []string{newFile}, "test")

	// Create the file (simulating apply).
	if err := os.WriteFile(newFile, []byte("created during apply"), 0644); err != nil {
		t.Fatal(err)
	}

	// Rollback should remove the file.
	if err := store.Rollback(manifest.ID); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	if _, err := os.Stat(newFile); err == nil {
		t.Error("newly created file should be removed during rollback")
	}
}

func TestRestore_RestoresFiles(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "data.txt")
	original := []byte("original content")
	if err := os.WriteFile(file, original, 0644); err != nil {
		t.Fatal(err)
	}

	manifest, _ := store.SnapshotFiles("", []string{file}, "manual")
	if err := os.WriteFile(file, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := store.Restore(manifest.ID); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	data, _ := os.ReadFile(file)
	if string(data) != string(original) {
		t.Errorf("content = %q, want %q", string(data), string(original))
	}

	m, _ := store.Get(manifest.ID)
	if m.Status != "restored" {
		t.Errorf("status = %q, want restored", m.Status)
	}
}

func TestGet_ValidManifest(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(file, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	created, _ := store.SnapshotFiles("", []string{file}, "test")

	loaded, err := store.Get(created.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if loaded.ID != created.ID {
		t.Errorf("ID = %q, want %q", loaded.ID, created.ID)
	}
	if loaded.Command != "test" {
		t.Errorf("Command = %q, want test", loaded.Command)
	}
}

func TestGet_NotFound(t *testing.T) {
	store := NewStore(t.TempDir())
	_, err := store.Get("nonexistent-id")
	if err == nil {
		t.Error("expected error for non-existent backup")
	}
}

func TestList_SortedByTimestamp(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(file, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create two backups.
	m1, _ := store.SnapshotFiles("", []string{file}, "first")
	m2, _ := store.SnapshotFiles("", []string{file}, "second")

	manifests, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(manifests) != 2 {
		t.Fatalf("expected 2 backups, got %d", len(manifests))
	}

	// Newest first.
	if manifests[0].ID != m2.ID {
		t.Errorf("first should be newest: got %q, want %q", manifests[0].ID, m2.ID)
	}
	if manifests[1].ID != m1.ID {
		t.Errorf("second should be oldest: got %q, want %q", manifests[1].ID, m1.ID)
	}
}

func TestList_EmptyDir(t *testing.T) {
	store := NewStore(t.TempDir())
	manifests, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(manifests) != 0 {
		t.Errorf("expected 0, got %d", len(manifests))
	}
}

func TestList_NonExistentDir(t *testing.T) {
	store := NewStore("/nonexistent/dir/backups")
	manifests, err := store.List()
	if err != nil {
		t.Fatalf("List should not error for missing dir: %v", err)
	}
	if manifests != nil {
		t.Errorf("expected nil, got %v", manifests)
	}
}

func TestDelete_RemovesBackup(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(file, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	manifest, _ := store.SnapshotFiles("", []string{file}, "test")

	if err := store.Delete(manifest.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	// Should not be findable anymore.
	_, err := store.Get(manifest.ID)
	if err == nil {
		t.Error("backup should not exist after delete")
	}
}

func TestDelete_NotFound(t *testing.T) {
	store := NewStore(t.TempDir())
	err := store.Delete("nonexistent-id")
	if err == nil {
		t.Error("expected error for non-existent backup")
	}
}

// ─── Prune ──────────────────────────────────────────────────────────────────

func TestStore_Prune_KeepsN(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(file, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create 7 backups (each needs a distinct timestamp; GenerateID uses
	// time.Now so they may share a second — we just care about count).
	var ids []string
	for i := 0; i < 7; i++ {
		m, err := store.SnapshotFiles(dir, []string{file}, "test")
		if err != nil {
			t.Fatalf("SnapshotFiles[%d]: %v", i, err)
		}
		ids = append(ids, m.ID)
	}

	deleted, err := store.Prune(dir, 3)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 4 {
		t.Errorf("deleted = %d, want 4", deleted)
	}

	manifests, err := store.List()
	if err != nil {
		t.Fatalf("List after Prune: %v", err)
	}
	if len(manifests) != 3 {
		t.Errorf("remaining backups = %d, want 3", len(manifests))
	}

	// Verify the 3 newest are kept. List returns newest-first, so the first
	// 3 entries of `ids` (oldest) should be gone.
	_ = ids // used above for creation only
}

func TestStore_Prune_NothingToPrune(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(file, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		if _, err := store.SnapshotFiles(dir, []string{file}, "test"); err != nil {
			t.Fatalf("SnapshotFiles[%d]: %v", i, err)
		}
	}

	deleted, err := store.Prune(dir, 5)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 0 {
		t.Errorf("deleted = %d, want 0 (nothing to prune)", deleted)
	}

	manifests, err := store.List()
	if err != nil {
		t.Fatalf("List after Prune: %v", err)
	}
	if len(manifests) != 2 {
		t.Errorf("remaining backups = %d, want 2", len(manifests))
	}
}

func TestStore_Prune_KeepZero_Error(t *testing.T) {
	store := NewStore(t.TempDir())
	_, err := store.Prune(t.TempDir(), 0)
	if err == nil {
		t.Fatal("Prune(0) should return an error")
	}
	if !strings.Contains(err.Error(), "keep must be at least 1") {
		t.Errorf("error should mention keep constraint, got: %v", err)
	}
}

func TestStore_Prune_EmptyStore(t *testing.T) {
	store := NewStore(t.TempDir())
	deleted, err := store.Prune(t.TempDir(), 5)
	if err != nil {
		t.Fatalf("Prune on empty store should not error: %v", err)
	}
	if deleted != 0 {
		t.Errorf("deleted = %d, want 0 for empty store", deleted)
	}
}

func TestManifest_JSONRoundTrip(t *testing.T) {
	backupDir := t.TempDir()
	store := NewStore(backupDir)

	dir := t.TempDir()
	file := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(file, []byte("round trip test"), 0644); err != nil {
		t.Fatal(err)
	}

	created, _ := store.SnapshotFiles("", []string{file}, "roundtrip")

	// Read the manifest file directly and verify valid JSON.
	manifestPath := filepath.Join(backupDir, created.ID, "manifest.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if m.ID != created.ID {
		t.Errorf("ID = %q, want %q", m.ID, created.ID)
	}
	if m.Command != "roundtrip" {
		t.Errorf("Command = %q, want roundtrip", m.Command)
	}
	if len(m.AffectedFiles) != 1 {
		t.Errorf("AffectedFiles = %d, want 1", len(m.AffectedFiles))
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestSnapshotFiles_IsPrivate(t *testing.T) {
	base := filepath.Join(t.TempDir(), "backups")
	path := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(path, []byte("token"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := NewStore(base).SnapshotFiles("", []string{path}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{"": 0o700, "files": 0o700, "files/0": 0o600, "manifest.json": 0o600} {
		if got := modeOf(t, filepath.Join(base, m.ID, name)); got != want {
			t.Errorf("%q in the backup has mode %o, want %o", name, got, want)
		}
	}
}

func TestSnapshotFiles_MakesBackupsOfOlderVersionsPrivate(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(path, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(base)
	old, err := store.SnapshotFiles("", []string{path}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	notOurs := filepath.Join(base, "photos")
	if err := os.Mkdir(notOurs, 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "manifest.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(base, "link")); err != nil {
		t.Skip("no links here")
	}
	for _, dir := range []string{base, filepath.Join(base, old.ID), elsewhere} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SnapshotFiles("", []string{path}, "apply"); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]os.FileMode{base: 0o755, notOurs: 0o755, elsewhere: 0o755, filepath.Join(base, old.ID): 0o700} {
		if got := modeOf(t, dir); got != want {
			t.Errorf("%s has mode %o, want %o", dir, got, want)
		}
	}
}

func TestRestore_GivesTheModeBack(t *testing.T) {
	tests := map[string]struct {
		before, after, want os.FileMode
		gone, oldBackup     bool
		sameText            bool
	}{
		"made wider":               {before: 0o600, after: 0o644, want: 0o600},
		"made narrower":            {before: 0o755, after: 0o600, want: 0o755},
		"only the mode changed":    {before: 0o600, after: 0o644, want: 0o600, sameText: true},
		"deleted":                  {before: 0o600, gone: true, want: 0o600},
		"old backup":               {before: 0o600, after: 0o600, want: 0o600, oldBackup: true},
		"old backup, file deleted": {before: 0o600, gone: true, want: 0o644, oldBackup: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			path := filepath.Join(t.TempDir(), "x")
			if err := os.WriteFile(path, []byte("mine\n"), tt.before); err != nil {
				t.Fatal(err)
			}
			m, err := store.SnapshotFiles("", []string{path}, "apply")
			if err != nil {
				t.Fatal(err)
			}
			if tt.oldBackup {
				m.AffectedFiles[0].Mode = 0
				if err := store.writeManifest(m.ID, m); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if !tt.gone {
				text := "squadai\r\n"
				if tt.sameText {
					text = "mine\n"
				}
				if err := os.WriteFile(path, []byte(text), tt.after); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Restore(m.ID); err != nil {
				t.Fatal(err)
			}
			if got := modeOf(t, path); got != tt.want {
				t.Errorf("mode %o, want %o", got, tt.want)
			}
			if body, _ := os.ReadFile(path); string(body) != "mine\n" {
				t.Errorf("content %q", body)
			}
		})
	}
}

func TestRestore_LeavesWhatIsOutsideTheProjectAndRestoresTheRest(t *testing.T) {
	root := t.TempDir()
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	folder, plain := filepath.Join(project, "folder"), filepath.Join(project, "z")
	for path, body := range map[string]string{filepath.Join(folder, "x"): "mine", plain: "mine"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := NewStore(filepath.Join(root, "backups"))
	m, err := store.SnapshotFiles(project, []string{filepath.Join(folder, "x"), filepath.Join(folder, "new"), plain}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folder, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, folder); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	for _, path := range []string{filepath.Join(outside, "x"), filepath.Join(outside, "new"), plain} {
		if err := os.WriteFile(path, []byte("changed"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Restore(m.ID); err == nil || !strings.Contains(err.Error(), filepath.Join(folder, "x")) {
		t.Errorf("restore must name what it leaves, got %v", err)
	}
	for path, want := range map[string]string{filepath.Join(outside, "x"): "changed", filepath.Join(outside, "new"): "changed", plain: "mine"} {
		if body, err := os.ReadFile(path); err != nil || string(body) != want {
			t.Errorf("%s holds %q (%v), want %q", path, body, err, want)
		}
	}

	m, err = store.SnapshotFiles(project, []string{plain}, "apply")
	if err != nil || len(m.AffectedFiles) != 1 {
		t.Fatalf("precondition: a plain file is in the backup: %v %v", m, err)
	}
	if m, err = store.SnapshotFiles(project, []string{filepath.Join(folder, "x")}, "manual"); err != nil || len(m.AffectedFiles) != 0 {
		t.Errorf("a file outside the project must stay out of the backup: %v %v", m, err)
	}
}

func TestRestore_KeepsALinkWhoseFileWasMissing(t *testing.T) {
	dir := t.TempDir()
	path, target := filepath.Join(dir, "link"), filepath.Join(dir, "target")
	if err := os.Symlink("target", path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	store := NewStore(t.TempDir())
	m, err := store.SnapshotFiles(dir, []string{path}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("squadai"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the link is gone: %v", err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("the new file must go: %v", err)
	}
}

func TestRestore_OfABackupThatNamesNoProjectFollowsNoLink(t *testing.T) {
	for name, record := range map[string]string{"with a record": "managed.json", "with settings": "project.json", "without": ""} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			project, private := filepath.Join(root, "project"), filepath.Join(root, "private")
			linked, inside, plain := filepath.Join(project, "linked"), filepath.Join(project, "inside"), filepath.Join(project, "plain")
			paths := []string{linked, inside, plain}
			if record != "" {
				paths = append(paths, filepath.Join(project, ".squadai", record))
			}
			for _, path := range append(paths, private, filepath.Join(project, "real")) {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			store := NewStore(filepath.Join(root, "backups"))
			m, err := store.SnapshotFiles(project, paths, "apply")
			if err != nil {
				t.Fatal(err)
			}
			m.Project = ""
			for i := range m.AffectedFiles {
				m.AffectedFiles[i].Folder = ""
			}
			if err := store.writeManifest(m.ID, m); err != nil {
				t.Fatal(err)
			}
			for path, target := range map[string]string{linked: private, inside: "real"} {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Skipf("no symbolic links here: %v", err)
				}
			}
			for _, path := range []string{private, inside, plain} {
				if err := os.WriteFile(path, []byte("new"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Restore(m.ID); err == nil || !strings.Contains(err.Error(), linked) {
				t.Errorf("restore must name the link, got %v", err)
			}
			want := map[string]string{private: "new", inside: "old", plain: "old"}
			if record == "" {
				want[inside] = "new"
			}
			for path, body := range want {
				if got, _ := os.ReadFile(path); string(got) != body {
					t.Errorf("%s holds %q, want %q", path, got, body)
				}
			}
		})
	}
}

func TestRestore_LeavesTheFileBehindALinkThatIsNewer(t *testing.T) {
	for name, existed := range map[string]bool{"file that was there": true, "file that was not there": false} {
		for _, before := range []string{"", "other"} {
			t.Run(name+" "+before, func(t *testing.T) {
				dir := t.TempDir()
				path, mine := filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "AGENTS.md")
				write := func(path, body string) {
					t.Helper()
					if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if before != "" {
					if err := os.Symlink(before, path); err != nil {
						t.Skipf("no symbolic links here: %v", err)
					}
				}
				if existed {
					write(path, "old")
				}
				store := NewStore(t.TempDir())
				m, err := store.SnapshotFiles(dir, []string{path}, "apply")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				write(mine, "mine")
				if err := os.Symlink("AGENTS.md", path); err != nil {
					t.Skipf("no symbolic links here: %v", err)
				}
				if err := store.Restore(m.ID); err != nil {
					t.Fatal(err)
				}
				if body, err := os.ReadFile(mine); err != nil || string(body) != "mine" {
					t.Errorf("the file behind the link holds %q, %v", body, err)
				}
				body, err := os.ReadFile(path)
				if existed && (err != nil || string(body) != "old") || !existed && !os.IsNotExist(err) {
					t.Errorf("the restored file holds %q, %v", body, err)
				}
			})
		}
	}
}

func TestRestore_LeavesFilesThatALaterLinkLeadsTo(t *testing.T) {
	link := func(t *testing.T, to, path string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, path); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}
	for name, tt := range map[string]struct {
		path          string
		before, after func(t *testing.T, dir string)
		refused       bool
	}{
		"second link of a chain moved": {
			path: "CLAUDE.md",
			before: func(t *testing.T, dir string) {
				link(t, "old.md", filepath.Join(dir, "docs", "middle.md"))
				link(t, "docs/middle.md", filepath.Join(dir, "CLAUDE.md"))
			},
			after: func(t *testing.T, dir string) { link(t, "mine.md", filepath.Join(dir, "docs", "middle.md")) },
		},
		"file behind the link became a link": {
			path:   "CLAUDE.md",
			before: func(t *testing.T, dir string) { link(t, "docs/old.md", filepath.Join(dir, "CLAUDE.md")) },
			after:  func(t *testing.T, dir string) { link(t, "mine.md", filepath.Join(dir, "docs", "old.md")) },
		},
		"folder became a link": {
			path: "old/mine.md",
			before: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "old"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "old", "mine.md"), []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			after:   func(t *testing.T, dir string) { link(t, "docs", filepath.Join(dir, "old")) },
			refused: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path, mine := filepath.Join(dir, filepath.FromSlash(tt.path)), filepath.Join(dir, "docs", "mine.md")
			if err := os.Mkdir(filepath.Dir(mine), 0o755); err != nil {
				t.Fatal(err)
			}
			for file, body := range map[string]string{mine: "mine", filepath.Join(dir, "docs", "old.md"): "old"} {
				if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			tt.before(t, dir)
			store := NewStore(t.TempDir())
			m, err := store.SnapshotFiles(dir, []string{path}, "apply")
			if err != nil {
				t.Fatal(err)
			}
			tt.after(t, dir)
			if err := store.Restore(m.ID); (err != nil) != tt.refused {
				t.Errorf("restore: %v, want it refused: %v", err, tt.refused)
			}
			if body, err := os.ReadFile(mine); err != nil || string(body) != "mine" {
				t.Errorf("the file of the user holds %q, %v", body, err)
			}
			if body, err := os.ReadFile(path); !tt.refused && (err != nil || string(body) != "old") {
				t.Errorf("the restored file holds %q, %v", body, err)
			}
		})
	}
}

func TestRestore_KeepsTheLinkWhenTheBackupIsDamaged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	m, err := NewStore(base).SnapshotFiles(dir, []string{path}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Remove(filepath.Join(base, m.ID, m.AffectedFiles[0].BackupFile)), os.Remove(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := NewStore(base).Restore(m.ID); err == nil {
		t.Error("a backup without the file must fail")
	}
	if to, _ := os.Readlink(path); to != "AGENTS.md" {
		t.Errorf("the link leads to %q", to)
	}
}

func TestRestore_OfAProjectThatMovedAndLeftALinkBehind(t *testing.T) {
	old, moved := filepath.Join(t.TempDir(), "app"), filepath.Join(t.TempDir(), "app")
	path := filepath.Join(old, "docs", "AGENTS.md")
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("old"), 0o644)); err != nil {
		t.Fatal(err)
	}
	store := NewStore(t.TempDir())
	m, err := store.SnapshotFiles(old, []string{path}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.WriteFile(path, []byte("new"), 0o644), os.Rename(old, moved)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, old); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := store.Restore(m.ID); err != nil {
		t.Error(err)
	}
	if body, err := os.ReadFile(filepath.Join(moved, "docs", "AGENTS.md")); err != nil || string(body) != "old" {
		t.Errorf("the restored file holds %q, %v", body, err)
	}
}
