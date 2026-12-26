package cli

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// itemKinds add an item of each kind that SquadAI names a file after. file is
// where Claude Code gets it.
var itemKinds = map[string]struct {
	add  func(cfg map[string]any, name string)
	file string
}{
	"skill":   {func(cfg map[string]any, name string) { object(cfg, "skills", name)["content"] = "x" }, ".claude/skills/%s/SKILL.md"},
	"command": {func(cfg map[string]any, name string) { object(cfg, "commands", name)["template"] = "x" }, ".claude/commands/%s.md"},
	"agent":   {func(cfg map[string]any, name string) { object(cfg, "agents", name)["prompt"] = "x" }, ".claude/agents/%s.md"},
	"plugin": {func(cfg map[string]any, name string) {
		plugin := object(cfg, "plugins", name)
		plugin["enabled"], plugin["install_method"], plugin["supported_agents"] = true, "skill_files", []string{"claude-code"}
	}, ".claude/skills/%s/SKILL.md"},
}

// smallProject makes a project in its own folder of parent, without applying.
func smallProject(t *testing.T, parent string) (project string) {
	t.Helper()
	newMachineWithEveryTool(t)
	project = filepath.Join(parent, "project")
	writeUserFile(t, filepath.Join(project, "README.md"), "my readme\n")
	t.Chdir(project)
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=conventional", "--agents=claude-code,opencode", "--mcp=none", "--json"}, &out); err != nil {
		t.Fatalf("init: %v\n%s", err, out.String())
	}
	editProject(t, project, func(cfg map[string]any) { object(cfg, "components", "plugins")["enabled"] = true })
	return project
}

// output runs a command that must succeed and returns what it prints.
func output(t *testing.T, run func([]string, io.Writer) error, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Errorf("%v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

// failsVerify checks that both kinds of verify fail and say why.
func failsVerify(t *testing.T, want ...string) string {
	t.Helper()
	var all strings.Builder
	for _, flags := range [][]string{nil, {"--ci"}, {"--json"}, {"--ci", "--json"}} {
		var out bytes.Buffer
		if err := RunVerify(flags, &out); err == nil {
			t.Errorf("verify %v passes:\n%s", flags, out.String())
		} else {
			fmt.Fprintln(&all, err)
		}
		text := out.String()
		if slices.Contains(flags, "--json") {
			text = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(text)
		}
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("verify %v does not say %q:\n%s", flags, w, out.String())
			}
		}
		all.WriteString(out.String())
	}
	return all.String()
}

func TestApply_LeavesOutANameThatLeadsOutOfItsFolder(t *testing.T) {
	for kind, item := range itemKinds {
		for _, name := range []string{"../../../victim", "../../README", "a/../../b", "/etc/x", `..\x`, `C:\x`, "C:/x", "a\x1b[31mb"} {
			t.Run(fmt.Sprintf("%s %q", kind, name), func(t *testing.T) {
				parent := t.TempDir()
				project := smallProject(t, parent)
				writeUserFile(t, filepath.Join(parent, "victim.md"), "beside the project\n")
				writeUserFile(t, filepath.Join(parent, "victim", "SKILL.md"), "beside the project\n")
				editProject(t, project, func(cfg map[string]any) { item.add(cfg, "good"); item.add(cfg, name) })
				before := projectFiles(t, parent)

				says := fmt.Sprintf("%s %q: its name", kind, name)
				for _, text := range []string{
					output(t, RunPlan), output(t, RunDiff), output(t, RunApply, "--dry-run"),
					applyOutput(t, "--overwrite-unmanaged"), applyOutput(t),
				} {
					if !strings.Contains(text, says) || strings.Contains(text, "\x1b[31m") {
						t.Errorf("the output does not say %q:\n%s", says, text)
					}
				}
				after := projectFiles(t, parent)
				if _, ok := after["project/"+fmt.Sprintf(item.file, "good")]; !ok {
					t.Errorf("the other %s is missing", kind)
				}
				for file, body := range before {
					if after[file] != body {
						t.Errorf("%s changed", file)
					}
				}
				failsVerify(t, says)
				removeOutput(t, "--force")
				maps.DeleteFunc(before, func(file, _ string) bool { return strings.HasPrefix(file, "project/.squadai/") })
				sameFiles(t, projectFiles(t, parent), before)
			})
		}
	}
}

func TestApply_WritesAnUnusualNameInsideItsFolder(t *testing.T) {
	for kind, item := range itemKinds {
		for _, name := range []string{"sub/name", "a:b", "x ", ".hidden", "a..b"} {
			t.Run(kind+" "+name, func(t *testing.T) {
				project := smallProject(t, t.TempDir())
				before := projectFiles(t, project)
				editProject(t, project, func(cfg map[string]any) { item.add(cfg, name) })
				applyOutput(t)
				got := projectFiles(t, project)
				file := fmt.Sprintf(item.file, name)
				if got[file] == "" {
					t.Fatalf("%s is missing", file)
				}
				applyOutput(t)
				sameFiles(t, projectFiles(t, project), got)
				passesVerify(t)
				if text := output(t, RunDiff); !strings.Contains(text, "Nothing to change.") {
					t.Errorf("diff still shows a change:\n%s", text)
				}
				removeOutput(t, "--force")
				sameFiles(t, projectFiles(t, project), before)
			})
		}
	}
}

