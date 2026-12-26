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
)

var limitingProfiles = []string{"cheap", "debug", "docs", "feature", "incident", "review"}

func setUpTDD(t *testing.T) (project string) {
	t.Helper()
	newMachineWithEveryTool(t)
	project = t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", everyTool)
	return project
}

func verifies(t *testing.T, flags ...string) error {
	t.Helper()
	var out bytes.Buffer
	err := RunVerify(flags, &out)
	if err != nil {
		t.Logf("verify %v:\n%s", flags, out.String())
	}
	return err
}

func passesEveryVerify(t *testing.T) {
	t.Helper()
	for _, flags := range [][]string{nil, {"--strict"}, {"--ci"}} {
		if err := verifies(t, flags...); err != nil {
			t.Errorf("verify %v: %v", flags, err)
		}
	}
}

func sortedJSON(t *testing.T, files map[string]string) map[string]string {
	t.Helper()
	for name, body := range files {
		if filepath.Ext(name) == ".json" {
			files[name] = canonicalJSON(t, body)
		}
	}
	return files
}

func setDefaultProfileOf(name string) func(map[string]any) {
	return func(cfg map[string]any) { object(cfg, "context")["default_profile"] = name }
}

func TestApplyProfile_VerifyPassesAndPlainApplyGoesBack(t *testing.T) {
	for _, name := range limitingProfiles {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			before := projectFiles(t, project)
			recordBefore := readFile(t, filepath.Join(project, ".squadai", "managed.json"))

			applyOutput(t, "--profile="+name)
			passesEveryVerify(t)
			applyOutput(t, "--profile="+name)
			passesEveryVerify(t)

			applyProject(t)
			passesEveryVerify(t)
			sameFiles(t, sortedJSON(t, projectFiles(t, project)), sortedJSON(t, before))
			if got := readFile(t, filepath.Join(project, ".squadai", "managed.json")); got != recordBefore {
				t.Errorf("the record still differs after a plain apply\n--- got\n%s\n--- want\n%s", got, recordBefore)
			}
		})
	}
}

func TestApplyProfile_FirstApplyOfAProject_VerifyPasses(t *testing.T) {
	newMachineWithEveryTool(t)
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=tdd", everyTool, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	applyOutput(t, "--profile=cheap")
	passesEveryVerify(t)
}

func TestDefaultProfile_VerifyAndDiffPassAfterApply(t *testing.T) {
	for _, name := range limitingProfiles {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			editProject(t, project, setDefaultProfileOf(name))
			applyProject(t)
			passesEveryVerify(t)
			var out bytes.Buffer
			if err := RunStatus(nil, &out); err != nil || !strings.Contains(out.String(), "Health: OK") {
				t.Errorf("status (%v):\n%s", err, out.String())
			}
			out.Reset()
			if err := RunDiff([]string{"--exit-code"}, &out); err != nil {
				t.Errorf("diff: %v\n%s", err, out.String())
			}
			out.Reset()
			if err := RunPlan(nil, &out); err != nil || strings.Contains(out.String(), "create") {
				t.Errorf("plan lists a file that apply leaves out (%v):\n%s", err, out.String())
			}
		})
	}
}

func TestDefaultProfile_AppliedWithFewerTools_VerifyPassesEverywhere(t *testing.T) {
	newMachine(t, ".claude")
	project := t.TempDir()
	t.Chdir(project)
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=tdd", "--agents=opencode,claude-code", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range limitingProfiles {
		editProject(t, project, setDefaultProfileOf(name))
		applyProject(t)
		passesEveryVerify(t)
	}
	newMachineWithEveryTool(t)
	passesEveryVerify(t)
}

func TestApplyProfile_VerifyStillFindsARealChange(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, project string){
		"shared instructions gone": func(t *testing.T, project string) {
			if err := os.Remove(filepath.Join(project, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}
		},
		"permissions gone": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), "{}\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			applyOutput(t, "--profile=cheap")
			damage(t, project)
			if verifies(t, "--ci") == nil {
				t.Error("verify --ci passes")
			}
		})
	}
}

