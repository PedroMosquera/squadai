package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/managed"
)

var modelLine = regexp.MustCompile(`(?m)^model: (.*)$`)

// roleModels returns the model line of each role by file, "" when it has none.
func roleModels(t *testing.T, project string, tools ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tool := range tools {
		files, err := filepath.Glob(filepath.Join(project, tool, "agents", "*.md"))
		if err != nil || len(files) < 4 {
			t.Fatalf("precondition: %s has roles, got %v (%v)", tool, files, err)
		}
		for _, file := range files {
			head, _, _ := strings.Cut(strings.TrimPrefix(readFile(t, file), "---\n"), "\n---\n")
			model := ""
			if m := modelLine.FindStringSubmatch(head); m != nil {
				model = m[1]
			}
			out[tool+"/"+filepath.Base(file)] = model
		}
	}
	return out
}

func TestApply_AC_1_RolesInToolsForAnyProviderUseTheModelOfTheSession(t *testing.T) {
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology="+methodology, "--model-tier=performance", everyTool, "--mcp=none")
			for role, model := range roleModels(t, project, ".opencode", ".pi") {
				if model != "" {
					t.Errorf("%s asks for %s, which needs an account that the user may not have", role, model)
				}
			}
			for role, model := range roleModels(t, project, ".cursor", ".claude") {
				if model == "" && role != ".claude/squadai-manager.md" {
					t.Errorf("%s lost its model line", role)
				}
			}
			passesVerify(t)
		})
	}
}

func TestApply_AC_1_AModelThatTheSetupNamesForTheToolStays(t *testing.T) {
	_, project := setUpTeam(t)
	editProject(t, project, func(cfg map[string]any) {
		object(cfg, "models", "profiles")["ours"] = map[string]any{"adapters": map[string]any{"opencode": "openai/gpt-6.2-sol"}}
		object(cfg, "models", "overrides")["sdd.verifier"] = "ours"
	})
	applyOutput(t)
	for role, model := range roleModels(t, project, ".opencode", ".pi") {
		want := map[string]string{
			".opencode/verifier.md": "openai/gpt-6.2-sol",
		}[role]
		if model != want {
			t.Errorf("%s has the model %q, want %q", role, model, want)
		}
	}
	passesVerify(t)
}

func TestApply_AC_1_OnlyAModelOfAnotherProviderInModelsJSONCounts(t *testing.T) {
	for _, c := range []struct {
		name, standard, want string
		personal             bool
	}{
		{"set by the user", "openai/gpt-6.2-sol", "openai/gpt-6.2-sol", true},
		{"set by the project", "openai/gpt-6.2-sol", "openai/gpt-6.2-sol", false},
		{"from squadai models update", "anthropic/claude-sonnet-9", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, project := setUpTeam(t)
			if !c.personal {
				dir = project
			}
			tiers := `{"tiers":{"standard":"` + c.standard + `"}}`
			writeUserFile(t, filepath.Join(dir, ".squadai", "models.json"), `{"schema_version":1,"adapters":{"opencode":`+tiers+`,"pi":`+tiers+`}}`)
			applyOutput(t)
			got := roleModels(t, project, ".opencode", ".pi")
			for _, role := range []string{".opencode/implementer.md", ".pi/implementer.md"} {
				if got[role] != c.want {
					t.Errorf("%s has the model %q, want %q", role, got[role], c.want)
				}
			}
			if model, ok := got[".opencode/verifier.md"]; !ok || model != "" {
				t.Errorf("a role of a tier that the file does not name has the model %q", model)
			}
			if !c.personal || c.want == "" {
				passesVerify(t)
			}
		})
	}
}

func TestApply_AC_2_TakesTheModelOutOfRolesOfEveryOlderVersion(t *testing.T) {
	for _, version := range append([]string{"0.11.1-conventional"}, olderProjects...) {
		t.Run(version, func(t *testing.T) {
			project := projectFrom(t, version)
			newMachineWithEveryTool(t)
			t.Chdir(project)
			for role, model := range roleModels(t, project, ".opencode", ".pi") {
				if !strings.HasPrefix(model, "anthropic/") {
					t.Fatalf("precondition: %s names a model of Anthropic's, got %q", role, model)
				}
			}
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			for role, model := range roleModels(t, project, ".opencode", ".pi") {
				if model != "" {
					t.Errorf("%s still has the model %s", role, model)
				}
			}
			passesVerify(t)
		})
	}
}

