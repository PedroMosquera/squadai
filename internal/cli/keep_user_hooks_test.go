package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
)

const agentTeamsVar = "CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS"

// setupHooksProject makes a project for Claude Code and Codex whose setup
// installs budget hooks for both, next to files the user already had.
func setupHooksProject(t *testing.T, files map[string]string) (project string) {
	t.Helper()
	home := t.TempDir()
	project = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	for _, dir := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range files {
		writeUserFile(t, filepath.Join(project, rel), content)
	}
	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=claude-code,codex", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	return project
}

func mustRun(t *testing.T, run func([]string, *bytes.Buffer) error, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

func runApply(args []string, out *bytes.Buffer) error  { return RunApply(args, out) }
func runVerify(args []string, out *bytes.Buffer) error { return RunVerify(args, out) }
func runRemove(args []string, out *bytes.Buffer) error { return RunRemove(args, out) }

func editProjectConfig(t *testing.T, project string, edit func(cfg map[string]any)) {
	t.Helper()
	path := filepath.Join(project, ".squadai", "project.json")
	cfg, _ := readExact(t, path).(map[string]any)
	edit(cfg)
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
}

func setAgentTeams(t *testing.T, project string, on bool) {
	t.Helper()
	editProjectConfig(t, project, func(cfg map[string]any) {
		cfg["claude"] = map[string]any{"agent_teams": map[string]any{"enabled": on}}
	})
}

func parseExactJSON(t *testing.T, data string) any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	return v
}

func readExact(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return parseExactJSON(t, string(data))
}

