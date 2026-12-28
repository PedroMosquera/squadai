package managed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const (
	// sidecarDir is the directory under the project root that holds SquadAI
	// local-only tracking files.
	sidecarDir = ".squadai"

	// sidecarFile is the file name for the centralized managed-keys sidecar.
	sidecarFile = "managed.json"

	// userSidecarFile, under ~/.squadai, records files outside the project
	// (agent config under HOME) keyed by absolute path. They cannot go in the
	// project sidecar: it is committed, and a home path is private and differs
	// on every machine.
	userSidecarFile = "managed-home.json"
)

// sidecarDoc is the on-disk structure of the sidecar file.
type sidecarDoc struct {
	Scope        string                      `json:"scope,omitempty"`
	ManagedFiles map[string]managedFileEntry `json:"managed_files"`
	CreatedFiles []string                    `json:"created_files,omitempty"`
	// Contents holds a digest of each file SquadAI writes as a whole, as it
	// last wrote it, so a later change by the user can be told apart.
	Contents map[string]string `json:"contents,omitempty"`
	// Kept are files that the user keeps as their own, and whether SquadAI
	// created them. It comes with a cloned repository, so every check has to
	// name those that a tool of the setup reads.
	Kept map[string]bool `json:"kept,omitempty"`
	// PersonalTools are the tools that someone applied with although the
	// project does not mention them.
	PersonalTools []string `json:"personal_tools,omitempty"`
	// Applied is how the last apply departed from the plain setup, nil when it
	// did not.
	Applied *AppliedSetup `json:"applied,omitempty"`
}

// managedFileEntry tracks which keys are managed for a single config file.
type managedFileEntry struct {
	ManagedKeys []string `json:"managed_keys"`
	// ManagedEntries narrows ownership below a top-level key to named
	// children (MCP server names under "mcpServers") or, for an array value,
	// to the exact string elements SquadAI wrote. A key missing here was
	// recorded before per-entry tracking existed, so callers must not read
	// its absence as "owns nothing".
	ManagedEntries map[string][]string `json:"managed_entries,omitempty"`
	// EntryFields says what SquadAI wrote into those children (MCP servers), by
	// top-level key and child.
	EntryFields map[string]map[string]EntryFields `json:"entry_fields,omitempty"`
	// ManagedPaths narrows ownership of a top-level key to what SquadAI added
	// beneath it. Each path walks object keys from that key's value; its last
	// segment names an object child or a string element of an array.
	ManagedPaths map[string][][]string `json:"managed_paths,omitempty"`
	// Settings has what the settings component wrote, by top-level key.
	Settings map[string]settingsRecord `json:"settings,omitempty"`
}

// mu guards concurrent reads and writes to the sidecar file within a single
// process. Cross-process safety is provided by the atomic rename in WriteAtomic.
var mu sync.Mutex

// SidecarPath returns the absolute path to the centralized managed-keys sidecar
// file for the given project root.
func SidecarPath(projectRoot string) string {
	return filepath.Join(projectRoot, sidecarDir, sidecarFile)
}

// ReadManagedKeys reads the managed keys recorded for configFile. Every
// function taking a file path accepts it absolute or relative to projectRoot,
// and uses the project sidecar when the file is inside the project and the
// per-user sidecar otherwise. If the sidecar does not exist, or the config
// file has no entry, an empty slice is returned without error.
func ReadManagedKeys(projectRoot, configFile string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, key, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}

	entry, ok := doc.ManagedFiles[key]
	if !ok {
		return nil, nil
	}

	out := make([]string, len(entry.ManagedKeys))
	copy(out, entry.ManagedKeys)
	return out, nil
}

// ReadKeysInUse is ReadManagedKeys without the keys under which SquadAI has
// nothing any more, which the file may lack.
func ReadKeysInUse(projectRoot, configFile string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, key, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}
	entry := doc.ManagedFiles[key]
	return slices.DeleteFunc(slices.Clone(entry.ManagedKeys), func(k string) bool {
		names, tracked := entry.ManagedEntries[k]
		return tracked && len(names) == 0 && len(entry.ManagedPaths[k]) == 0 && !entry.Settings[k].ours()
	}), nil
}

