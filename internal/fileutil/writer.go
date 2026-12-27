package fileutil

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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

var lineEnding = regexp.MustCompile("\r*\n")

// PlainText returns s with plain line endings. It counts every carriage return
// before a newline as part of the line ending, as git leaves none of them.
func PlainText(s string) string {
	if !strings.Contains(s, "\r\n") {
		return s
	}
	return lineEnding.ReplaceAllString(s, "\n")
}

// PlainSource is PlainText for a text that SquadAI writes a newline after. A
// carriage return at its end would become part of that line ending.
func PlainSource(s string) string { return strings.TrimRight(PlainText(s), "\r") }

// ReadText is os.ReadFile for text that is compared or merged with SquadAI's. It
// returns PlainText, for which WriteAtomic puts back the line endings of the file.
// Git checks files out with Windows line endings under core.autocrlf.
func ReadText(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	return []byte(PlainText(string(data))), err
}

type textLine struct{ text, ending string }

func linesOf(data string) []textLine {
	var lines []textLine
	for line := range strings.Lines(data) {
		text := line
		if at := lineEnding.FindStringIndex(line); at != nil {
			text = line[:at[0]]
		}
		lines = append(lines, textLine{text, line[len(text):]})
	}
	return lines
}

// withLineEndings returns content with the line endings of now. The lines above
// and below what changed keep their own, and so does a line that now has too. Any
// other gets the one that most lines there have.
func withLineEndings(content, now []byte) []byte {
	if !bytes.Contains(now, []byte("\r\n")) {
		return content
	}
	have, want := linesOf(string(now)), linesOf(string(content))
	most, windows := "\n", 0
	for _, line := range have {
		if len(line.ending) > 1 {
			windows++
		}
	}
	if 2*windows > len(have) {
		most = "\r\n"
	}
	keep := func(to *textLine, from textLine) {
		if to.ending != "" && from.ending != "" {
			to.ending = from.ending
		} else if to.ending != "" {
			to.ending = most
		}
	}
	// From the end first: a section of SquadAI ends in a line that no user has.
	last, end := len(have), len(want)
	for last > 0 && end > 0 && have[last-1].text == want[end-1].text {
		last, end = last-1, end-1
		keep(&want[end], have[last])
	}
	first := 0
	for first < min(last, end) && have[first].text == want[first].text {
		keep(&want[first], have[first])
		first++
	}
	others := make(map[string][]textLine)
	for _, line := range have[first:last] {
		others[line.text] = append(others[line.text], line)
	}
	for i := first; i < end; i++ {
		from := textLine{ending: most}
		if same := others[want[i].text]; len(same) > 0 {
			from, others[want[i].text] = same[0], same[1:]
		}
		keep(&want[i], from)
	}
	var out bytes.Buffer
	for _, line := range want {
		out.WriteString(line.text + line.ending)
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
