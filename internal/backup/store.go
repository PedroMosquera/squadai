package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// Store manages backup manifests and file snapshots on disk.
//
// Storage layout:
//
//	<baseDir>/<id>/manifest.json
//	<baseDir>/<id>/files/0
//	<baseDir>/<id>/files/1
//	...
type Store struct {
	baseDir string
}

// NewStore creates a Store rooted at the given directory.
func NewStore(baseDir string) *Store {
	return &Store{baseDir: baseDir}
}

// SnapshotFiles creates a backup by copying the given file paths.
// Files that don't exist are recorded as non-existent (for rollback
// to know they should be removed). Duplicate paths are deduplicated. Files that
// a link forbids to change in projectDir are left out.
func (s *Store) SnapshotFiles(projectDir string, paths []string, command string) (*Manifest, error) {
	// Deduplicate paths while preserving order.
	seen := make(map[string]bool)
	unique := make([]string, 0, len(paths))
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			unique = append(unique, p)
		}
	}

	id, err := GenerateID()
	if err != nil {
		return nil, fmt.Errorf("generate backup id: %w", err)
	}
	backupDir := filepath.Join(s.baseDir, id)
	filesDir := filepath.Join(backupDir, "files")

	if err := os.MkdirAll(filesDir, 0700); err != nil {
		return nil, fmt.Errorf("create backup dir: %w", err)
	}

	s.closeOldBackups()

	manifest := &Manifest{
		ID:            id,
		Timestamp:     time.Now().UTC(),
		Command:       command,
		Project:       projectDir,
		AffectedFiles: make([]FileSnapshot, 0, len(unique)),
		Status:        "complete",
	}

	for i, path := range unique {
		if link, _ := fileutil.LinkProblem(projectDir, path); link != "" {
			continue
		}
		snap := FileSnapshot{
			Path:       path,
			BackupFile: fmt.Sprintf("files/%d", i),
		}
		if snap.Folder, err = fileutil.Follow(projectDir, filepath.Dir(path)); err == nil && isLink(path) {
			snap.Target, err = fileutil.Follow(projectDir, path)
		}
		if err != nil {
			os.RemoveAll(backupDir)
			return nil, err
		}

		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				snap.ExistedBefore = false
				manifest.AffectedFiles = append(manifest.AffectedFiles, snap)
				continue
			}
			// Clean up on failure.
			os.RemoveAll(backupDir)
			return nil, fmt.Errorf("read %s: %w", path, err)
		}

		info, err := os.Stat(path)
		if err != nil {
			os.RemoveAll(backupDir)
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
		snap.ExistedBefore = true
		snap.ChecksumBefore = Checksum(data)
		snap.Mode = info.Mode().Perm()

		dest := filepath.Join(backupDir, snap.BackupFile)
		if _, err := fileutil.WriteAtomic("", dest, data, 0600); err != nil {
			os.RemoveAll(backupDir)
			return nil, fmt.Errorf("backup %s: %w", path, err)
		}

		manifest.AffectedFiles = append(manifest.AffectedFiles, snap)
	}

	if err := s.writeManifest(id, manifest); err != nil {
		os.RemoveAll(backupDir)
		return nil, err
	}

	return manifest, nil
}

// closeOldBackups keeps other users of the machine out of the backups of versions up
// to 0.11, which let everybody read them.
func (s *Store) closeOldBackups() {
	entries, _ := os.ReadDir(s.baseDir)
	for _, entry := range entries {
		dir := filepath.Join(s.baseDir, entry.Name())
		if info, err := entry.Info(); err != nil || !info.IsDir() || info.Mode().Perm()&0o077 == 0 {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
			_ = os.Chmod(dir, 0o700)
		}
	}
}

// Rollback restores all files from a backup and marks the manifest as "rolled_back".
func (s *Store) Rollback(id string) error {
	manifest, err := s.restoreFiles(id)
	if err != nil {
		return err
	}
	manifest.Status = "rolled_back"
	return s.writeManifest(id, manifest)
}

// Restore restores all files from a backup and marks the manifest as "restored".
func (s *Store) Restore(id string) error {
	manifest, err := s.restoreFiles(id)
	if err != nil {
		return err
	}
	manifest.Status = "restored"
	return s.writeManifest(id, manifest)
}

