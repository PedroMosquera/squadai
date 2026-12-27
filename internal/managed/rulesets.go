package managed

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// rulesKey is OpenCode's, at the top level and in each role: the last rule
// that matches applies.
const rulesKey = "permission"

// roleKeys hold roles by name.
var roleKeys = []string{"agent", "mode"}

// RuleSets returns the path of each object with OpenCode's rules that doc has.
func RuleSets(doc map[string]any) (paths [][]string) {
	if doc[rulesKey] != nil {
		paths = append(paths, []string{rulesKey})
	}
	for _, key := range roleKeys {
		roles, _ := doc[key].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(roles)) {
			if role, _ := roles[name].(map[string]any); role[rulesKey] != nil {
				paths = append(paths, []string{key, name, rulesKey})
			}
		}
	}
	return paths
}

// ruleSet returns the path of the rules that path is in, nil when it is no rule.
func ruleSet(path []string) []string {
	switch {
	case path[0] == rulesKey:
		return path[:1]
	case len(path) > 2 && slices.Contains(roleKeys, path[0]) && path[2] == rulesKey:
		return path[:3]
	}
	return nil
}

// ToolOf returns the tool that OpenCode 2 takes a section of its rules for.
func ToolOf(section string) string {
	switch section {
	case "bash":
		return "shell"
	case "task":
		return "subagent"
	case "write", "patch", "apply_patch":
		return "edit"
	}
	return section
}

// sameTool reports whether two rules of one set, as paths in it, can be for the
// same tool.
func sameTool(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 || strings.ContainsAny(a[0]+b[0], "*?") {
		return true
	}
	return ToolOf(a[0]) == ToolOf(b[0])
}

// coversTools reports whether rule a, as a path in its set like b, is in another
// section that is for more tools than one.
func coversTools(a, b []string) bool {
	return len(a) > 0 && len(b) > 0 && a[0] != b[0] && strings.ContainsAny(a[0], "*?")
}

// inOneForm returns values, all of key, with OpenCode's rules in the same form.
// A single word for a section is its rule for "*", and is spelled out where
// another of the values has rules for that section.
func inOneForm(key string, values ...any) []any {
	docs := make([]map[string]any, len(values))
	sets := make(map[string][]string)
	for i, value := range values {
		docs[i] = map[string]any{key: clone(value)}
		for _, path := range RuleSets(docs[i]) {
			sets[textOf(path)] = path
		}
	}
	for _, path := range sets {
		var in []map[string]any // the objects that have the rules
		sections := make(map[string]bool)
		for _, doc := range docs {
			node := doc
			for _, name := range path[:len(path)-1] {
				node, _ = node[name].(map[string]any)
			}
			if node[rulesKey] == nil {
				continue
			}
			node[rulesKey] = spelledOut(node[rulesKey])
			rules, _ := node[rulesKey].(map[string]any)
			in = append(in, rules)
			for name, section := range rules {
				if _, isMap := section.(map[string]any); isMap {
					sections[name] = true
				}
			}
		}
		for _, rules := range in {
			for name := range sections {
				if rules[name] != nil {
					rules[name] = spelledOut(rules[name])
				}
			}
		}
	}
	out := make([]any, len(docs))
	for i, doc := range docs {
		out[i] = doc[key]
	}
	return out
}

func spelledOut(rule any) any {
	if word, isWord := rule.(string); isWord {
		return map[string]any{"*": word}
	}
	return rule
}

// protects reports whether p is a rule whose loss would let something through.
func (p part) protects() bool {
	if ruleSet(p.path) != nil {
		return p.kind == child && RuleStrength(p.value) > 0
	}
	return p.kind == element && len(p.path) == 2 && (p.path[1] == "deny" || p.path[1] == "ask")
}

// loosens reports whether p is less strict than rule, which is in the same set and for the same tool.
func (p part) loosens(rule part) bool {
	set := ruleSet(p.path)
	return set != nil && slices.Equal(ruleSet(rule.path), set) && sameTool(p.path[len(set):], rule.path[len(set):]) &&
		RuleStrength(p.value) < RuleStrength(rule.value)
}

// weakens reports whether p would replace current by a rule that lets more through.
func (p part) weakens(current any) bool {
	return ruleSet(p.path) != nil && RuleStrength(p.value) < RuleStrength(current)
}

// RuleStrength orders rules by how little they let through. For a section it is
// that of its strictest rule, and -1 for what is no rule.
func RuleStrength(rule any) int {
	strength := slices.Index([]string{"allow", "ask", "deny"}, fmt.Sprint(rule))
	section, _ := rule.(map[string]any)
	for _, rule := range section {
		strength = max(strength, RuleStrength(rule))
	}
	return strength
}
