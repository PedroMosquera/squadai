package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

type declaredProject struct {
	t       *testing.T
	dir     string
	adapter domain.Adapter
}

func (p declaredProject) path() string { return p.adapter.ProjectConfigFile(p.dir) }

func (p declaredProject) write(text string) {
	p.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p.path()), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(p.path(), []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// apply runs the settings step with declared as the setup, and the permissions
// step after it when rules is set.
func (p declaredProject) apply(declared string, rules bool, policy domain.ApplyPolicy) error {
	p.t.Helper()
	var want map[string]any
	if err := json.Unmarshal([]byte(declared), &want); err != nil {
		p.t.Fatal(err)
	}
	inst := newTestInstaller(string(p.adapter.ID()), want)
	inst.SetApplyPolicy(policy)
	steps := []domain.ComponentInstaller{inst}
	if rules {
		steps = append(steps, permissions.New())
	}
	plans := make([][]domain.PlannedAction, len(steps))
	for i, step := range steps {
		var err error
		if plans[i], err = step.Plan(p.adapter, p.t.TempDir(), p.dir); err != nil {
			p.t.Fatal(err)
		}
	}
	for i, step := range steps {
		for _, a := range plans[i] {
			var err error
			a.ProjectDir = p.dir
			if a.Action == domain.ActionSkip {
				if recorder, ok := step.(domain.SkipRecorder); ok {
					err = recorder.RecordSkipped(a)
				}
			} else {
				err = step.Apply(a)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (p declaredProject) mustApply(declared string, rules bool) {
	p.t.Helper()
	if err := p.apply(declared, rules, domain.ApplyPolicy{}); err != nil {
		p.t.Fatal(err)
	}
}

func (p declaredProject) text() string {
	p.t.Helper()
	data, err := os.ReadFile(p.path())
	if err != nil {
		p.t.Fatal(err)
	}
	return string(data)
}

// expect compares keys with want, order included.
func (p declaredProject) expect(what, want string, keys ...string) {
	p.t.Helper()
	data := []byte(p.text())
	doc, err := fileutil.DecodeJSONObject(data)
	if err != nil {
		p.t.Fatal(err)
	}
	for key := range doc {
		if !slices.Contains(keys, key) {
			delete(doc, key)
		}
	}
	got, err := fileutil.ReadKeyOrder(data).Marshal(doc)
	if err != nil {
		p.t.Fatal(err)
	}
	wanted, err := fileutil.DecodeJSONObject([]byte(want))
	if err != nil {
		p.t.Fatal(err)
	}
	expected, err := fileutil.ReadKeyOrder([]byte(want)).Marshal(wanted)
	if err != nil {
		p.t.Fatal(err)
	}
	if string(got) != string(expected) {
		p.t.Errorf("%s: got %s want %s", what, got, expected)
	}
}

func TestApply_KeepsWhatTheUserAddsToADeclaredKey(t *testing.T) {
	for name, tc := range map[string]struct {
		adapter                        domain.Adapter
		key, declared, added           string
		changed, afterChange, afterEnd string
	}{
		"sandbox": {
			claude.New(), "sandbox",
			`{"sandbox":{"enabled":true,"filesystem":{"allowWrite":["a"]}}}`,
			`{"sandbox":{"enabled":true,"filesystem":{"allowWrite":["a"],"denyWrite":["mine"]}}}`,
			`{"sandbox":{"enabled":true}}`,
			`{"sandbox":{"enabled":true,"filesystem":{"denyWrite":["mine"]}}}`,
			`{"sandbox":{"filesystem":{"denyWrite":["mine"]}}}`,
		},
		"plugins": {
			claude.New(), "enabledPlugins",
			`{"enabledPlugins":{"a@m":true}}`,
			`{"enabledPlugins":{"a@m":true,"mine@m":true}}`,
			`{"enabledPlugins":{"b@m":true}}`,
			`{"enabledPlugins":{"mine@m":true,"b@m":true}}`,
			`{"enabledPlugins":{"mine@m":true}}`,
		},
		"list": {
			opencode.New(), "instructions",
			`{"instructions":["a.md"]}`, `{"instructions":["a.md","mine.md"]}`,
			`{"instructions":["b.md"]}`, `{"instructions":["mine.md","b.md"]}`, `{"instructions":["mine.md"]}`,
		},
		"permission": {
			opencode.New(), "permission",
			`{"permission":{"webfetch":"allow"}}`, `{"permission":{"webfetch":"allow","edit":"deny"}}`,
			`{"permission":{"webfetch":"ask"}}`, `{"permission":{"webfetch":"ask","edit":"deny"}}`, `{"permission":{"edit":"deny"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := declaredProject{t, t.TempDir(), tc.adapter}
			p.mustApply(tc.declared, false)
			p.write(tc.added)
			p.mustApply(tc.declared, false)
			p.expect("same setup", tc.added, tc.key)

			stale, found, err := managed.InspectStale(p.dir, p.path())
			if err != nil || !found {
				t.Fatalf("nothing of SquadAI on record: %v", err)
			}
			left, _ := fileutil.DecodeJSONObject(stale.Stripped)
			want, _ := fileutil.DecodeJSONObject([]byte(tc.afterEnd))
			if !managedKeysMatch(left, want) {
				t.Errorf("removal leaves %s, want %s", stale.Stripped, tc.afterEnd)
			}

			p.mustApply(tc.changed, false)
			p.expect("changed setup", tc.afterChange, tc.key)
			p.mustApply(`{}`, false)
			p.expect("no setup", tc.afterEnd, tc.key)
		})
	}
}

func TestApply_DeclaredValueStandsUnlessTheUserIsStricter(t *testing.T) {
	const declared = `{"permission":{"edit":"ask","webfetch":"ask"},"sandbox":{"enabled":true}}`
	p := declaredProject{t, t.TempDir(), opencode.New()}
	p.mustApply(declared, false)
	p.write(`{"permission":{"edit":"allow","webfetch":"deny"},"sandbox":{"enabled":false}}`)
	inst := newTestInstaller("opencode", map[string]any{"sandbox": map[string]any{"enabled": true}})
	if results, err := inst.Verify(p.adapter, t.TempDir(), p.dir); err != nil || !slices.ContainsFunc(results, func(r domain.VerifyResult) bool { return !r.Passed }) {
		t.Errorf("verify passes with the sandbox switched off: %v %v", results, err)
	}
	p.mustApply(declared, false)
	p.expect("after a change", `{"permission":{"edit":"ask","webfetch":"deny"},"sandbox":{"enabled":true}}`, "permission", "sandbox")
}

func TestApply_ConflictsWithWhatTheUserHadFirst(t *testing.T) {
	const own = `{"sandbox":{"enabled":false,"mine":1}}`
	const declared = `{"sandbox":{"enabled":true},"theme":"dark"}`
	for name, tc := range map[string]struct {
		policy domain.ApplyPolicy
		want   string
	}{
		"nobody asked": {domain.ApplyPolicy{}, own},
		"keep":         {domain.ApplyPolicy{KeepUserValues: true}, `{"sandbox":{"enabled":false,"mine":1},"theme":"dark"}`},
		"replace":      {domain.ApplyPolicy{OverwriteAll: true}, `{"sandbox":{"enabled":true,"mine":1},"theme":"dark"}`},
	} {
		t.Run(name, func(t *testing.T) {
			p := declaredProject{t, t.TempDir(), opencode.New()}
			p.write(own)
			err := p.apply(declared, false, tc.policy)
			var conflict *domain.ConflictError
			if errors.As(err, &conflict) != (name == "nobody asked") {
				t.Fatalf("apply: %v", err)
			}
			if conflict != nil && (len(conflict.Conflicts) != 1 || conflict.Conflicts[0].Key != "sandbox") {
				t.Errorf("conflicts = %v, want sandbox", conflict.Conflicts)
			}
			p.expect("file", tc.want, "sandbox", "theme")
		})
	}
}

func TestApply_ModelListsHoldOnlyWhatIsDeclared(t *testing.T) {
	p := declaredProject{t, t.TempDir(), claude.New()}
	const declared = `{"availableModels":["haiku"]}`
	p.mustApply(declared, false)
	p.write(`{"availableModels":["haiku","opus"]}`)
	p.mustApply(declared, false)
	p.expect("after an addition", declared, "availableModels")
}

func TestApply_OpenCodeWordsSettleBesideSquadAIsRules(t *testing.T) {
	for _, declared := range []string{
		`{"permission":"ask"}`,
		`{"permission":{"bash":"allow","read":"allow","webfetch":"deny"}}`,
		`{"permission":{"bash":{"*":"ask","git *":"allow"}}}`,
	} {
		p := declaredProject{t, t.TempDir(), opencode.New()}
		p.mustApply(declared, true)
		first := p.text()
		if fileutil.ReadKeyOrder([]byte(first)).Child("permission").Child("bash").Keys() == nil {
			t.Fatalf("%s: no rules in %s", declared, first)
		}
		for range 2 {
			p.mustApply(declared, true)
			if got := p.text(); got != first {
				t.Fatalf("%s: another apply changes the file to %s", declared, got)
			}
		}
		stale, _, err := managed.InspectStale(p.dir, p.path())
		if err != nil {
			t.Fatal(err)
		}
		if left, _ := fileutil.DecodeJSONObject(stale.Stripped); left["permission"] != nil {
			t.Errorf("%s: removal leaves %s", declared, stale.Stripped)
		}
	}
}

func TestApply_OpenCodeRulesOfTheUserKeepTheLastWord(t *testing.T) {
	for name, tc := range map[string]struct {
		first, file, declared, want string
		agreed                      bool
	}{
		"the user was first": {
			``, `{"permission":{"*":"deny","bash":{"rm *":"deny"}}}`,
			`{"permission":{"bash":{"*":"allow"},"edit":"allow"}}`,
			`{"permission":{"edit":"allow","*":"deny","bash":{"*":"allow","rm *":"deny"}}}`,
			true,
		},
		"a new rule goes after the general ones of the setup": {
			`{"permission":{"bash":{"*":"ask","git *":"allow"}}}`,
			`{"permission":{"bash":{"*":"ask","git *":"allow","mine *":"deny"}}}`,
			`{"permission":{"bash":{"*":"ask","git *":"allow","git push*":"deny","mine x*":"allow"}}}`,
			`{"permission":{"bash":{"*":"ask","git *":"allow","git push*":"deny","mine x*":"allow","mine *":"deny"}}}`,
			false,
		},
		"a deny in between": {
			`{"permission":{"bash":{"*":"ask","y *":"ask"}}}`,
			`{"permission":{"bash":{"*":"ask","z*":"deny","y *":"ask"}}}`,
			`{"permission":{"bash":{"*":"ask","y *":"ask","z1":"allow"}}}`,
			`{"permission":{"bash":{"*":"ask","z1":"allow","z*":"deny","y *":"ask"}}}`,
			false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := declaredProject{t, t.TempDir(), opencode.New()}
			if tc.first != "" {
				p.mustApply(tc.first, false)
			}
			p.write(tc.file)
			err := p.apply(tc.declared, false, domain.ApplyPolicy{})
			if (err != nil) != tc.agreed {
				t.Fatalf("apply without consent: %v", err)
			}
			if tc.agreed {
				p.expect("file without consent", tc.file, "permission")
				err = p.apply(tc.declared, false, domain.ApplyPolicy{OverwriteAll: true})
			}
			if err != nil {
				t.Fatal(err)
			}
			p.expect("file", tc.want, "permission")
		})
	}
}

func TestApply_ACommandLineIsOneValue(t *testing.T) {
	const written = `{"formatter":{"f":{"command":["npx","-y","fmt@1","-e","A","-e","B","$FILE"],"extensions":[]}}}`
	const changed = `{"formatter":{"f":{"command":["npx","-y","fmt@2","-e","A","-e","B","$FILE"],"extensions":[]}}}`
	p := declaredProject{t, t.TempDir(), opencode.New()}
	p.mustApply(written, false)
	p.expect("first", written, "formatter")
	p.mustApply(changed, false)
	p.expect("another version", changed, "formatter")
	p.mustApply(`{"formatter":{"f":{"extensions":[]}}}`, false)
	p.expect("dropped", `{"formatter":{"f":{"extensions":[]}}}`, "formatter")
}

func TestApply_AStricterRuleInAnotherFormStays(t *testing.T) {
	for name, tc := range map[string]struct{ declared, user, later, afterLater, afterEnd string }{
		"rules for a word": {
			`{"permission":{"edit":"allow"}}`,
			`{"permission":{"edit":{"*":"allow","secrets/**":"deny"}}}`,
			`{"permission":{"edit":"ask"}}`,
			`{"permission":{"edit":{"*":"ask","secrets/**":"deny"}}}`,
			`{"permission":{"edit":{"secrets/**":"deny"}}}`,
		},
		"a word for rules": {
			`{"permission":{"edit":{"*":"allow"}}}`,
			`{"permission":{"edit":"deny"}}`,
			`{"permission":{"edit":{"*":"ask"}}}`,
			`{"permission":{"edit":"deny"}}`,
			`{"permission":{"edit":"deny"}}`,
		},
		"one role": {
			`{"agent":{"build":{"permission":{"edit":"ask"}}}}`,
			`{"agent":{"build":{"permission":{"edit":"deny","webfetch":"deny"}}}}`,
			`{"agent":{"build":{"permission":{"edit":"allow"}}}}`,
			`{"agent":{"build":{"permission":{"edit":"deny","webfetch":"deny"}}}}`,
			`{"agent":{"build":{"permission":{"edit":"deny","webfetch":"deny"}}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := declaredProject{t, t.TempDir(), opencode.New()}
			p.mustApply(tc.declared, false)
			p.expect("first", tc.declared, "permission", "agent")
			p.write(tc.user)
			p.mustApply(tc.declared, false)
			p.expect("same setup", tc.user, "permission", "agent")
			p.mustApply(tc.later, false)
			p.expect("changed setup", tc.afterLater, "permission", "agent")
			p.mustApply(`{}`, false)
			p.expect("no setup", tc.afterEnd, "permission", "agent")
		})
	}
}

// OpenCode applies the last rule that matches.
func TestApply_ADeclaredDenyGoesAfterTheRulesItRestricts(t *testing.T) {
	for name, tc := range map[string]struct{ first, file, declared, want string }{
		"rules": {
			`{}`, `{"permission":{"bash":{"ls *":"allow","*":"allow","curl local*":"allow"}}}`,
			`{"permission":{"bash":{"curl *":"deny"}}}`,
			`{"permission":{"bash":{"ls *":"allow","*":"allow","curl *":"deny","curl local*":"allow"}}}`,
		},
		"a word for the section": {
			`{}`, `{"permission":{"bash":"allow"}}`,
			`{"permission":{"bash":{"curl *":"deny"}}}`,
			`{"permission":{"bash":{"*":"allow","curl *":"deny"}}}`,
		},
		"a word for everything": {
			`{}`, `{"permission":"allow"}`,
			`{"permission":{"bash":{"curl *":"deny"},"webfetch":"ask"}}`,
			`{"permission":{"*":"allow","bash":{"curl *":"deny"},"webfetch":"ask"}}`,
		},
		"added later": {
			`{"permission":{"webfetch":"allow"}}`,
			`{"permission":{"webfetch":"allow","bash":"allow"}}`,
			`{"permission":{"webfetch":"allow","bash":{"curl *":"deny"}}}`,
			`{"permission":{"webfetch":"allow","bash":{"*":"allow","curl *":"deny"}}}`,
		},
		"one role": {
			`{}`, `{"agent":{"build":{"permission":{"bash":{"*":"allow"}}}}}`,
			`{"agent":{"build":{"permission":{"bash":{"curl *":"deny"}}}}}`,
			`{"agent":{"build":{"permission":{"bash":{"*":"allow","curl *":"deny"}}}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := declaredProject{t, t.TempDir(), opencode.New()}
			p.mustApply(tc.first, false)
			p.write(tc.file)
			if err := p.apply(tc.declared, false, domain.ApplyPolicy{OverwriteAll: true}); err != nil {
				t.Fatal(err)
			}
			p.expect("file", tc.want, "permission", "agent")
		})
	}
}

func TestApply_SquadAIsOwnRuleGivesWayToTheSetup(t *testing.T) {
	for _, word := range []string{"deny", "allow"} {
		p := declaredProject{t, t.TempDir(), opencode.New()}
		declared := `{"permission":{"bash":{"git rebase*":"` + word + `"}}}`
		rule := func() any {
			doc, err := fileutil.DecodeJSONObject([]byte(p.text()))
			if err != nil {
				t.Fatal(err)
			}
			return doc["permission"].(map[string]any)["bash"].(map[string]any)["git rebase*"]
		}
		p.mustApply(`{}`, true)
		if rule() != "ask" {
			t.Fatal("precondition: SquadAI has no such rule")
		}
		for range 2 {
			p.mustApply(declared, true)
			if rule() != word {
				t.Errorf("%s: the rule says %v", declared, rule())
			}
		}
		p.mustApply(`{}`, true)
		if rule() != "ask" {
			t.Errorf("without %s the rule says %v, want SquadAI's own", declared, rule())
		}
	}
}
