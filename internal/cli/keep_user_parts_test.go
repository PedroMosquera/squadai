package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// declared is what the setup asks for in the three keys that Claude Code's
// settings share with other parts of SquadAI and with the user.
func declared(name, rule, command string) map[string]any {
	return map[string]any{
		"env":         map[string]any{name: "1"},
		"permissions": map[string]any{"allow": []any{rule}},
		"hooks":       map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}}},
	}
}

func hookCommands(doc map[string]any) []string {
	var out []string
	events, _ := doc["hooks"].(map[string]any)
	for event, groups := range events {
		for _, group := range groups.([]any) {
			for _, hook := range group.(map[string]any)["hooks"].([]any) {
				out = append(out, event+" "+hook.(map[string]any)["command"].(string))
			}
		}
	}
	slices.Sort(out)
	return out
}

func rulesOf(doc map[string]any, list string) []any {
	permissions, _ := doc["permissions"].(map[string]any)
	rules, _ := permissions[list].([]any)
	return rules
}

// addUserParts adds one value of the user's to each of the three keys.
func addUserParts(t *testing.T, project string) {
	t.Helper()
	editClaudeDoc(t, project, func(doc map[string]any) {
		doc["env"].(map[string]any)["MY"] = "x"
		permissions := doc["permissions"].(map[string]any)
		deny, _ := permissions["deny"].([]any)
		permissions["deny"] = append([]any{"Read(mine)"}, deny...)
		events := doc["hooks"].(map[string]any)
		groups, _ := events["PreToolUse"].([]any)
		events["PreToolUse"] = append(groups, map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "./guard.sh"}}})
	})
}

func checkParts(t *testing.T, when, project string, vars map[string]any, allow []any, hooks []string, user bool) {
	t.Helper()
	doc := claudeDoc(t, project)
	hooks = append([]string{"PreToolUse squadai budget-hook --event PreToolUse", "Stop squadai budget-hook --event Stop", "UserPromptSubmit squadai budget-hook --event UserPromptSubmit"}, hooks...)
	if user {
		vars["MY"] = "x"
		hooks = append(hooks, "PreToolUse ./guard.sh")
	}
	slices.Sort(hooks)
	if !reflect.DeepEqual(doc["env"], any(vars)) {
		t.Errorf("%s: env = %v, want %v", when, doc["env"], vars)
	}
	if got := rulesOf(doc, "allow"); !reflect.DeepEqual(got, allow) {
		t.Errorf("%s: allow = %v, want %v", when, got, allow)
	}
	if deny := rulesOf(doc, "deny"); len(deny) < 2 || slices.Contains(deny, any("Read(mine)")) != user {
		t.Errorf("%s: deny = %v, want SquadAI's rules, and the user's: %v", when, deny, user)
	}
	if got := hookCommands(doc); !slices.Equal(got, hooks) {
		t.Errorf("%s: hooks = %q, want %q", when, got, hooks)
	}
}

func checkSettled(t *testing.T, when string) {
	t.Helper()
	mustRun(t, runVerify)
	for _, a := range planActions(t) {
		if a.Action != domain.ActionSkip && strings.HasSuffix(a.TargetPath, "settings.json") {
			t.Errorf("%s: still planned: %s %s, %s", when, a.Component, a.Action, a.Description)
		}
	}
}

func setupParts(t *testing.T, files map[string]string, settings map[string]any) string {
	t.Helper()
	project := setupHooksProject(t, files)
	setAgentTeams(t, project, true)
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 5, "enforcement": "block"})
	setClaudeAdapter(t, project, "settings", settings)
	return project
}

