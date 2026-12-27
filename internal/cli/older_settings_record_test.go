package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestOlderRecord_KeepsWhatTheUserAddedToDeclaredSettings(t *testing.T) {
	rel := filepath.Join(".claude", "settings.json")
	setAdapter := func(project string, on bool) {
		editProjectConfig(t, project, func(cfg map[string]any) {
			cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
			cfg["adapters"].(map[string]any)["claude-code"] = map[string]any{"enabled": on, "settings": map[string]any{
				"env":     map[string]any{"DECLARED": "1"},
				"sandbox": map[string]any{"enabled": true},
			}}
		})
	}
	for name, remove := range map[string]func(project string){
		"remove":              func(string) { mustRun(t, runRemove, "--force") },
		"remove for the tool": func(string) { mustRun(t, runRemove, "--agent=claude-code", "--force") },
		"tool switched off": func(project string) {
			setAdapter(project, false)
			mustRun(t, runApply, "--no-review", "--json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setupHooksProject(t, nil)
			setAdapter(project, true)
			mustRun(t, runApply, "--no-review", "--json")

			settings := readExact(t, filepath.Join(project, rel)).(map[string]any)
			settings["env"].(map[string]any)["MINE"] = "x"
			settings["sandbox"].(map[string]any)["mine"] = true
			data, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, filepath.Join(project, rel), string(data))

			// The record as versions up to 0.11.0 wrote it.
			path := filepath.Join(project, ".squadai", "managed.json")
			record := readExact(t, path).(map[string]any)
			entry := record["managed_files"].(map[string]any)[rel].(map[string]any)
			delete(entry, "settings")
			delete(object(entry, "managed_entries"), "env")
			entry["managed_keys"] = append(entry["managed_keys"].([]any), "env", "sandbox")
			if data, err = json.Marshal(record); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, path, string(data))

			remove(project)
			if data, err = os.ReadFile(filepath.Join(project, rel)); err != nil {
				t.Fatal(err)
			}
			left := parseJSON(t, string(data))
			if env := object(left, "env"); env["MINE"] != "x" || env["DECLARED"] != nil {
				t.Errorf("env = %v, want only what the user added", env)
			}
			if sandbox := object(left, "sandbox"); sandbox["mine"] != true || sandbox["enabled"] != nil {
				t.Errorf("sandbox = %v, want only what the user added", sandbox)
			}
		})
	}
}

// asRecordedBy0_11 rewrites the record of file as 0.11.0 left it.
func asRecordedBy0_11(t *testing.T, project, file string) {
	t.Helper()
	path := filepath.Join(project, ".squadai", "managed.json")
	record := readExact(t, path).(map[string]any)
	delete(object(object(record, "managed_files"), file), "settings")
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))
}

func TestOlderRecord_TheSetupCanChangeADeclaredRule(t *testing.T) {
	first := map[string]any{"webfetch": "ask", "bash": map[string]any{"*prod*": "deny"}}
	for name, next := range map[string]map[string]any{
		"another rule":   {"webfetch": "ask", "bash": map[string]any{"*prod*": "deny", "ls *": "allow"}},
		"a stricter one": {"webfetch": "deny", "bash": map[string]any{"*prod*": "deny"}},
		"other section":  {"webfetch": "ask", "edit": "ask", "bash": map[string]any{"*prod*": "deny"}},
	} {
		for _, mine := range []bool{false, true} {
			for _, between := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, own rule %v, apply between %v", name, mine, between), func(t *testing.T) {
					project := setUpTDD(t)
					path := filepath.Join(project, "opencode.json")
					declareForOpenCode(t, project, first)
					mustRun(t, runApply, "--no-review")
					asRecordedBy0_11(t, project, "opencode.json")
					if mine {
						writeUserFile(t, path, strings.Replace(readFile(t, path), `"*prod*": "deny"`, `"*prod*": "deny", "make *": "allow"`, 1))
					}
					if between {
						mustRun(t, runApply, "--no-review")
						passesEveryVerify(t)
					}
					declareForOpenCode(t, project, next)
					if name == "a stricter one" {
						if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
							t.Error("apply replaced a rule that nothing shows to be SquadAI's")
						}
						mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
					}
					mustRun(t, runApply, "--no-review")
					passesEveryVerify(t)
					rules := object(jsonObject(t, path), "permission")
					for section, want := range next {
						globs, isMap := want.(map[string]any)
						if !isMap && rules[section] != want {
							t.Errorf("%s = %v, want %v", section, rules[section], want)
						}
						for glob, want := range globs {
							if got := object(rules, section)[glob]; got != want {
								t.Errorf("%s %q = %v, want %v", section, glob, got, want)
							}
						}
					}
					if got := object(rules, "bash")["make *"]; mine && got != "allow" {
						t.Errorf("the rule of the user is %v", got)
					}
				})
			}
		}
	}
}

