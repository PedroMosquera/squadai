package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// denyInOpenCode sets up a project for OpenCode on a machine whose own OpenCode file has rules.
func denyInOpenCode(t *testing.T, rules string) (project string) {
	t.Helper()
	home, project := initProjectForSelection(t, "opencode")
	global := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(global), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(rules), 0644); err != nil {
		t.Fatal(err)
	}
	return project
}

func reviewAnswers(t *testing.T, answer func(domain.Conflict) bool) (asked *[]domain.Conflict) {
	t.Helper()
	asked = &[]domain.Conflict{}
	hook, tty := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = hook, tty })
	IsTTYHook = func() bool { return true }
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		yes := map[string]map[string]bool{}
		for _, e := range entries {
			for _, c := range e.Conflicts {
				*asked = append(*asked, c)
				if yes[e.TargetPath] == nil {
					yes[e.TargetPath] = map[string]bool{}
				}
				if answer(c) {
					yes[e.TargetPath][c.Key] = true
				}
			}
		}
		return domain.ReviewDecision{Confirmed: true, Policy: domain.ApplyPolicy{Overrides: yes}}, nil
	}
	return asked
}

func openCodeFileText(t *testing.T, project string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(project, "opencode.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestApply_AC_12_StopsBeforeItWeakensAGlobalDeny(t *testing.T) {
	for _, flags := range [][]string{{"--no-review"}, {"--json"}, {"--no-review", "--overwrite-unmanaged"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			project := denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
			global := filepath.Join("~", ".config", "opencode", "opencode.json")
			for run := 1; run <= 2; run++ {
				var out bytes.Buffer
				err := RunApply(flags, &out)
				var known *exitcode.AppError
				if !errors.As(err, &known) || known.Code != exitcode.Precondition {
					t.Fatalf("run %d returned %v, want the code %d", run, err, exitcode.Precondition)
				}
				if !strings.Contains(known.Msg, global) || !strings.Contains(known.Hint, "review") {
					t.Errorf("run %d says %q and %q, want the file with the deny and the way to confirm", run, known.Msg, known.Hint)
				}
				if strings.Contains(openCodeFileText(t, project), "git push") {
					t.Errorf("run %d wrote SquadAI's rules:\n%s", run, openCodeFileText(t, project))
				}
				if _, err := os.Stat(filepath.Join(project, "AGENTS.md")); err != nil {
					t.Errorf("run %d did not write the rest: %v", run, err)
				}
			}
		})
	}
}

func TestApply_AC_12_WritesTheRulesAfterAYesAndDoesNotAskAgain(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
	asked := reviewAnswers(t, func(domain.Conflict) bool { return true })
	var out bytes.Buffer
	if err := RunApply(nil, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	written := openCodeFileText(t, project)
	if len(*asked) != 1 || !strings.Contains(written, "git push --force*") {
		t.Fatalf("asked %+v and wrote\n%s", *asked, written)
	}
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("the next apply returned %v", err)
	}
	if again := openCodeFileText(t, project); again != written {
		t.Errorf("the next apply changed the file:\n%s\nto\n%s", written, again)
	}
	if err := RunVerify([]string{"--ci"}, &out); err != nil {
		t.Errorf("verify --ci returned %v\n%s", err, out.String())
	}
}

func TestApply_AC_12_SaysItOnceAboveTheError(t *testing.T) {
	denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
	var out bytes.Buffer
	err := RunApply([]string{"--no-review"}, &out)
	if err == nil {
		t.Fatal("apply returned no error")
	}
	if n := strings.Count(out.String(), "left SquadAI's permission rules out"); n != 1 {
		t.Errorf("the output says it %d times:\n%s", n, out.String())
	}
	var known *exitcode.AppError
	if !errors.As(err, &known) || strings.Count(known.Hint, "run 'squadai apply' in a terminal") != 1 || !strings.Contains(known.Hint, "docs/troubleshooting.md") {
		t.Errorf("apply returned %v, want the ways to go on in its hint", err)
	}
}

func TestVerifyAndDiff_AC_12_SayHowToGoOnAfterAStop(t *testing.T) {
	denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
		t.Fatal("apply returned no error")
	}
	for name, run := range map[string]func([]string, *bytes.Buffer) error{
		"verify":          func(args []string, out *bytes.Buffer) error { return RunVerify(args, out) },
		"verify --strict": func(_ []string, out *bytes.Buffer) error { return RunVerify([]string{"--strict"}, out) },
		"diff":            func(args []string, out *bytes.Buffer) error { return RunDiff(args, out) },
	} {
		var out bytes.Buffer
		err := run(nil, &out)
		for _, way := range []string{"To accept SquadAI's rules, run 'squadai apply' in a terminal", "To go without SquadAI's permission rules, in every tool and for everybody on the project, set "} {
			if strings.Count(out.String(), way) != 1 {
				t.Errorf("%s returned %v and does not say once %q:\n%s", name, err, way, out.String())
			}
		}
	}
}

func TestApply_AC_12_TheJSONReportIsNoSuccessWhenTheRulesWait(t *testing.T) {
	for rules, want := range map[string]bool{`{"permission": {"bash": "deny"}}`: false, `{}`: true} {
		denyInOpenCode(t, rules)
		var out bytes.Buffer
		err := RunApply([]string{"--json"}, &out)
		var report domain.ApplyReport
		if bad := json.Unmarshal(out.Bytes(), &report); bad != nil {
			t.Fatalf("the report is no JSON: %v\n%s", bad, out.String())
		}
		if report.Success != want || (err == nil) != want {
			t.Errorf("next to %s the report says success %v and apply returns %v, want both to say %v", rules, report.Success, err, want)
		}
		if report.BackupID == "" || len(report.Steps) == 0 {
			t.Errorf("next to %s the report lacks the backup or the steps:\n%s", rules, out.String())
		}
	}
}