// Get loads a manifest by ID.
func (s *Store) Get(id string) (*Manifest, error) {
	path := filepath.Join(s.baseDir, id, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("backup %q not found", id)
		}
		return nil, fmt.Errorf("read manifest: %w", err)
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	return &m, nil
}

// List returns all manifests sorted by timestamp (newest first).
func (s *Store) List() ([]Manifest, error) {
	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read backup dir: %w", err)
	}

	var manifests []Manifest
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		m, err := s.Get(entry.Name())
		if err != nil {
			continue // skip corrupt entries
		}
		manifests = append(manifests, *m)
	}

	sort.Slice(manifests, func(i, j int) bool {
		return manifests[i].Timestamp.After(manifests[j].Timestamp)
	})

	return manifests, nil
}

// Prune removes all but the most recent `keep` backups.
// Returns the number of deleted backups.
// Returns an error if keep < 1.
func (s *Store) Prune(keep int) (int, error) {
	if keep < 1 {
		return 0, fmt.Errorf("keep must be at least 1, got %d", keep)
	}
	manifests, err := s.List()
	if err != nil {
		return 0, err
	}
	if len(manifests) <= keep {
		return 0, nil
	}
	deleted := 0
	for _, m := range manifests[keep:] {
		if err := s.Delete(m.ID); err != nil {
			return deleted, fmt.Errorf("failed to delete backup %s: %w", m.ID, err)
		}
		deleted++
	}
	return deleted, nil
}

// Delete removes a backup and all its files.
func (s *Store) Delete(id string) error {
	dir := filepath.Join(s.baseDir, id)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return fmt.Errorf("backup %q not found", id)
	}
	return os.RemoveAll(dir)
}

// restoreFiles is the shared implementation for Rollback and Restore.
// It restores all files from the backup to their original locations. A file
// that cannot be restored does not stop the others.
func (s *Store) restoreFiles(id string) (*Manifest, error) {
	manifest, err := s.Get(id)
	if err != nil {
		return nil, err
	}
	project := manifest.project()
	var failed []error
	for _, snap := range manifest.AffectedFiles {
		if err := restoreFile(filepath.Join(s.baseDir, id), project, snap); err != nil {
			failed = append(failed, fmt.Errorf("restore %s: %w", snap.Path, err))
		}
	}
	return manifest, errors.Join(failed...)
}

func restoreFile(backupDir, project string, snap FileSnapshot) error {
	if project == "" {
		if link := fileutil.AnyLink(snap.Path); link != "" {
			return fmt.Errorf("%s stays as it is: it is a link, and this backup does not say which project it is from", link)
		}
	}
	folder, err := fileutil.Follow(project, filepath.Dir(snap.Path))
	if err != nil {
		return err
	}
	if snap.Folder != "" && folder != snap.Folder {
		return fmt.Errorf("it stays as it is: its folder is %s now and was %s when the backup was made", folder, snap.Folder)
	}
	var data []byte
	if snap.ExistedBefore {
		if data, err = os.ReadFile(filepath.Join(backupDir, snap.BackupFile)); err != nil {
			return fmt.Errorf("read backup: %w", err)
		}
	}
	if isLink(snap.Path) {
		if _, err := fileutil.Target(project, snap.Path); err != nil {
			return err
		}
		target, err := fileutil.Follow(project, snap.Path)
		if err != nil {
			return err
		}
		// The file behind a newer link is not the one in the backup.
		if target != snap.Target {
			if err := os.Remove(snap.Path); err != nil {
				return err
			}
		}
	}
	if !snap.ExistedBefore {
		return fileutil.Remove(project, snap.Path)
	}
	mode := snap.Mode
	if mode == 0 {
		mode = 0o644
		if info, err := os.Stat(snap.Path); err == nil {
			mode = info.Mode().Perm()
		}
	}
	return fileutil.RestoreFile(project, snap.Path, data, mode)
}

func isLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// writeManifest persists a manifest to disk.
func (s *Store) writeManifest(id string, m *Manifest) error {
	path := filepath.Join(s.baseDir, id, "manifest.json")
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	if _, err := fileutil.WriteAtomic("", path, append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}