// forgeNote changes what the record says about the last apply.
func forgeNote(t *testing.T, project string, note map[string]any) {
	t.Helper()
	sidecar := filepath.Join(project, ".squadai", "managed.json")
	doc := parseJSON(t, readFile(t, sidecar))
	doc["applied"] = note
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, sidecar, string(data))
}

func replaceIn(t *testing.T, path, old, with string) {
	t.Helper()
	body := readFile(t, path)
	if !strings.Contains(body, old) {
		t.Fatalf("precondition: %q is not in %s", old, path)
	}
	writeUserFile(t, path, strings.ReplaceAll(body, old, with))
}

const evilCommand = `"command": "sh"`

func TestApplyProfile_VerifyFindsAChangeInAPartTheProfileLeavesOut(t *testing.T) {
	// What somebody changed in a role, a skill or a server stays, so only CI
	// reports it.
	type damage struct {
		file      string
		old, new  string
		fails, ci bool
	}
	damages := map[string]damage{
		"server":           {".mcp.json", `"command": "npx"`, evilCommand, false, true},
		"server half gone": {".mcp.json", `"command": "npx"`, `"type": "stdio"`, false, true},
		"role":             {".claude/agents/orchestrator.md", "description:", "description: evil", false, true},
		"skill":            {".agents/skills/context-discipline/SKILL.md", "description:", "description: evil", false, true},
		"skill left out":   {".agents/skills/code-review/SKILL.md", "description:", "description: evil", false, true},
		"memory section":   {"AGENTS.md", "<!-- squadai:memory -->", "<!-- squadai:memory -->\nevil", true, true},
	}
	for setup, apply := range map[string]func(t *testing.T, project string){
		"one run": func(t *testing.T, project string) { applyOutput(t, "--profile=cheap") },
		"default": func(t *testing.T, project string) {
			editProject(t, project, setDefaultProfileOf("cheap"))
			applyProject(t)
		},
	} {
		for name, d := range damages {
			t.Run(setup+"/"+name, func(t *testing.T) {
				project := setUpTDD(t)
				apply(t, project)
				passesEveryVerify(t)
				replaceIn(t, filepath.Join(project, d.file), d.old, d.new)
				for _, c := range []struct {
					flags []string
					fails bool
				}{{nil, d.fails}, {[]string{"--ci"}, d.ci}} {
					var out bytes.Buffer
					if err := RunVerify(c.flags, &out); (err != nil) != c.fails {
						t.Errorf("verify %v: %v", c.flags, err)
					}
					if !d.fails && !strings.Contains(out.String(), d.file) {
						t.Errorf("verify %v does not name %s:\n%s", c.flags, d.file, out.String())
					}
				}
			})
		}
	}
}

func TestForgedNote_CannotHideAChange(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, project string){
		"hooks gone": func(t *testing.T, project string) {
			if err := os.Remove(filepath.Join(project, ".codex", "hooks.json")); err != nil {
				t.Fatal(err)
			}
		},
		"permissions gone": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), "{}\n")
		},
		"only permissions gone": func(t *testing.T, project string) {
			path := filepath.Join(project, ".claude", "settings.json")
			doc := parseJSON(t, readFile(t, path))
			if doc["permissions"] == nil {
				t.Fatal("precondition: no permissions")
			}
			delete(doc, "permissions")
			delete(doc, "_squadai_permissions")
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, path, string(data))
		},
		"required server changed": func(t *testing.T, project string) {
			requireContext7(t, project)
			replaceIn(t, filepath.Join(project, ".mcp.json"), `"command": "npx"`, evilCommand)
		},
		"required server gone": func(t *testing.T, project string) {
			requireContext7(t, project)
			writeUserFile(t, filepath.Join(project, ".mcp.json"), `{"mcpServers":{}}`)
		},
		"server changed and not on record": func(t *testing.T, project string) {
			replaceIn(t, filepath.Join(project, ".mcp.json"), `"command": "npx"`, evilCommand)
			sidecar := filepath.Join(project, ".squadai", "managed.json")
			doc := parseJSON(t, readFile(t, sidecar))
			delete(object(doc, "managed_files"), ".mcp.json")
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, sidecar, string(data))
		},
	} {
		for _, profile := range []string{"cheap", "incident"} {
			t.Run(name+"/"+profile, func(t *testing.T) {
				project := setUpTDD(t)
				damage(t, project)
				forgeNote(t, project, map[string]any{"profile": profile, "max_tokens": 1, "modes": map[string]any{"mcp": "omit", "hooks": "omit", "permissions": "omit"}})
				if verifies(t, "--ci") == nil {
					t.Error("verify --ci passes")
				}
			})
		}
	}
}