func TestApply_AC_2_KeepsAModelThatTheUserChose(t *testing.T) {
	for _, version := range append([]string{"0.11.1-conventional"}, olderProjects...) {
		for name, model := range map[string]string{"another provider": "openai/gpt-6.2-sol", "another model that SquadAI knows": "anthropic/claude-haiku-5-5"} {
			t.Run(version+" "+name, func(t *testing.T) {
				project := projectFrom(t, version)
				newMachineWithEveryTool(t)
				t.Chdir(project)
				mine := map[string]string{}
				for _, file := range []string{".opencode/agents/implementer.md", ".pi/agents/implementer.md"} {
					mine[file] = modelLine.ReplaceAllString(readFile(t, filepath.Join(project, file)), "model: "+model)
					writeUserFile(t, filepath.Join(project, file), mine[file])
				}
				namesOnce(t, project, applyOutput(t), mine, "delete the file and apply again")
				holds(t, project, mine)
			})
		}
	}
}

func TestApply_AC_2_KeepsAModelThatTheUserBroughtUpToDate(t *testing.T) {
	for version, roles := range map[string][]string{
		"0.9.0-sdd":  {".opencode/agents/implementer.md", ".pi/agents/implementer.md", ".opencode/agents/verifier.md"},
		"0.10.0-tdd": {".opencode/agents/implementer.md", ".pi/agents/implementer.md", ".opencode/agents/reviewer.md"},
	} {
		for _, crlf := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, CRLF %v", version, crlf), func(t *testing.T) {
				project := projectFrom(t, version)
				newMachineWithEveryTool(t)
				t.Chdir(project)
				mine := map[string]string{}
				for _, file := range roles {
					old := readFile(t, filepath.Join(project, file))
					mine[file] = strings.NewReplacer("claude-sonnet-5-5", "claude-sonnet-5-6", "claude-fable-5-1", "claude-fable-5-2").Replace(old)
					if mine[file] == old {
						t.Fatalf("precondition: %s names an older model", file)
					}
					if crlf {
						mine[file] = strings.ReplaceAll(mine[file], "\n", "\r\n")
					}
					writeUserFile(t, filepath.Join(project, file), mine[file])
				}
				namesOnce(t, project, applyOutput(t), mine, "delete the file and apply again")
				holds(t, project, mine)
			})
		}
	}
}

var newerModels = strings.NewReplacer("claude-sonnet-5-5", "claude-sonnet-5-6", "claude-fable-5-1", "claude-fable-5-2")

// bringUpToDate sets the newer model in a role that an older version wrote.
func bringUpToDate(t *testing.T, project string, files ...string) map[string]string {
	t.Helper()
	mine := map[string]string{}
	for _, file := range files {
		old := readFile(t, filepath.Join(project, file))
		if mine[file] = newerModels.Replace(old); mine[file] == old {
			t.Fatalf("precondition: %s names an older model", file)
		}
		writeUserFile(t, filepath.Join(project, file), mine[file])
	}
	return mine
}

func TestApply_AC_2_KeepsANewerModelAfterATeammateWithoutTheTool(t *testing.T) {
	project := projectFrom(t, "0.10.0-tdd")
	mine := bringUpToDate(t, project, ".opencode/agents/debugger.md", ".pi/agents/debugger.md")
	newMachine(t, ".claude")
	t.Chdir(project)
	applyOutput(t)
	holds(t, project, mine)
	newMachineWithEveryTool(t)
	namesOnce(t, project, applyOutput(t), mine, "delete the file and apply again")
	holds(t, project, mine)
}

