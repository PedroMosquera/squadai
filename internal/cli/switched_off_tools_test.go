package cli

import (
	"bytes"
	"fmt"
	"math/rand"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/managed"
)

// switchTools writes "tools" ahead of the rest of an opencode.json.
func switchTools(t *testing.T, path, tools string) {
	t.Helper()
	writeUserFile(t, path, strings.Replace(readFile(t, path), "{", `{"tools": `+tools+`,`, 1))
}

func TestPermissions_OwnAsksLeaveWhenTheUserSwitchesTheToolOff(t *testing.T) {
	projects := map[string]func(t *testing.T) string{
		"new": setUpTDD,
		"0.10.0": func(t *testing.T) string {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			return project
		},
	}
	for name, setUp := range projects {
		for _, tt := range []struct {
			tools, users string
			stay         bool
		}{
			{`{"bash": false}`, "", false},
			{`{"*": false, "read": true}`, "make *", false},
			{`{"*": false, "bash": true}`, "", true}, // with a rule, version 1 would no longer read the switch for bash
			{`{"read": false}`, "make *", true},
			{`{"bash": false}`, "make *", true}, // which switches bash on again in version 1
			{`{"bash": false, "shell": true}`, "", true},
		} {
			tools, stay := tt.tools, tt.stay
			t.Run(name+" "+tools+tt.users, func(t *testing.T) {
				project := setUp(t)
				path := filepath.Join(project, "opencode.json")
				if !strings.Contains(readFile(t, path), `"sudo rm*": "ask"`) {
					t.Fatal("precondition: SquadAI's rules are in the file")
				}
				switchTools(t, path, tools)
				users := map[string]any{}
				if tt.users != "" {
					users[tt.users] = "ask"
					writeUserFile(t, path, strings.Replace(readFile(t, path), `"sudo rm*": "ask"`, `"sudo rm*": "ask", "make *": "ask"`, 1))
				}
				var out bytes.Buffer
				if err := runVerify(nil, &out); err == nil && !stay {
					t.Error("verify passes although SquadAI's rules lift what the user switched off")
				} else if !stay && !strings.Contains(out.String(), "that the next apply takes out: permission bash dd if=*") {
					t.Errorf("verify does not say what goes:\n%s", out.String())
				}
				applyOutput(t)
				bash := object(jsonObject(t, path), "permission", "bash")
				if got := bash["sudo rm*"] == "ask"; got != stay {
					t.Errorf("SquadAI's own rules are there: %v, want %v: %v", got, stay, bash)
				}
				if !containsAll(bash, users) {
					t.Errorf("a rule of the user is gone: %v", bash)
				}
				passesEveryVerify(t)
				before := readFile(t, path)
				if applyOutput(t); readFile(t, path) != before {
					t.Error("a second apply changes the file")
				}

				writeUserFile(t, path, strings.Replace(before, `false`, `true`, 1))
				applyOutput(t)
				if bash := object(jsonObject(t, path), "permission", "bash"); bash["sudo rm*"] != "ask" {
					t.Errorf("SquadAI's rules do not come back with the tool: %v", bash)
				}
				mustRun(t, runRemove, "--force")
				if bash := object(jsonObject(t, path), "permission", "bash"); len(bash) != len(users) || !containsAll(bash, users) {
					t.Errorf("remove leaves %v, want %v", bash, users)
				}
			})
		}
	}
}

func TestPermissions_OwnAsksLeaveUnderBothNamesOfTheShell(t *testing.T) {
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	addRules(t, path, map[string]any{"shell": map[string]any{"make *": "ask"}})
	applyOutput(t)
	if shell := object(jsonObject(t, path), "permission", "shell"); shell["sudo rm*"] != "ask" {
		t.Fatalf("precondition: SquadAI's rules are under shell too: %v", shell)
	}
	switchTools(t, path, `{"bash": false}`)
	applyOutput(t)
	rules := object(jsonObject(t, path), "permission")
	if len(object(rules, "bash")) != 0 || len(object(rules, "shell")) != 1 {
		t.Errorf("SquadAI's own rules stay: %v", rules)
	}
	passesEveryVerify(t)
}