func TestSettings_OwnOnlyThePartsTheyWrote(t *testing.T) {
	project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	vars := func(names ...string) map[string]any {
		out := map[string]any{agentTeamsVar: "1"}
		for _, name := range names {
			out[name] = "1"
		}
		return out
	}
	mustRun(t, runApply, "--no-review")
	checkParts(t, "first apply", project, vars("FOO"), []any{"Read(a)"}, []string{"Stop a.sh"}, false)
	checkSettled(t, "first apply")
	for range 2 {
		mustRun(t, runApply, "--no-review")
		checkParts(t, "another apply", project, vars("FOO"), []any{"Read(a)"}, []string{"Stop a.sh"}, false)
	}

	addUserParts(t, project)
	mustRun(t, runApply, "--no-review")
	checkParts(t, "after an edit of the user", project, vars("FOO"), []any{"Read(a)"}, []string{"Stop a.sh"}, true)
	checkSettled(t, "after an edit of the user")

	setClaudeAdapter(t, project, "settings", declared("BAR", "Read(b)", "b.sh"))
	mustRun(t, runApply, "--no-review")
	checkParts(t, "setup changed", project, vars("BAR"), []any{"Read(b)"}, []string{"Stop b.sh"}, true)
	checkSettled(t, "setup changed")

	setClaudeAdapter(t, project, "settings", map[string]any{})
	mustRun(t, runApply, "--no-review")
	checkParts(t, "nothing declared", project, vars(), nil, nil, true)
	checkSettled(t, "nothing declared")

	setClaudeAdapter(t, project, "settings", declared("BAR", "Read(b)", "b.sh"))
	mustRun(t, runApply, "--no-review")
	mustRun(t, runRemove, "--force")
	want := parseExactJSON(t, `{"env":{"MY":"x"},"permissions":{"deny":["Read(mine)"]},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./guard.sh"}]}]}}`)
	if got := claudeDoc(t, project); !reflect.DeepEqual(any(got), want) {
		t.Errorf("after remove the file holds %v, want %v", got, want)
	}
}

func TestSettings_JoinAFileTheUserHadFirst(t *testing.T) {
	const user = `{"env":{"MY":"x","SAME":"1"},"permissions":{"deny":["Read(mine)"],"defaultMode":"plan"},"hooks":{"Stop":[{"hooks":[{"type":"prompt","prompt":"mine"},{"type":"command","command":"same.sh","timeout":3}]}]}}`
	project := setupParts(t, map[string]string{filepath.Join(".claude", "settings.json"): user}, map[string]any{
		"env":         map[string]any{"FOO": "1", "SAME": "1"},
		"permissions": map[string]any{"allow": []any{"Read(a)"}, "deny": []any{"Read(mine)", "Read(b)"}, "defaultMode": "acceptEdits"},
		"hooks":       map[string]any{"Stop": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "same.sh"}, map[string]any{"type": "prompt", "prompt": "ours"}}}}},
	})
	said := mustRun(t, runApply, "--no-review")
	note := "Note: " + filepath.Join(project, ".claude", "settings.json") + ` keeps your own hooks.Stop "same.sh" and permissions.defaultMode`
	if strings.Count(said, note) != 1 {
		t.Errorf("want one line with %q:\n%s", note, said)
	}
	checkSettled(t, "after apply")
	doc := claudeDoc(t, project)
	if want := any(map[string]any{"MY": "x", "SAME": "1", "FOO": "1", agentTeamsVar: "1"}); !reflect.DeepEqual(doc["env"], want) {
		t.Errorf("env = %v, want %v", doc["env"], want)
	}
	if mode := doc["permissions"].(map[string]any)["defaultMode"]; mode != "plan" || !reflect.DeepEqual(rulesOf(doc, "allow"), []any{"Read(a)"}) {
		t.Errorf("permissions = %v", doc["permissions"])
	}
	if deny := rulesOf(doc, "deny"); deny[0] != "Read(mine)" || !slices.Contains(deny, any("Read(b)")) {
		t.Errorf("deny = %v", deny)
	}
	mustRun(t, runRemove, "--force")
	if got := claudeDoc(t, project); !reflect.DeepEqual(any(got), parseExactJSON(t, user)) {
		t.Errorf("after remove the file holds %v, was %s", got, user)
	}
}