// WriteManagedKeys atomically updates (or creates) the sidecar file so that the
// entry for configFile contains exactly keys (sorted).
func WriteManagedKeys(projectRoot, configFile string, keys []string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}

	sorted := make([]string, len(keys))
	copy(sorted, keys)
	sort.Strings(sorted)

	if doc.ManagedFiles == nil {
		doc.ManagedFiles = make(map[string]managedFileEntry)
	}
	entry := doc.ManagedFiles[configFile]
	entry.ManagedKeys = sorted
	for key := range entry.ManagedEntries {
		if !containsString(sorted, key) {
			delete(entry.ManagedEntries, key)
		}
	}
	if len(entry.ManagedEntries) == 0 {
		entry.ManagedEntries = nil
	}
	maps.DeleteFunc(entry.EntryFields, func(key string, _ map[string]EntryFields) bool { return !containsString(sorted, key) })
	for key := range entry.ManagedPaths {
		if !containsString(sorted, key) {
			delete(entry.ManagedPaths, key)
		}
	}
	if len(entry.ManagedPaths) == 0 {
		entry.ManagedPaths = nil
	}
	doc.ManagedFiles[configFile] = entry

	return writeDoc(projectRoot, file, doc)
}

// OlderPaths returns the paths beneath key of configFile, now with the value
// current, that a version without per-path records has on record as a whole.
func OlderPaths(projectRoot, configFile, key string, current any) ([][]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}
	entry := doc.ManagedFiles[configFile]
	if _, byPath := entry.ManagedPaths[key]; byPath {
		return nil, nil
	}
	paths, _ := entry.recorded(key, current)
	return paths, nil
}

// OwnPaths returns the paths beneath key of configFile, now with the value
// current, that a component other than settings has on record and that SquadAI
// writes with the value they have.
func OwnPaths(projectRoot, configFile, key string, current any) ([][]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, err
	}
	paths, _ := doc.ManagedFiles[configFile].recorded(key, current)
	return slices.DeleteFunc(paths, func(path []string) bool {
		value, _ := valueBelow(current, path)
		return len(path) == 0 || !isOwn(func() ProjectSetup { return nil }, key, path, value)
	}), nil
}

// ForgetPaths takes paths beneath key off the record of configFile.
func ForgetPaths(projectRoot, configFile, key string, paths [][]string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}
	entry := doc.ManagedFiles[configFile]
	if len(paths) == 0 || entry.ManagedPaths[key] == nil {
		return nil
	}
	entry.ManagedPaths[key] = slices.DeleteFunc(entry.ManagedPaths[key], func(p []string) bool {
		return slices.ContainsFunc(paths, func(q []string) bool { return slices.Equal(p, q) })
	})
	return writeDoc(projectRoot, file, doc)
}

// AddManagedPaths records paths as owned under key in configFile, keeping
// paths recorded before, and adds key to the file's managed keys in the same
// atomic write. An empty paths list still marks key as path-tracked, so
// removal strips nothing beneath it rather than the whole key.
func AddManagedPaths(projectRoot, configFile, key string, paths [][]string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}
	if doc.ManagedFiles == nil {
		doc.ManagedFiles = make(map[string]managedFileEntry)
	}
	entry := doc.ManagedFiles[configFile]
	if !containsString(entry.ManagedKeys, key) {
		entry.ManagedKeys = append(entry.ManagedKeys, key)
		sort.Strings(entry.ManagedKeys)
	}
	if entry.ManagedPaths == nil {
		entry.ManagedPaths = make(map[string][][]string)
	}
	merged := append([][]string{}, entry.ManagedPaths[key]...)
	for _, p := range paths {
		if !slices.ContainsFunc(merged, func(q []string) bool { return slices.Equal(p, q) }) {
			merged = append(merged, slices.Clone(p))
		}
	}
	slices.SortFunc(merged, func(a, b []string) int { return slices.Compare(a, b) })
	entry.ManagedPaths[key] = merged
	doc.ManagedFiles[configFile] = entry

	return writeDoc(projectRoot, file, doc)
}