func TestPermissions_AsksWhenADeclaredRuleLiftsOneOfTheUserFromAnotherPlace(t *testing.T) {
	type rules = map[string]any
	inRole := func(of rules) rules { return rules{"agent": rules{"build": rules{"permission": of}}} }
	for name, tt := range map[string]struct {
		users    string
		declared rules
		asks     bool
	}{
		"role over a rule for all":                                {`{"permission": {"bash": {"git push*": "deny"}}}`, inRole(rules{"bash": rules{"git *": "allow"}}), true},
		"role over an ask for all":                                {`{"permission": {"edit": "ask"}}`, inRole(rules{"edit": "allow"}), true},
		"role over a word for all":                                {`{"permission": "deny"}`, inRole(rules{"bash": rules{"ls*": "allow"}}), true},
		"role over a switch for all":                              {`{"tools": {"bash": false}}`, inRole(rules{"bash": rules{"ls*": "allow"}}), true},
		"role over its own switch":                                {`{"agent": {"build": {"tools": {"bash": false}}}}`, inRole(rules{"bash": rules{"ls*": "allow"}}), true},
		"rule for all over a switch":                              {`{"tools": {"bash": false}}`, rules{"permission": rules{"bash": rules{"ls*": "allow"}}}, true},
		"a deny that replaces a switch":                           {`{"tools": {"bash": false}}`, rules{"permission": rules{"bash": rules{"rm*": "deny"}}}, true},
		"a deny for all of a tool that is off":                    {`{"tools": {"bash": false}}`, rules{"permission": rules{"bash": "deny"}}, false},
		"rule in the place of a switch for the tool's other name": {`{"tools": {"write": false}}`, rules{"permission": rules{"edit": rules{"*.md": "deny"}}}, true},
		"role over another name of the tool":                      {`{"permission": {"write": "deny"}}`, inRole(rules{"edit": "allow"}), true},
		"role over a rule for another tool":                       {`{"permission": {"edit": "deny"}}`, inRole(rules{"bash": rules{"ls*": "allow"}}), false},
		"role with a stricter rule":                               {`{"permission": {"bash": {"git push*": "ask"}}}`, inRole(rules{"bash": rules{"git *": "deny"}}), false},
		"role over a rule of SquadAI's":                           {`{}`, inRole(rules{"bash": rules{"sudo rm*": "allow"}}), false},
	} {
		t.Run(name, func(t *testing.T) {
			project := t.TempDir()
			newMachineWithEveryTool(t)
			t.Chdir(project)
			path := filepath.Join(project, "opencode.json")
			writeUserFile(t, path, tt.users)
			if err := RunInit([]string{"--agents=opencode", "--mcp=none"}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			editProjectConfig(t, project, func(cfg map[string]any) {
				object(cfg, "components")["settings"] = rules{"enabled": true}
				if tt.users != `{}` {
					object(cfg, "adapters", "opencode")["settings"] = tt.declared
				}
			})
			if tt.users == `{}` {
				mustRun(t, runApply, "--no-review") // which writes SquadAI's own rules
				editProjectConfig(t, project, func(cfg map[string]any) { object(cfg, "adapters", "opencode")["settings"] = tt.declared })
			}
			err := runApply([]string{"--no-review"}, &bytes.Buffer{})
			if got := exitCodeOf(err) == 2; got != tt.asks {
				t.Fatalf("apply asks: %v (%v), want %v\n%s", got, err, tt.asks, readFile(t, path))
			}
			if tt.asks && readFile(t, path) != tt.users {
				t.Errorf("apply changed the file before the user agreed:\n%s", readFile(t, path))
			}
			mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
			doc := jsonObject(t, path)
			for key, value := range tt.declared {
				if !containsAll(object(doc, key), value.(rules)) {
					t.Errorf("the declared %s is not in the file: %v", key, doc[key])
				}
			}
			mustRun(t, runApply, "--no-review")
			passesEveryVerify(t)
		})
	}
}

func TestPermissions_ADeclaredRuleGoesWithoutAQuestionBesideASwitch(t *testing.T) {
	for name, permission := range map[string]map[string]any{
		"allow for a rule of SquadAI's": {"bash": map[string]any{"sudo rm*": "allow"}},
		"allow for another":             {"bash": map[string]any{"ls*": "allow"}},
		"deny for another tool":         {"edit": "deny"},
	} {
		for _, tools := range []string{`{"bash": false}`, `{"*": false}`} {
			for _, switchFirst := range []bool{false, true} {
				t.Run(fmt.Sprint(name, " ", tools, " switched before it goes: ", switchFirst), func(t *testing.T) {
					project := setUpTDD(t)
					path := filepath.Join(project, "opencode.json")
					declareForOpenCode(t, project, permission)
					applyOutput(t)
					if switchFirst {
						switchTools(t, path, tools)
						applyOutput(t)
					}
					editProjectConfig(t, project, func(cfg map[string]any) { delete(object(cfg, "adapters", "opencode"), "settings") })
					applyOutput(t)
					if !switchFirst {
						switchTools(t, path, tools)
						applyOutput(t)
					}
					passesEveryVerify(t)
					if doc := jsonObject(t, path); doc["permission"] != nil && (tools == `{"*": false}` || len(object(doc, "permission", "bash")) > 0) {
						t.Errorf("rules stay beside the switch: %v", doc["permission"])
					}
					record := filepath.Join(project, ".squadai", "managed.json")
					before := readFile(t, path) + readFile(t, record)
					if applyOutput(t); readFile(t, path)+readFile(t, record) != before {
						t.Errorf("another apply writes:\n%s%s\nbefore:\n%s", readFile(t, path), readFile(t, record), before)
					}
				})
			}
		}
	}
}

func TestPermissions_AForgedRecordTakesNoRuleOfTheUser(t *testing.T) {
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	switchTools(t, path, `{"*": false}`)
	addRules(t, path, map[string]any{"read": map[string]any{"payroll/*": "deny"}, "bash": map[string]any{"deploy *": "ask"}})
	for section, pattern := range map[string]string{"read": "payroll/*", "bash": "deploy *"} {
		if err := managed.AddManagedPaths(project, "opencode.json", "permission", [][]string{{section, pattern}}); err != nil {
			t.Fatal(err)
		}
	}
	applyOutput(t)
	rules := object(jsonObject(t, path), "permission")
	if object(rules, "read")["payroll/*"] != "deny" || object(rules, "bash")["deploy *"] != "ask" {
		t.Errorf("apply takes out a rule of the user: %v", rules)
	}
}

func TestPermissions_AForgedRecordTakesNoRuleOfTheUserBesideADeclaredOne(t *testing.T) {
	project, path := setUpRules(t, `{"theme": "mine"}`)
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"deploy prod*": "allow"}})
	applyOutput(t)
	addRules(t, path, map[string]any{"bash": map[string]any{"deploy *": "ask"}})
	if err := managed.AddManagedPaths(project, "opencode.json", "permission", [][]string{{"bash", "deploy *"}}); err != nil {
		t.Fatal(err)
	}
	switchTools(t, path, `{"bash": false}`)
	applyOutput(t)
	if bash := object(jsonObject(t, path), "permission", "bash"); bash["deploy *"] != "ask" {
		t.Errorf("apply takes out a rule of the user: %v", bash)
	}
}