func TestOlderRecord_AsksBeforeItReplacesWhatTheUserSet(t *testing.T) {
	for _, version := range olderProjects {
		for file, mine := range map[string]string{
			".claude/settings.json": `"sandbox": {"enabled": true}`,
			"opencode.json":         `"share": "disabled"`,
		} {
			for _, between := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s %s, apply between %v", version, file, between), func(t *testing.T) {
					newMachineWithEveryTool(t)
					project := projectFrom(t, version)
					t.Chdir(project)
					path := filepath.Join(project, filepath.FromSlash(file))
					writeUserFile(t, path, strings.Replace(readFile(t, path), "{", `{"$schema": "https://example.com/schema.json", `+mine+",", 1))
					if between {
						mustRun(t, runApply, "--no-review")
					}
					before := readFile(t, path)
					editProjectConfig(t, project, func(cfg map[string]any) {
						object(cfg, "components")["settings"] = map[string]any{"enabled": true}
						object(object(cfg, "adapters"), "claude-code")["settings"] = map[string]any{"sandbox": map[string]any{"enabled": false}}
						object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"share": "auto"}
					})
					if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
						t.Error("apply did not ask")
					}
					if got := readFile(t, path); !strings.Contains(got, strings.Fields(mine)[1]) {
						t.Errorf("apply changed\n%s\nto\n%s", before, got)
					}
				})
			}
		}
	}
}

func TestOlderRecord_AsksBeforeItWeakensOrReplacesARuleOfTheUser(t *testing.T) {
	for name, tt := range map[string]struct {
		mine, declared map[string]any
	}{
		"a deny for every tool": {map[string]any{"*": "deny"}, map[string]any{"webfetch": "ask", "bash": map[string]any{"git *": "allow"}}},
		"an ask made stricter":  {map[string]any{"bash": map[string]any{"make *": "ask"}}, map[string]any{"webfetch": "ask", "bash": map[string]any{"make *": "deny"}}},
	} {
		for _, between := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, apply between %v", name, between), func(t *testing.T) {
				project := setUpTDD(t)
				path := filepath.Join(project, "opencode.json")
				declareForOpenCode(t, project, map[string]any{"webfetch": "ask"})
				mustRun(t, runApply, "--no-review")
				asRecordedBy0_11(t, project, "opencode.json")
				addRules(t, path, tt.mine)
				if between {
					mustRun(t, runApply, "--no-review")
				}
				before := readFile(t, path)
				declareForOpenCode(t, project, tt.declared)
				if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
					t.Error("apply did not ask")
				}
				if got := readFile(t, path); got != before {
					t.Errorf("apply changed\n%s\nto\n%s", before, got)
				}
			})
		}
	}
}

func TestSettings_AValueTheUserHadFirstStaysTheirsWhenTheSetupDeclaresIt(t *testing.T) {
	for _, version := range append([]string{""}, olderProjects...) {
		t.Run("from "+version, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			if version != "" {
				project = projectFrom(t, version)
			}
			t.Chdir(project)
			if version == "" {
				if err := RunInit([]string{"--methodology=tdd", everyTool, "--json"}, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), "{}")
				writeUserFile(t, filepath.Join(project, "opencode.json"), "{}")
			}
			claude, openCode := filepath.Join(project, ".claude", "settings.json"), filepath.Join(project, "opencode.json")
			writeUserFile(t, claude, strings.Replace(strings.Replace(readFile(t, claude), "{", `{"sandbox": {"enabled": true},`, 1), ",}", "}", 1))
			addRules(t, openCode, map[string]any{"webfetch": "ask"})
			declare := func(sandbox bool, webfetch string) {
				editProjectConfig(t, project, func(cfg map[string]any) {
					object(cfg, "components")["settings"] = map[string]any{"enabled": true}
					object(object(cfg, "adapters"), "claude-code")["settings"] = map[string]any{"sandbox": map[string]any{"enabled": sandbox}}
					object(object(cfg, "adapters"), "opencode")["settings"] = map[string]any{"permission": map[string]any{"webfetch": webfetch}}
				})
			}
			declare(true, "ask")
			mustRun(t, runApply, "--no-review")
			for name, change := range map[string]func(){"sandbox": func() { declare(false, "ask") }, "webfetch": func() { declare(true, "deny") }} {
				change()
				if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err == nil {
					t.Errorf("apply replaced %s of the user without a question", name)
				}
			}
			if object(jsonObject(t, claude), "sandbox")["enabled"] != true || object(jsonObject(t, openCode), "permission")["webfetch"] != "ask" {
				t.Errorf("the values of the user are gone:\n%s\n%s", readFile(t, claude), readFile(t, openCode))
			}
		})
	}
}