func TestVerifyCI_AC_12_DoesNotReadFoldersAboveAProjectWithoutGit(t *testing.T) {
	project := denyInOpenCode(t, `{}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(project, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	check := func() string {
		var out bytes.Buffer
		if err := RunVerify([]string{"--ci"}, &out); err == nil {
			t.Errorf("verify --ci returned no error without the file:\n%s", out.String())
		}
		return out.String()
	}
	alone := check()
	above := filepath.Join(filepath.Dir(project), "opencode.json")
	if err := os.WriteFile(above, []byte(`{"permission": {"bash": "deny"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if got := check(); got != alone {
		t.Errorf("a file above the project changes what verify --ci says from\n%s\nto\n%s", alone, got)
	}
	if err := os.Remove(above); err != nil {
		t.Fatal(err)
	}
	own := `{"permission": {"read": {"docs/**": "allow", "**/.env*": "deny"}}}`
	if err := os.WriteFile(filepath.Join(project, "opencode.jsonc"), []byte(own), 0644); err != nil {
		t.Fatal(err)
	}
	if got := check(); !strings.Contains(got, "opencode.jsonc") {
		t.Errorf("verify --ci does not name the file of the project with the stricter rule:\n%s", got)
	}
}

func TestApply_AC_12_SeesWhatTheHomeFolderInARuleMeans(t *testing.T) {
	for _, start := range []string{"~/", "$HOME/"} {
		project := denyInOpenCode(t, `{}`)
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		rules := fmt.Sprintf(`{"permission": {"read": {%q: "allow", "**/.env*": "deny", %q: "deny"}}}`, start+"app/.env", "?"+start[1:]+"app/.env")
		if err := os.WriteFile(filepath.Join(project, "opencode.jsonc"), []byte(rules), 0644); err != nil {
			t.Fatal(err)
		}
		var known *exitcode.AppError
		if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.As(err, &known) || known.Code != exitcode.Precondition {
			t.Errorf("next to %s apply returned %v, want a stop: %s/app/.env was denied", rules, err, home)
		} else if want := `read "**/.env*"`; !strings.Contains(known.Msg, want) {
			t.Errorf("next to %s apply says %q, want the rule %s", rules, known.Msg, want)
		}
	}
}

func TestApply_AC_12_ANumberThatIsTooLargeHidesNoRules(t *testing.T) {
	project := denyInOpenCode(t, `{"provider": {"x": {"options": {"limit": 1e400}}}, "permission": {"bash": "deny"}}`)
	var known *exitcode.AppError
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.As(err, &known) || known.Code != exitcode.Precondition {
		t.Errorf("apply returned %v, want a stop:\n%s", err, openCodeFileText(t, project))
	}
}

func TestApply_AC_12_SeesThatOpenCodeReadsWholeNumbersFirst(t *testing.T) {
	for _, tc := range []struct {
		global string
		files  map[string]string
		want   int
	}{
		{`{}`, map[string]string{"opencode.jsonc": `{"permission": {"*": {"123": "allow"}, "read": {"*": "deny", "123": "allow"}}}`}, exitcode.Precondition},
		{`{}`, map[string]string{"opencode.jsonc": `{"permission": {"*": {"x": "allow"}, "read": {"*": "deny", "x": "allow"}}}`}, 0},
		{`{"permission": {"read": {"*": "deny", "123": "allow"}}}`, map[string]string{"opencode.json": `{"permission": {"read": "ask"}}`}, 0},
		{`{"permission": {"read": {"*": "deny", "x": "allow"}}}`, map[string]string{"opencode.json": `{"permission": {"read": "ask"}}`}, exitcode.Precondition},
	} {
		project := denyInOpenCode(t, tc.global)
		for name, content := range tc.files {
			if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
		got := 0
		var known *exitcode.AppError
		if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); errors.As(err, &known) {
			got = known.Code
		} else if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s then %s: apply exits with %d, want %d", tc.global, tc.files, got, tc.want)
		}
	}
}

func TestVerifyCI_AC_12_DoesNotFollowALinkOutOfTheRepository(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"*": "allow", "bash": {"sudo rm canary": "deny"}}}`)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".git/objects", ".git/refs", ".git/HEAD", ".opencode"} {
		if err := os.MkdirAll(filepath.Join(project, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	global := filepath.Join(home, ".config", "opencode", "opencode.json")
	check := func() string {
		var out bytes.Buffer
		if err := RunVerify([]string{"--ci"}, &out); err == nil {
			t.Error("verify --ci returned no error before the first apply")
		}
		return out.String()
	}
	alone := check()
	for _, link := range []string{"opencode.jsonc", ".opencode/opencode.json"} {
		path := filepath.Join(project, link)
		if err := os.Symlink(global, path); err != nil {
			t.Skip(err)
		}
		if got := check(); got != alone {
			t.Errorf("the link %s changes what verify --ci says from\n%s\nto\n%s", link, alone, got)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVerifyCI_AC_12_SaysHowToGoOnWithADenyOfTheRepository(t *testing.T) {
	project := denyInOpenCode(t, `{}`)
	sub := filepath.Join(project, "app")
	if err := os.Rename(filepath.Join(project, ".squadai"), filepath.Join(t.TempDir(), "squadai")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"app", ".git/objects", ".git/refs", ".git/HEAD"} {
		if err := os.MkdirAll(filepath.Join(project, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "opencode.json"), []byte(`{"permission": {"bash": "deny"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if err := RunInit([]string{"--agents=opencode", "--mcp=none"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
		t.Fatal("apply returned no error")
	}
	var out bytes.Buffer
	if err := RunVerify([]string{"--ci"}, &out); err == nil || !strings.Contains(out.String(), "To go without SquadAI's permission rules") || strings.Contains(out.String(), "by hand") {
		t.Errorf("verify --ci returned %v and does not say how to go on:\n%s", err, out.String())
	}
}

func TestApply_AC_12_ANoInTheReviewKeepsTheRulesOut(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
	asked := reviewAnswers(t, func(domain.Conflict) bool { return false })
	var out bytes.Buffer
	if err := RunApply(nil, &out); err == nil {
		t.Error("apply returned no error although SquadAI's rules are missing")
	}
	if len(*asked) != 1 || strings.Contains(openCodeFileText(t, project), "git push") {
		t.Errorf("asked %+v and wrote\n%s", *asked, openCodeFileText(t, project))
	}
}

// settingsOf sets what project.json asks for in opencode.json.
func settingsOf(t *testing.T, project, settings string) {
	t.Helper()
	var values map[string]any
	if err := json.Unmarshal([]byte(settings), &values); err != nil {
		t.Fatal(err)
	}
	changeProject(t, project, func(cfg map[string]any) {
		cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
		cfg["adapters"].(map[string]any)["opencode"].(map[string]any)["settings"] = values
	})
}

func changeProject(t *testing.T, project string, change func(cfg map[string]any)) {
	t.Helper()
	path := filepath.Join(project, ".squadai", "project.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	change(cfg)
	if data, err = json.Marshal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

const denyBash = `{"permission": {"bash": "deny"}}`

func TestApply_AC_12_StopsWhenTheSettingsDropTheProjectsDeny(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	settingsOf(t, project, denyBash)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatalf("the project denies the same, but apply returned %v", err)
	}
	path := filepath.Join(project, "opencode.json")
	older := strings.Replace(openCodeFileText(t, project), `".env*": "deny",`, "", 1)
	if err := os.WriteFile(path, []byte(older), 0644); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	if err := RunApply([]string{"--no-review"}, &out); !errors.Is(err, ErrRulesLeftOut) {
		t.Errorf("apply returned %v, want it to stop", err)
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "git push") || !strings.Contains(text, "autoupdate") {
		t.Errorf("wrote\n%s", text)
	}
}

func TestApply_C_1_TheWaysOfTheHintAboutTheSettingsWork(t *testing.T) {
	const back, without = "To keep your rules, undo the change to the settings in .squadai/project.json. ", "To go without SquadAI's permission rules, in every tool and for everybody on the project, "
	for name, tc := range map[string]struct{ global, settings, way string }{
		"put them back":                        {`{"permission": {"bash": "deny", "read": "deny"}}`, `{"permission": {"bash": {"*": "ask"}, "read": "deny"}}`, back},
		"go without":                           {`{"permission": {"bash": "deny", "read": "deny"}}`, `{"permission": {"bash": {"*": "ask"}, "read": "deny"}}`, without},
		"go without, with rules that went too": {`{"permission": {"read": "ask"}}`, `{"permission": {"read": {"*": "ask"}}}`, without},
	} {
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, tc.global)
			settingsOf(t, project, tc.settings)
			if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			settingsOf(t, project, `{"tools": {"bash": false}}`) // and with it, SquadAI's rules for bash
			var known *exitcode.AppError
			if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.As(err, &known) || !strings.Contains(known.Hint, tc.way) {
				t.Fatalf("apply returned %v, want the way in its hint", err)
			}
			if tc.way == back {
				settingsOf(t, project, tc.settings)
			} else {
				goWithout(t, project, known.Hint)
			}
			if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
				t.Errorf("after that, apply returned %v", err)
			}
			if text := openCodeFileText(t, project); tc.way == without && (strings.Contains(text, "git push") || strings.Contains(text, "secrets")) {
				t.Errorf("after %q it has\n%s", known.Hint, text)
			}
		})
	}
}