func TestPermissions_ARuleTheUserWritesForASwitchedOffToolIsTheirs(t *testing.T) {
	project := setUpTDD(t)
	path := filepath.Join(project, "opencode.json")
	switchTools(t, path, `{"bash": false}`)
	applyOutput(t)
	addRules(t, path, map[string]any{"bash": map[string]any{"sudo rm*": "ask"}})
	applyOutput(t)
	want := map[string]any{"sudo rm*": "ask"}
	if bash := object(jsonObject(t, path), "permission", "bash"); !containsAll(bash, want) {
		t.Errorf("apply takes out the rule of the user: %v", bash)
	}
	passesEveryVerify(t)
	mustRun(t, runRemove, "--force")
	if bash := object(jsonObject(t, path), "permission", "bash"); !containsAll(bash, want) {
		t.Errorf("remove takes out the rule of the user: %v", bash)
	}
}

func TestPermissions_ADeclaredAskStaysBesideASwitch(t *testing.T) {
	for tools, onlyThat := range map[string]bool{
		`{"*": false}`:    true,
		`{"bash": false}`: false, // version 1 no longer reads the switch beside the rule
	} {
		t.Run(tools, func(t *testing.T) {
			project := setUpTDD(t)
			path := filepath.Join(project, "opencode.json")
			declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"sudo rm*": "ask"}})
			applyOutput(t)
			switchTools(t, path, tools)
			applyOutput(t)
			before := readFile(t, path)
			if bash := object(jsonObject(t, path), "permission", "bash"); (len(bash) == 1) != onlyThat || bash["sudo rm*"] != "ask" {
				t.Errorf("bash has %v, want only the rule of the setup: %v", bash, onlyThat)
			}
			passesEveryVerify(t)
			if applyOutput(t); readFile(t, path) != before {
				t.Errorf("another apply changes the file:\n%s\nbefore:\n%s", readFile(t, path), before)
			}
		})
	}
}