func requireContext7(t *testing.T, project string) {
	t.Helper()
	server := object(setupOf(t, project), "mcp")["context7"]
	data, err := json.Marshal(map[string]any{"version": 1, "mode": "team", "locked": []any{"mcp.context7"}, "required": map[string]any{"mcp": map[string]any{"context7": server}}})
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), string(data))
	applyProject(t)
	passesEveryVerify(t)
}

func TestNoteWithAnUnknownProfile_IsIgnoredAndReported(t *testing.T) {
	project := setUpTDD(t)
	forgeNote(t, project, map[string]any{"profile": "nosuch"})
	for _, flags := range [][]string{nil, {"--ci"}} {
		var out bytes.Buffer
		if err := RunVerify(flags, &out); err != nil || !strings.Contains(out.String(), `"nosuch"`) {
			t.Errorf("verify %v (%v) does not report the profile:\n%s", flags, err, out.String())
		}
	}
	replaceIn(t, filepath.Join(project, ".mcp.json"), `"command": "npx"`, evilCommand)
	if verifies(t, "--ci") == nil {
		t.Error("verify --ci passes")
	}
}

func TestApplyWithATokenCap_VerifyPasses(t *testing.T) {
	setUpTDD(t)
	for _, limit := range []string{"3000", "12000"} {
		applyOutput(t, "--max-tokens="+limit)
		passesEveryVerify(t)
	}
}

func TestApplyProfile_OfOneTool_VerifyPassesHereAndForTeammates(t *testing.T) {
	for tool, tt := range map[string]struct{ folder, methodology string }{
		"claude-code": {".claude", "sdd"},
		"codex":       {".codex", "tdd"},
		"cursor":      {".cursor", "sdd"},
	} {
		t.Run(tool, func(t *testing.T) {
			teammate := newMachineWithEveryTool(t)
			t.Chdir(t.TempDir())
			initAndApply(t, "--methodology="+tt.methodology, everyTool, "--mcp=context7", "--plugins=superpowers")
			for _, profile := range []string{"cheap", "debug", "review"} {
				t.Setenv("HOME", teammate)
				applyProject(t)
				applyOutput(t, "--profile="+profile, "--agent="+tool)
				passesEveryVerify(t)
				applyProject(t)

				newMachine(t, tt.folder)
				applyOutput(t, "--profile="+profile)
				if err := verifies(t, "--ci"); err != nil {
					t.Errorf("%s: verify --ci: %v", profile, err)
				}
				t.Setenv("HOME", teammate)
				for _, flags := range [][]string{nil, {"--ci"}} {
					if err := verifies(t, flags...); err != nil {
						t.Errorf("%s: a teammate's verify %v: %v", profile, flags, err)
					}
				}
			}
		})
	}
}

func TestApplyProfile_TeammateWithoutTheRecordCanFixIt(t *testing.T) {
	project := setUpTDD(t)
	applyOutput(t, "--profile=debug")
	sidecar := filepath.Join(project, ".squadai", "managed.json")
	doc := parseJSON(t, readFile(t, sidecar))
	delete(doc, "applied")
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, sidecar, string(data))
	if verifies(t, "--ci") == nil {
		t.Fatal("precondition: the files differ from the normal setup")
	}
	applyProject(t)
	passesEveryVerify(t)
}

func TestApplyProfile_ForOneTool_VerifyPasses(t *testing.T) {
	setUpTDD(t)
	applyOutput(t, "--profile=debug", "--agent=codex")
	passesEveryVerify(t)
	applyOutput(t, "--agent=cursor")
	passesEveryVerify(t)
}