func TestApply_AC_2_KeepsANewerModelWhenTheRoleGoes(t *testing.T) {
	for name, change := range map[string]func(cfg map[string]any){
		"tool off": switchOff("adapters", "opencode"),
		"another way of working": func(cfg map[string]any) {
			cfg["methodology"] = "sdd"
			delete(cfg, "team")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			mine := bringUpToDate(t, project, ".opencode/agents/debugger.md")
			other := filepath.Join(project, ".opencode", "agents", "planner.md")
			readFile(t, other)
			editProject(t, project, change)
			namesOnce(t, project, applyOutput(t), mine)
			holds(t, project, mine)
			if name == "tool off" {
				if _, err := os.Stat(other); !os.IsNotExist(err) {
					t.Errorf("a role that nobody edited stays: %v", err)
				}
			}
		})
	}
}

const newerCatalog = `{"schema_version":1,"adapters":{
	"opencode":{"tiers":{"premium":"anthropic/claude-fable-5-2","standard":"anthropic/claude-sonnet-5-6","cheap":"anthropic/claude-haiku-5-5"}},
	"pi":{"tiers":{"premium":"anthropic/claude-fable-5-2","standard":"anthropic/claude-sonnet-5-6","cheap":"anthropic/claude-haiku-5-5"}}}}`

func TestApply_AC_2_KeepsANewerModelWhenModelsJSONComesLater(t *testing.T) {
	for name, tt := range map[string]struct {
		file string
		off  bool
	}{
		"for the user":              {file: "home"},
		"for the project":           {file: "project"},
		"and the tool switched off": {file: "home", off: true},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			dir := map[string]string{"home": newMachineWithEveryTool(t), "project": project}[tt.file]
			t.Chdir(project)
			mine := bringUpToDate(t, project, ".opencode/agents/debugger.md", ".pi/agents/debugger.md")
			writeUserFile(t, filepath.Join(dir, ".squadai", "models.json"), newerCatalog)
			if tt.off {
				editProject(t, project, switchOff("adapters", "opencode"))
			}
			for range 2 {
				namesOnce(t, project, applyOutput(t), mine)
				holds(t, project, mine)
			}
		})
	}
}