// ReadManagedEntries returns the child names SquadAI owns under the top-level
// key of configFile. tracked is false when the sidecar predates per-entry
// tracking for that key (or has no entry at all); the caller then has to
// decide ownership from the key-level record in ReadManagedKeys.
func ReadManagedEntries(projectRoot, configFile, key string) (names []string, tracked bool, err error) {
	mu.Lock()
	defer mu.Unlock()

	doc, _, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return nil, false, err
	}
	stored, ok := doc.ManagedFiles[configFile].ManagedEntries[key]
	if !ok {
		return nil, false, nil
	}
	out := make([]string, len(stored))
	copy(out, stored)
	return out, true, nil
}

// WriteManagedEntries records exactly names (sorted) as the children SquadAI
// owns under key in configFile, and adds key to the file's managed keys in the
// same atomic write. An empty names list is stored as tracked-and-empty.
func WriteManagedEntries(projectRoot, configFile, key string, names []string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}

	sorted := make([]string, len(names))
	copy(sorted, names)
	sort.Strings(sorted)

	if doc.ManagedFiles == nil {
		doc.ManagedFiles = make(map[string]managedFileEntry)
	}
	entry := doc.ManagedFiles[configFile]
	if !containsString(entry.ManagedKeys, key) {
		entry.ManagedKeys = append(entry.ManagedKeys, key)
		sort.Strings(entry.ManagedKeys)
	}
	if entry.ManagedEntries == nil {
		entry.ManagedEntries = make(map[string][]string)
	}
	entry.ManagedEntries[key] = sorted
	maps.DeleteFunc(entry.EntryFields[key], func(name string, _ EntryFields) bool { return !containsString(sorted, name) })
	doc.ManagedFiles[configFile] = entry

	return writeDoc(projectRoot, file, doc)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// RemoveManagedFile drops the managed-keys entry for configFile so drift
// checks stop expecting the file. No-op if no entry exists.
func RemoveManagedFile(projectRoot, configFile string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, configFile, err := loadFor(projectRoot, configFile)
	if err != nil {
		return err
	}
	if _, ok := doc.ManagedFiles[configFile]; !ok {
		return nil
	}
	delete(doc.ManagedFiles, configFile)
	return writeDoc(projectRoot, file, doc)
}

// locate returns the sidecar file that records path and the key path is
// stored under there.
func locate(projectRoot, path string) (file, key string, err error) {
	if projectRoot == "" {
		return SidecarPath(projectRoot), path, nil
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(projectRoot, abs)
	}
	if rel, relErr := filepath.Rel(projectRoot, abs); relErr == nil && insideProject(rel) {
		return SidecarPath(projectRoot), rel, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("resolve user sidecar for %s: %w", path, err)
	}
	return filepath.Join(home, sidecarDir, userSidecarFile), filepath.Clean(abs), nil
}

// RecordPath returns the file that records what SquadAI wrote to path.
func RecordPath(projectRoot, path string) (string, error) {
	file, _, err := locate(projectRoot, path)
	return file, err
}

func insideProject(rel string) bool {
	return filepath.IsLocal(filepath.FromSlash(rel))
}

// loadFor reads the sidecar that records path; file and key are where a
// write of path's record belongs.
func loadFor(projectRoot, path string) (doc sidecarDoc, file, key string, err error) {
	file, key, err = locate(projectRoot, path)
	if err != nil {
		return sidecarDoc{}, "", "", err
	}
	if file == SidecarPath(projectRoot) {
		doc, err = readSidecar(projectRoot)
	} else {
		doc, err = readDoc(file)
	}
	return doc, file, key, err
}