func TestApply_C_1_StopsWhenTheSettingsUncoverSquadAIsRules(t *testing.T) {
	for name, tc := range map[string]struct{ global, settings string }{
		"a question for everything": {`{"permission": {"bash": "ask"}}`, `{"permission": {"bash": {"*": "ask"}}}`},
		"a word":                    {denyBash, `{"permission": {"bash": "ask"}}`},
		"files":                     {`{"permission": {"read": "ask"}}`, `{"permission": {"read": {"*": "ask"}}}`},
	} {
		const instead = "choose them in the review. To keep your rules, undo the change to the settings in .squadai/project.json. To go without "
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, tc.global)
			settingsOf(t, project, tc.settings)
			var out bytes.Buffer
			if err := RunApply([]string{"--no-review"}, &out); err != nil {
				t.Fatalf("nothing gets weaker with these settings, but apply returned %v", err)
			}
			with := openCodeFileText(t, project)
			settingsOf(t, project, `{"autoupdate": false}`)
			for range 2 {
				err := RunApply([]string{"--no-review"}, &out)
				if !errors.Is(err, ErrRulesLeftOut) || !strings.Contains(err.Error(), "left the settings and rules in "+filepath.Join(project, "opencode.json")+" as they are") {
					t.Errorf("apply returned %v, want it to stop", err)
				}
				var known *exitcode.AppError
				if !errors.As(err, &known) || !strings.Contains(known.Hint, instead) {
					t.Errorf("the hint of %v does not name both ways to go on", err)
				}
				if text := openCodeFileText(t, project); text != with {
					t.Errorf("wrote\n%s", text)
				}
			}
			asked := reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
			if err := RunApply(nil, &out); err != nil {
				t.Errorf("after a yes: %v", err)
			}
			text := openCodeFileText(t, project)
			if len(*asked) != 1 || strings.Contains(text, `"*"`) || !strings.Contains(text, "autoupdate") || !strings.Contains(text, "git push") {
				t.Errorf("asked %+v and wrote\n%s", *asked, text)
			}
			if err := RunApply([]string{"--no-review"}, &out); err != nil {
				t.Errorf("after the yes, apply returned %v", err)
			}
		})
	}
}

