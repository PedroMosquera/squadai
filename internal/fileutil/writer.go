package fileutil

import (
	"bytes"
	"os"
	"path/filepath"
)

// WriteResult reports what happened during a write.
type WriteResult struct {
	// Changed is true if the file content was modified (or created).
	Changed bool

	// Created is true if the file did not exist before.
	Created bool
}

// WriteAtomic writes content to path atomically using a temp file + rename.
// It creates parent directories as needed. If the file already exists with
// identical content, it is left untouched (idempotent).
//
// An existing file keeps its mode, plus the execute bits of perm, and Windows
// line endings if it has no other. A link stays and the file behind it is
// written, unless Target returns an error.
func WriteAtomic(projectDir, path string, content []byte, perm os.FileMode) (WriteResult, error) {
	path, err := Target(projectDir, path)
	if err != nil {
		return WriteResult{}, err
	}
	if info, err := os.Stat(path); err == nil {
		mode := info.Mode().Perm()
		perm = mode | perm&(mode>>2)&0o111 // whoever can read it can run it
	}
	// A shell cannot run a script with Windows line endings.
	if now, err := os.ReadFile(path); err == nil && hasWindowsLines(now) && !bytes.HasPrefix(content, []byte("#!")) {
		content = bytes.ReplaceAll(plainLines(content), []byte("\n"), []byte("\r\n"))
	}
	return replace(path, content, perm)
}

// RestoreFile is WriteAtomic for a file that gets back an earlier mode, which it
// never has with the present content.
func RestoreFile(projectDir, path string, content []byte, mode os.FileMode) error {
	path, err := Target(projectDir, path)
	if err != nil {
		return err
	}
	res, err := replace(path, content, mode)
	if err != nil || res.Changed {
		return err
	}
	return os.Chmod(path, mode)
}

func replace(path string, content []byte, perm os.FileMode) (WriteResult, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return WriteResult{}, err
	}

	// Check existing content for idempotency.
	existing, readErr := os.ReadFile(path)
	created := os.IsNotExist(readErr)
	if readErr == nil && bytes.Equal(existing, content) {
		return WriteResult{Changed: false, Created: false}, nil
	}

	// Write to temp file in the same directory (ensures same filesystem for rename).
	tmp, err := os.CreateTemp(dir, ".squadai-*.tmp")
	if err != nil {
		return WriteResult{}, err
	}
	tmpName := tmp.Name()

	// Clean up temp file on any failure path.
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return WriteResult{}, err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return WriteResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return WriteResult{}, err
	}

	// Atomic rename.
	if err := os.Rename(tmpName, path); err != nil {
		return WriteResult{}, err
	}
	tmpName = "" // prevent deferred cleanup

	return WriteResult{Changed: true, Created: created}, nil
}

// ReadText is os.ReadFile for text that is compared or merged with SquadAI's:
// when every line ends as on Windows, it returns plain line endings, which
// WriteAtomic turns back. Git checks files out that way with core.autocrlf.
func ReadText(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil && hasWindowsLines(data) {
		data = plainLines(data)
	}
	return data, err
}

func hasWindowsLines(data []byte) bool {
	n := bytes.Count(data, []byte("\n"))
	return n > 0 && n == bytes.Count(data, []byte("\r\n")) && !bytes.Contains(data, []byte("\r\r\n"))
}

func plainLines(data []byte) []byte { return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")) }

// ReadFileOrEmpty is ReadText, returning empty bytes if the file doesn't exist.
func ReadFileOrEmpty(path string) ([]byte, error) {
	data, err := ReadText(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, err
	}
	return data, nil
}
