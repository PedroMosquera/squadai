package managed

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/marker"
)

// StaleContent is the result of removing SquadAI's content from one file in
// memory. Nothing is written.
type StaleContent struct {
	// Stripped is the file content with SquadAI's content removed.
	Stripped []byte
	// Found reports whether any SquadAI content was recognized and removed.
	Found bool
	// OnlySquadAI reports whether nothing but whitespace, or an empty JSON
	// object, remains after removal.
	OnlySquadAI bool
	// Created reports whether the sidecar records SquadAI creating the file.
	Created bool
	// Kept reports whether a section the caller asked to keep is still there.
	Kept bool
	// Unreadable reports whether SquadAI has entries in a JSON file that is not
	// a plain JSON object, or in a TOML file that cannot be edited safely, so
	// they cannot be taken out. Problem says more about a TOML file.
	Unreadable bool
	Problem    error
}

// Deletable reports whether the whole file may be removed. Creation alone is
// not enough (the user may have added content since), and neither is an empty
// remainder (the user may own a file that only holds SquadAI content, or an
// install predating created-file tracking). Otherwise strip in place.
func (s StaleContent) Deletable() bool {
	return s.Found && s.OnlySquadAI && s.Created
}

// InspectStale computes what removing SquadAI's content from the file at path
// would leave. Marker blocks (HTML or hash comments) are stripped from any
// file; for .json files the top-level keys recorded in the sidecar are
// removed instead. A JSON file that does not parse as an object reports
// Found=false, so callers keep it. exists is false when path is absent.
func InspectStale(projectRoot, path string) (stale StaleContent, exists bool, err error) {
	return InspectStaleKeeping(projectRoot, path)
}

// InspectStaleKeeping is InspectStale leaving the keep marker sections in
// place. A file that still holds a kept section is never OnlySquadAI, so it
// is stripped in place rather than deleted.
func InspectStaleKeeping(projectRoot, path string, keep ...string) (stale StaleContent, exists bool, err error) {
	return inspectStale(projectRoot, path, nil, keep)
}

// InspectStaleParts is InspectStale for only the named marker sections or
// top-level JSON keys.
func InspectStaleParts(projectRoot, path string, parts ...string) (stale StaleContent, exists bool, err error) {
	return inspectStale(projectRoot, path, parts, nil)
}

func inspectStale(projectRoot, path string, only, keep []string) (stale StaleContent, exists bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return StaleContent{}, false, nil
		}
		return StaleContent{}, false, fmt.Errorf("read %s: %w", path, err)
	}

	mu.Lock()
	doc, _, rel, err := loadFor(projectRoot, path)
	mu.Unlock()
	if err != nil {
		return StaleContent{}, true, err
	}
	for _, f := range doc.CreatedFiles {
		if f == rel {
			stale.Created = true
			break
		}
	}

	if strings.EqualFold(filepath.Ext(path), ".json") {
		entry := doc.ManagedFiles[rel]
		if len(only) > 0 {
			entry.ManagedKeys = slices.DeleteFunc(slices.Clone(entry.ManagedKeys), func(k string) bool { return !slices.Contains(only, k) })
		}
		stale.Stripped, stale.Found, stale.OnlySquadAI = stripOwnedJSON(data, entry)
		var obj map[string]any
		err := json.Unmarshal(data, &obj)
		stale.Unreadable = len(entry.ManagedKeys) > 0 && err != nil
		if stale.Created && len(only) == 0 && err == nil && len(obj) == 0 {
			stale.Found, stale.OnlySquadAI = true, true
		}
		return stale, true, nil
	}

	if strings.EqualFold(filepath.Ext(path), ".toml") {
		p, err := codexconfig.PlanFor(path, projectRoot, nil)
		if err != nil {
			return StaleContent{}, true, err
		}
		stale.Stripped = []byte(p.Next)
		stale.Found = p.Next != p.Now
		stale.OnlySquadAI = strings.TrimSpace(p.Next) == ""
		stale.Problem = p.Problem
		stale.Unreadable = p.Problem != nil && codexconfig.HasBlock(p.Now)
		return stale, true, nil
	}

	if len(only) > 0 {
		keep = slices.DeleteFunc(marker.SectionIDs(string(data)), func(id string) bool { return slices.Contains(only, id) })
	}
	stripped, _ := marker.StripAllExcept(string(data), keep...)
	stale.Stripped = []byte(stripped)
	stale.Found = stripped != string(data)
	stale.OnlySquadAI = strings.TrimSpace(stripped) == ""
	for _, id := range keep {
		if marker.HasSection(stripped, id) {
			stale.Kept = true
		}
	}
	return stale, true, nil
}

// ApplyStale writes the result of InspectStale for path: it deletes the file
// when Deletable, otherwise writes Stripped in place. The sidecar forgets the
// file unless a kept squadai section is still in it.
func ApplyStale(projectRoot, path string, stale StaleContent) error {
	if !stale.Found {
		return nil
	}
	if stale.Deletable() {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	} else {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("stat %s: %w", path, err)
		}
		if _, err := fileutil.WriteAtomic(path, stale.Stripped, info.Mode().Perm()); err != nil {
			return fmt.Errorf("strip %s: %w", path, err)
		}
	}
	if projectRoot == "" || stale.Kept {
		return nil
	}
	return ForgetFile(projectRoot, path)
}

type legacyRule struct {
	marker string
	owned  func(current any) [][]string
}

var legacyOwned = map[string]legacyRule{}

// RegisterLegacyOwnership makes removal treat a whole-key record of key that
// has no managed_paths, and whose record also names marker, as owning only
// the paths owned returns for the key's current value. marker tells an older
// binary's record apart from another owner (settings, team policy) that
// still records key whole today. Not safe for concurrent use: call it from init.
func RegisterLegacyOwnership(key, marker string, owned func(current any) [][]string) {
	legacyOwned[key] = legacyRule{marker: marker, owned: owned}
}