// rolesWithAModel returns the roles for OpenCode and Pi, relative to project.
func rolesWithAModel(t *testing.T, project string) []string {
	t.Helper()
	var out []string
	for _, dir := range []string{".opencode/agents", ".pi/agents"} {
		entries, err := os.ReadDir(filepath.Join(project, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			out = append(out, dir+"/"+e.Name())
		}
	}
	return out
}

// giveModel sets the model of roles, as an older version did for such a setup.
func giveModel(t *testing.T, project, model string, files ...string) {
	t.Helper()
	for _, file := range files {
		path := filepath.Join(project, file)
		writeUserFile(t, path, modelLine.ReplaceAllString(readFile(t, path), "model: "+model))
	}
}

// addAgent sets up an agent of the user's, with the files that an older version
// wrote for it.
func addAgent(t *testing.T, project, model string) (files []string) {
	t.Helper()
	line := ""
	if model != "" {
		line = "model: " + model + "\n"
	}
	editProject(t, project, func(cfg map[string]any) {
		object(cfg, "agents")["helper"] = map[string]any{"description": "Helps", "model": model}
	})
	files = []string{".opencode/agents/helper.md", ".pi/agents/helper.md"}
	for _, file := range files {
		writeUserFile(t, filepath.Join(project, file), "---\ndescription: Helps\n"+line+"---\n")
		if err := managed.TrackCreatedFile(project, file); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestApply_AC_2_TakesOutNewerModelsBesideOthersOfTheSetup(t *testing.T) {
	const openai = "openai/gpt-6.2-sol"
	for name, set := range map[string]func(t *testing.T, project string) (models string){
		"an agent of the user's": func(t *testing.T, project string) string {
			addAgent(t, project, "")
			return newerCatalog
		},
		"the small model for a role": func(t *testing.T, project string) string {
			editProject(t, project, func(cfg map[string]any) { object(cfg, "models", "overrides")["tdd.implementer"] = "cheap" })
			giveModel(t, project, "anthropic/claude-haiku-5-5", ".opencode/agents/implementer.md", ".pi/agents/implementer.md", ".cursor/agents/implementer.md")
			return newerCatalog
		},
		"another provider for a role": func(t *testing.T, project string) string {
			editProject(t, project, func(cfg map[string]any) {
				object(cfg, "models", "profiles")["review"] = map[string]any{"tier": "premium", "adapters": map[string]any{"opencode": openai}}
				object(cfg, "models", "overrides")["tdd.reviewer"] = "review"
			})
			giveModel(t, project, openai, ".opencode/agents/reviewer.md")
			return newerCatalog
		},
		"another provider for a tier": func(t *testing.T, project string) string {
			giveModel(t, project, openai, ".opencode/agents/debugger.md", ".opencode/agents/planner.md", ".opencode/agents/reviewer.md")
			return strings.Replace(newerCatalog, "anthropic/claude-fable-5-2", openai, 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			bringUpToDate(t, project, rolesWithAModel(t, project)...)
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), set(t, project))
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			passesVerify(t)
		})
	}
}

func TestApply_AC_2_KeepsNewerModelsThatOnlyTheUserCanHaveSet(t *testing.T) {
	inEveryRole := func(tiers string) func(t *testing.T, project string) map[string]string {
		return func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), `{"schema_version":1,"adapters":{`+tiers+`}}`)
			return bringUpToDate(t, project, rolesWithAModel(t, project)...)
		}
	}
	for name, set := range map[string]func(t *testing.T, project string) map[string]string{
		"in every role, with a models.json for an older one": inEveryRole(`"opencode":{"tiers":{"standard":"anthropic/claude-sonnet-5-5"}},
			"pi":{"tiers":{"standard":"anthropic/claude-sonnet-5-5"}}`),
		"in every role, with a models.json for another tier": inEveryRole(`"opencode":{"tiers":{"cheap":"openai/gpt-6.2-mini"}},
			"pi":{"tiers":{"cheap":"openai/gpt-6.2-mini"}}`),
		"in every role, with a models.json for one tier": inEveryRole(`"opencode":{"tiers":{"standard":"anthropic/claude-sonnet-5-6"}},
			"pi":{"tiers":{"standard":"anthropic/claude-sonnet-5-6"}}`),
		"in every role, with a models.json for one tool": inEveryRole(`"opencode":{"tiers":{"premium":"anthropic/claude-fable-5-2","standard":"anthropic/claude-sonnet-5-6"}}`),
		"in every role, without a models.json": func(t *testing.T, project string) map[string]string {
			return bringUpToDate(t, project, rolesWithAModel(t, project)...)
		},
		"in the only role left": func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
			const role = ".opencode/agents/debugger.md"
			for _, file := range rolesWithAModel(t, project) {
				if file == role {
					continue
				}
				if err := os.Remove(filepath.Join(project, file)); err != nil {
					t.Fatal(err)
				}
			}
			return bringUpToDate(t, project, role)
		},
		"in every role but one, which has another provider": func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
			const role = ".opencode/agents/debugger.md"
			mine := bringUpToDate(t, project, rolesWithAModel(t, project)...)
			giveModel(t, project, "openai/gpt-6.2-sol", role)
			mine[role] = readFile(t, filepath.Join(project, role))
			return mine
		},
		"in both files of one role, beside other providers": func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
			editProject(t, project, func(cfg map[string]any) {
				for _, profile := range []string{"premium", "balanced"} {
					object(cfg, "models", "profiles", profile)["adapters"] = map[string]any{"opencode": "openai/gpt-6.2-sol", "pi": "openai/gpt-6.2-sol"}
				}
			})
			giveModel(t, project, "openai/gpt-6.2-sol", otherRoles(t, project, "orchestrator.md")...)
			return bringUpToDate(t, project, ".opencode/agents/orchestrator.md", ".pi/agents/orchestrator.md")
		},
		"in both files of one role, beside the small model": func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
			others := otherRoles(t, project, "orchestrator.md")
			editProject(t, project, func(cfg map[string]any) {
				for _, file := range others {
					object(cfg, "models", "overrides")["tdd."+strings.TrimSuffix(filepath.Base(file), ".md")] = "cheap"
				}
			})
			giveModel(t, project, "anthropic/claude-haiku-5-5", others...)
			return bringUpToDate(t, project, ".opencode/agents/orchestrator.md", ".pi/agents/orchestrator.md")
		},
		"in an agent of their own": func(t *testing.T, project string) map[string]string {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
			bringUpToDate(t, project, rolesWithAModel(t, project)...)
			return bringUpToDate(t, project, addAgent(t, project, "anthropic/claude-sonnet-5-5")[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			mine := set(t, project)
			for range 2 {
				namesOnce(t, project, applyOutput(t), mine)
				holds(t, project, mine)
			}
		})
	}
}