// readSidecar reads the project sidecar, discarding records of paths outside
// the project. Older versions wrote home files there as "../" paths that only
// resolve on the machine that wrote them. Ignoring them means such a file is
// stripped rather than deleted, and the next write drops them.
func readSidecar(projectRoot string) (sidecarDoc, error) {
	doc, err := readDoc(SidecarPath(projectRoot))
	if err != nil {
		return doc, err
	}
	var created []string
	for _, f := range doc.CreatedFiles {
		if insideProject(f) {
			created = append(created, f)
		}
	}
	doc.CreatedFiles = created
	for f := range doc.ManagedFiles {
		if !insideProject(f) {
			delete(doc.ManagedFiles, f)
		}
	}
	for f := range doc.Contents {
		if !insideProject(f) {
			delete(doc.Contents, f)
		}
	}
	maps.DeleteFunc(doc.Kept, func(f string, _ bool) bool {
		return !insideProject(f) || canKeep != nil && !canKeep(projectRoot, filepath.Join(projectRoot, f))
	})
	doc.releaseKept()
	return doc, nil
}

// canKeep says which files a record can give to the user. Without a limit, one
// that comes with a repository could hide any file from the checks.
var canKeep func(projectRoot, path string) bool

// RegisterCanKeep sets the limit. Call it from init only.
func RegisterCanKeep(can func(projectRoot, path string) bool) { canKeep = can }

// releaseKept drops what else the record says about the files in Kept. Another
// branch or an older version may have put it back.
func (doc *sidecarDoc) releaseKept() {
	doc.CreatedFiles = slices.DeleteFunc(doc.CreatedFiles, func(f string) bool {
		_, kept := doc.Kept[f]
		if kept {
			doc.Kept[f] = true
		}
		return kept
	})
	for f := range doc.Kept {
		delete(doc.Contents, f)
		delete(doc.ManagedFiles, f)
	}
}

// endKeeping makes file SquadAI's again, which has written it.
func (doc *sidecarDoc) endKeeping(file string) {
	if doc.Kept[file] && !slices.Contains(doc.CreatedFiles, file) {
		doc.CreatedFiles = append(doc.CreatedFiles, file)
		slices.Sort(doc.CreatedFiles)
	}
	delete(doc.Kept, file)
}

// readDoc returns an empty doc if the file does not exist; returns an error
// for any other I/O or parse failure.
func readDoc(path string) (sidecarDoc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return sidecarDoc{}, nil
		}
		return sidecarDoc{}, fmt.Errorf("read sidecar: %w", err)
	}

	var doc sidecarDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		if merged, ok := bothSides(data); ok {
			return merged, nil
		}
		return sidecarDoc{}, unreadable(path, data, err)
	}
	doc.complete()

	return doc, nil
}

func unreadable(path string, data []byte, cause error) error {
	what := fmt.Sprintf("is not valid JSON (%v)", cause)
	if bytes.HasPrefix(data, []byte("<<<<<<< ")) || bytes.Contains(data, []byte("\n<<<<<<< ")) {
		what = "has a merge conflict"
	}
	name, fix := path, "Repair it, or put back an older copy of it,"
	if filepath.Base(path) == sidecarFile {
		name, fix = sidecarDir+"/"+sidecarFile, "Put back a version that is right, for example with 'git checkout HEAD -- "+sidecarDir+"/"+sidecarFile+"',"
		if what == "has a merge conflict" {
			fix = "Keep the entries of both sides, or bring the conflict back as git wrote it with 'git checkout --merge " + sidecarDir + "/" + sidecarFile + "',"
		}
	}
	return exitcode.Wrap(exitcode.Config, "E-104",
		fmt.Sprintf("%s, the record of what SquadAI wrote, %s", name, what),
		fix+" then run 'squadai apply'. Do not delete it: without the record, SquadAI cannot tell its entries in your settings from yours.", cause)
}