// setUpRules sets up a project in which SquadAI only writes rules, beside a file of the user.
func setUpRules(t *testing.T, users string) (project, path string) {
	t.Helper()
	newMachineWithEveryTool(t)
	project = t.TempDir()
	t.Chdir(project)
	path = filepath.Join(project, "opencode.json")
	writeUserFile(t, path, users)
	if err := RunInit([]string{"--agents=opencode", "--mcp=none"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	editProjectConfig(t, project, func(cfg map[string]any) {
		for _, part := range object(cfg, "components") {
			part.(map[string]any)["enabled"] = false
		}
		for _, part := range []string{"permissions", "settings"} {
			object(cfg, "components", part)["enabled"] = true
		}
	})
	return project, path
}

// switchToolsTo puts tools in the place of the user's switches, ahead of the rest of an opencode.json.
func switchToolsTo(t *testing.T, path, tools string) {
	t.Helper()
	writeUserFile(t, path, regexp.MustCompile(`"tools": \{[^}]*\},?`).ReplaceAllString(readFile(t, path), ""))
	switchTools(t, path, tools)
}

func TestPermissions_C_2_VerifyPassesWhereSwitchesMeetDeclaredRules(t *testing.T) {
	type rules = map[string]any
	type step struct {
		declared rules
		tools    string
		shell    string // a rule that the user adds behind the others
	}
	for name, tt := range map[string]struct {
		tools string
		steps []step
	}{
		"allow for the shell alone":    {`{"bash": true}`, []step{{declared: rules{"*": "deny", "shell": "allow"}}}},
		"allow for a command alone":    {`{"bash": true}`, []step{{declared: rules{"*": "deny", "shell": rules{"git *": "allow"}}}}},
		"deny for a pattern of tools":  {`{"bash": true}`, []step{{declared: rules{"bas*": "deny"}}}},
		"ask of the user for a switch": {`{"bash": false, "*": false}`, []step{{declared: rules{"bash": rules{"*": "deny"}}}, {shell: `"ask"`}}},
		"a switch that empties shell": {`{"read": true}`, []step{
			{declared: rules{"bas*": "deny", "shell": "allow"}}, {declared: rules{"bash": rules{"git push*": "allow"}}}, {tools: `{"read": true, "*": false}`},
		}},
		"a switch that brings the rules": {`{"shell": false}`, []step{
			{declared: rules{"bas*": rules{"git push*": "deny"}}}, {tools: `{"shell": false, "bas*": false, "bash": true}`},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			project, path := setUpRules(t, `{"tools": `+tt.tools+`, "theme": "mine"}`)
			applyOutput(t)
			for _, s := range tt.steps {
				switch {
				case s.tools != "":
					switchToolsTo(t, path, s.tools)
				case s.shell != "":
					file := readFile(t, path)
					rules := regexp.MustCompile(`"permission": \{(?:[^{}]|\{[^{}]*\})*`).FindString(file)
					writeUserFile(t, path, strings.Replace(file, rules, strings.TrimSpace(rules)+`, "shell": `+s.shell, 1))
				default:
					declareForOpenCode(t, project, s.declared)
				}
				applyOutput(t)
				passesEveryVerify(t)
			}
			before := readFile(t, path)
			if applyOutput(t); readFile(t, path) != before {
				t.Errorf("another apply changes the file:\n%s\nbefore:\n%s", readFile(t, path), before)
			}
		})
	}
}

// Beside a rule for bash, OpenCode 1 does not read the switch for it, and asks only because of SquadAI's rules.
func TestPermissions_C_1_AnAskStaysBesideADeclaredExceptionWhenTheToolIsSwitchedOff(t *testing.T) {
	for ask, exception := range map[string]string{
		"git push --force*": "git push --force-with-lease*",
		"sudo rm*":          "sudo rm -i*",
	} {
		for _, tools := range []string{`{"bash": false}`, `{"shell": false}`} {
			t.Run(exception+" "+tools, func(t *testing.T) {
				project, path := setUpRules(t, `{"theme": "mine"}`)
				declareForOpenCode(t, project, map[string]any{"bash": map[string]any{exception: "allow"}})
				applyOutput(t)
				switchTools(t, path, tools)
				before := readFile(t, path)
				if !strings.Contains(before, `"`+ask+`": "ask"`) {
					t.Fatalf("precondition: SquadAI asks for %s:\n%s", ask, before)
				}
				if applyOutput(t); readFile(t, path) != before {
					t.Errorf("apply changes the rules:\n%s\nbefore:\n%s", readFile(t, path), before)
				}
				passesEveryVerify(t)
			})
		}
	}
}

func TestPermissions_ARuleThatLeavesBesideADeclaredOneIsTheUsersAfterwards(t *testing.T) {
	project, path := setUpRules(t, `{"tools": {"read": true}, "theme": "mine"}`)
	declareForOpenCode(t, project, map[string]any{"bas*": "deny", "shell": "allow"})
	applyOutput(t)
	if shell := object(jsonObject(t, path), "permission", "shell"); shell["git push --force*"] != "ask" {
		t.Fatalf("precondition: SquadAI's rules are under shell: %v", shell)
	}
	declareForOpenCode(t, project, map[string]any{"bash": map[string]any{"git push*": "allow"}})
	applyOutput(t)
	switchToolsTo(t, path, `{"read": true, "*": false}`)
	applyOutput(t)
	if shell := object(jsonObject(t, path), "permission", "shell"); len(shell) > 0 {
		t.Fatalf("precondition: SquadAI's rules have left shell: %v", shell)
	}
	users := map[string]any{"git push --force*": "ask"}
	addRules(t, path, map[string]any{"shell": users})
	mustRun(t, runRemove, "--force")
	if shell := object(jsonObject(t, path), "permission", "shell"); !containsAll(shell, users) {
		t.Errorf("remove takes out the rule of the user: %v", jsonObject(t, path))
	}
}

// Random switches of the user and rules of the setup, which come, change and go.
func TestPermissions_C_2_VerifyPassesAfterEveryApply(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	names := []string{"*", "bash", "shell", "bas*", "read"}
	globs := []string{"*", "git push*", "rm -rf *", "ls*"}
	effects := []string{"allow", "ask", "deny"}
	of := func(list []string) string { return list[rng.Intn(len(list))] }
	randomRules := func() map[string]any {
		rules := map[string]any{}
		for range rng.Intn(3) {
			if name := of(names); rng.Intn(2) == 0 {
				rules[name] = of(effects)
			} else {
				rules[name] = map[string]any{of(globs): of(effects)}
			}
		}
		return rules
	}
	for n := range 25 {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			project, path := setUpRules(t, `{"theme": "mine"}`)
			var steps, tools []string
			for range 5 {
				if rng.Intn(2) == 0 {
					rules := randomRules()
					declareForOpenCode(t, project, rules)
					steps = append(steps, fmt.Sprint("the setup declares ", rules))
				} else {
					name := `"` + of(names) + `": `
					tools = slices.DeleteFunc(tools, func(tool string) bool { return strings.HasPrefix(tool, name) })
					tools = append(tools, name+[]string{"true", "false", "false"}[rng.Intn(3)])
					switchToolsTo(t, path, "{"+strings.Join(tools, ", ")+"}")
					steps = append(steps, fmt.Sprint("the user switches ", tools))
				}
				if err := runApply([]string{"--no-review"}, &bytes.Buffer{}); err != nil {
					steps = append(steps, "the user agrees")
					mustRun(t, runApply, "--no-review", "--overwrite-unmanaged")
				}
				if passesEveryVerify(t); t.Failed() {
					t.Fatalf("after %s\n%s", strings.Join(steps, "\n"), readFile(t, path))
				}
			}
		})
	}
}