func TestOlderRecord_AsksWhenADroppedAllowStandsAgainstANewDeny(t *testing.T) {
	for _, between := range []bool{true, false} {
		t.Run(fmt.Sprintf("apply between %v", between), func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			declareForOpenCode(t, project, map[string]any{"webfetch": "ask", "bash": map[string]any{"ls*": "allow"}})
			mustRun(t, runApply, "--no-review")
			asRecordedBy0_11(t, project, "opencode.json")
			if between {
				mustRun(t, runApply, "--no-review")
			}
			declareForOpenCode(t, project, map[string]any{"webfetch": "ask", "bash": map[string]any{"*": "deny"}})
			var out bytes.Buffer
			if err := runApply([]string{"--no-review"}, &out); err == nil || !strings.Contains(out.String()+err.Error(), "permission.bash.ls*") {
				t.Errorf("err = %v, want a stop for the allow that stands against the new deny:\n%s", err, out.String())
			}
			mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
			text := readFile(t, path)
			if !strings.Contains(text, `"ls*": "allow"`) {
				t.Errorf("an allow that can be the user's is gone:\n%s", text)
			}
			writeUserFile(t, path, regexp.MustCompile(`,\s*"ls\*": "allow"`).ReplaceAllString(text, ""))
			mustRun(t, runApply, "--no-review")
			if effects := openCodeEffects(t, path); !strings.Contains(effects, "bash ls: deny") {
				t.Errorf("the declared deny does not count:\n%s", effects)
			}
			passesEveryVerify(t)
		})
	}
}

func TestOlderRecord_ARuleAddedToADeclaredOneCountsAsInANewProject(t *testing.T) {
	first := map[string]any{"bash": map[string]any{"git * origin*": "allow"}}
	next := map[string]any{"bash": map[string]any{"git * origin*": "allow", "git push *": "ask", "*": "deny"}}
	effects := func(upgraded bool) string {
		project := setUpTDD(t)
		if upgraded {
			declareForOpenCode(t, project, first)
			mustRun(t, runApply, "--no-review")
			asRecordedBy0_11(t, project, "opencode.json")
		}
		declareForOpenCode(t, project, next)
		mustRun(t, runApply, "--no-review")
		passesEveryVerify(t)
		return openCodeEffects(t, filepath.Join(project, "opencode.json"))
	}
	if upgraded, fresh := effects(true), effects(false); upgraded != fresh {
		t.Errorf("a new project:\n%s\nafter an upgrade:\n%s", fresh, upgraded)
	}
}

func TestOlderRecord_TheSetupCanAddAnAllowBelowItsOwnAsk(t *testing.T) {
	type rules = map[string]any
	for name, steps := range map[string][]rules{
		"in one section": {{"bash": rules{"*": "ask"}}, {"bash": rules{"*": "ask", "ls*": "allow"}}, {"bash": rules{"*": "ask", "ls*": "allow", "rm x*": "allow"}}},
		"for one tool":   {{"*": "ask"}, {"*": "ask", "webfetch": "allow"}},
		"from a word":    {{"bash": "ask"}, {"bash": rules{"*": "ask", "ls*": "allow"}}},
		"the other name": {{"bash": "ask"}, {"bash": "ask", "shell": "allow"}},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			declareForOpenCode(t, project, steps[0])
			mustRun(t, runApply, "--no-review")
			asRecordedBy0_11(t, project, "opencode.json")
			mustRun(t, runApply, "--no-review")
			for _, next := range steps[1:] {
				declareForOpenCode(t, project, next)
				mustRun(t, runApply, "--no-review")
				passesEveryVerify(t)
			}
		})
	}
}

func TestApply_AConflictNamesTheWayOut(t *testing.T) {
	for _, args := range [][]string{{"--no-review"}, {"--no-review", "--json"}} {
		project := setUpTDD(t)
		writeUserFile(t, filepath.Join(project, "opencode.json"), `{"permission": {"webfetch": "ask"}}`)
		declareForOpenCode(t, project, map[string]any{"webfetch": "deny"})
		var out bytes.Buffer
		if err := runApply(args, &out); err == nil || !strings.Contains(out.String(), "--overwrite-unmanaged") {
			t.Errorf("apply %v: err = %v, want a way out of the conflict in\n%s", args, err, out.String())
		}
	}
}