func TestUserHooks_SurviveApplySwitchingOffAndRemove(t *testing.T) {
	guard := `"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./guard.sh","timeout":2.5}]}]`
	for name, content := range map[string]string{
		"fractional timeout": `{"hooks":{` + guard + `}}`,
		"comment":            `{"hooks":{"_comment":"mine",` + guard + `}}`,
		"empty group":        `{"permissions":{"deny":["Read(x)"]},"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[]}]}}`,
		"large numbers":      `{"n":12345678901234567890,"id":9007199254740993,"far":1e999,"hooks":{` + guard + `}}`,
		"hooks of no use":    `{"id":9007199254740993,"hooks":["mine"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			files := []string{filepath.Join(".claude", "settings.json"), filepath.Join(".codex", "hooks.json")}
			project := setupHooksProject(t, map[string]string{files[0]: content, files[1]: content})
			before := parseExactJSON(t, content).(map[string]any)
			check := func(when string) {
				t.Helper()
				for _, rel := range files {
					now, _ := readExact(t, filepath.Join(project, rel)).(map[string]any)
					for key, value := range before {
						if key == "hooks" || key == "permissions" {
							continue
						}
						if !reflect.DeepEqual(value, now[key]) {
							t.Errorf("%s: %s in %s is %v, was %v", when, key, rel, now[key], value)
						}
					}
					events, isMap := before["hooks"].(map[string]any)
					if !isMap && !reflect.DeepEqual(before["hooks"], now["hooks"]) {
						t.Errorf("%s: hooks in %s are %v, were %v", when, rel, now["hooks"], before["hooks"])
					}
					nowEvents, _ := now["hooks"].(map[string]any)
					for event, value := range events {
						got := nowEvents[event]
						if groups, isList := got.([]any); isList && len(groups) > 1 {
							got = groups[:1]
						}
						if !reflect.DeepEqual(value, got) {
							t.Errorf("%s: %s in %s is %v, was %v", when, event, rel, got, value)
						}
					}
				}
			}

			out := mustRun(t, runApply, "--no-review")
			check("after apply")
			for _, rel := range files {
				data, _ := os.ReadFile(filepath.Join(project, rel))
				installed := strings.Contains(string(data), "squadai budget-hook")
				named := strings.Contains(out, "Note: left "+filepath.Join(project, rel)+" as it is")
				if wantLeft := name == "hooks of no use"; installed == wantLeft || named != wantLeft {
					t.Errorf("%s: hooks installed %v, named as left alone %v\n%s", rel, installed, named, out)
				}
			}
			mustRun(t, runVerify)
			first, _ := os.ReadFile(filepath.Join(project, files[0]))
			mustRun(t, runApply, "--no-review", "--json")
			if second, _ := os.ReadFile(filepath.Join(project, files[0])); !bytes.Equal(first, second) {
				t.Errorf("a second apply changed\n%s\nto\n%s", first, second)
			}

			setBudgetUsage(t, project, map[string]any{})
			mustRun(t, runApply, "--no-review", "--json")
			check("after switching off")
			setBudgetUsage(t, project, map[string]any{"daily_token_budget": 5, "enforcement": "block"})
			mustRun(t, runApply, "--no-review", "--json")

			mustRun(t, runRemove, "--force")
			for _, rel := range files {
				if now := readExact(t, filepath.Join(project, rel)); !reflect.DeepEqual(now, any(before)) {
					t.Errorf("after remove %s holds\n%v\nwas\n%v", rel, now, before)
				}
			}
		})
	}
}

func TestUserHooks_CodexFileThatIsNoObjectDoesNotStopTheRest(t *testing.T) {
	for content, left := range map[string]bool{"null": false, "[]": true, "{\n  // mine\n  \"hooks\": {}\n}\n": true} {
		t.Run(content, func(t *testing.T) {
			rel := filepath.Join(".codex", "hooks.json")
			project := setupHooksProject(t, map[string]string{rel: content})
			var out bytes.Buffer
			if err := RunPlan(nil, &out); err != nil {
				t.Fatalf("RunPlan: %v", err)
			}
			said := mustRun(t, runApply, "--no-review")
			if !strings.Contains(claudeSettings(t, project), "squadai budget-hook") {
				t.Error("Claude Code got no hooks")
			}
			if strings.Contains(said, "Note: left "+filepath.Join(project, rel)) != left {
				t.Errorf("left alone and named should be %v:\n%s", left, said)
			}
			if err := RunVerify(nil, &out); (err != nil) != (content == "[]") {
				t.Errorf("verify: %v, want an error only for a file that Codex cannot read either", err)
			}
			mustRun(t, runRemove, "--force")
			data, err := os.ReadFile(filepath.Join(project, rel))
			if err != nil || left && string(data) != content || strings.Contains(string(data), "squadai") {
				t.Errorf("after remove the file holds %q, %v, was %q", data, err, content)
			}
		})
	}
}

func TestAgentTeamsEnv_UserValueStaysAndIsNamed(t *testing.T) {
	rel := filepath.Join(".claude", "settings.json")
	for name, tc := range map[string]struct {
		env   string
		teams bool
	}{
		"on by the user, off in the setup": {`{"` + agentTeamsVar + `":"1","A":"b"}`, false},
		"only that value":                  {`{"` + agentTeamsVar + `":"1"}`, false},
		"off by the user, on in the setup": {`{"` + agentTeamsVar + `":"0"}`, true},
		"env that is no object":            {`"mine"`, true},
	} {
		t.Run(name, func(t *testing.T) {
			project := setupHooksProject(t, map[string]string{rel: `{"env":` + tc.env + `}`})
			setAgentTeams(t, project, tc.teams)
			want := parseExactJSON(t, tc.env)
			check := func(when string) {
				t.Helper()
				if got := readExact(t, filepath.Join(project, rel)).(map[string]any)["env"]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s: env = %v, want %v", when, got, want)
				}
			}
			if out := mustRun(t, runApply, "--no-review"); !strings.Contains(out, "Note: left "+filepath.Join(project, rel)+" as it is") {
				t.Errorf("apply does not say that it left the value:\n%s", out)
			}
			check("after apply")
			mustRun(t, runVerify)
			mustRun(t, runApply, "--no-review", "--json")
			check("after a second apply")
			mustRun(t, runRemove, "--force")
			check("after remove")
		})
	}
}

func TestAgentTeamsEnv_OwnValueGoesWhenSwitchedOffAndOnRemove(t *testing.T) {
	rel := filepath.Join(".claude", "settings.json")
	env := func(project string) any {
		return readExact(t, filepath.Join(project, rel)).(map[string]any)["env"]
	}
	project := setupHooksProject(t, map[string]string{rel: `{"env":{"A":"b"}}`})
	user := map[string]any{"A": "b"}
	for _, off := range []func(){
		func() { setAgentTeams(t, project, false); mustRun(t, runApply, "--no-review") },
		func() { mustRun(t, runRemove, "--force") },
	} {
		setAgentTeams(t, project, true)
		mustRun(t, runApply, "--no-review")
		mustRun(t, runVerify)
		if got, want := env(project), (map[string]any{"A": "b", agentTeamsVar: "1"}); !reflect.DeepEqual(got, any(want)) {
			t.Fatalf("switched on, env = %v, want %v", got, want)
		}
		off()
		if got := env(project); !reflect.DeepEqual(got, any(user)) {
			t.Errorf("switched off, env = %v, want %v", got, user)
		}
	}
}

func TestAgentTeamsEnv_RecordGoesWhenTheUserTookTheValueOut(t *testing.T) {
	project := setupHooksProject(t, nil)
	setAgentTeams(t, project, true)
	mustRun(t, runApply, "--no-review")
	settings := filepath.Join(project, ".claude", "settings.json")
	doc := readExact(t, settings).(map[string]any)
	delete(doc, "env")
	data, _ := json.Marshal(doc)
	writeUserFile(t, settings, string(data))

	setAgentTeams(t, project, false)
	mustRun(t, runApply, "--no-review")
	for _, a := range planActions(t) {
		if a.Component == domain.ComponentAgentTeams && a.Action != domain.ActionSkip {
			t.Errorf("still planned after apply: %+v", a)
		}
	}
	if record, _ := os.ReadFile(filepath.Join(project, ".squadai", "managed.json")); strings.Contains(string(record), agentTeamsVar) {
		t.Errorf("record still names the value:\n%s", record)
	}
}

func TestUserHooks_BlankFilesAndByteOrderMarksTakeHooks(t *testing.T) {
	const bom = "\uFEFF"
	files := []string{filepath.Join(".claude", "settings.json"), filepath.Join(".codex", "hooks.json")}
	for name, before := range map[string]string{
		"empty": "", "whitespace": "\n\n", "mark only": bom, "mark and settings": bom + "{\n  \"model\": \"opus\"\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			project := setupHooksProject(t, map[string]string{files[0]: before, files[1]: before})
			setAgentTeams(t, project, true)
			mustRun(t, runApply, "--no-review")
			first := map[string]string{}
			for _, rel := range files {
				now := readFile(t, rel)
				first[rel] = now
				if !strings.Contains(now, "squadai budget-hook") || strings.HasPrefix(now, bom) != strings.HasPrefix(before, bom) ||
					strings.Contains(now, "opus") != strings.Contains(before, "opus") {
					t.Errorf("%s holds\n%q", rel, now)
				}
			}
			if !strings.Contains(first[files[0]], agentTeamsVar) {
				t.Error("Agent Teams was not switched on")
			}
			mustRun(t, runApply, "--no-review", "--json")
			for _, rel := range files {
				if again := readFile(t, rel); again != first[rel] {
					t.Errorf("a second apply changed %s to\n%s", rel, again)
				}
			}
			mustRun(t, runVerify, "--ci")

			mustRun(t, runRemove, "--force")
			for _, rel := range files {
				if now := readFile(t, rel); strings.Contains(now, "squadai") || strings.Contains(now, agentTeamsVar) || strings.Contains(before, "opus") && now != before {
					t.Errorf("after remove %s holds %q, was %q", rel, now, before)
				}
			}
		})
	}
}

func TestUserHooks_CommentedFileFailsCIOnlyWhileTheHooksAreMissing(t *testing.T) {
	files := []string{filepath.Join(".claude", "settings.json"), filepath.Join(".codex", "hooks.json")}
	project := setupHooksProject(t, nil)
	setAgentTeams(t, project, true)
	mustRun(t, runApply, "--no-review")
	for _, rel := range files {
		writeUserFile(t, rel, "// mine\n"+readFile(t, rel))
	}
	report := mustRun(t, runVerify, "--ci")
	for _, rel := range files {
		if found := linesWith(report, "[WARN]", rel, "line 1", "comment"); len(found) != 1 || strings.Contains(found[0], "missing") {
			t.Errorf("verify --ci says about %s: %q", rel, found)
		}
	}

	for _, rel := range files {
		writeUserFile(t, rel, "{\n// mine\n}\n")
	}
	report, err := runVerifyOutput("--ci")
	if exitCodeOf(err) != exitcode.Drift {
		t.Errorf("verify --ci: %v, want exit code %d", err, exitcode.Drift)
	}
	for _, rel := range files {
		if len(linesWith(report, "[FAIL]", rel, "line 2", "missing from it", "SquadAI's hooks")) != 1 {
			t.Errorf("verify --ci does not say that %s lacks the hooks:\n%s", rel, report)
		}
	}
	if len(linesWith(report, "[FAIL]", files[0], agentTeamsVar)) != 1 {
		t.Errorf("verify --ci does not say that Agent Teams is missing:\n%s", report)
	}
}