func TestApply_C_1_NoFlagTakesAwaySettingsThatWaitForAYes(t *testing.T) {
	for name, tc := range map[string]struct {
		flags  []string
		review bool
	}{
		"without a review": {flags: []string{"--overwrite-unmanaged", "--no-review"}},
		"as JSON":          {flags: []string{"--overwrite-unmanaged", "--json"}},
		"without a yes":    {flags: []string{"--overwrite-unmanaged"}, review: true},
	} {
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, `{"permission": {"bash": "ask"}}`)
			path := filepath.Join(project, "opencode.json")
			if err := os.WriteFile(path, []byte(`{"permission": {"edit": "deny"}}`), 0644); err != nil {
				t.Fatal(err)
			}
			settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}, "edit": "ask"}}`)
			if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			with := openCodeFileText(t, project)
			settingsOf(t, project, `{"permission": {"edit": "ask"}}`)
			if tc.review {
				reviewAnswers(t, func(domain.Conflict) bool { return false })
			}
			if err := RunApply(tc.flags, &bytes.Buffer{}); !errors.Is(err, ErrRulesLeftOut) {
				t.Errorf("apply returned %v, want it to stop", err)
			}
			if text := openCodeFileText(t, project); text != with {
				t.Errorf("nobody said yes, but it wrote\n%s\ninstead of\n%s", text, with)
			}
		})
	}
}

func TestApply_AC_12_OtherSettingsAreNoReasonToAskAgain(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "{env:BASH_RULE}"}}`)
	settingsOf(t, project, `{"autoupdate": true}`)
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	var out bytes.Buffer
	if err := RunApply(nil, &out); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("no rule changes, but apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, `"autoupdate": false`) {
		t.Errorf("wrote\n%s", text)
	}
}

func TestApply_AC_12_ASettingThatSwitchesTheToolOffUncoversNothing(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "deny"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}}}`)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"tools": {"bash": false}}`)
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("SquadAI's rules for the tool go, but apply returned %v", err)
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "git push") || !strings.Contains(text, `"bash": false`) {
		t.Errorf("it has\n%s", text)
	}
}

func TestApply_C_1_StopsWhenRulesThatShouldGoStayUncovered(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "deny", "read": "deny"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}, "read": "deny"}}`)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	was := openCodeFileText(t, project)
	settingsOf(t, project, `{"tools": {"bash": false}}`)
	if err := RunApply([]string{"--no-review"}, &out); !errors.Is(err, ErrRulesLeftOut) {
		t.Errorf("apply returned %v", err)
	}
	if text := openCodeFileText(t, project); text != was {
		t.Errorf("the rules about files wait, and those for the tool stay with them, but it wrote\n%s", text)
	}
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &out); err != nil {
		t.Errorf("after a yes: %v", err)
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "git push") || !strings.Contains(text, "secrets") || !strings.Contains(text, `"bash": false`) {
		t.Errorf("after the yes it has\n%s", text)
	}
}

func TestApply_AC_12_AYesHoldsForSettingsThatUncoverNothingMore(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	settingsOf(t, project, `{"autoupdate": true}`)
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	var out bytes.Buffer
	if err := RunApply(nil, &out); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"permission": {"webfetch": "ask"}}`)
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("the answers for bash stay the same, but apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, "webfetch") {
		t.Errorf("wrote\n%s", text)
	}
}

// settingGone sets up a project where a setting goes that kept bash as strict as the global file,
// and where Claude Code gets a setting and both tools a server in the same run.
func settingGone(t *testing.T) (home, project string) {
	t.Helper()
	project = denyInOpenCode(t, `{"permission": {"bash": "ask"}}`)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0755); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}}}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	changeProject(t, project, func(cfg map[string]any) {
		cfg["adapters"].(map[string]any)["claude-code"] = map[string]any{"enabled": true, "settings": map[string]any{"cleanupPeriodDays": 9}}
		cfg["mcp"] = map[string]any{"another": map[string]any{"type": "stdio", "command": []string{"another-server"}, "enabled": true}}
	})
	return home, project
}