var restorableKeys = map[string]bool{}

// RegisterRestorable marks key as one whose recorded previous value in
// restore_values may be written back on removal. A restore_values entry
// for any other key is ignored, so a committed .squadai/managed.json cannot
// restore a value SquadAI never wrote. Not safe for concurrent use: call it
// from init.
func RegisterRestorable(key string) {
	restorableKeys[key] = true
}

// stripOwnedJSON removes SquadAI's content from a JSON object: the recorded
// previous user value for keys registered as restorable (restore_values), the recorded
// nested paths for keys SquadAI merged into (permissions), the named children
// or string array elements for keys with per-entry ownership (MCP servers,
// plugin packages), a string while it still is the recorded one, the legacy
// ownership registered for a key recorded whole by an older binary, otherwise
// the whole owned top-level key. This is the single place that interprets the
// sidecar for removal. Output matches MergeAndWriteJSON's format and keeps the
// key order of data.
func stripOwnedJSON(data []byte, entry managedFileEntry) (out []byte, found, empty bool) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		return data, false, false
	}
	for _, key := range entry.ManagedKeys {
		val, ok := obj[key]
		if !ok {
			continue
		}
		if prev, restore := entry.RestoreValues[key]; restore && restorableKeys[key] {
			obj[key] = prev
			found = true
			continue
		}
		paths, perPath := entry.ManagedPaths[key]
		if rule, legacy := legacyOwned[key]; legacy && !perPath && slices.Contains(entry.ManagedKeys, rule.marker) {
			paths, perPath = rule.owned(val), true
		}
		if perPath {
			for _, p := range paths {
				if removePath(obj, append([]string{key}, p...)) {
					found = true
				}
			}
			continue
		}
		names, perEntry := entry.ManagedEntries[key]
		if !perEntry {
			delete(obj, key)
			found = true
			continue
		}
		switch children := val.(type) {
		case map[string]any:
			for _, name := range names {
				if _, ok := children[name]; ok {
					delete(children, name)
					found = true
				}
			}
			if len(children) == 0 {
				delete(obj, key)
			}
		case []any:
			kept := slices.DeleteFunc(slices.Clone(children), func(e any) bool {
				s, ok := e.(string)
				return ok && slices.Contains(names, s)
			})
			if len(kept) == len(children) {
				continue
			}
			found = true
			if len(kept) == 0 {
				delete(obj, key)
			} else {
				obj[key] = kept
			}
		case string:
			if slices.Contains(names, children) {
				delete(obj, key)
				found = true
			}
		}
	}
	if !found {
		return data, false, false
	}
	out, err := fileutil.ReadKeyOrder(data).Marshal(obj)
	if err != nil {
		return data, false, false
	}
	return out, true, len(obj) == 0
}

// removePath deletes the object child or string array element that path
// names under node and reports whether it did. A container left empty by the
// deletion is deleted too, so nothing SquadAI added lingers as an empty shell.
func removePath(node map[string]any, path []string) bool {
	if len(path) == 0 {
		return false
	}
	head := path[0]
	child, ok := node[head]
	if !ok {
		return false
	}
	if len(path) == 1 {
		delete(node, head)
		return true
	}
	removed := false
	switch c := child.(type) {
	case map[string]any:
		removed = removePath(c, path[1:])
		if removed && len(c) == 0 {
			delete(node, head)
		}
	case []any:
		if len(path) != 2 {
			return false
		}
		kept := slices.DeleteFunc(slices.Clone(c), func(e any) bool {
			s, ok := e.(string)
			return ok && s == path[1]
		})
		removed = len(kept) != len(c)
		switch {
		case removed && len(kept) == 0:
			delete(node, head)
		case removed:
			node[head] = kept
		}
	}
	return removed
}

// ForgetKeys drops the sidecar records of the given top-level keys of the
// JSON file at path.
func ForgetKeys(projectRoot, path string, keys ...string) error {
	mu.Lock()
	defer mu.Unlock()

	doc, file, rel, err := loadFor(projectRoot, path)
	if err != nil {
		return err
	}
	entry, ok := doc.ManagedFiles[rel]
	if !ok {
		return nil
	}
	entry.ManagedKeys = slices.DeleteFunc(entry.ManagedKeys, func(k string) bool { return slices.Contains(keys, k) })
	for _, k := range keys {
		delete(entry.ManagedEntries, k)
		delete(entry.ManagedPaths, k)
	}
	if len(entry.ManagedKeys) == 0 {
		delete(doc.ManagedFiles, rel)
	} else {
		doc.ManagedFiles[rel] = entry
	}
	return writeDoc(file, doc)
}

// ForgetFile drops every record of this project for the file at path.
func ForgetFile(projectRoot, path string) error {
	if codexconfig.IsConfig(path) {
		return codexconfig.Release(path, projectRoot)
	}
	mu.Lock()
	defer mu.Unlock()

	doc, file, rel, err := loadFor(projectRoot, path)
	if err != nil {
		return err
	}

	changed := false
	if _, ok := doc.ManagedFiles[rel]; ok {
		delete(doc.ManagedFiles, rel)
		changed = true
	}
	if _, ok := doc.Contents[rel]; ok {
		delete(doc.Contents, rel)
		changed = true
	}
	kept := doc.CreatedFiles[:0]
	for _, f := range doc.CreatedFiles {
		if f == rel {
			changed = true
			continue
		}
		kept = append(kept, f)
	}
	doc.CreatedFiles = kept
	if !changed {
		return nil
	}
	return writeDoc(file, doc)
}
