package managed

import (
	"encoding/json"
	"maps"
	"slices"
)

var entryTexts = map[string]map[string]string{}

// RegisterEntryText says that SquadAI only ever writes text for the child name
// of key: with another text it is the user's. Call it from init only.
func RegisterEntryText(key, name, text string) {
	if entryTexts[key] == nil {
		entryTexts[key] = make(map[string]string)
	}
	entryTexts[key][name] = text
}

// recorded returns the parts of key that other components than settings have on
// record, as paths beneath current. A path may end in the text a child must
// have to count. narrowed is false when entry claims the whole value.
func (entry managedFileEntry) recorded(key string, current any) (paths [][]string, narrowed bool) {
	if paths, narrowed = entry.ManagedPaths[key]; narrowed {
		return paths, true
	}
	if rule, legacy := legacyOwned[key]; legacy && slices.Contains(entry.ManagedKeys, rule.marker) {
		if _, isMap := current.(map[string]any); !isMap && !slices.Contains(entry.ManagedKeys, key) {
			return nil, true // a single value that is not on record is the user's
		}
		return rule.owned(current), true
	}
	names, narrowed := entry.ManagedEntries[key]
	texts := entryTexts[key]
	children, _ := current.(map[string]any)
	for _, name := range names {
		fields, known := entry.EntryFields[key][name]
		if server, isMap := children[name].(map[string]any); known && isMap && !fields.Started(server) {
			continue // the user made it another server
		}
		if text, fixed := texts[name]; fixed {
			paths = append(paths, []string{name, text})
		} else {
			paths = append(paths, []string{name})
		}
	}
	return paths, narrowed
}

// ShareKeys prepares writing the keys in want, each as a whole, to a JSON file
// that holds have. out is want with what other components have on record under
// those keys and is still in have. owned are the keys with nothing of the
// user's in them, whose value may be replaced.
func ShareKeys(projectRoot, configFile string, want, have map[string]any) (out map[string]any, owned []string, err error) {
	mu.Lock()
	doc, _, rel, err := loadFor(projectRoot, configFile)
	mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	entry := doc.ManagedFiles[rel]
	out = maps.Clone(want)
	for key, value := range want {
		current, present := have[key]
		if !present {
			continue
		}
		paths, narrowed := entry.recorded(key, current)
		mine := slices.Contains(entry.WholeKeys, key)
		if narrowed {
			out[key] = withRecorded(value, current, paths)
			mine = mine || nothingElse(current, paths)
		} else {
			mine = mine || slices.Contains(entry.ManagedKeys, key)
		}
		if mine {
			owned = append(owned, key)
		}
	}
	return out, owned, nil
}

// withRecorded returns want with what paths name in have. Where both have a
// value that is no container, that of want stays. want is nil for no value.
func withRecorded(want, have any, paths [][]string) any {
	if want == nil && slices.ContainsFunc(paths, func(p []string) bool { return len(p) == 0 }) {
		return have
	}
	switch have := have.(type) {
	case map[string]any:
		object, isMap := want.(map[string]any)
		if want != nil && !isMap {
			return want
		}
		beneath := make(map[string][][]string)
		for _, p := range paths {
			if len(p) > 0 {
				beneath[p[0]] = append(beneath[p[0]], p[1:])
			}
		}
		out := make(map[string]any, len(object)+len(beneath))
		maps.Copy(out, object)
		for name, rest := range beneath {
			if child, present := have[name]; present {
				if value := withRecorded(out[name], child, rest); value != nil {
					out[name] = value
				}
			}
		}
		if want != nil || len(out) > 0 {
			return out
		}
	case []any:
		list, isList := want.([]any)
		if want != nil && !isList {
			return want
		}
		out := slices.Clone(list)
		for _, element := range have {
			text, isText := element.(string)
			named := slices.ContainsFunc(paths, func(p []string) bool { return slices.Equal(p, []string{text}) })
			if isText && named && !slices.Contains(list, element) {
				out = append(out, element)
			}
		}
		if want != nil || len(out) > 0 {
			return out
		}
	default:
		if want == nil {
			return have
		}
	}
	return want
}

// nothingElse reports whether value is empty without what paths name in it.
func nothingElse(value any, paths [][]string) bool {
	data, err := json.Marshal(map[string]any{"": value})
	if err != nil {
		return false
	}
	var rest map[string]any
	if err := json.Unmarshal(data, &rest); err != nil {
		return false
	}
	for _, p := range paths {
		removePath(rest, append([]string{""}, p...))
	}
	return len(rest) == 0
}

// notCertain returns what stays of a key claimed as a whole: children with
// another text than SquadAI's, and deny and ask rules that paths do not name.
func notCertain(key string, value any, paths [][]string) map[string]any {
	doc := make(map[string]any)
	for _, p := range partsOf(key, value) {
		text, isText := p.value.(string)
		changed := p.kind == child && isText && slices.ContainsFunc(paths, func(q []string) bool {
			return len(q) == len(p.path) && slices.Equal(q[:len(q)-1], p.path[1:]) && q[len(q)-1] != text
		})
		if changed || key == "permissions" && p.protects() && !p.among(paths) {
			p.set(doc, nil)
		}
	}
	left, _ := doc[key].(map[string]any)
	return left
}

// ClaimKeys records keys of configFile that the caller wrote as a whole, beside
// the ones on record.
func ClaimKeys(projectRoot, configFile string, keys []string) error {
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
	entry.ManagedKeys = union(entry.ManagedKeys, keys)
	entry.WholeKeys = union(entry.WholeKeys, keys)
	doc.ManagedFiles[configFile] = entry
	return writeDoc(projectRoot, file, doc)
}

func union(a, b []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b))))
}