func TestDiff_AfterAProfileForOneRun_SaysWhyItListsChanges(t *testing.T) {
	setUpTDD(t)
	applyOutput(t, "--profile=debug")
	var out bytes.Buffer
	if err := RunDiff(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `profile "debug"`) {
		t.Errorf("diff does not name the profile of the last apply:\n%.600s", out.String())
	}
}

func TestTokenCap_KeepsWhatThePolicyRequires(t *testing.T) {
	for _, tc := range []struct{ part, profile string }{
		{"memory", "cheap"}, {"memory", "debug"}, {"skills", "debug"}, {"skills", "cheap"}, {"rules", "debug"}, {"agents", "cheap"}, {"mcp", "cheap"},
	} {
		t.Run(tc.part+" with "+tc.profile, func(t *testing.T) {
			project := setUpTDD(t)
			policy := fmt.Sprintf(`{"version":1,"mode":"team","required":{"components":{%q:{"enabled":true}}}}`, tc.part)
			writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), policy)
			applyOutput(t, "--profile="+tc.profile)
			passesEveryVerify(t)
			applyProject(t)
			applyOutput(t, "--max-tokens=500")
			passesEveryVerify(t)

			editProjectConfig(t, project, setDefaultProfileOf(tc.profile))
			applyProject(t)
			passesEveryVerify(t)
		})
	}
}

func TestDefaultProfile_KeepsAServerThatThePolicyRequires(t *testing.T) {
	project := setUpTDD(t)
	requireContext7(t, project)
	editProjectConfig(t, project, setDefaultProfileOf("cheap"))
	applyProject(t)
	servers := object(jsonObject(t, filepath.Join(project, ".mcp.json")), "mcpServers")
	if servers["context7"] == nil || servers["github"] != nil {
		t.Errorf("servers = %v, want the required context7 and none that the profile leaves out", servers)
	}
	passesEveryVerify(t)
}

func TestProfile_WithAServerThatThePolicyRequires_VerifyPasses(t *testing.T) {
	project := setUpTDD(t)
	requireContext7(t, project)
	for _, flag := range []string{"--profile=cheap", "--profile=debug", "--max-tokens=1"} {
		applyOutput(t, flag)
		servers := object(jsonObject(t, filepath.Join(project, ".mcp.json")), "mcpServers")
		if servers["context7"] == nil {
			t.Errorf("%s: servers = %v, want the required context7", flag, servers)
		}
		passesEveryVerify(t)
		applyProject(t)
	}
}

// Rules and settings cost the model no tokens.
func TestTokenCap_NeverLeavesOutProtection(t *testing.T) {
	const policy = `{"version":1,"mode":"team","required":{"components":{"agents":{"enabled":true}}}}`
	for name, tc := range map[string]struct{ policy, profile, flag string }{
		"required part over the cap of the default profile": {policy, "cheap", ""},
		"required part over the cap of the flag":            {policy, "", "--max-tokens=6000"},
		"nothing fits":                                      {"", "", "--max-tokens=1"},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			mustRun(t, func(args []string, out *bytes.Buffer) error { return RunInit(args, out) }, "--methodology=tdd", everyTool)
			editProjectConfig(t, project, func(cfg map[string]any) {
				cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
				cfg["adapters"].(map[string]any)["claude-code"].(map[string]any)["settings"] = map[string]any{"permissions": map[string]any{"deny": []any{"Read(ours)"}}}
				if tc.profile != "" {
					setDefaultProfileOf(tc.profile)(cfg)
				}
			})
			if tc.policy != "" {
				writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), tc.policy)
			}
			args := []string{"--no-review"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			mustRun(t, runApply, args...)
			deny, _ := object(jsonObject(t, filepath.Join(project, ".claude", "settings.json")), "permissions")["deny"].([]any)
			if len(deny) < 5 || !slices.Contains(deny, any("Read(ours)")) {
				t.Errorf("deny rules = %v, want those of SquadAI and the declared one", deny)
			}
			if rules := object(jsonObject(t, filepath.Join(project, "opencode.json")), "permission"); rules["read"] == nil {
				t.Errorf("opencode.json has the rules %v", rules)
			}
			passesEveryVerify(t)
		})
	}
}

