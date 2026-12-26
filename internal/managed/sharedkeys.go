package managed

import "slices"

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
		return slices.DeleteFunc(slices.Clone(paths), func(path []string) bool { return key == rulesKey && changedRule(current, path) }), true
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

// changedRule reports whether rules, OpenCode's, has another word at path than
// every version of SquadAI writes there.
func changedRule(rules any, path []string) bool {
	if len(path) != 2 {
		return false
	}
	sections, _ := rules.(map[string]any)
	section, _ := sections[path[0]].(map[string]any)
	word, present := section[path[1]]
	return present && word != ownRules[path[0]]
}

// ownRules holds what the permissions component writes in each section.
var ownRules = map[string]string{"bash": "ask", "shell": "ask", "read": "deny"}

// ruleBelow returns the rule of the permissions component that p replaced, ""
// when there is none.
func (entry managedFileEntry) ruleBelow(p part) string {
	path := p.path[1:]
	if p.path[0] != rulesKey || !slices.ContainsFunc(entry.ManagedPaths[rulesKey], func(q []string) bool { return slices.Equal(q, path) }) {
		return ""
	}
	return ownRules[path[0]]
}

// notCertain returns what stays of a key claimed as a whole: its deny and ask
// rules, which can be the user's.
func notCertain(key string, value any) map[string]any {
	doc := make(map[string]any)
	for _, p := range partsOf(key, value) {
		if p.protects() {
			p.set(doc, nil)
		}
	}
	left, _ := doc[key].(map[string]any)
	return left
}

func union(a, b []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(slices.Concat(a, b))))
}