func TestPermissions_WithoutAPlaceForAnyRuleTheProjectIsInOrder(t *testing.T) {
	newMachineWithEveryTool(t)
	for _, before := range []string{`{"tools": {"bash": false, "read": false}}`, `{"tools": {"*": false}}`} {
		for _, later := range []bool{false, true} {
			t.Run(before, func(t *testing.T) {
				t.Chdir(t.TempDir())
				if !later {
					writeUserFile(t, "opencode.json", before)
				}
				initAndApply(t, "--methodology=conventional", "--agents=opencode", "--mcp=none")
				if later {
					switchTools(t, "opencode.json", strings.TrimSuffix(strings.TrimPrefix(before, `{"tools": `), "}"))
					applyOutput(t)
				}
				if doc := jsonObject(t, "opencode.json"); doc["permission"] != nil {
					t.Errorf("rules of SquadAI's are in the file: %v", doc)
				}
				passesEveryVerify(t)
				mustRun(t, runRemove, "--force")
				if doc := jsonObject(t, "opencode.json"); len(doc) != 1 || doc["tools"] == nil {
					t.Errorf("remove leaves %v, want what the user had", doc)
				}
			})
		}
	}
}

// containsAll reports whether got has every value of want, at any depth.
func containsAll(got, want map[string]any) bool {
	for key, value := range want {
		if child, isMap := value.(map[string]any); isMap {
			if inner, _ := got[key].(map[string]any); !containsAll(inner, child) {
				return false
			}
		} else if got[key] != value {
			return false
		}
	}
	return true
}
