package managed

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var sharedKeys = []string{"env", "hooks", "permissions"}

// randomSettings draws parts from a small pool, so that what the user has and
// what the setup asks for often meet.
func randomSettings(r *rand.Rand) map[string]any {
	doc := make(map[string]any)
	env := make(map[string]any)
	for _, name := range []string{"A", "B", "C"} {
		if r.Intn(2) == 0 {
			env[name] = fmt.Sprint(r.Intn(2))
		}
	}
	rules := make(map[string]any)
	for _, list := range []string{"allow", "deny", "ask"} {
		var values []any
		for _, i := range r.Perm(3)[:r.Intn(3)] {
			values = append(values, fmt.Sprintf("Read(%d)", i))
		}
		if len(values) > 0 {
			rules[list] = values
		}
	}
	events := make(map[string]any)
	for _, event := range []string{"Stop", "PreToolUse"} {
		var groups []any
		for _, matcher := range []string{"", "Bash"} {
			var entries []any
			for _, i := range r.Perm(3)[:r.Intn(3)] {
				entries = append(entries, map[string]any{"type": "command", "command": fmt.Sprintf("%d.sh", i), "timeout": float64(r.Intn(2) + 1)})
			}
			if len(entries) > 0 {
				group := map[string]any{"hooks": entries}
				if matcher != "" {
					group["matcher"] = matcher
				}
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			events[event] = groups
		}
	}
	for key, value := range map[string]map[string]any{"env": env, "permissions": rules, "hooks": events} {
		if len(value) > 0 {
			doc[key] = value
		}
	}
	return doc
}

// randomFirm draws values for keys in which the setup has the last word.
// Those of kind differ in shape between two setups.
func randomFirm(r *rand.Rand, prefix string) map[string]any {
	doc := make(map[string]any)
	if r.Intn(2) == 0 {
		doc["sandbox"] = map[string]any{prefix + "on": r.Intn(2) == 0, "net": map[string]any{prefix + "hosts": []any{fmt.Sprint(r.Intn(3)), "x"}}}
	}
	if r.Intn(2) == 0 {
		doc["plugin"] = []any{prefix + fmt.Sprint(r.Intn(3)), prefix + "x"}
	}
	if r.Intn(2) == 0 {
		doc["formatter"] = map[string]any{prefix: []any{"-e", fmt.Sprint(r.Intn(3)), "-e", "x"}}
	}
	if r.Intn(2) == 0 {
		doc[prefix+"kind"] = []any{"text", 1.0, []any{}, map[string]any{"a": 1.0}, map[string]any{"a": map[string]any{"b": 1.0}}, []any{"a"}}[r.Intn(6)]
	}
	return doc
}

func TestMergeSettings_RandomAdditionsToDeclaredKeys(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	parts := func(doc map[string]any) map[string]string {
		out := make(map[string]string)
		for key, value := range doc {
			for _, p := range partsOf(key, value) {
				out[p.id] = textOf(p.value)
			}
		}
		return out
	}
	for i := range 500 {
		project := t.TempDir()
		have, users := make(map[string]any), make(map[string]string)
		for round := range 5 {
			want := randomFirm(r, "setup")
			for again := range 3 {
				if sandbox, _ := have["sandbox"].(map[string]any); again == 2 && sandbox["setupon"] != nil {
					sandbox["setupon"] = "changed"
				}
				m, err := MergeSettings(project, "s.json", nil, want, have, SettingsOptions{})
				if err != nil {
					t.Fatal(err)
				}
				if len(m.Conflicts)+len(m.Kept)+len(m.Unsure) > 0 || again == 1 && m.Changed {
					t.Fatalf("%d: %s into %s: changed %v, conflicts %v, kept %v, unsure %v", i, textOf(want), textOf(have), m.Changed, m.Conflicts, m.Kept, m.Unsure)
				}
				next := maps.Clone(have)
				maps.Copy(next, m.Values)
				maps.DeleteFunc(next, func(_ string, value any) bool { return value == nil })
				have = object(t, textOf(next))
				if err := RecordSettings(project, "s.json", m); err != nil {
					t.Fatal(err)
				}
			}
			expected := parts(want)
			maps.Copy(expected, users)
			if got := parts(have); textOf(got) != textOf(expected) {
				t.Fatalf("%d: %s, want %s", i, textOf(got), textOf(expected))
			}
			if round < 4 { // the user adds something beside it
				for key, value := range randomFirm(r, "user") {
					if key == "userkind" && have[key] != nil {
						continue
					}
					for _, p := range partsOf(key, value) {
						if _, state := p.find(have); state != blocked && users[p.id] == "" {
							p.set(have, nil)
							users[p.id] = textOf(p.value)
						}
					}
				}
			}
		}
	}
}

func partSet(doc map[string]any) map[string]string {
	out := make(map[string]string)
	for _, key := range sharedKeys {
		for _, p := range partsOf(key, doc[key]) {
			out[p.id] = textOf(p.value)
		}
	}
	return out
}

func TestMergeSettings_RandomUsersAndSetups(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := range 500 {
		project := t.TempDir()
		path := filepath.Join(project, "s.json")
		have := randomSettings(r)
		users := partSet(have)
		original := textOf(have)
		apply := func(want map[string]any) {
			t.Helper()
			for round := range 2 {
				m, err := MergeSettings(project, path, sharedKeys, want, have, SettingsOptions{})
				if err != nil {
					t.Fatal(err)
				}
				if round == 1 && m.Changed {
					t.Fatalf("%d: a second merge of %s changes %s", i, textOf(want), textOf(have))
				}
				next := make(map[string]any)
				for key, value := range have {
					next[key] = value
				}
				for key, value := range m.Values {
					if next[key] = value; value == nil {
						delete(next, key)
					}
				}
				have = object(t, textOf(next))
				if err := RecordSettings(project, path, m); err != nil {
					t.Fatal(err)
				}
			}
		}
		check := func(want map[string]any) {
			t.Helper()
			expected := partSet(want)
			for id, value := range users {
				expected[id] = value
			}
			if got := partSet(have); textOf(got) != textOf(expected) {
				t.Fatalf("%d: %s with %s for the setup and %s for the user", i, textOf(got), textOf(partSet(want)), textOf(users))
			}
		}
		for range 3 {
			want := randomSettings(r)
			apply(want)
			check(want)
		}
		if err := os.WriteFile(path, []byte(textOf(have)), 0o644); err != nil {
			t.Fatal(err)
		}
		stale, _, err := InspectStale(project, path)
		if err != nil {
			t.Fatal(err)
		}
		var left map[string]any
		if err := json.Unmarshal(stale.Stripped, &left); err != nil {
			t.Fatal(err)
		}
		if textOf(left) != original {
			t.Fatalf("%d: after removal %s, was %s", i, textOf(left), original)
		}
	}
}

func TestMergeSettings_LeavesShapesItCannotUse(t *testing.T) {
	want := object(t, `{"env":{"A":"1"},"permissions":{"deny":["Read(a)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a.sh"}]}]}}`)
	for text, labels := range map[string][]string{
		`{"env":"mine","permissions":"mine","hooks":"mine"}`:                                        {"env.A", `hooks.Stop "a.sh"`, `permissions.deny "Read(a)"`},
		`{"env":["mine"],"permissions":{"deny":"mine"},"hooks":{"Stop":{"mine":1}}}`:                {"env.A", `hooks.Stop "a.sh"`, `permissions.deny "Read(a)"`},
		`{"env":{"A":{"mine":1}},"permissions":{"deny":["Read(a)",{"mine":1}]}}`:                    {"env.A"},
		`{"env":{"A":"1"},"hooks":{"Stop":["mine",{"hooks":"mine"},{"hooks":["mine"]}],"Stop2":7}}`: nil,
		`{"env":null,"permissions":{"deny":null},"hooks":{"Stop":null}}`:                            nil,
	} {
		project := t.TempDir()
		have := object(t, text)
		m, err := MergeSettings(project, "s.json", sharedKeys, want, have, SettingsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(m.Kept, labels) {
			t.Errorf("%s: kept %q, want %q", text, m.Kept, labels)
		}
		if textOf(have) != textOf(object(t, text)) {
			t.Errorf("%s was changed to %s", text, textOf(have))
		}
		got := partSet(m.Values)
		for id, value := range partSet(have) {
			if value != "null" && got[id] != value {
				t.Errorf("%s: lost %s", text, id)
			}
		}
	}
}

func writeRecord(t *testing.T, project, record string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(project, ".squadai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SidecarPath(project), []byte(`{"managed_files":{"s.json":`+record+`}}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMergeSettings_NeverDropsADenyOnAGuess(t *testing.T) {
	project := t.TempDir()
	writeRecord(t, project, `{"managed_keys":["permissions"]}`)
	have := object(t, `{"permissions":{"allow":["Read(a)"],"deny":["Read(d)","Read(mine)"]}}`)
	want := object(t, `{"permissions":{"allow":["Read(a)"],"deny":["Read(d)"]}}`)
	m, err := MergeSettings(project, "s.json", sharedKeys, want, have, SettingsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if m.Changed || len(m.Unsure) > 0 {
		t.Errorf("changed %v, named %q, want nothing for a rule of the user's", m.Changed, m.Unsure)
	}
	if err := RecordSettings(project, "s.json", m); err != nil {
		t.Fatal(err)
	}
	if m, err = MergeSettings(project, "s.json", sharedKeys, nil, have, SettingsOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := m.Values["permissions"]; textOf(got) != `{"deny":["Read(d)","Read(mine)"]}` {
		t.Errorf("permissions = %s, want both deny rules without the allow rule", textOf(got))
	}
	if !slices.Equal(m.Unsure, []string{`permissions.deny "Read(d)"`}) {
		t.Errorf("named %q, want the rule that the setup no longer asks for", m.Unsure)
	}
}

func TestInspectStale_OlderRecords(t *testing.T) {
	RegisterLegacyOwnership("test-rules", "test-marker", func(any) [][]string { return [][]string{{"ours"}} })
	RegisterOwnEntries(rulesKey, func(_ ProjectSetup, path []string, _ any) bool {
		return slices.Contains([]string{"a*", "b*", "c"}, path[1])
	})
	t.Cleanup(func() { delete(legacyOwned, "test-rules"); delete(ownEntries, rulesKey) })
	for name, tc := range map[string]struct{ record, file, left, setup string }{
		"deny and ask of a whole key": {
			`{"managed_keys":["permissions"]}`,
			`{"permissions":{"allow":["a","mine"],"deny":["d"],"ask":["q"]}}`, `{"permissions":{"allow":["mine"],"ask":["q"],"deny":["d"]}}`,
			`{"permissions":{"allow":["a"],"deny":["d"],"ask":["q"]}}`,
		},
		"whole key without a setup": {
			`{"managed_keys":["permissions","theme"]}`,
			`{"permissions":{"allow":["a"]},"theme":"x"}`, `{"permissions":{"allow":["a"]},"theme":"x"}`, ``,
		},
		"rule that the user made stricter": {
			`{"managed_keys":["permission"],"managed_paths":{"permission":[["bash","a*"],["bash","b*"],["read","c"]]}}`,
			`{"permission":{"bash":{"a*":"deny","b*":"ask"},"read":{"c":"deny"}}}`, `{"permission":{"bash":{"a*":"deny"}}}`, ``,
		},
		"OpenCode's rules of a whole key": {
			`{"managed_keys":["permission"]}`,
			`{"permission":{"edit":"deny","webfetch":"allow","bash":{"x*":"ask","y*":"allow"}}}`, `{"permission":{"bash":{"x*":"ask"},"edit":"deny"}}`,
			`{"permission":{"edit":"deny","webfetch":"allow","bash":{"x*":"ask","y*":"allow"}}}`,
		},
		"key that a version took off its list": {
			`{"managed_keys":["test-marker"]}`,
			`{"test-marker":1,"test-rules":{"mine":1,"ours":1}}`, `{"test-rules":{"mine":1}}`, ``,
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			writeRecord(t, project, tc.record)
			if tc.setup != "" {
				setup := `{"adapters":{"any":{"settings":` + tc.setup + `}}}`
				if err := os.WriteFile(filepath.Join(project, ".squadai", "project.json"), []byte(setup), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(project, "s.json")
			if err := os.WriteFile(path, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			stale, _, err := InspectStale(project, path)
			if err != nil {
				t.Fatal(err)
			}
			if got := textOf(object(t, string(stale.Stripped))); got != tc.left {
				t.Errorf("left %s, want %s", got, tc.left)
			}
		})
	}
}

func TestMergeSettings_HooksKeepToTheirOwnGroup(t *testing.T) {
	want := object(t, `{"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":"p","timeout":1},{"type":"command","command":"a.sh"}]}]}}`)
	have := object(t, `{"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":"p","timeout":9},{"type":"command","command":"mine.sh"}]}]}}`)
	m, err := MergeSettings(t.TempDir(), "s.json", sharedKeys, want, have, SettingsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wanted := `{"Stop":[{"hooks":[{"prompt":"p","timeout":9,"type":"prompt"},{"command":"mine.sh","type":"command"}]},{"hooks":[{"command":"a.sh","type":"command"}]}]}`
	if got := textOf(m.Values["hooks"]); got != wanted {
		t.Errorf("hooks = %s, want %s", got, wanted)
	}
	if !slices.Equal(m.Kept, []string{`hooks.Stop "p"`}) {
		t.Errorf("kept %q", m.Kept)
	}
}

func TestMergeSettings_ListsOfSeparateEntriesKeepWhatTheUserAdds(t *testing.T) {
	for _, path := range [][]string{{"deniedMcpServers"}, {"claudeMdExcludes"}, {"skills", "paths"}} {
		if !isSet(path) {
			t.Errorf("%v: an entry the user adds later goes with the next apply", path)
		}
	}
}
