package managed

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
)

// HasConflict reports whether the record holds a merge conflict that
// SettleConflict can settle. Reading such a record gives both sides.
func HasConflict(projectRoot string) bool {
	data, err := os.ReadFile(SidecarPath(projectRoot))
	if err != nil {
		return false
	}
	_, ok := bothSides(data)
	return ok
}

// SettleConflict writes the record with the entries of both sides.
func SettleConflict(projectRoot string) error {
	if !HasConflict(projectRoot) {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()

	doc, err := readSidecar(projectRoot)
	if err != nil {
		return err
	}
	return writeSidecar(projectRoot, doc)
}

// bothSides merges the two sides of a git merge conflict. What either side has
// on record is SquadAI's: each one recorded only what it wrote itself.
func bothSides(data []byte) (sidecarDoc, bool) {
	var ours, theirs strings.Builder
	inOurs, inTheirs, found := true, true, false
	for line := range strings.Lines(string(data)) {
		switch {
		case strings.HasPrefix(line, "<<<<<<<"):
			inOurs, inTheirs, found = true, false, true
			continue
		case strings.HasPrefix(line, "|||||||"):
			inOurs, inTheirs = false, false
			continue
		case strings.HasPrefix(line, "======="):
			inOurs, inTheirs = false, true
			continue
		case strings.HasPrefix(line, ">>>>>>>"):
			inOurs, inTheirs = true, true
			continue
		}
		if inOurs {
			ours.WriteString(line)
		}
		if inTheirs {
			theirs.WriteString(line)
		}
	}
	var a, b sidecarDoc
	if !found || json.Unmarshal([]byte(ours.String()), &a) != nil || json.Unmarshal([]byte(theirs.String()), &b) != nil {
		return sidecarDoc{}, false
	}
	a.complete()
	b.complete()
	return mergeDocs(a, b), true
}

func mergeDocs(a, b sidecarDoc) sidecarDoc {
	a.CreatedFiles = union(a.CreatedFiles, b.CreatedFiles)
	a.PersonalTools = union(a.PersonalTools, b.PersonalTools)
	if a.Kept == nil {
		a.Kept = b.Kept
	}
	for file, created := range b.Kept {
		a.Kept[file] = a.Kept[file] || created
	}
	if !reflect.DeepEqual(a.Applied, b.Applied) {
		a.Applied = nil
	}
	if a.Contents == nil {
		a.Contents = b.Contents
	}
	for file, digest := range b.Contents {
		if _, known := a.Contents[file]; !known {
			a.Contents[file] = digest
		}
	}
	if a.ManagedFiles == nil {
		a.ManagedFiles = b.ManagedFiles
	}
	for file, theirs := range b.ManagedFiles {
		ours, known := a.ManagedFiles[file]
		if !known {
			a.ManagedFiles[file] = theirs
			continue
		}
		ours.ManagedKeys = union(ours.ManagedKeys, theirs.ManagedKeys)
		if ours.ManagedEntries == nil {
			ours.ManagedEntries = theirs.ManagedEntries
		}
		for key, names := range theirs.ManagedEntries {
			ours.ManagedEntries[key] = union(ours.ManagedEntries[key], names)
		}
		if ours.ManagedPaths == nil {
			ours.ManagedPaths = theirs.ManagedPaths
		}
		for key, paths := range theirs.ManagedPaths {
			for _, path := range paths {
				if !slices.ContainsFunc(ours.ManagedPaths[key], func(p []string) bool { return slices.Equal(p, path) }) {
					ours.ManagedPaths[key] = append(ours.ManagedPaths[key], path)
				}
			}
		}
		if ours.EntryFields == nil {
			ours.EntryFields = theirs.EntryFields
		}
		for key, entries := range theirs.EntryFields {
			if ours.EntryFields[key] == nil {
				ours.EntryFields[key] = entries
			}
			for name, fields := range entries {
				ours.EntryFields[key][name] = ours.EntryFields[key][name].and(fields)
			}
		}
		if ours.Settings == nil {
			ours.Settings = theirs.Settings
		}
		for key, record := range theirs.Settings {
			ours.Settings[key] = ours.Settings[key].and(key, record)
		}
		a.ManagedFiles[file] = ours
	}
	return a
}

func (f EntryFields) and(other EntryFields) EntryFields {
	out := EntryFields{}
	maps.Copy(out, f)
	for field, sums := range other {
		out[field] = append(slices.DeleteFunc(slices.Clone(out[field]), func(sum string) bool { return slices.Contains(sums, sum) }), sums...)
	}
	return out
}

// and keeps a part that either side found: there it can be the user's.
func (r settingsRecord) and(key string, other settingsRecord) settingsRecord {
	forms := inOneForm(key, r.Wrote, r.Found, r.Older, other.Wrote, other.Found, other.Older)
	wrote, found, older := settingsRecord{Wrote: forms[0], Found: forms[1], Older: forms[2]}.parts(key)
	otherWrote, otherFound, otherOlder := settingsRecord{Wrote: forms[3], Found: forms[4], Older: forms[5]}.parts(key)
	known := make(map[string]bool)
	first := func(parts []part) []part {
		return slices.DeleteFunc(parts, func(p part) bool {
			before := known[p.id]
			known[p.id] = true
			return before
		})
	}
	found = first(slices.Concat(found, otherFound))
	older = first(slices.Concat(older, otherOlder))
	wrote = first(slices.Concat(wrote, otherWrote))
	return settingsRecord{Wrote: valueOf(key, wrote), Found: valueOf(key, found), Older: valueOf(key, older), Mixed: r.Mixed || other.Mixed}
}
