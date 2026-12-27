package cli

import (
	"bytes"
	"fmt"
	"path/filepath"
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
				if err := runVerify(nil, &bytes.Buffer{}); err == nil && !stay {
					t.Error("verify passes although SquadAI's rules lift what the user switched off")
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
