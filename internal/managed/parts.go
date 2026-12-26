package managed

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// part is the smallest piece of a settings value that has one owner: a child
// of an object, an element of a list, or a hook in Claude Code's schema.
type part struct {
	kind  partKind
	path  []string // from the top-level key down to the object or list it is in, a child's own name included
	id    string
	value any
	group map[string]any // of a hook: the fields of its group beside "hooks"
}

type partKind int

const (
	child partKind = iota
	element
	hook
)

const hooksKey = "hooks"

// onlyListed are lists that rule out what is not in them. An addition of the
// user would undo them, so they have one owner.
var onlyListed = []string{"availableModels", "enabled_providers"}

// sets are where each entry of a list stands for itself. Any other list is one
// value: a command line breaks when a repeated word goes or a new one comes last.
var sets = [][]string{
	{hooksKey}, {"permissions"}, {"sandbox"}, {"enabledMcpjsonServers"}, {"disabledMcpjsonServers"},
	{"deniedMcpServers"}, {"claudeMdExcludes"},
	{"instructions"}, {"plugin"}, {"disabled_providers"}, {"watcher"}, {"skills"},
}

func isSet(path []string) bool {
	return path[len(path)-1] != "args" && slices.ContainsFunc(sets, func(set []string) bool {
		return len(set) <= len(path) && slices.Equal(set, path[:len(set)])
	})
}

type partState int

const (
	absent  partState = iota
	present           // with the value that find returns
	blocked           // something else is where its object or list would be
)

func same(a, b any) bool { return textOf(a) == textOf(b) }

func textOf(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(data)
}

func partsOf(key string, value any) []part {
	if value == nil {
		return nil
	}
	if events, isMap := value.(map[string]any); isMap && key == hooksKey {
		var out []part
		for _, event := range slices.Sorted(maps.Keys(events)) {
			out = append(out, hooksOf(event, events[event])...)
		}
		return out
	}
	if slices.Contains(onlyListed, key) {
		return []part{{kind: child, path: []string{key}, id: idOf([]string{key}), value: value}}
	}
	return walk(value, []string{key})
}

func walk(value any, path []string) (out []part) {
	object, isMap := value.(map[string]any)
	list, isList := value.([]any)
	switch {
	case isMap:
		for _, name := range slices.Sorted(maps.Keys(object)) {
			out = append(out, walk(object[name], append(slices.Clone(path), name))...)
		}
	case isList && isSet(path):
		for _, e := range list {
			out = append(out, part{kind: element, path: path, id: idOf(path, textOf(e)), value: e})
		}
	default:
		out = append(out, part{kind: child, path: path, id: idOf(path), value: value})
	}
	return out
}

func hooksOf(event string, value any) (out []part) {
	path := []string{hooksKey, event}
	groups, isList := value.([]any)
	if !isList {
		return walk(value, path)
	}
	for _, value := range groups {
		group, _ := value.(map[string]any)
		entries, isList := group["hooks"].([]any)
		if !isList {
			out = append(out, walk([]any{value}, path)...)
			continue
		}
		fields := maps.Clone(group)
		delete(fields, "hooks")
		for _, entry := range entries {
			out = append(out, part{kind: hook, path: path, id: hookID(event, group, entry), value: entry, group: fields})
		}
	}
	return out
}

// hookID leaves out how a hook runs, so that a hook with another timeout is
// the same hook with a change.
func hookID(event string, group map[string]any, entry any) string {
	matcher := ""
	if value := group["matcher"]; value != nil {
		matcher = textOf(value)
	}
	fields, _ := entry.(map[string]any)
	if command, _ := fields["command"].(string); command != "" {
		return idOf([]string{hooksKey, event}, matcher, command)
	}
	if fields != nil {
		what := maps.Clone(fields)
		for _, how := range []string{"timeout", "async", "statusMessage"} {
			delete(what, how)
		}
		entry = what
	}
	return idOf([]string{hooksKey, event}, matcher, textOf(entry))
}

func idOf(path []string, more ...string) string {
	return textOf([]any{path, more})
}

// label names a part for the user, without the value of a variable.
func (p part) label() string {
	name := strings.Join(p.path, ".")
	switch p.kind {
	case element:
		return name + " " + textOf(p.value)
	case hook:
		fields, _ := p.value.(map[string]any)
		for _, field := range []string{"command", "prompt", "url"} {
			if text, _ := fields[field].(string); text != "" {
				return name + " " + textOf(text)
			}
		}
	}
	return name
}