func TestSettings_ValueTheUserChangedLaterStays(t *testing.T) {
	project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	mustRun(t, runApply, "--no-review")
	editClaudeDoc(t, project, func(doc map[string]any) {
		doc["env"].(map[string]any)["FOO"] = "2"
		for _, group := range doc["hooks"].(map[string]any)["Stop"].([]any) {
			hook := group.(map[string]any)["hooks"].([]any)[0].(map[string]any)
			if hook["command"] == "a.sh" {
				hook["timeout"] = 7
			}
		}
	})
	check := func(when string) {
		t.Helper()
		doc := claudeDoc(t, project)
		if got := doc["env"].(map[string]any)["FOO"]; got != "2" {
			t.Errorf("%s: FOO = %v, want 2", when, got)
		}
		if data, _ := json.Marshal(doc["hooks"]); strings.Count(string(data), "a.sh") != 1 || !strings.Contains(string(data), `"timeout":7`) {
			t.Errorf("%s: hooks = %s", when, data)
		}
	}
	said := mustRun(t, runApply, "--no-review")
	if note := `keeps your own env.FOO and hooks.Stop "a.sh"`; !strings.Contains(said, note) {
		t.Errorf("want %q:\n%s", note, said)
	}
	check("after apply")
	checkSettled(t, "after apply")
	setClaudeAdapter(t, project, "settings", map[string]any{})
	mustRun(t, runApply, "--no-review")
	check("no longer declared")
}

func TestSettings_ValueChangedByBothStays(t *testing.T) {
	project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	mustRun(t, runApply, "--no-review")
	editClaudeDoc(t, project, func(doc map[string]any) { doc["env"].(map[string]any)["FOO"] = "2" })
	setClaudeAdapter(t, project, "settings", declared("BAR", "Read(a)", "a.sh"))
	mustRun(t, runApply, "--no-review")
	if env := claudeDoc(t, project)["env"].(map[string]any); env["FOO"] != "2" || env["BAR"] != "1" {
		t.Errorf("env = %v, want the user's FOO and the setup's BAR", env)
	}
}

func TestAgentTeamsEnv_SwitchedOffWhileTheSettingsWantIt(t *testing.T) {
	project := setupParts(t, nil, map[string]any{"env": map[string]any{agentTeamsVar: "1"}})
	mustRun(t, runApply, "--no-review")
	setAgentTeams(t, project, false)
	mustRun(t, runApply, "--no-review")
	if env, _ := claudeDoc(t, project)["env"].(map[string]any); env[agentTeamsVar] != "1" {
		t.Errorf("env = %v, want what the settings ask for", env)
	}
	checkSettled(t, "switched off")
}