func TestApply_DoesNotCheckTheNameOfAnItemThatIsOff(t *testing.T) {
	for kind, item := range itemKinds {
		t.Run(kind, func(t *testing.T) {
			project := smallProject(t, t.TempDir())
			editProject(t, project, func(cfg map[string]any) {
				item.add(cfg, "../../../victim")
				if kind == "plugin" {
					switchOff("plugins", "../../../victim")(cfg)
				} else {
					switchOff("components", kind+"s")(cfg)
				}
			})
			if out := applyOutput(t); strings.Contains(out, "victim") {
				t.Errorf("apply names an item that is off:\n%s", out)
			}
			passesVerify(t)
			removeOutput(t, "--force")
		})
	}
}

func TestApply_LeavesOutAPluginOfThePolicyByItsName(t *testing.T) {
	project := smallProject(t, t.TempDir())
	writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"),
		`{"version":1,"required":{"plugins":{"../../../victim":{"enabled":true,"install_method":"skill_files","supported_agents":["claude-code"]}}}}`)
	if out := applyOutput(t); !strings.Contains(out, `plugin "../../../victim": its name`) {
		t.Errorf("apply does not name the plugin:\n%s", out)
	}
	failsVerify(t, `plugin "../../../victim": its name`)
	removeOutput(t, "--force")
}

func TestRemove_WorksWithANameThatNoOtherCommandAccepts(t *testing.T) {
	project := smallProject(t, t.TempDir())
	before := projectFiles(t, project)
	applyOutput(t)
	editProject(t, project, func(cfg map[string]any) { object(cfg, "mcp", "a\nb")["enabled"] = true })
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review"}, &out); err == nil {
		t.Fatal("precondition: apply refuses a line break in the name of a server")
	}
	removeOutput(t, "--force")
	got := projectFiles(t, project)
	sameFiles(t, got, before)
}

const secret = "TOP-SECRET-LINE"

// fileFields are the fields of project.json and policy.json that name a file.
var fileFields = map[string]struct {
	set   func(t *testing.T, project, path string)
	names string
	file  string // where the text goes
}{
	"content_file": {func(t *testing.T, project, path string) {
		editProject(t, project, func(cfg map[string]any) { object(cfg, "skills", "mine")["content_file"] = path })
	}, `skill "mine": content_file`, ".claude/skills/mine/SKILL.md"},
	"prompt_file": {func(t *testing.T, project, path string) {
		editProject(t, project, func(cfg map[string]any) { object(cfg, "agents", "mine")["prompt_file"] = path })
	}, `agent "mine": prompt_file`, ".claude/agents/mine.md"},
	"prompt_file of the policy": {func(t *testing.T, project, path string) {
		writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), fmt.Sprintf(`{"version":1,"required":{"agents":{"mine":{"prompt_file":%q}}}}`, path))
	}, `agent "mine": prompt_file`, ".claude/agents/mine.md"},
	"team_standards_file": {func(t *testing.T, project, path string) {
		editProject(t, project, func(cfg map[string]any) { object(cfg, "rules")["team_standards_file"] = path })
	}, `rules: team_standards_file`, "AGENTS.md"},
	"instructions_template": {func(t *testing.T, project, path string) {
		editProject(t, project, func(cfg map[string]any) { object(cfg, "copilot")["instructions_template"] = "file:" + path })
	}, `copilot: instructions_template`, ".github/copilot-instructions.md"},
	"instructions_template of the policy": {func(t *testing.T, project, path string) {
		writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), fmt.Sprintf(`{"version":1,"required":{"copilot":{"instructions_template":%q}}}`, "file:"+path))
	}, `copilot: instructions_template`, ".github/copilot-instructions.md"},
}