func (p part) find(doc map[string]any) (value any, state partState) {
	parents := p.path
	if p.kind == child {
		parents = p.path[:len(p.path)-1]
	}
	var node any = doc
	for _, name := range parents {
		object, isMap := node.(map[string]any)
		if !isMap {
			return nil, blocked
		}
		if node = object[name]; node == nil {
			return nil, absent
		}
	}
	switch p.kind {
	case child:
		object, isMap := node.(map[string]any)
		if !isMap {
			return nil, blocked
		}
		if value, ok := object[p.path[len(p.path)-1]]; ok {
			return value, present
		}
	case element:
		list, isList := node.([]any)
		if !isList {
			return nil, blocked
		}
		if slices.ContainsFunc(list, func(e any) bool { return same(e, p.value) }) {
			return p.value, present
		}
	case hook:
		groups, isList := node.([]any)
		if !isList {
			return nil, blocked
		}
		if entries, i, _ := p.locate(groups); entries != nil {
			return entries[i], present
		}
	}
	return nil, absent
}

// locate returns the hooks that p is among, its index there and the index of
// their group, nil when it is not in groups.
func (p part) locate(groups []any) (entries []any, at, group int) {
	for g, value := range groups {
		fields, _ := value.(map[string]any)
		entries, _ := fields["hooks"].([]any)
		for i, entry := range entries {
			if hookID(p.path[1], fields, entry) == p.id {
				return entries, i, g
			}
		}
	}
	return nil, 0, 0
}

// set writes p into doc, which find did not call blocked. beside says which
// hooks p may join in a group of theirs alone.
func (p part) set(doc map[string]any, beside func(id string) bool) {
	node, last := doc, p.path[len(p.path)-1]
	for _, name := range p.path[:len(p.path)-1] {
		next, _ := node[name].(map[string]any)
		if next == nil {
			next = make(map[string]any)
			node[name] = next
		}
		node = next
	}
	list, _ := node[last].([]any)
	switch p.kind {
	case child:
		node[last] = p.value
	case element:
		node[last] = append(list, p.value)
	case hook:
		if entries, i, _ := p.locate(list); entries != nil {
			entries[i] = p.value
			return
		}
		if len(list) > 0 {
			group, _ := list[len(list)-1].(map[string]any)
			entries, _ := group["hooks"].([]any)
			fields := maps.Clone(group)
			delete(fields, "hooks")
			theirs := func(entry any) bool { return !beside(hookID(p.path[1], group, entry)) }
			if len(entries) > 0 && same(fields, p.group) && !slices.ContainsFunc(entries, theirs) {
				group["hooks"] = append(entries, p.value)
				return
			}
		}
		group := map[string]any{}
		maps.Copy(group, p.group)
		group["hooks"] = []any{p.value}
		node[last] = append(list, group)
	}
}

// drop takes p out of doc, where find says it is present, with every object
// and list that this leaves empty.
func (p part) drop(doc map[string]any) {
	parents := []map[string]any{doc}
	for _, name := range p.path[:len(p.path)-1] {
		parents = append(parents, parents[len(parents)-1][name].(map[string]any))
	}
	node, last := parents[len(parents)-1], p.path[len(p.path)-1]
	switch p.kind {
	case child:
		delete(node, last)
	case element:
		list := node[last].([]any)
		i := slices.IndexFunc(list, func(e any) bool { return same(e, p.value) })
		node[last] = slices.Delete(slices.Clone(list), i, i+1)
	case hook:
		groups := node[last].([]any)
		entries, i, g := p.locate(groups)
		if len(entries) > 1 {
			groups[g].(map[string]any)["hooks"] = slices.Delete(slices.Clone(entries), i, i+1)
		} else {
			node[last] = slices.Delete(slices.Clone(groups), g, g+1)
		}
	}
	for i := len(parents) - 1; i >= 0; i-- {
		switch v := parents[i][p.path[i]].(type) {
		case map[string]any:
			if len(v) == 0 {
				delete(parents[i], p.path[i])
			}
		case []any:
			if len(v) == 0 {
				delete(parents[i], p.path[i])
			}
		}
	}
}

func clone(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, child := range v {
			out[name] = clone(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = clone(e)
		}
		return out
	}
	return value
}

func valueOf(key string, parts []part) any {
	doc := make(map[string]any)
	for _, p := range parts {
		p.set(doc, func(string) bool { return true })
	}
	return clone(doc[key])
}

func without(key string, value, recorded any) any {
	forms := inOneForm(key, value, recorded)
	doc, dropped := map[string]any{key: forms[0]}, false
	for _, p := range partsOf(key, forms[1]) {
		if current, state := p.find(doc); state == present && same(current, p.value) {
			p.drop(doc)
			dropped = true
		}
	}
	if !dropped {
		return value
	}
	return doc[key]
}
