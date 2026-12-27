package managed

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// RecordContents remembers the given contents by path. SquadAI must have
// written each of these files as a whole. Files outside the project are skipped.
func RecordContents(projectRoot string, contents map[string][]byte) error {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}
	changed := false
	for path, content := range contents {
		file, rel, err := locate(projectRoot, path)
		if err != nil {
			return err
		}
		sum := Digest(content)
		if file != SidecarPath(projectRoot) || doc.Contents[rel] == sum {
			continue
		}
		if doc.Contents == nil {
			doc.Contents = make(map[string]string)
		}
		doc.Contents[rel] = sum
		doc.endKeeping(rel)
		changed = true
	}
	if !changed {
		return nil
	}
	return writeDoc(projectRoot, SidecarPath(projectRoot), doc)
}

// ContentRecord is what the sidecar knows about a file SquadAI writes whole.
type ContentRecord struct {
	// Created reports whether SquadAI created the file.
	Created bool
	// Known reports whether its content is on record. Versions before the
	// record existed left none.
	Known bool
	// Same reports whether the given content is the recorded one.
	Same bool
	// Kept reports whether the user keeps the file as their own. Nothing else is
	// known about it then.
	Kept bool
}

// CompareContent looks up the file at path and compares content with its record.
func CompareContent(projectRoot, path string, content []byte) (ContentRecord, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, rel, err := loadFor(projectRoot, path)
	if err != nil {
		return ContentRecord{}, err
	}
	if _, kept := doc.Kept[rel]; kept || IsOneOf(projectRoot, slices.Collect(maps.Keys(doc.Kept)), path) {
		return ContentRecord{Kept: true}, nil
	}
	sum, known := doc.Contents[rel]
	return ContentRecord{
		Created: slices.Contains(doc.CreatedFiles, rel),
		Known:   known,
		Same:    known && sum == Digest(content),
	}, nil
}

// IsOneOf reports whether path is one of files, which are relative to projectRoot,
// or leads to the same file under another name, as through a linked folder.
func IsOneOf(projectRoot string, files []string, path string) bool {
	if len(files) == 0 {
		return false
	}
	info, err := os.Stat(path)
	return slices.ContainsFunc(files, func(file string) bool {
		known := filepath.Join(projectRoot, file)
		if known == path {
			return true
		}
		other, missing := os.Stat(known)
		return err == nil && missing == nil && os.SameFile(info, other)
	})
}

// Digest identifies the content of a file. It ignores line endings, which git
// may convert on checkout.
func Digest(data []byte) string {
	sum := sha256.Sum256([]byte(fileutil.PlainText(string(data))))
	return hex.EncodeToString(sum[:16])
}

// ListRecordedFiles returns every file inside the project that the sidecar
// has any record of (relative paths), sorted.
func ListRecordedFiles(projectRoot string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return nil, err
	}
	all := slices.Concat(doc.CreatedFiles, slices.Collect(maps.Keys(doc.ManagedFiles)), slices.Collect(maps.Keys(doc.Contents)), slices.Collect(maps.Keys(doc.Kept)))
	slices.Sort(all)
	return slices.Compact(all), nil
}

// RememberPersonalTools adds to the tools that someone applied with although
// the project does not mention them.
func RememberPersonalTools(projectRoot string, tools []string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}
	all := slices.Concat(doc.PersonalTools, tools)
	slices.Sort(all)
	all = slices.Compact(all)
	if slices.Equal(all, doc.PersonalTools) {
		return nil
	}
	doc.PersonalTools = all
	return writeDoc(projectRoot, SidecarPath(projectRoot), doc)
}

// AppliedSetup names the profile and token cap of an apply that differ from
// what the setup asks for. It comes with a cloned repository, so it must never
// say that a file needs no check.
type AppliedSetup struct {
	Profile   string `json:"profile,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
}

// RecordApplied remembers how the last apply departed from the plain setup, or
// forgets it when applied is nil.
func RecordApplied(projectRoot string, applied *AppliedSetup) error {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(doc.Applied, applied) {
		return nil
	}
	doc.Applied = applied
	return writeSidecar(projectRoot, doc)
}

// ReadApplied returns what RecordApplied remembered, or nil.
func ReadApplied(projectRoot string) (*AppliedSetup, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	return doc.Applied, err
}

// ListPersonalTools returns what RememberPersonalTools collected.
func ListPersonalTools(projectRoot string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	return doc.PersonalTools, err
}

// ListKept returns the files that the user keeps as their own (relative paths).
func ListKept(projectRoot string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	return slices.Sorted(maps.Keys(doc.Kept)), err
}

// KeepFiles records that the user keeps the files at paths, all inside the
// project, as their own. That ends when SquadAI writes the file again.
func KeepFiles(projectRoot string, paths []string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}
	for _, path := range paths {
		_, rel, err := locate(projectRoot, path)
		if err != nil {
			return err
		}
		if doc.Kept == nil {
			doc.Kept = make(map[string]bool)
		}
		doc.Kept[rel] = doc.Kept[rel] || slices.Contains(doc.CreatedFiles, rel)
	}
	doc.releaseKept()
	return writeSidecar(projectRoot, doc)
}