func TestApply_NeverReadsAFileThatIsNotInTheProject(t *testing.T) {
	ways := map[string]func(t *testing.T, project, outside string) (path string){
		"with dots": func(_ *testing.T, _, _ string) string { return "../../secret.txt" },
		"absolute":  func(_ *testing.T, _, outside string) string { return outside },
		"dots to an absolute path": func(_ *testing.T, _, outside string) string {
			return strings.Repeat("../", 40) + strings.TrimPrefix(outside, "/")
		},
		"a link": func(t *testing.T, project, outside string) string {
			link(t, outside, filepath.Join(project, ".squadai", "linked.md"))
			return "linked.md"
		},
		"a relative link": func(t *testing.T, project, _ string) string {
			link(t, "../../secret.txt", filepath.Join(project, ".squadai", "linked.md"))
			return "linked.md"
		},
		"a folder that is a link": func(t *testing.T, project, outside string) string {
			link(t, filepath.Dir(outside), filepath.Join(project, ".squadai", "linked"))
			return "linked/secret.txt"
		},
		"the git folder": func(t *testing.T, project, _ string) string {
			writeUserFile(t, filepath.Join(project, ".git", "config"), secret+"\n")
			return "../.git/config"
		},
		"a link to the git folder": func(t *testing.T, project, _ string) string {
			writeUserFile(t, filepath.Join(project, ".git", "config"), secret+"\n")
			link(t, "../.git/config", filepath.Join(project, ".squadai", "linked.md"))
			return "linked.md"
		},
		"a folder": func(_ *testing.T, _, _ string) string { return "../docs" },
		"no file":  func(_ *testing.T, _, _ string) string { return "missing.md" },
	}
	for field, f := range fileFields {
		for way, make := range ways {
			t.Run(field+" "+way, func(t *testing.T) {
				parent := t.TempDir()
				project := smallProject(t, parent)
				outside := filepath.Join(parent, "secret.txt")
				writeUserFile(t, outside, secret+"\n")
				f.set(t, project, make(t, project, outside))

				var all strings.Builder
				for _, text := range []string{output(t, RunPlan), output(t, RunDiff), applyOutput(t)} {
					if !strings.Contains(text, f.names) {
						t.Errorf("the output does not say %q:\n%s", f.names, text)
					}
					all.WriteString(text)
				}
				all.WriteString(output(t, RunDiff, "--json"))
				for _, run := range []func([]string, io.Writer) error{RunStatus, RunDoctor} {
					var out bytes.Buffer
					_ = run(nil, &out)
					all.WriteString(out.String())
				}
				all.WriteString(failsVerify(t, f.names, "a regular file inside the project"))
				if strings.Contains(all.String(), secret) {
					t.Errorf("the output holds the text of the file:\n%s", all.String())
				}
				got := projectFiles(t, project)
				for file, body := range got {
					if strings.Contains(body, secret) && !strings.HasPrefix(file, ".git/") {
						t.Errorf("%s holds the text of the file", file)
					}
				}
				if got[".claude/agents/reviewer.md"] == "" {
					t.Error("the rest of the setup was not written")
				}
				removeOutput(t, "--force")
			})
		}
	}
}

func TestApply_ReadsAFileElsewhereInTheProject(t *testing.T) {
	for field, f := range fileFields {
		for way, path := range map[string]string{"another folder": "../docs/text.md", "a link inside": "linked.md", "with a slash": "/own.md"} {
			t.Run(field+" "+way, func(t *testing.T) {
				project := smallProject(t, t.TempDir())
				for _, file := range []string{"docs/text.md", ".squadai/own.md"} {
					writeUserFile(t, filepath.Join(project, file), "Our own words.")
				}
				link(t, "../docs/text.md", filepath.Join(project, ".squadai", "linked.md"))
				f.set(t, project, path)
				applyOutput(t)
				if got := projectFiles(t, project)[f.file]; !strings.Contains(got, "Our own words.") {
					t.Errorf("%s holds\n%s", f.file, got)
				}
				passesVerify(t)
			})
		}
	}
}

func TestApply_DoesNotPutABuiltInFileInPlaceOfAnItemThatIsLeftOut(t *testing.T) {
	project := smallProject(t, t.TempDir())
	own := filepath.Join(project, ".squadai", "skills", "testing.md")
	writeUserFile(t, own, "Our own way of testing.")
	editProject(t, project, func(cfg map[string]any) { object(cfg, "agents", "implementer")["prompt_file"] = "skills/testing.md" })
	applyOutput(t)
	before := projectFiles(t, project)
	for _, file := range []string{".claude/skills/testing/SKILL.md", ".claude/agents/implementer.md"} {
		if !strings.Contains(before[file], "Our own way of testing.") {
			t.Fatalf("precondition: %s has the user's text:\n%s", file, before[file])
		}
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		applyOutput(t)
		sameFiles(t, projectFiles(t, project), before)
	}
	failsVerify(t, `skill "testing"`, `agent "implementer"`)
}

func TestApply_KeepsWhatItWroteForAnItemThatIsLeftOut(t *testing.T) {
	for field, f := range fileFields {
		t.Run(field, func(t *testing.T) {
			project := smallProject(t, t.TempDir())
			writeUserFile(t, filepath.Join(project, ".squadai", "own.md"), "Our own words.")
			f.set(t, project, "own.md")
			applyOutput(t)
			before := projectFiles(t, project)
			f.set(t, project, "missing.md")
			for range 2 {
				applyOutput(t)
				sameFiles(t, projectFiles(t, project), before)
			}
			failsVerify(t, f.names)
		})
	}
}