// The records are the ones that these versions write for a project whose
// settings are declared("FOO", "Read(a)", "a.sh").
func TestSettings_RecordOfAnOlderVersion(t *testing.T) {
	const file = `{"_squadai_permissions":"managed","env":{"FOO":"1","` + agentTeamsVar + `":"1"},"permissions":{"allow":["Read(a)"],"deny":["Read(./.env*)","Read(**/secrets/**)"]},` +
		`"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./guard.sh"}]}],"Stop":[{"hooks":[{"type":"command","command":"a.sh"}]}]}}`
	records := map[string]string{
		"0.9.0":  `{"managed_keys":["_squadai_permissions","permissions"]}`,
		"0.10.0": `{"managed_keys":["_squadai_permissions","env","hooks","permissions"]}`,
		"0.11.0": `{"managed_keys":["_squadai_permissions","env","hooks","permissions"],"managed_paths":{"permissions":[["deny","Read(**/secrets/**)"],["deny","Read(./.env*)"]]}}`,
		"0.11.0 after this one": `{"managed_keys":["_squadai_permissions","env","hooks","permissions"],"managed_entries":{"env":["` + agentTeamsVar + `"]},` +
			`"managed_paths":{"permissions":[["deny","Read(**/secrets/**)"],["deny","Read(./.env*)"]]}}`,
		"0.10.0 with the user's values": `{"managed_keys":["_squadai_permissions"],"managed_entries":{"env":["` + agentTeamsVar + `"],"hooks":[],"permissions":[]}}`,
	}
	for version, record := range records {
		for name, applyFirst := range map[string]bool{"setup changed before the upgrade": false, "setup changed after the upgrade": true} {
			t.Run(version+", "+name, func(t *testing.T) {
				project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
				editClaude := func(edit func(doc map[string]any)) { editClaudeDoc(t, project, edit) }
				writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), file)
				writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), `{"managed_files":{".claude/settings.json":`+record+`}}`)
				editClaude(func(doc map[string]any) {
					doc["env"].(map[string]any)["MY"] = "x"
					deny := doc["permissions"].(map[string]any)["deny"].([]any)
					doc["permissions"].(map[string]any)["deny"] = append(deny, "Read(mine)")
				})
				said := ""
				if applyFirst {
					said = mustRun(t, runApply, "--no-review")
				}
				setClaudeAdapter(t, project, "settings", declared("BAR", "Read(b)", "b.sh"))
				said += mustRun(t, runApply, "--no-review")
				checkSettled(t, "after apply")

				doc := claudeDoc(t, project)
				env := doc["env"].(map[string]any)
				if env["BAR"] != "1" || env["MY"] != "x" || env[agentTeamsVar] != "1" {
					t.Errorf("env = %v", env)
				}
				if allow := rulesOf(doc, "allow"); !slices.Contains(allow, any("Read(b)")) {
					t.Errorf("allow = %v lacks what the setup asks for", allow)
				}
				if deny := rulesOf(doc, "deny"); !slices.Contains(deny, any("Read(mine)")) || !slices.Contains(deny, any("Read(./.env*)")) {
					t.Errorf("deny = %v", deny)
				}
				commands := hookCommands(doc)
				if !slices.Contains(commands, "Stop b.sh") || !slices.Contains(commands, "PreToolUse ./guard.sh") {
					t.Errorf("hooks = %q", commands)
				}
				for what, stays := range map[string]bool{
					"env.FOO":                     env["FOO"] != nil,
					`permissions.allow "Read(a)"`: slices.Contains(rulesOf(doc, "allow"), any("Read(a)")),
					`hooks.Stop "a.sh"`:           slices.Contains(commands, "Stop a.sh"),
				} {
					if stays != strings.Contains(said, what) {
						t.Errorf("%s stays: %v, but named: %v\n%s", what, stays, !stays, said)
					}
				}
				if said := mustRun(t, runApply, "--no-review"); strings.Contains(said, "cannot tell") {
					t.Errorf("named again:\n%s", said)
				}
				mustRun(t, runRemove, "--force")
				after := claudeDoc(t, project)
				if env, _ := after["env"].(map[string]any); env["MY"] != "x" || env["BAR"] != nil || !slices.Contains(rulesOf(after, "deny"), any("Read(mine)")) {
					t.Errorf("after remove the file holds %v", after)
				}
			})
		}
	}
}

type olderRecord struct {
	Keys    []string            `json:"managed_keys"`
	Entries map[string][]string `json:"managed_entries"`
}

// readAsOlderVersion returns the record of .claude/settings.json without what
// versions up to 0.10.0 do not know.
func readAsOlderVersion(t *testing.T, project string) olderRecord {
	t.Helper()
	var doc struct {
		Files map[string]olderRecord `json:"managed_files"`
	}
	data, err := os.ReadFile(filepath.Join(project, ".squadai", "managed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Files[filepath.Join(".claude", "settings.json")]
}

func TestSettings_OlderVersionGoesOnWhereTheUserHasNothing(t *testing.T) {
	project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), `{"_squadai_permissions":"managed","env":{"FOO":"1","`+agentTeamsVar+`":"1"},"permissions":{"allow":["Read(a)"],"deny":["Read(./.env*)"]}}`)
	writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"),
		`{"managed_files":{".claude/settings.json":{"managed_keys":["_squadai_permissions","env","permissions"],"managed_paths":{"permissions":[["deny","Read(./.env*)"]]}}}}`)
	for range 2 {
		mustRun(t, runApply, "--no-review")
		if got := readAsOlderVersion(t, project).Keys; !slices.Contains(got, "permissions") || !slices.Contains(got, "env") {
			t.Errorf("managed_keys = %q, so an older version takes the rest for the user's and stops", got)
		}
	}
}

