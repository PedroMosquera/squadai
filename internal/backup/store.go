package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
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
	return s.snapshot(projectDir, paths, command, false)
}

// snapshot also records links that lead into a missing folder when nowhere is set.
func (s *Store) snapshot(projectDir string, paths []string, command string, nowhere bool) (*Manifest, error) {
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
		if link, _ := fileutil.LinkProblem(projectDir, path); link != "" && !(nowhere && fileutil.LeadsNowhere(projectDir, path)) {
			continue
		}
		snap := FileSnapshot{
			Path:       path,
			BackupFile: fmt.Sprintf("files/%d", i),
		}
		if snap.Folder, err = fileutil.Follow(projectDir, filepath.Dir(path)); err == nil && isLink(path) {
			if snap.Target, err = fileutil.Follow(projectDir, path); err == nil {
				snap.Link, err = os.Readlink(path)
			}
		}
		if err != nil {
			os.RemoveAll(backupDir)
			return nil, err
		}

		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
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
	manifest, err := s.Get(id)
	if err != nil {
		return err
	}
	if err := s.restoreFiles(*manifest); err != nil {
		return err
	}
	if err := s.setStatus(id, "rolled_back"); err != nil {
		return err
	}
	_ = s.NoteLeft(id) // best effort, the files are back
	return nil
}

// Restore restores all files of m, which can come from AsOf, and marks its manifest as
// "restored".
func (s *Store) Restore(m Manifest) error {
	if err := s.restoreFiles(m); err != nil {
		return err
	}
	return s.setStatus(m.ID, "restored")
}

func (s *Store) setStatus(id, status string) error {
	manifest, err := s.Get(id)
	if err != nil {
		return err
	}
	manifest.Status = status
	return s.writeManifest(id, manifest)
}

// CopyOf returns the file with the content that f, a file of m, had.
func (s *Store) CopyOf(m Manifest, f FileSnapshot) string {
	return filepath.Join(s.baseDir, m.ID, filepath.FromSlash(f.BackupFile))
}

// SnapshotCurrent backs up the files that Restore of manifest would change, as they
// are now.
func (s *Store) SnapshotCurrent(manifest Manifest, command string) (*Manifest, error) {
	project := manifest.ProjectDir()
	paths := make([]string, 0, len(manifest.AffectedFiles))
	add := func(snap FileSnapshot) {
		if snap.Part || whyLeftAlone(project, snap) == nil {
			paths = append(paths, snap.Path)
		}
	}
	for _, snap := range manifest.AffectedFiles {
		add(snap)
		if current, _ := os.Readlink(snap.Path); snap.Link != "" && current != snap.Link {
			behind := snap.Target
			if !filepath.IsAbs(behind) {
				behind = filepath.Join(project, behind)
			}
			add(FileSnapshot{Path: behind})
		}
	}
	return s.snapshot(project, paths, command, true)
}