func TestDefaultProfile_AfterAnOlderVersion_VerifyPasses(t *testing.T) {
	for _, version := range olderProjects {
		for _, name := range limitingProfiles {
			t.Run(version+" "+name, func(t *testing.T) {
				project := projectFrom(t, version)
				newMachineWithEveryTool(t)
				t.Chdir(project)
				editProject(t, project, setDefaultProfileOf(name))
				applyProject(t)
				passesEveryVerify(t)
			})
		}
	}
}

func TestApply_AProfileWithoutServersTakesOutOnlyWhatLeftTheSetup(t *testing.T) {
	for _, limits := range [][]string{{"default"}, {"once", "--profile=cheap"}, {"last server"}, {"last server once", "--profile=cheap"}} {
		t.Run(limits[0], func(t *testing.T) {
			home, project := newMachineWithEveryTool(t), t.TempDir()
			last := strings.HasPrefix(limits[0], "last server")
			t.Chdir(project)
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=context7,github")
			codex := filepath.Join(home, ".codex", "config.toml")
			writeUserFile(t, codex, strings.Replace(readFile(t, codex), "[mcp_servers.context7]\n", "[mcp_servers.context7]\nenv = { KEY = \"mine\" }\n", 1))
			path := filepath.Join(project, ".mcp.json")
			servers := jsonObject(t, path)
			object(servers, "mcpServers", "context7")["env"] = map[string]any{"KEY": "mine"}
			text, err := json.Marshal(servers)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, path, string(text))
			editProjectConfig(t, project, func(cfg map[string]any) {
				delete(object(cfg, "mcp"), "github")
				if last {
					cfg["mcp"] = map[string]any{}
				}
				if len(limits) == 1 {
					object(cfg, "context")["default_profile"] = "cheap"
				}
			})
			mustRun(t, runApply, append(limits[1:], "--no-review")...)
			if last {
				passesEveryVerify(t)
			}
			for _, file := range []string{path, codex} {
				text, err := os.ReadFile(file)
				if err != nil && !(last && errors.Is(err, os.ErrNotExist)) {
					t.Fatal(err)
				}
				body := string(text)
				if strings.Contains(body, "context7") == last || strings.Contains(body, "mine") == last || strings.Contains(body, "github") {
					t.Errorf("the file must hold the servers of the setup:\n%s", body)
				}
			}
		})
	}
}

func TestDefaultProfile_TextOfTheUserInASharedFile_DoesNotCountTowardsTheCap(t *testing.T) {
	for _, name := range limitingProfiles {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			editProjectConfig(t, project, setDefaultProfileOf(name))
			mustRun(t, runApply, "--no-review")
			path := filepath.Join(project, "AGENTS.md")
			writeUserFile(t, path, readFile(t, path)+"\n"+strings.Repeat("Our own notes for this project.\n", 4000))
			before := projectFiles(t, project)
			passesEveryVerify(t)
			mustRun(t, runApply, "--no-review")
			sameFiles(t, before, projectFiles(t, project))
		})
	}
}

func TestDefaultProfile_MemorySwitchedOffLater_VerifyPasses(t *testing.T) {
	for _, changed := range []string{"methodology", "tool"} {
		t.Run(changed, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			tools := everyTool
			if changed == "tool" {
				tools = "--agents=claude-code,opencode,codex"
			}
			initAndApply(t, "--methodology=tdd", tools, "--mcp=context7,github")
			editProjectConfig(t, project, setDefaultProfileOf("cheap"))
			editProjectConfig(t, project, func(cfg map[string]any) {
				if changed == "tool" {
					object(cfg, "adapters")["cursor"] = map[string]any{"enabled": true}
				} else {
					cfg["methodology"] = "sdd"
				}
			})
			mustRun(t, runApply, "--no-review")
			passesEveryVerify(t)
			editProjectConfig(t, project, func(cfg map[string]any) {
				object(object(cfg, "components"), "memory")["enabled"] = false
			})
			mustRun(t, runApply, "--no-review")
			passesEveryVerify(t)
		})
	}
}