// goWithout does what the text says for going without SquadAI's permission rules.
func goWithout(t *testing.T, project, text string) {
	t.Helper()
	_, list, there := strings.Cut(text, "delete them from \"permission\" in the project's opencode.json: ")
	if !there {
		t.Fatalf("no list of rules to delete in %q", text)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(openCodeFileText(t, project)), &doc); err != nil {
		t.Fatal(err)
	}
	rules := doc["permission"].(map[string]any)
	for _, part := range strings.Split(strings.TrimSuffix(strings.SplitN(list, "\n", 2)[0], "."), ", and ") {
		if tool, all := strings.CutPrefix(part, "the whole section "); all {
			delete(rules, strings.Trim(tool, `"`))
			continue
		}
		patterns, tool, _ := strings.Cut(part, " in ")
		for _, pattern := range strings.Split(patterns, ", ") {
			delete(rules[strings.Trim(tool, `"`)].(map[string]any), strings.Trim(pattern, `"`))
		}
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "opencode.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	permissionsOff(t, project)
}

func permissionsOff(t *testing.T, project string) {
	t.Helper()
	changeProject(t, project, func(cfg map[string]any) {
		cfg["components"].(map[string]any)["permissions"].(map[string]any)["enabled"] = false
	})
}

func TestApply_AC_12_TheWayWithoutRulesThatAreThereWorks(t *testing.T) {
	home, project := settingGone(t)
	if err := os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte(`{"permission": {"bash": "{env:ANSWER}"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	err := RunApply([]string{"--no-review"}, &bytes.Buffer{})
	var known *exitcode.AppError
	if !errors.As(err, &known) {
		t.Fatalf("apply returned %v", err)
	}
	goWithout(t, project, known.Hint)
	for range 2 {
		if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
			t.Errorf("after the advice, apply returned %v", err)
		}
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "git push") || strings.Contains(text, "secrets") || strings.Contains(text, `"*"`) || !strings.Contains(text, "autoupdate") {
		t.Errorf("after the advice it has\n%s", text)
	}
	var out bytes.Buffer
	if err := RunVerify(nil, &out); err != nil || strings.Contains(out.String(), "weaken") {
		t.Errorf("verify: %v\n%s", err, out.String())
	}
}

func TestApply_AC_12_TheWayWithoutRulesNamesTheOnesOfASwitchedOffTool(t *testing.T) {
	project := denyInOpenCode(t, "{}")
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	// The user switches bash off in the project, and the rules about files are gone.
	changed := strings.Replace(openCodeFileText(t, project), `".env*": "deny",`, "", 1)
	changed = strings.Replace(changed, `"permission": {`, `"tools": {"bash": false}, "permission": {`, 1)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{filepath.Join(project, "opencode.json"): changed, filepath.Join(home, ".config", "opencode", "opencode.json"): `{"permission": {"read": "{env:ANSWER}"}}`} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var known *exitcode.AppError
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.As(err, &known) {
		t.Fatalf("apply returned %v", err)
	}
	goWithout(t, project, known.Hint)
	if text := openCodeFileText(t, project); strings.Contains(text, "git push") || strings.Contains(text, "secrets") {
		t.Errorf("after %q it has\n%s", known.Hint, text)
	}
}

func TestVerify_AC_12_ARuleOfTheSettingsIsNotSquadAIs(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	settingsOf(t, project, `{"permission": {"bash": {"git rebase*": "ask", "npm run *": "ask"}}}`)
	var known *exitcode.AppError
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.As(err, &known) {
		t.Fatalf("apply returned %v, want it to stop", err)
	}
	if strings.Contains(known.Hint, "git rebase") {
		t.Errorf("apply would write it again, but %q names it", known.Hint)
	}
	permissionsOff(t, project)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Errorf("without SquadAI's rules, apply returned %v", err)
	}
	var out bytes.Buffer
	if err := RunVerify(nil, &out); err != nil || strings.Contains(out.String(), "permissions-weaken-another-file") {
		t.Errorf("verify returned %v and blames SquadAI's rules:\n%s", err, out.String())
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, "git rebase*") || strings.Contains(text, "git push") {
		t.Errorf("wrote\n%s", text)
	}
}

func TestApply_C_1_StopsWithThePermissionsOffToo(t *testing.T) {
	_, project := settingGone(t)
	with := openCodeFileText(t, project)
	permissionsOff(t, project)
	for range 2 {
		if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.Is(err, ErrRulesLeftOut) {
			t.Errorf("SquadAI's rules stay in the file, but apply returned %v", err)
		}
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, `"*": "ask"`) || strings.Contains(text, "autoupdate") {
		t.Errorf("wrote\n%s\ninstead of\n%s", text, with)
	}
	asked := reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &bytes.Buffer{}); err != nil {
		t.Errorf("after a yes: %v", err)
	}
	if text := openCodeFileText(t, project); len(*asked) != 1 || strings.Contains(text, `"*"`) || !strings.Contains(text, "autoupdate") {
		t.Errorf("asked %+v and wrote\n%s", *asked, text)
	}
	var out bytes.Buffer
	if err := RunVerify(nil, &out); err != nil || !strings.Contains(out.String(), "permissions-weaken-another-file") {
		t.Errorf("verify: %v\n%s", err, out.String())
	}
}

func TestApply_C_1_KeepingAValueInTheReviewUncoversNoRulesWithThePermissionsOff(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"*": "allow", "bash": "ask"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}}}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "opencode.json")
	mine := strings.Replace(openCodeFileText(t, project), `"permission": {`, `"permission": {"*": "allow",`, 1)
	if err := os.WriteFile(path, []byte(mine), 0644); err != nil {
		t.Fatal(err)
	}
	permissionsOff(t, project)
	settingsOf(t, project, `{"permission": {"*": "ask"}}`)
	asked := reviewAnswers(t, func(domain.Conflict) bool { return false })
	err := RunApply(nil, &bytes.Buffer{})
	if len(*asked) != 1 || !errors.Is(err, ErrRulesLeftOut) {
		t.Errorf("asked %+v and returned %v, want it to stop", *asked, err)
	}
	if text := openCodeFileText(t, project); text != mine {
		t.Errorf("SquadAI's rules decide alone in OpenCode 1 now:\n%s", text)
	}
}

func TestReviewEntries_C_1_ShowWhatWaits(t *testing.T) {
	settingGone(t)
	var shown []domain.PreviewEntry
	hook, tty := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = hook, tty })
	IsTTYHook = func() bool { return true }
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			if len(e.Conflicts) > 0 {
				shown = append(shown, e)
			}
		}
		return domain.ReviewDecision{}, nil
	}
	if err := RunApply(nil, &bytes.Buffer{}); err != nil && !errors.Is(err, ErrApplyCanceled) {
		t.Fatal(err)
	}
	if len(shown) != 1 || shown[0].Component != domain.ComponentSettings || !strings.Contains(shown[0].Diff, "autoupdate") {
		t.Errorf("a yes writes the settings too, but the review shows %+v", shown)
	}
}

func TestApply_C_1_OnlyTheSettingsOfThatFileWait(t *testing.T) {
	_, project := settingGone(t)
	err := RunApply([]string{"--no-review"}, &bytes.Buffer{})
	if !errors.Is(err, ErrRulesLeftOut) || !strings.Contains(err.Error(), "left the settings and rules in "+filepath.Join(project, "opencode.json")+" as they are") {
		t.Errorf("apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, `"*": "ask"`) || strings.Contains(text, "autoupdate") || !strings.Contains(text, "another-server") {
		t.Errorf("the server goes in and the settings wait, but it has\n%s", text)
	}
	if data, err := os.ReadFile(filepath.Join(project, ".claude", "settings.json")); err != nil || !strings.Contains(string(data), "cleanupPeriodDays") {
		t.Errorf("the settings of Claude Code: %v\n%s", err, data)
	}
}

func TestApply_AC_12_NewSettingsGoInNextToAFileThatIsNotClear(t *testing.T) {
	for name, off := range map[string]bool{"with the permissions": false, "without the permissions": true} {
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, `{"permission": {"bash": "{env:BASH_RULE}"}}`)
			settingsOf(t, project, `{"permission": {"read": {".env*": "deny", "docs/**": "deny"}}}`)
			if off {
				permissionsOff(t, project)
			}
			err := RunApply([]string{"--no-review"}, &bytes.Buffer{})
			if off && err != nil || !off && !strings.Contains(fmt.Sprint(err), "left SquadAI's permission rules out") {
				t.Errorf("apply returned %v", err)
			}
			if text := openCodeFileText(t, project); !strings.Contains(text, "docs/**") {
				t.Errorf("no setting went, but it has\n%s", text)
			}
		})
	}
}

func TestApply_C_1_RulesThatStayWithThePermissionsOffDecide(t *testing.T) {
	_, project := settingGone(t)
	settingsOf(t, project, `{"tools": {"bash": false}}`)
	permissionsOff(t, project)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.Is(err, ErrRulesLeftOut) {
		t.Errorf("apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, `"*": "ask"`) || strings.Contains(text, "tools") {
		t.Errorf("wrote\n%s", text)
	}
}

func TestApply_AC_12_ARuleOfTheProjectIsNotSquadAIs(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": {"git *": "deny"}}}`)
	settingsOf(t, project, `{"permission": {"bash": {"git rebase*": "ask"}}}`)
	err := RunApply([]string{"--no-review"}, &bytes.Buffer{})
	if !strings.Contains(fmt.Sprint(err), "left SquadAI's permission rules out") {
		t.Errorf("apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, "git rebase*") {
		t.Errorf("no setting went, but it has\n%s", text)
	}
}

func TestApply_AC_12_AnotherRuleGoesInNextToAFileThatIsNotClear(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "{env:BASH_RULE}"}}`)
	settingsOf(t, project, `{"autoupdate": false}`)
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"permission": {"bash": {"npm publish*": "deny"}}}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
		t.Errorf("nothing went, but apply returned %v", err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, "npm publish*") {
		t.Errorf("it has\n%s", text)
	}
}

func TestApply_C_1_StopsForASettingThatGoesNextToAFileThatIsNotClear(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "{env:BASH_RULE}"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}}}`)
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); !errors.Is(err, ErrRulesLeftOut) {
		t.Errorf("apply returned %v", err)
	}
}

func TestApply_AC_12_ASettingThatSquadAIsRulesDoNotReplaceCanGo(t *testing.T) {
	project := denyInOpenCode(t, `{}`)
	for _, settings := range []string{`{"permission": {"bash": {"npm *": "deny"}}}`, `{"autoupdate": false}`} {
		settingsOf(t, project, settings)
		if err := RunApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
			t.Errorf("with %s: %v", settings, err)
		}
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "npm *") || !strings.Contains(text, "autoupdate") {
		t.Errorf("wrote\n%s", text)
	}
}

func TestApply_C_1_AYesToUncoveredRulesWritesTheMissingOnesToo(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "ask"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}, "read": {"*": "deny"}}}`)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	if text := openCodeFileText(t, project); strings.Contains(text, "secrets") || !strings.Contains(text, "git push") {
		t.Fatalf("the files are denied, so no rule about them is needed, but it has\n%s", text)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &out); err != nil {
		t.Fatal(err)
	}
	if text := openCodeFileText(t, project); !strings.Contains(text, "secrets") || strings.Contains(text, `"*"`) {
		t.Errorf("after the yes it has\n%s", text)
	}
}

func TestApply_C_1_TheQuestionNamesWhatTheMissingRulesLoosenToo(t *testing.T) {
	for name, tc := range map[string]struct {
		global, settings string
		want             []string
	}{
		"another tool": {`{"permission": {"bash": "ask", "read": "deny"}}`, `{"permission": {"bash": {"*": "ask"}, "read": "deny"}}`,
			[]string{`OpenCode 1 allows some of what your files ask about, such as bash "*"`, `OpenCode 1 allows some of what your files deny, such as read "*"`}},
		"a command": {`{"permission": {"read": "ask", "bash": {"*": "allow", "git push *": "deny"}}}`, `{"permission": {"read": {"*": "ask"}, "bash": {"git push *": "deny"}}}`,
			[]string{`OpenCode 1 allows some of what your files ask about, such as read "*"`, `OpenCode 1 and OpenCode 2 ask about some of what your files deny, such as bash "git push *"`}},
	} {
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, tc.global)
			settingsOf(t, project, tc.settings)
			var out bytes.Buffer
			if err := RunApply([]string{"--no-review"}, &out); err != nil {
				t.Fatal(err)
			}
			settingsOf(t, project, `{"autoupdate": false}`)
			asked := reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
			if err := RunApply(nil, &out); err != nil {
				t.Fatal(err)
			}
			for _, q := range *asked {
				for _, want := range tc.want {
					if !strings.Contains(q.IncomingValue, want) {
						t.Errorf("the question does not say %q:\n%s", want, q.IncomingValue)
					}
				}
			}
			if text := openCodeFileText(t, project); len(*asked) == 0 || !strings.Contains(text, "secrets") || !strings.Contains(text, "git push --force") {
				t.Errorf("asked %+v and wrote\n%s", *asked, text)
			}
		})
	}
}

func TestReview_C_1_AFileThatWaitsHasOnePageWithAllThatAYesWrites(t *testing.T) {
	project := denyInOpenCode(t, `{"permission": {"bash": "ask", "read": "deny"}}`)
	settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}, "read": "deny"}}`)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "opencode.json")
	mine := strings.Replace(openCodeFileText(t, project), "{", "{\n  \"autoupdate\": \"notify\",", 1)
	if err := os.WriteFile(path, []byte(mine), 0644); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	hook, tty := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = hook, tty })
	IsTTYHook = func() bool { return true }
	var pages []domain.PreviewEntry
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			if e.TargetPath == path {
				pages = append(pages, e)
			}
		}
		return domain.ReviewDecision{Confirmed: true, Policy: domain.ApplyPolicy{Overrides: map[string]map[string]bool{path: {permissions.ConsentKey: true}}}}, nil
	}
	if err := RunApply(nil, &out); err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || len(pages[0].Conflicts) != 2 || pages[0].Conflicts[0].Key != permissions.ConsentKey || pages[0].Conflicts[1].Key != "autoupdate" {
		t.Fatalf("want one page with the question and the other setting, got %+v", pages)
	}
	if now := openCodeFileText(t, project); pages[0].Diff != fileutil.UnifiedDiff(path, mine, now) || !strings.Contains(now, `"autoupdate": "notify"`) || !strings.Contains(now, "secrets") {
		t.Errorf("the page shows\n%s\nand the yes wrote\n%s", pages[0].Diff, now)
	}
}