func TestSettings_RecordFitsOlderVersions(t *testing.T) {
	record := func(project string) olderRecord { return readAsOlderVersion(t, project) }
	project := setupHooksProject(t, map[string]string{filepath.Join(".claude", "settings.json"): `{"env":{"MY":"x"}}`})
	setAgentTeams(t, project, true)
	mustRun(t, runApply, "--no-review")
	if got := record(project); !slices.Contains(got.Keys, "env") || !slices.Equal(got.Entries["env"], []string{agentTeamsVar}) {
		t.Errorf("record = %+v, want env with the agent teams variable alone", got)
	}

	project = setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	mustRun(t, runApply, "--no-review")
	if got := record(project); !slices.Contains(got.Keys, "env") || !slices.Contains(got.Keys, "permissions") {
		t.Errorf("record = %+v lacks keys that hold only SquadAI's values", got)
	}
	addUserParts(t, project)
	mustRun(t, runApply, "--no-review")
	for _, key := range []string{"env", "permissions", "hooks"} {
		if got := record(project); slices.Contains(got.Keys, key) {
			t.Errorf("managed_keys = %q names %s, which older versions would then replace with the user's value in it", got.Keys, key)
		} else if key != "permissions" && got.Entries[key] == nil {
			t.Errorf("no trace of %s that outlives an older version: %+v", key, got)
		}
	}
}

func TestSettings_RuleTheOverlayWantsTooStays(t *testing.T) {
	overlayRule := "Read(./.env*)"
	project := setupParts(t, nil, map[string]any{"permissions": map[string]any{"deny": []any{overlayRule, "Read(b)"}}, "env": map[string]any{agentTeamsVar: "1"}})
	mustRun(t, runApply, "--no-review")
	checkSettled(t, "both ask for it")
	setClaudeAdapter(t, project, "settings", map[string]any{})
	mustRun(t, runApply, "--no-review")
	doc := claudeDoc(t, project)
	if deny := rulesOf(doc, "deny"); !slices.Contains(deny, any(overlayRule)) || slices.Contains(deny, any("Read(b)")) {
		t.Errorf("deny = %v, want %s without Read(b)", deny, overlayRule)
	}
	if env, _ := doc["env"].(map[string]any); env[agentTeamsVar] != "1" {
		t.Errorf("env = %v lacks the agent teams variable", env)
	}
	checkSettled(t, "settings no longer ask")
	mustRun(t, runRemove, "--force")
	if _, err := os.Stat(filepath.Join(project, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Errorf("remove left the file: %v, %s", err, fmt.Sprint(claudeDoc(t, project)))
	}
}

func TestSettings_FailedApplyLeavesTheirPartsKnown(t *testing.T) {
	project := setupParts(t, nil, declared("FOO", "Read(a)", "a.sh"))
	mustRun(t, runApply, "--no-review")
	setClaudeAdapter(t, project, "settings", declared("BAR", "Read(b)", "b.sh"))
	codex := filepath.Join(project, ".codex", "hooks.json")
	if err := os.Remove(codex); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(codex), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(codex), 0o755) })
	var out strings.Builder
	if err := RunApply([]string{"--no-review"}, &out); err == nil || !strings.Contains(out.String(), "All changes rolled back") {
		t.Fatalf("apply did not fail after its changes: %v\n%s", err, out.String())
	}
	if env := claudeDoc(t, project)["env"].(map[string]any); env["FOO"] != "1" {
		t.Fatalf("the failed apply was not rolled back: %v", env)
	}
	if err := os.Chmod(filepath.Dir(codex), 0o755); err != nil {
		t.Fatal(err)
	}
	mustRun(t, runApply, "--no-review")
	checkParts(t, "after the next apply", project, map[string]any{"BAR": "1", agentTeamsVar: "1"}, []any{"Read(b)"}, []string{"Stop b.sh"}, false)
}