func otherRoles(t *testing.T, project, role string) []string {
	t.Helper()
	return slices.DeleteFunc(rolesWithAModel(t, project), func(file string) bool { return filepath.Base(file) == role })
}

func TestApply_AC_2_KeepsANewerModelBesideAQuotedOne(t *testing.T) {
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	const role = ".opencode/agents/debugger.md"
	mine := bringUpToDate(t, project, role)
	mine[role] = strings.Replace(mine[role], agents.RefinementPlaceholder, "Our config:\n\nmodel: anthropic/claude-sonnet-5-6\n", 1)
	if !strings.Contains(mine[role], "Our config") {
		t.Fatal("precondition: the role has a place for the project's instructions")
	}
	writeUserFile(t, filepath.Join(project, role), mine[role])
	out := applyOutput(t)
	holds(t, project, mine)
	namesOnce(t, project, out, mine)
}

func TestApply_AC_2_TakesOutANewerModelThatTheSetupGave(t *testing.T) {
	const orchestrator = ".opencode/agents/orchestrator.md" // no profile covers it
	for name, give := range map[string]func(t *testing.T, home, project string){
		"models.json of the user": func(t *testing.T, home, _ string) {
			writeUserFile(t, filepath.Join(home, ".squadai", "models.json"), newerCatalog)
		},
		"models.json of the project": func(t *testing.T, _, project string) {
			writeUserFile(t, filepath.Join(project, ".squadai", "models.json"), newerCatalog)
		},
		"a profile": func(t *testing.T, _, project string) {
			editProject(t, project, func(cfg map[string]any) {
				for profile, model := range map[string]string{"premium": "anthropic/claude-fable-5-2", "balanced": "anthropic/claude-sonnet-5-6"} {
					object(cfg, "models", "profiles", profile)["adapters"] = map[string]any{"opencode": model, "pi": model}
				}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			home := newMachineWithEveryTool(t)
			t.Chdir(project)
			files := rolesWithAModel(t, project)
			if name == "a profile" {
				files = otherRoles(t, project, filepath.Base(orchestrator))
			}
			bringUpToDate(t, project, files...)
			give(t, home, project)
			out := applyOutput(t)
			if strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			if says := strings.Contains(out, "claude-fable-5-2: .opencode/agents/debugger.md, "); says != (name != "a profile") {
				t.Errorf("apply says that it took the models out: %v\n%s", says, out[strings.Index(out, "Apply complete"):])
			}
			for role, model := range roleModels(t, project, ".opencode", ".pi") {
				if (model != "") != (name == "a profile" && !strings.HasSuffix(role, "/orchestrator.md")) {
					t.Errorf("%s has the model %q", role, model)
				}
			}
			passesVerify(t)
		})
	}
	t.Run("a profile for other roles", func(t *testing.T) {
		project := projectFrom(t, "0.10.0-tdd")
		newMachineWithEveryTool(t)
		t.Chdir(project)
		mine := bringUpToDate(t, project, orchestrator)
		editProject(t, project, func(cfg map[string]any) {
			object(cfg, "models", "profiles", "balanced")["adapters"] = map[string]any{"opencode": "anthropic/claude-sonnet-5-6"}
		})
		namesOnce(t, project, applyOutput(t), mine)
		holds(t, project, mine)
	})
}

func TestApply_AC_2_SaysOnceWhichModelsItTakesOut(t *testing.T) {
	const role, small = ".opencode/agents/implementer.md", "anthropic/claude-haiku-5-5"
	for name, setUp := range map[string]func(t *testing.T, home, project string){
		"nothing edited": func(*testing.T, string, string) {},
		"nothing edited, with Windows line endings": func(*testing.T, string, string) {},
		"set by hand to what a models.json names": func(t *testing.T, home, project string) {
			giveModel(t, project, small, role)
			writeUserFile(t, filepath.Join(home, ".squadai", "models.json"), `{"schema_version":1,"adapters":{"opencode":{"tiers":{"standard":"`+small+`"}}}}`)
		},
		"set by hand to the tier of the setup": func(t *testing.T, _, project string) {
			giveModel(t, project, small, role)
			editProject(t, project, func(cfg map[string]any) { object(cfg, "models", "overrides")["tdd.implementer"] = "cheap" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			home := newMachineWithEveryTool(t)
			t.Chdir(project)
			setUp(t, home, project)
			before := roleModels(t, project, ".opencode", ".pi")
			if strings.HasSuffix(name, "Windows line endings") {
				rewrite(t, project, func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }, ".opencode/agents/*.md", ".pi/agents/*.md")
			}
			var dry bytes.Buffer
			if err := RunApply([]string{"--dry-run"}, &dry); err != nil {
				t.Fatal(err)
			}
			first, second := applyOutput(t), applyOutput(t)
			taken := map[string][]string{}
			for file := range before {
				if !modelLine.MatchString(readFile(t, filepath.Join(project, strings.Replace(file, "/", "/agents/", 1)))) {
					taken[before[file]] = append(taken[before[file]], strings.Replace(file, "/", "/agents/", 1))
				}
			}
			if taken[before[".opencode/implementer.md"]] == nil {
				t.Fatal("precondition: the role loses its model")
			}
			var list strings.Builder
			for _, model := range slices.Sorted(maps.Keys(taken)) {
				slices.Sort(taken[model])
				fmt.Fprintf(&list, "\n  %s: %s", model, strings.Join(taken[model], ", "))
			}
			backup, _, _ := strings.Cut(first[strings.Index(first, "Backup: ")+len("Backup: "):], "\n")
			for name, out := range map[string]string{"dry run": dry.String(), "apply": first} {
				if !strings.Contains(out, "of their own:"+list.String()+"\n  To give") || strings.Contains(out, "Backup "+backup+" has the files") != (name == "apply") {
					t.Errorf("%s: want the files by model:%s\ngot:\n%s", name, &list, out[strings.LastIndex(out, "\n  skip"):])
				}
			}
			if strings.Contains(second, "model of your session") {
				t.Errorf("the next apply says it again:\n%s", second)
			}
		})
	}
}

func TestApply_AC_2_TheNoteOnModelsIsAboutRolesOnly(t *testing.T) {
	_, project := setUpTeam(t)
	command := map[string]any{"description": "Ship it", "template": "Ship.", "model": "openai/gpt-6.2-sol"}
	editProject(t, project, func(cfg map[string]any) { object(cfg, "commands")["ship"] = command })
	applyOutput(t)
	file := filepath.Join(project, ".opencode", "commands", "ship.md")
	if !modelLine.MatchString(readFile(t, file)) {
		t.Fatalf("precondition: the command names a model:\n%s", readFile(t, file))
	}
	delete(command, "model")
	editProject(t, project, func(cfg map[string]any) { object(cfg, "commands")["ship"] = command })
	if out := applyOutput(t); modelLine.MatchString(readFile(t, file)) || strings.Contains(out, "of your session") {
		t.Errorf("the command:\n%s\napply says:\n%s", readFile(t, file), out[strings.Index(out, "Apply complete"):])
	}
}

func TestApply_AC_2_WithJSONTheNoteOnModelsGoesToStderr(t *testing.T) {
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	var out bytes.Buffer
	said := captureStderr(t, func() {
		if err := RunApply([]string{"--json"}, &out); err != nil {
			t.Fatal(err)
		}
	})
	if !json.Valid(out.Bytes()) || !strings.Contains(said, "claude-sonnet-5-5: .opencode/agents/brainstormer.md") {
		t.Errorf("stderr:\n%s\nstdout is JSON: %v", said, json.Valid(out.Bytes()))
	}
}

func TestApply_AC_2_DeletesARoleOfTheSetupWithANewerModel(t *testing.T) {
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	// 0.10.0 wrote a role of project.json the same way, and recorded only its name.
	editProject(t, project, func(cfg map[string]any) {
		cfg["agents"] = map[string]any{"helper": map[string]any{"description": "Helps", "mode": "subagent", "model": "anthropic/claude-sonnet-5-6", "prompt": "Do it."}}
	})
	applyOutput(t)
	helper := filepath.Join(project, ".opencode", "agents", "helper.md")
	readFile(t, helper)
	forgetContents(t, project)
	editProject(t, project, switchOff("adapters", "opencode"))
	if out := applyOutput(t); strings.Contains(out, "keep ") || strings.Contains(out, "of your session") {
		t.Errorf("apply kept files that hold nothing of the user's, or says that a role it deletes changes its model:\n%s", out[strings.Index(out, "Apply complete"):])
	}
	if _, err := os.Stat(helper); !os.IsNotExist(err) {
		t.Errorf("the role stays: %v", err)
	}
}

func TestApply_AC_1_ATierOnARoleStillChangesNothing(t *testing.T) {
	tier := func(project string) {
		editProject(t, project, func(cfg map[string]any) {
			for _, role := range []string{"orchestrator", "implementer"} {
				object(cfg, "team", role)["model"] = "premium"
			}
		})
	}
	t.Run("new setup", func(t *testing.T) {
		newMachineWithEveryTool(t)
		project := t.TempDir()
		t.Chdir(project)
		initAndApply(t, "--methodology=conventional", everyTool, "--mcp=none")
		before := roleModels(t, project, ".opencode", ".pi", ".cursor", ".claude")
		tier(project)
		applyOutput(t)
		if got := roleModels(t, project, ".opencode", ".pi", ".cursor", ".claude"); !maps.Equal(got, before) {
			t.Errorf("the roles have the models\n%v\nwant\n%v", got, before)
		}
	})
	t.Run("upgrade", func(t *testing.T) {
		project := projectFrom(t, "0.11.1-conventional")
		newMachineWithEveryTool(t)
		t.Chdir(project)
		tier(project)
		if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
			t.Fatal(err)
		}
		if out := applyOutput(t); strings.Contains(out, "keep ") {
			t.Errorf("apply names files that nobody changed:\n%s", out[strings.Index(out, "Apply complete"):])
		}
		passesVerify(t)
	})
}