// folder returns the folder of the backup with id. An id can come from the command
// line or a manifest, and must not lead anywhere else.
func (s *Store) folder(id string) (string, error) {
	dir := filepath.Join(s.baseDir, id)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\:`) {
		return "", fmt.Errorf("backup %q not found", id)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("backup %q not found", id)
	}
	return dir, nil
}

// Get loads a manifest by ID.
func (s *Store) Get(id string) (*Manifest, error) {
	dir, err := s.folder(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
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
	m.ID = id
	for i := range m.AffectedFiles {
		m.AffectedFiles[i].Part = false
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

// Of returns those of manifests that belong to project, in the same order.
func Of(manifests []Manifest, project string) []Manifest {
	var out []Manifest
	for _, m := range manifests {
		if dir := m.ProjectDir(); dir != "" && project != "" && fileutil.SameFile(dir, project) {
			out = append(out, m)
		}
	}
	return out
}

// Since returns those of ofProject that were made after m, oldest first. ofProject has
// the order of List.
func Since(m Manifest, ofProject []Manifest) []Manifest {
	var later []Manifest
	for _, b := range slices.Backward(ofProject) {
		if b.ID != m.ID && !b.Timestamp.Before(m.Timestamp) {
			later = append(later, b)
		}
	}
	return later
}

// AsOf returns m with every file that brings the project back to the moment of m: what
// m has, and what only the later backups of the project have, each from the oldest one.
// A run backs up a file before it changes it, so that is how the file was until then.
// Only m itself can name files outside the project that are not Codex's.
func (s *Store) AsOf(m Manifest, later []Manifest) Manifest {
	project, runs := m.ProjectDir(), append([]Manifest{m}, later...)
	var files []FileSnapshot
	listed, oldest := map[string]bool{}, map[string]FileSnapshot{}
	_, _, shared := sharedPaths(project)
	for i, b := range runs {
		runs[i].AffectedFiles = slices.Clone(b.AffectedFiles)
		for j, snap := range b.AffectedFiles {
			runs[i].AffectedFiles[j].Path = nameNow(snap.Path, b.ProjectDir(), project, shared)
		}
	}
	for _, b := range runs {
		for _, snap := range b.AffectedFiles {
			if b.ID != m.ID {
				if snap.ExistedBefore && !filepath.IsLocal(filepath.FromSlash(snap.BackupFile)) {
					continue
				}
				snap.BackupFile = "../" + b.ID + "/" + snap.BackupFile
				if _, in := within(project, snap.Path); !in && !slices.Contains(shared, snap.Path) {
					continue
				}
			}
			file := snap.file(project)
			if first, ok := oldest[file]; ok {
				snap.setContent(first)
			} else {
				oldest[file] = snap
				if listed[snap.Path] && snap.Target != "" {
					// The path is a link since, and SquadAI changed the file behind it.
					if _, in := within(project, file); !in {
						continue
					}
					behind := FileSnapshot{Path: file}
					behind.setContent(snap)
					snap = behind
				}
			}
			if !listed[snap.Path] {
				listed[snap.Path] = true
				files = append(files, snap)
			}
		}
	}
	m.AffectedFiles = s.sharedFiles(project, files, runs)
	return m
}

// nameNow returns the name that path, from a run in dir, has for project and in shared.
// Two runs can call the project or the home folder by different names, such as a link.
func nameNow(path, dir, project string, shared []string) string {
	for _, p := range shared {
		if filepath.Base(p) == filepath.Base(path) && fileutil.SameFile(filepath.Dir(p), filepath.Dir(path)) {
			return p
		}
	}
	if rel, in := within(dir, path); in {
		return filepath.Join(project, rel)
	}
	return path
}

func within(dir, path string) (rel string, in bool) {
	rel, err := filepath.Rel(dir, path)
	return rel, err == nil && filepath.IsLocal(rel)
}

// Unreadable returns the ids of the backups made after m whose manifest cannot be read.
// They can be of any project. A backup without a project does not look at later ones.
func (s *Store) Unreadable(m Manifest) (ids []string) {
	if m.ProjectDir() == "" {
		return nil
	}
	entries, _ := os.ReadDir(s.baseDir)
	for _, entry := range entries {
		stamp, _, _ := strings.Cut(entry.Name(), "-")
		made, err := time.Parse(idTime, stamp)
		if err != nil || made.Before(m.Timestamp.Truncate(time.Second)) {
			continue
		}
		if _, err := s.Get(entry.Name()); err != nil {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

// Prune removes all but the most recent `keep` backups of project.
// Returns the number of deleted backups.
// Returns an error if keep < 1.
func (s *Store) Prune(project string, keep int) (int, error) {
	if keep < 1 {
		return 0, fmt.Errorf("keep must be at least 1, got %d", keep)
	}
	manifests, err := s.List()
	if err != nil {
		return 0, err
	}
	manifests = Of(manifests, project)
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
	dir, err := s.folder(id)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// restoreFiles is the shared implementation for Rollback and Restore.
// It restores all files of manifest to their original locations. A file
// that cannot be restored does not stop the others.
func (s *Store) restoreFiles(manifest Manifest) error {
	dir, project := filepath.Join(s.baseDir, manifest.ID), manifest.ProjectDir()
	var files, links []FileSnapshot
	for _, snap := range manifest.AffectedFiles {
		if snap.Link == "" || snap.Part {
			files = append(files, snap)
		} else {
			links = append(links, snap)
		}
	}
	var failed []error
	restore := func(files []FileSnapshot) {
		for _, snap := range files {
			if err := restoreFile(dir, project, snap); err != nil {
				failed = append(failed, fmt.Errorf("restore %s: %w", snap.Path, err))
			}
		}
	}
	restore(files)
	// A link may lead through another one, which has to be back first.
	for left := -1; left != len(links); {
		left = len(links)
		links = slices.DeleteFunc(links, func(snap FileSnapshot) bool { return restoreLink(dir, project, snap) })
	}
	restore(links)
	return errors.Join(failed...)
}

// whyLeftAlone returns why a restore must not touch the file of snap, or nil.
func whyLeftAlone(project string, snap FileSnapshot) error {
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
	if info, err := os.Lstat(snap.Path); err == nil && info.IsDir() {
		return errors.New("it stays as it is: it is a folder now")
	}
	if isLink(snap.Path) {
		// The folder may come back with the other files of the backup.
		if _, err := fileutil.Target(project, snap.Path); err != nil && !fileutil.LeadsNowhere(project, snap.Path) {
			return err
		}
		_, err = fileutil.Follow(project, snap.Path)
	}
	return err
}

func restoreFile(backupDir, project string, snap FileSnapshot) error {
	if snap.Part {
		return restorePart(project, snap)
	}
	if err := whyLeftAlone(project, snap); err != nil {
		return err
	}
	data, err := content(backupDir, snap)
	if err != nil {
		return err
	}
	if isLink(snap.Path) {
		target, err := fileutil.Follow(project, snap.Path)
		if err != nil {
			return err
		}
		// The file that the link leads to now is not the one in the backup.
		if target != snap.Target {
			if err := os.Remove(snap.Path); err != nil {
				return err
			}
		}
	}
	return restoreContent(project, snap.Path, snap, data)
}

func content(backupDir string, snap FileSnapshot) ([]byte, error) {
	if !snap.ExistedBefore {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(backupDir, snap.BackupFile))
	if err != nil {
		return nil, fmt.Errorf("read backup: %w", err)
	}
	return data, nil
}

// restoreContent brings back what was at path, or that nothing was there.
func restoreContent(project, path string, snap FileSnapshot, data []byte) error {
	if !snap.ExistedBefore {
		return fileutil.Remove(project, path)
	}
	mode := snap.Mode
	if mode == 0 {
		mode = 0o644
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
	}
	return fileutil.RestoreFile(project, path, data, mode)
}

// restoreLink brings back the link of snap and the file behind it. It reports
// false, with the file at the path of snap untouched, when it cannot, for example
// because the link would lead to another file now.
func restoreLink(backupDir, project string, snap FileSnapshot) bool {
	data, err := content(backupDir, snap)
	if err != nil || whyLeftAlone(project, snap) != nil {
		return false
	}
	id, err := GenerateID()
	if err != nil || os.MkdirAll(filepath.Dir(snap.Path), 0o755) != nil {
		return false
	}
	link := filepath.Join(filepath.Dir(snap.Path), ".squadai-"+id+".tmp")
	if err := os.Symlink(snap.Link, link); err != nil {
		return false
	}
	defer os.Remove(link)
	if target, err := fileutil.Follow(project, link); err != nil || target != snap.Target {
		return false
	}
	return restoreContent(project, link, snap, data) == nil && os.Rename(link, snap.Path) == nil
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