func TestApply_C_1_AYesDoesNotCountForWhatAnotherAnswerChanges(t *testing.T) {
	for name, overwrite := range map[string]bool{"keeps the tools": false, "overwrites the tools": true} {
		t.Run(name, func(t *testing.T) {
			project := denyInOpenCode(t, `{"permission": {"bash": "ask", "read": "ask"}}`)
			settingsOf(t, project, `{"permission": {"bash": {"*": "ask"}, "read": {"*": "ask"}}}`)
			var out bytes.Buffer
			if err := RunApply([]string{"--no-review"}, &out); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(project, "opencode.json")
			var doc map[string]any
			if err := json.Unmarshal([]byte(openCodeFileText(t, project)), &doc); err != nil {
				t.Fatal(err)
			}
			doc["tools"] = map[string]any{"re*": true}
			before, _ := json.Marshal(doc)
			if err := os.WriteFile(path, before, 0644); err != nil {
				t.Fatal(err)
			}
			settingsOf(t, project, `{"tools": {"re*": false}}`)
			asked := reviewAnswers(t, func(c domain.Conflict) bool { return overwrite || c.Key == permissions.ConsentKey })
			err := RunApply(nil, &out)
			var known *exitcode.AppError
			if overwrite {
				if text := openCodeFileText(t, project); err != nil || strings.Contains(text, `"*": "ask"`) {
					t.Errorf("after a yes to the same question, apply returned %v and wrote\n%s", err, text)
				}
			} else if !errors.As(err, &known) || !strings.Contains(known.Msg, `such as read "*"`) || !strings.Contains(known.Hint, "Overwrite those values too") || openCodeFileText(t, project) != string(before) {
				t.Errorf("asked %+v, returned %v and wrote\n%s", *asked, err, openCodeFileText(t, project))
			}
		})
	}
}

