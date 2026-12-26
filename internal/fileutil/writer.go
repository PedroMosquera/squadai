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
// An existing file keeps its mode, plus the execute bits of perm, and the line
// endings it has. A link stays and the file behind it is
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
	if now, err := os.ReadFile(path); err == nil && !bytes.HasPrefix(content, []byte("#!")) {
		content = withLineEndings(content, now)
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

// ReadText is os.ReadFile for text that is compared or merged with SquadAI's. It
// returns plain line endings, for which WriteAtomic puts back those of the file.
// Git checks files out with Windows line endings under core.autocrlf.
func ReadText(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), err
}

// withLineEndings returns content with the line endings of now: a line that now
// has too keeps its own, and any other gets the one that most lines there have.
func withLineEndings(content, now []byte) []byte {
	if !bytes.Contains(now, []byte("\r\n")) {
		return content
	}
	windows, total := 0, 0
	has := make(map[string][]bool)
	for line := range bytes.Lines(now) {
		text, ended := bytes.CutSuffix(line, []byte("\n"))
		if !ended {
			break
		}
		text, isWindows := bytes.CutSuffix(text, []byte("\r"))
		has[string(text)] = append(has[string(text)], isWindows)
		total++
		if isWindows {
			windows++
		}
	}
	var out bytes.Buffer
	for line := range bytes.Lines(content) {
		text, ended := bytes.CutSuffix(line, []byte("\n"))
		if _, known := has[string(text)]; !known && ended {
			text = bytes.TrimSuffix(text, []byte("\r"))
		}
		out.Write(text)
		if !ended {
			break
		}
		isWindows := 2*windows > total
		if endings := has[string(text)]; len(endings) > 0 {
			isWindows, has[string(text)] = endings[0], endings[1:]
		}
		if isWindows {
			out.WriteByte('\r')
		}
		out.WriteByte('\n')
	}
	return out.Bytes()
}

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
