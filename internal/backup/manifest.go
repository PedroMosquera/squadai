package backup

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// Manifest records a backup snapshot for rollback/restore.
type Manifest struct {
	ID            string         `json:"id"`
	Timestamp     time.Time      `json:"timestamp"`
	Command       string         `json:"command"`
	Project       string         `json:"project,omitempty"` // empty in backups of older versions
	AffectedFiles []FileSnapshot `json:"affected_files"`
	Status        string         `json:"status"` // "complete", "rolled_back", "restored"
}

// FileSnapshot records one file's state before mutation.
type FileSnapshot struct {
	Path           string `json:"path"`
	ChecksumBefore string `json:"checksum_before,omitempty"` // SHA-256 hex; empty if file didn't exist
	ExistedBefore  bool   `json:"existed_before"`
	BackupFile     string `json:"backup_file"` // relative path within backup dir (e.g., "files/0")
	// Mode is 0 when unknown, as in backups of older versions.
	Mode os.FileMode `json:"mode,omitempty"`
	// Folder is where the folder of Path was, links followed, and Target where Path
	// led when it was a link. Backups of older versions have neither.
	Folder string `json:"folder,omitempty"`
	Target string `json:"target,omitempty"`
	// Link is what Path said when it was a link. Versions up to 0.11.1 ignore it.
	Link string `json:"link,omitempty"`
	// Left says what the run left at Path, for a file that all projects share: a
	// checksum or noFile. It is empty when that is unknown.
	Left string `json:"left,omitempty"`

	// Part says that a restore changes only what the project has in the file. AsOf
	// decides that, and no manifest does.
	Part bool `json:"part,omitempty"`
	// Because says why a file that all projects share goes back in part, or as a whole
	// although others changed it.
	Because string `json:"-"`
	// Plan is what happens to Codex's config when it has Part.
	Plan  *codexconfig.Plan `json:"-"`
	mayGo bool
}

// file returns where the content of snap was, links followed.
func (snap FileSnapshot) file(project string) string {
	path := snap.Target
	if path == "" {
		folder := snap.Folder
		if folder == "" {
			folder = filepath.Dir(snap.Path)
			if now, err := fileutil.Follow(project, folder); err == nil {
				folder = now
			}
		}
		path = filepath.Join(folder, filepath.Base(snap.Path))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(project, path)
	}
	return path
}

func (snap *FileSnapshot) setContent(of FileSnapshot) {
	snap.ExistedBefore, snap.ChecksumBefore, snap.BackupFile, snap.Mode = of.ExistedBefore, of.ChecksumBefore, of.BackupFile, of.Mode
}

// ProjectDir returns the project whose files are in the backup, or "" when nobody can
// tell. Older versions did not name it, but most of their backups hold its settings or
// its record.
func (m *Manifest) ProjectDir() string {
	if m.Project != "" {
		return m.Project
	}
	for _, f := range m.AffectedFiles {
		dir, name := filepath.Split(f.Path)
		dir = filepath.Clean(dir)
		if filepath.Base(dir) == ".squadai" && (name == "managed.json" || name == "project.json") {
			return filepath.Dir(dir)
		}
	}
	return ""
}

const idTime = "20060102T150405Z"

// GenerateID creates a unique backup ID based on timestamp + random suffix.
// Returns an error when crypto/rand fails; callers propagate rather than
// panic so the pipeline can surface a clean failure.
func GenerateID() (string, error) {
	now := time.Now().UTC()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("crypto/rand: %w", err)
	}
	return fmt.Sprintf("%s-%s", now.Format(idTime), hex.EncodeToString(b)), nil
}

// Checksum computes SHA-256 hex digest of the given data.
func Checksum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// ChecksumFile computes SHA-256 hex digest of a file's contents.
func ChecksumFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ResolveBackupDir expands ~ in the backup directory path and returns
// an absolute path. If backupDir is empty, returns the default location.
func ResolveBackupDir(backupDir, homeDir string) string {
	if backupDir == "" {
		return fmt.Sprintf("%s/.squadai/backups", homeDir)
	}
	if strings.HasPrefix(backupDir, "~/") {
		return homeDir + backupDir[1:]
	}
	return backupDir
}