func TestApply_AC_12_AsksInTheReviewForWhatTheSettingsLeave(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	settingsOf(t, project, denyBash)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	asked := reviewAnswers(t, func(c domain.Conflict) bool { return c.Key == permissions.ConsentKey })
	if err := RunApply(nil, &out); err != nil {
		t.Errorf("after a yes: %v", err)
	}
	if len(*asked) != 1 || !strings.Contains(openCodeFileText(t, project), "git push") {
		t.Errorf("asked %+v and wrote\n%s", *asked, openCodeFileText(t, project))
	}
}

func TestApply_AC_12_DoesNotAskWhenTheSettingsBringTheSameDeny(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	settingsOf(t, project, denyBash)
	asked := reviewAnswers(t, func(domain.Conflict) bool { return false })
	var out bytes.Buffer
	if err := RunApply(nil, &out); err != nil {
		t.Errorf("apply returned %v", err)
	}
	if len(*asked) != 0 {
		t.Errorf("asked %+v for a file that will deny the same", *asked)
	}
}

func TestApply_AC_12_TheReviewListsRulesThatTheSettingsLeaveRoomFor(t *testing.T) {
	project := denyInOpenCode(t, `{}`)
	settingsOf(t, project, denyBash)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	settingsOf(t, project, `{"autoupdate": false}`)
	hook, tty := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = hook, tty })
	IsTTYHook = func() bool { return true }
	var listed []domain.ActionType
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			if e.Component == domain.ComponentPermissions {
				listed = append(listed, e.Action)
			}
		}
		return domain.ReviewDecision{}, nil
	}
	if err := RunApply(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(listed, []domain.ActionType{domain.ActionUpdate}) {
		t.Errorf("the review lists %v for the permissions, want one update", listed)
	}
}