func TestApply_AC_2_TakesTheModelOutWithoutARecordOfTheFiles(t *testing.T) {
	project := projectFrom(t, "0.11.1-conventional")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	if out := applyOutput(t); strings.Contains(out, "keep ") {
		t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
	}
	for role, model := range roleModels(t, project, ".opencode", ".pi") {
		if model != "" {
			t.Errorf("%s still has the model %s", role, model)
		}
	}
}

func TestApply_AC_1_AC_3_ClaudeCodeGetsTheDescriptionOfEveryRole(t *testing.T) {
	for _, version := range append([]string{"0.11.1-conventional", "0.11.1-conventional without a record"}, olderProjects...) {
		t.Run(version, func(t *testing.T) {
			version, noRecord := strings.CutSuffix(version, " without a record")
			project := projectFrom(t, version)
			if noRecord {
				if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
					t.Fatal(err)
				}
			}
			newMachineWithEveryTool(t)
			t.Chdir(project)
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			roles, err := filepath.Glob(filepath.Join(project, ".claude", "agents", "*.md"))
			if err != nil || len(roles) < 4 {
				t.Fatalf("roles %v, %v", roles, err)
			}
			for _, role := range roles {
				_, text, _ := strings.Cut(readFile(t, role), "\ndescription: ")
				if text, _, _ = strings.Cut(text, "\n"); len(text) < 20 {
					t.Errorf("%s has the description %q", filepath.Base(role), text)
				}
			}
			passesVerify(t)
		})
	}
}

func TestApply_AC_3_KeepsADescriptionOfTheOrchestratorThatTheUserWrote(t *testing.T) {
	const file = ".claude/agents/orchestrator.md"
	for _, version := range append([]string{"0.11.1-conventional"}, olderProjects...) {
		t.Run(version, func(t *testing.T) {
			project := projectFrom(t, version)
			newMachineWithEveryTool(t)
			t.Chdir(project)
			mine := map[string]string{file: strings.Replace(readFile(t, filepath.Join(project, file)), "description: |\n", "description: Leads my team.\n", 1)}
			writeUserFile(t, filepath.Join(project, file), mine[file])
			namesOnce(t, project, applyOutput(t), mine, "delete the file and apply again")
			holds(t, project, mine)
		})
	}
}