// HasRecord reports whether the project has a record of what SquadAI wrote.
func HasRecord(projectRoot string) bool {
	_, err := os.Stat(SidecarPath(projectRoot))
	return !os.IsNotExist(err)
}

// TrackCreatedFile records that SquadAI created the file at relPath.
// Idempotent: calling twice does not duplicate the entry.
func TrackCreatedFile(projectRoot, relPath string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, relPath, err := loadFor(projectRoot, relPath)
	if err != nil {
		return err
	}

	for _, f := range doc.CreatedFiles {
		if f == relPath {
			return nil // already tracked
		}
	}

	delete(doc.Kept, relPath)
	doc.CreatedFiles = append(doc.CreatedFiles, relPath)
	sort.Strings(doc.CreatedFiles)

	return writeDoc(projectRoot, file, doc)
}

// UntrackCreatedFile removes relPath from the created-files list, with the
// record of its content.
// No-op if not present.
func UntrackCreatedFile(projectRoot, relPath string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, relPath, err := loadFor(projectRoot, relPath)
	if err != nil {
		return err
	}

	filtered := doc.CreatedFiles[:0]
	for _, f := range doc.CreatedFiles {
		if f != relPath {
			filtered = append(filtered, f)
		}
	}
	_, hasContent := doc.Contents[relPath]
	if len(filtered) == len(doc.CreatedFiles) && !hasContent {
		return nil // not present, no-op
	}
	doc.CreatedFiles = filtered
	delete(doc.Contents, relPath)

	return writeDoc(projectRoot, file, doc)
}

// ListManagedFiles returns the files inside the project that have managed
// entries (keys of managed_files), sorted. Returns an empty slice (not nil) when the sidecar
// does not exist or no entries are recorded.
func ListManagedFiles(projectRoot string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(doc.ManagedFiles))
	for f := range doc.ManagedFiles {
		out = append(out, f)
	}
	sort.Strings(out)
	return out, nil
}

// ListCreatedFiles returns the files inside the project that SquadAI created
// (relative paths), sorted. Files it created under HOME are shared by every
// project and are not listed. Returns an empty slice (not nil) when the
// sidecar does not exist.
func ListCreatedFiles(projectRoot string) ([]string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return nil, err
	}

	out := make([]string, len(doc.CreatedFiles))
	copy(out, doc.CreatedFiles)
	return out, nil
}

// SetScope records the scope ("global" or "repo") in the sidecar.
func SetScope(projectRoot, scope string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}

	doc.Scope = scope
	return writeSidecar(projectRoot, doc)
}

// GetScope returns the scope from the sidecar, defaulting to "repo".
func GetScope(projectRoot string) (string, error) {
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return "", err
	}

	if doc.Scope == "" {
		return "repo", nil
	}
	return doc.Scope, nil
}

// DeleteSidecar removes the .squadai/managed.json file and the .squadai/ dir
// if it becomes empty afterwards.
func DeleteSidecar(projectRoot string) error {
	mu.Lock()
	defer mu.Unlock()

	path := SidecarPath(projectRoot)
	if err := fileutil.Remove(projectRoot, path); err != nil {
		return fmt.Errorf("delete sidecar: %w", err)
	}

	dir := filepath.Join(projectRoot, sidecarDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read sidecar dir: %w", err)
	}
	if len(entries) == 0 {
		if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove sidecar dir: %w", err)
		}
	}
	return nil
}

func writeSidecar(projectRoot string, doc sidecarDoc) error {
	return writeDoc(projectRoot, SidecarPath(projectRoot), doc)
}

func writeDoc(projectRoot, path string, doc sidecarDoc) error {
	data, err := json.MarshalIndent(doc.forOlderVersions(), "", "  ")
	if err != nil {
		return fmt.Errorf("marshal sidecar: %w", err)
	}
	data = append(data, '\n')

	if _, err := fileutil.WriteAtomic(projectRoot, path, data, 0644); err != nil {
		return fmt.Errorf("write sidecar: %w", err)
	}

	return nil
}