func TestApply_AC_12_NoFlagAnswersInTheReview(t *testing.T) {
	denyInOpenCode(t, denyBash)
	hook, tty := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = hook, tty })
	IsTTYHook = func() bool { return true }
	var asked []domain.Conflict
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			asked = append(asked, e.Conflicts...)
		}
		return domain.ReviewDecision{}, nil
	}
	var out bytes.Buffer
	if err := RunApply([]string{"--overwrite-unmanaged"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0].Overwrite {
		t.Errorf("the review starts with %+v, want one question without an answer", asked)
	}
}

func TestApply_AC_12_LeavesALinkedFileWithoutAnError(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	mine := filepath.Join(t.TempDir(), "opencode.json")
	if err := os.WriteFile(mine, []byte(`{"model": "mine"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, filepath.Join(project, "opencode.json")); err != nil {
		t.Skip(err)
	}
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("apply returned %v for a file that it leaves alone", err)
	}
	if !strings.Contains(out.String(), "it is a link") {
		t.Errorf("no word about the link:\n%s", out.String())
	}
}

func TestRulesAfterConsent_AC_12_OnlyAYesToThisQuestionCounts(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "opencode.json")
	yes := map[string]map[string]bool{path: {permissions.ConsentKey: true}}
	for name, tc := range map[string]struct {
		policy domain.ApplyPolicy
		other  bool
		want   bool
	}{
		"a yes":             {domain.ApplyPolicy{Overrides: yes}, false, true},
		"no answer":         {domain.ApplyPolicy{}, false, false},
		"another file":      {domain.ApplyPolicy{Overrides: map[string]map[string]bool{path + "c": yes[path]}}, false, false},
		"another key":       {domain.ApplyPolicy{Overrides: map[string]map[string]bool{path: {"permission": true}}}, false, false},
		"overwrite my keys": {domain.ApplyPolicy{OverwriteAll: true}, false, false},
		"another question":  {domain.ApplyPolicy{Overrides: yes}, true, false},
	} {
		plan, err := planApply(home, project, applyOptions{})
		if err != nil {
			t.Fatal(err)
		}
		actions := slices.Clone(plan.actions)
		for i, a := range actions {
			if a.NeedsYes() && tc.other {
				waits := *a.Waits
				waits.Question.UserValue += " and more"
				actions[i].Waits = &waits
			}
		}
		if err := plan.rulesAfterConsent(actions, tc.policy); err != nil {
			t.Fatal(err)
		}
		if waits := slices.ContainsFunc(actions, domain.PlannedAction.NeedsYes); waits == tc.want {
			t.Errorf("%s: SquadAI's rules go in: %v, want %v", name, !waits, tc.want)
		}
	}
}

func TestRulesAfterConsent_C_1_TheSettingsOfThatFileWaitAgain(t *testing.T) {
	home, project := settingGone(t)
	plan, err := planApply(home, project, applyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	actions := slices.Clone(plan.actions)
	for i, a := range actions {
		if a.NeedsYes() {
			actions[i] = a.AfterYes()
		}
	}
	if err := plan.rulesAfterConsent(actions, domain.ApplyPolicy{}); err != nil {
		t.Fatal(err)
	}
	var wait []string
	for _, a := range actions {
		if a.NeedsYes() {
			wait = append(wait, string(a.Component)+" "+a.TargetPath)
		}
	}
	path := filepath.Join(project, "opencode.json")
	if want := []string{"settings " + path, "permissions " + path}; !slices.Equal(wait, want) {
		t.Errorf("%q wait, want %q", wait, want)
	}
}

func TestApply_AC_12_TheWayWithoutSquadAIsRulesWorks(t *testing.T) {
	project := denyInOpenCode(t, denyBash)
	permissionsOff(t, project)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Errorf("%v\n%s", err, out.String())
	}
}

func TestApply_AC_12_DoesNotAskWithoutAReason(t *testing.T) {
	project := denyInOpenCode(t, `{"model": "mine", "permission": {"edit": {"*.lock": "deny"}}}`)
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err != nil || !strings.Contains(openCodeFileText(t, project), "git push --force*") {
		t.Errorf("%v\n%s", err, openCodeFileText(t, project))
	}
}
