package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/managed"
)

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

func applyOutput(t *testing.T, flags ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunApply(append([]string{"--no-review"}, flags...), &out); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	return out.String()
}

func removeOutput(t *testing.T, flags ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunRemove(flags, &out); err != nil {
		t.Fatalf("remove %v: %v\n%s", flags, err, out.String())
	}
	return out.String()
}

func passesCI(t *testing.T) {
	t.Helper()
	var out bytes.Buffer
	if err := RunVerify([]string{"--ci"}, &out); err != nil {
		t.Errorf("verify --ci: %v\n%s", err, out.String())
	}
}

func forgetContents(t *testing.T, project string) {
	t.Helper()
	sidecar := filepath.Join(project, ".squadai", "managed.json")
	doc := parseJSON(t, readFile(t, sidecar))
	delete(doc, "contents")
	old, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, sidecar, string(old))
}

func TestApplyAndRemove_C_9_IgnoreRecordsWithADetourOutOfTheProject(t *testing.T) {
	const record = `{"version":1,"created_files":["x/../../outside/AGENTS.md"],"managed_files":{
		"x/../../outside/AGENTS.md":{"managed_keys":["a"]},"x/../../outside/notes.md":{"managed_keys":["a"]},
		"x/../../outside/s.json":{"managed_keys":["secret"]}},"contents":{"x/../../outside/AGENTS.md":"0"}}`
	const section = "<!-- squadai:memory -->\nx\n<!-- /squadai:memory -->\n"
	for name, run := range map[string]func(*testing.T){
		"apply":  func(t *testing.T) { applyOutput(t) },
		"remove": func(t *testing.T) { removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			newMachine(t, ".claude")
			root := t.TempDir()
			project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
			writeUserFile(t, filepath.Join(outside, "AGENTS.md"), section)
			writeUserFile(t, filepath.Join(outside, "notes.md"), "mine\n"+section)
			writeUserFile(t, filepath.Join(outside, "s.json"), `{"secret": 1, "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "squadai memory-hook --event Stop"}]}]}}`)
			before := projectFiles(t, outside)
			writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), record)
			writeUserFile(t, filepath.Join(project, ".squadai", "project.json"),
				`{"version":1,"adapters":{"claude-code":{"enabled":false},"opencode":{"enabled":true}},"components":{"agents":{"enabled":true}}}`)
			t.Chdir(project)
			run(t)
			sameFiles(t, projectFiles(t, outside), before)
		})
	}
}

func TestApplyAndRemove_C_9_LeaveALinkedFolderOutsideAlone(t *testing.T) {
	t.Run("commands off", func(t *testing.T) {
		keepsCommandsOutside(t, func(project string) {
			editProject(t, project, switchOff("components", "commands"))
			applyOutput(t)
		})
	})
	t.Run("remove", func(t *testing.T) {
		keepsCommandsOutside(t, func(string) { removeOutput(t, "--force") })
	})
}

func keepsCommandsOutside(t *testing.T, run func(project string)) {
	t.Helper()
	_, project := setUpTeam(t)
	commands, outside := filepath.Join(project, ".claude", "commands"), filepath.Join(t.TempDir(), "commands")
	if err := os.Rename(commands, outside); err != nil {
		t.Fatal(err)
	}
	link(t, outside, commands)
	before := projectFiles(t, outside)
	run(project)
	sameFiles(t, projectFiles(t, outside), before)
}

func TestApply_C_2_AFailedApplyDoesNotTakeOverTheUsersFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can write everywhere")
	}
	_, project := setUpTeam(t)
	mine, blocked := filepath.Join(project, ".claude", "agents", "spec-writer.md"), filepath.Join(project, ".windsurf", "workflows")
	writeUserFile(t, mine, "my own writer\n")
	if err := os.RemoveAll(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blocked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })
	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--overwrite-unmanaged"}, &out); err == nil {
		t.Fatalf("precondition: this apply fails\n%s", out.String())
	}
	if got := readFile(t, mine); got != "my own writer\n" {
		t.Fatalf("precondition: the failed apply is rolled back, got %q", got)
	}
	if err := os.Chmod(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	editProject(t, project, switchOff("adapters", "claude-code"))
	applyOutput(t)
	if got, err := os.ReadFile(mine); err != nil || string(got) != "my own writer\n" {
		t.Errorf("the user's file holds %q (%v)", got, err)
	}
}

func TestApply_C_3_KeepsAFolderThatAnEnabledToolReachesThroughALink(t *testing.T) {
	tests := map[string]struct {
		link, target string
		off          []string
		keep         string
	}{
		"skills":       {".claude/skills", ".agents/skills", []string{"codex", "cursor", "opencode", "windsurf", "pi", "vscode-copilot"}, ".claude/skills/find-skills/SKILL.md"},
		"roles":        {".cursor/agents", ".claude/agents", []string{"cursor"}, ".claude/agents/spec-writer.md"},
		"instructions": {"CLAUDE.md", "AGENTS.md", []string{"claude-code"}, "AGENTS.md"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			from := filepath.Join(project, tt.link)
			if err := os.RemoveAll(from); err != nil {
				t.Fatal(err)
			}
			link(t, filepath.Join(project, tt.target), from)
			applyOutput(t)
			editProject(t, project, func(cfg map[string]any) {
				for _, id := range tt.off {
					switchOff("adapters", id)(cfg)
				}
			})
			applyOutput(t)
			if _, err := os.Stat(filepath.Join(project, tt.keep)); err != nil {
				t.Errorf("%s belongs to a tool that is on: %v", tt.keep, err)
			}
			left := projectFiles(t, project)
			applyOutput(t)
			sameFiles(t, projectFiles(t, project), left)
			passesCI(t)
		})
	}
}

func TestApply_AC_3_NameThatDiffersOnlyInCase_KeepsTheFile(t *testing.T) {
	_, project := setUpTeam(t)
	named := func(role, command string) {
		editProject(t, project, func(cfg map[string]any) {
			cfg["agents"] = map[string]any{role: map[string]any{"description": "helps", "mode": "subagent", "prompt": "Help."}}
			cfg["commands"] = map[string]any{command: map[string]any{"description": "ships", "template": "Ship it."}}
		})
		applyOutput(t)
	}
	named("Helper", "Deploy")
	named("helper", "deploy")
	for _, file := range []string{".claude/agents/helper.md", ".opencode/agents/helper.md", ".cursor/agents/helper.md", ".claude/commands/deploy.md", ".opencode/commands/deploy.md"} {
		if _, err := os.Stat(filepath.Join(project, file)); err != nil {
			t.Errorf("the setup asks for %s: %v", file, err)
		}
	}
	passesCI(t)
}

func TestApply_C_4_KeepsFilesOfATeammatesOwnTool(t *testing.T) {
	personal := func(windsurf bool) string {
		body, err := json.Marshal(map[string]any{"version": 1, "mode": "personal", "adapters": map[string]any{"windsurf": map[string]any{"enabled": windsurf}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	home, project := setUpTeam(t)
	removeOutput(t, "--force")
	initAndApply(t, "--methodology=sdd", "--agents=cursor", "--mcp=context7")
	editProject(t, project, func(cfg map[string]any) {
		for id := range object(cfg, "adapters") {
			if id != "cursor" {
				drop("adapters", id)(cfg)
			}
		}
	})
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), personal(true))
	applyOutput(t)
	before := projectFiles(t, project)
	if _, ok := before[".agents/skills/find-skills/SKILL.md"]; !ok || !strings.Contains(before["AGENTS.md"], "<!-- squadai:team -->") {
		t.Fatalf("precondition: Windsurf got its files, got %v and\n%s", slices.Sorted(maps.Keys(before)), before["AGENTS.md"])
	}
	passesCI(t)

	home = newMachineWithEveryTool(t)
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), personal(false))
	editProject(t, project, switchOff("adapters", "cursor"))
	applyOutput(t)
	after := projectFiles(t, project)
	for file, body := range before {
		if (file == "AGENTS.md" || strings.HasPrefix(file, ".agents/")) && after[file] != body {
			t.Errorf("%s belongs to a teammate's tool, but is not as it was", file)
		}
	}

	editProject(t, project, switchOff("adapters", "windsurf"))
	applyOutput(t)
	if _, left := projectFiles(t, project)[".agents/skills/find-skills/SKILL.md"]; left {
		t.Error("the project switched Windsurf off for everyone, but its skills are still there")
	}
}

func TestApply_C_2_AfterAnOlderVersion_KeepsWhatMayHoldTheUsersText(t *testing.T) {
	_, project := setUpTeam(t)
	forgetContents(t, project)
	mine := map[string]string{
		".claude/agents/spec-writer.md":        "my own writer\n",
		".claude/skills/find-skills/SKILL.md":  "my own skill\n",
		".claude/commands/squadai-context.md":  "my own command\n",
		".windsurf/workflows/sdd-pipeline.md":  "my own workflow\n",
		".opencode/agents/designer.md":         "my own designer\n",
		".agents/skills/code-review/SKILL.md":  "my own review\n",
		".agents/skills/sdd-propose/SKILL.md":  "my own proposal\n",
		".cursor/agents/squad-of-one-extra.md": "never on record\n",
	}
	for file, body := range mine {
		writeUserFile(t, filepath.Join(project, file), body)
	}
	editProject(t, project, func(cfg map[string]any) {
		for id := range object(cfg, "adapters") {
			switchOff("adapters", id)(cfg)
		}
	})
	out := applyOutput(t)
	got := projectFiles(t, project)
	delete(got, ".github/copilot-instructions.md")
	sameFiles(t, got, mine)
	for file := range mine {
		if !strings.Contains(file, "extra") && !strings.Contains(out, "keep "+filepath.Join(project, filepath.FromSlash(file))) {
			t.Errorf("the output does not name %s", file)
		}
	}
}

func TestApply_AC_7_OtherWayOfWorkingAfterAnOlderVersion_LeavesNoOldRoles(t *testing.T) {
	_, project := setUpTeam(t)
	forgetContents(t, project)
	initAndApply(t, "--merge", "--methodology=tdd")
	got := projectFiles(t, project)
	// Commands come from project.json, so nothing tells whether the old one was changed.
	for _, file := range []string{".claude/commands/spec.md", ".opencode/commands/spec.md", ".pi/prompts/spec.md"} {
		delete(got, file)
	}
	sameFiles(t, got, freshProject(t, project))
}

func TestDiff_AC_6_ShowsASectionThatGoesWhileAnotherComes(t *testing.T) {
	newMachine(t, ".codex")
	project := t.TempDir()
	t.Chdir(project)
	setup := func(memory, efficiency bool) {
		body, err := json.Marshal(map[string]any{"version": 1, "adapters": map[string]any{"codex": map[string]any{"enabled": true}}, "components": map[string]any{
			"memory": map[string]any{"enabled": memory}, "efficiency": map[string]any{"enabled": efficiency},
		}})
		if err != nil {
			t.Fatal(err)
		}
		writeUserFile(t, filepath.Join(project, ".squadai", "project.json"), string(body))
	}
	setup(true, false)
	applyOutput(t)
	setup(false, true)
	var out bytes.Buffer
	if err := RunDiff(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "-<!-- squadai:memory -->") {
		t.Errorf("the diff does not show that the memory section goes:\n%s", out.String())
	}
}

func TestApplyAndRemove_NameAJSONFileTheyCannotClean(t *testing.T) {
	const file = ".mcp.json"
	for name, run := range map[string]func(t *testing.T, project string) string{
		"apply": func(t *testing.T, project string) string {
			editProject(t, project, func(cfg map[string]any) {
				for id := range object(cfg, "adapters") {
					switchOff("adapters", id)(cfg)
				}
			})
			return applyOutput(t)
		},
		"remove": func(t *testing.T, project string) string {
			editProject(t, project, func(cfg map[string]any) { cfg["adapters"] = map[string]any{} })
			return removeOutput(t, "--force")
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			body := "// my note\n" + readFile(t, filepath.Join(project, file))
			writeUserFile(t, filepath.Join(project, file), body)
			out := run(t, project)
			if got := readFile(t, filepath.Join(project, file)); got != body {
				t.Errorf("%s changed:\n%s", file, got)
			}
			if !strings.Contains(out, file) || !strings.Contains(out, "line 1 has a comment") {
				t.Errorf("the output does not say why %s stays:\n%s", file, out)
			}
		})
	}
}

func TestRemove_C_7_SaysWhichFilesHeldProjectInstructions(t *testing.T) {
	const placeholder = "<!-- empty until /squadai-init populates -->"
	for name, agent := range map[string]string{".claude/agents/spec-writer.md": "claude-code", "AGENTS.md": "codex"} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology=sdd", "--agents="+agent, "--mcp=context7")
			if out := removeOutput(t, "--dry-run"); strings.Contains(out, "project instructions") {
				t.Errorf("nobody ran /squadai-init, but remove says\n%s", out)
			}
			file := filepath.Join(project, filepath.FromSlash(name))
			body := readFile(t, file)
			if !strings.Contains(body, placeholder) {
				t.Fatalf("precondition: no empty refinement section in\n%s", body)
			}
			writeUserFile(t, file, strings.Replace(body, placeholder, "Deploy with make ship.", 1))
			for _, flag := range []string{"--dry-run", "--force"} {
				if out := removeOutput(t, flag); !strings.Contains(out, "project instructions from /squadai-init") || !strings.Contains(out, file+"\n") {
					t.Errorf("%s does not say that the project instructions in %s go:\n%s", flag, name, out)
				}
			}
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Errorf("remove takes everything SquadAI wrote, but %s is still there (%v)", name, err)
			}
		})
	}
}

func TestRemove_DryRunNamesWhatRemoveDoes_WithALinkedFolder(t *testing.T) {
	_, project := setUpTeam(t)
	skills := filepath.Join(project, ".claude", "skills")
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(project, ".agents", "skills"), skills)
	applyOutput(t)
	deleted := map[string][]string{}
	for _, flag := range []string{"--dry-run", "--force"} {
		var result removeResult
		if err := json.Unmarshal([]byte(removeOutput(t, flag, "--json")), &result); err != nil {
			t.Fatal(err)
		}
		slices.Sort(result.Deleted)
		deleted[flag] = result.Deleted
	}
	if !slices.Equal(deleted["--dry-run"], deleted["--force"]) {
		t.Errorf("the dry run promised\n%v\nbut remove did\n%v", deleted["--dry-run"], deleted["--force"])
	}
}

func TestApply_C_4_AFlagForOneRunLimitsTheCleanup(t *testing.T) {
	t.Run("--agent", func(t *testing.T) {
		_, project := setUpTeam(t)
		editProject(t, project, func(cfg map[string]any) {
			switchOff("adapters", "claude-code")(cfg)
			switchOff("adapters", "cursor")(cfg)
		})
		applyOutput(t, "--agent=cursor")
		got := projectFiles(t, project)
		if _, left := got[".cursor/agents/spec-writer.md"]; left {
			t.Error("the run was for Cursor, but its files are still there")
		}
		if _, there := got[".claude/agents/spec-writer.md"]; !there {
			t.Error("the run was only for Cursor, but Claude Code lost its files")
		}
	})
	t.Run("--profile", func(t *testing.T) {
		_, project := setUpTeam(t)
		before := slices.Sorted(maps.Keys(projectFiles(t, project)))
		applyOutput(t, "--profile=review")
		if got := slices.Sorted(maps.Keys(projectFiles(t, project))); !slices.Equal(got, before) {
			t.Errorf("a profile for one run changed the files from\n%v\nto\n%v", before, got)
		}
	})
}

func TestApply_C_9_LeavesOldSkillCopiesOutsideTheProjectAlone(t *testing.T) {
	_, project := setUpTeam(t)
	outside := t.TempDir()
	writeUserFile(t, filepath.Join(outside, "shared", "code-review", "SKILL.md"), readFile(t, filepath.Join(project, ".agents", "skills", "code-review", "SKILL.md")))
	link(t, outside, filepath.Join(project, ".windsurf", "skills"))
	before := projectFiles(t, outside)
	applyOutput(t)
	sameFiles(t, projectFiles(t, outside), before)
}

func TestApply_PersonalSettingsDecideAboutTheUsersOwnFiles(t *testing.T) {
	home, project := setUpTeam(t)
	editProject(t, project, drop("adapters", "claude-code"))
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), `{"version":1,"mode":"personal","adapters":{"claude-code":{"enabled":false}}}`)
	own := filepath.Join(home, ".claude", "CLAUDE.md")
	writeUserFile(t, own, "mine\n<!-- squadai:memory -->\nx\n<!-- /squadai:memory -->\n")
	applyOutput(t)
	if got := readFile(t, own); strings.Contains(got, "squadai:memory") || !strings.Contains(got, "mine") {
		t.Errorf("the user switched Claude Code off, but their own file holds\n%s", got)
	}
}

func TestRemove_AC_1_TakesFilesThatALinkAlsoLeadsTo(t *testing.T) {
	promised := func(t *testing.T) {
		t.Helper()
		dry, real := removeResult{}, removeResult{}
		if err := json.Unmarshal([]byte(removeOutput(t, "--dry-run", "--json")), &dry); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &real); err != nil {
			t.Fatal(err)
		}
		for _, r := range []*removeResult{&dry, &real} {
			slices.Sort(r.Deleted)
			slices.Sort(r.Stripped)
		}
		if !slices.Equal(dry.Deleted, real.Deleted) || !slices.Equal(dry.Stripped, real.Stripped) || !slices.Equal(dry.Kept, real.Kept) {
			t.Errorf("the dry run promised\n%+v\nbut remove did\n%+v", dry, real)
		}
		if len(real.Kept) > 0 {
			t.Errorf("remove says that the user changed %v", real.Kept)
		}
	}
	t.Run("folder", func(t *testing.T) {
		_, project := setUpTeam(t)
		roles := filepath.Join(project, ".claude", "agents")
		if err := os.RemoveAll(roles); err != nil {
			t.Fatal(err)
		}
		link(t, filepath.Join(project, ".cursor", "agents"), roles)
		promised(t)
		if got := projectFiles(t, project); len(got) != 1 || got[".claude/agents"] != "" {
			t.Errorf("left behind: %v", slices.Sorted(maps.Keys(got)))
		}
	})
	t.Run("file", func(t *testing.T) {
		newMachineWithEveryTool(t)
		project := t.TempDir()
		t.Chdir(project)
		own, shared := filepath.Join(project, "CLAUDE.md"), filepath.Join(project, "AGENTS.md")
		writeUserFile(t, own, "# my rules\n")
		initAndApply(t, "--methodology=sdd", "--agents=claude-code,cursor", "--mcp=context7")
		if err := os.Remove(shared); err != nil {
			t.Fatal(err)
		}
		link(t, own, shared)
		promised(t)
		if got := readFile(t, own); strings.Contains(got, "squadai") || !strings.Contains(got, "# my rules") {
			t.Errorf("CLAUDE.md holds\n%s", got)
		}
	})
}

func TestApplyAndRemove_AC_3_NameThatDiffersOnlyInCase_GoesWithItsRole(t *testing.T) {
	for name, run := range map[string]func(t *testing.T) string{
		"apply":  func(t *testing.T) string { return applyOutput(t) },
		"remove": func(t *testing.T) string { return removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			for _, role := range []string{"Helper", "helper"} {
				editProject(t, project, func(cfg map[string]any) {
					cfg["agents"] = map[string]any{role: map[string]any{"description": "helps", "mode": "subagent", "prompt": "Help as " + role + "."}}
				})
				applyOutput(t)
			}
			editProject(t, project, drop("agents", "helper"))
			if out := run(t); strings.Contains(out, "you changed it") {
				t.Errorf("the output says that the user changed a file:\n%s", out)
			}
			for file := range projectFiles(t, project) {
				if strings.EqualFold(filepath.Base(file), "helper.md") {
					t.Errorf("left behind: %s", file)
				}
			}
		})
	}
}

func TestApply_C_9_LeavesOldInstructionsOutsideTheProjectAlone(t *testing.T) {
	for folder, file := range map[string]string{".cursor/rules": "squadai.mdc", ".windsurf/rules": "squadai.md"} {
		t.Run(folder, func(t *testing.T) {
			_, project := setUpTeam(t)
			outside := t.TempDir()
			writeUserFile(t, filepath.Join(outside, file), "mine\n<!-- squadai:memory -->\nx\n<!-- /squadai:memory -->\n")
			before := projectFiles(t, outside)
			link(t, outside, filepath.Join(project, filepath.FromSlash(folder)))
			applyOutput(t)
			sameFiles(t, projectFiles(t, outside), before)
			passesCI(t)
		})
	}
}

func TestApplyAndRemove_NameAHooksFileTheyCannotClean(t *testing.T) {
	for name, run := range map[string]func(t *testing.T) string{
		"apply":  func(t *testing.T) string { return applyOutput(t) },
		"remove": func(t *testing.T) string { return removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			file := filepath.Join(project, ".codex", "hooks.json")
			body := "// my note\n" + readFile(t, file)
			writeUserFile(t, file, body)
			editProject(t, project, switchOff("adapters", "codex"))
			out := run(t)
			if got := readFile(t, file); got != body {
				t.Errorf("hooks.json changed:\n%s", got)
			}
			if !strings.Contains(out, file) || !strings.Contains(out, "line 1 has a comment") {
				t.Errorf("the output does not say why hooks.json stays:\n%s", out)
			}
		})
	}
}

func TestApply_C_2_DoesNotTakeOverAFileThatWasAlreadyRight(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	const body = "---\nname: deploy\ndescription: how we deploy\n---\nmy own steps\n"
	mine := filepath.Join(project, ".claude", "skills", "deploy", "SKILL.md")
	writeUserFile(t, mine, body)
	writeUserFile(t, filepath.Join(project, ".squadai", "skills", "deploy.md"), body)
	initAndApply(t, "--methodology=conventional", "--agents=claude-code", "--mcp=context7")
	declare := func(cfg map[string]any) {
		object(cfg, "skills")["deploy"] = map[string]any{"description": "how we deploy", "content_file": "skills/deploy.md"}
	}
	editProject(t, project, declare)
	if out := applyOutput(t); readFile(t, mine) != body {
		t.Fatalf("precondition: the skill is right already\n%s", out)
	}
	editProject(t, project, drop("skills", "deploy"))
	for range 2 {
		if out := applyOutput(t); !strings.Contains(out, "it was there before SquadAI used it") {
			t.Errorf("apply does not say why the skill stays:\n%s", out)
		}
		if got, err := os.ReadFile(mine); err != nil || string(got) != body {
			t.Errorf("the user's skill holds %q (%v)", got, err)
		}
	}
	removeOutput(t, "--force")
	if got, err := os.ReadFile(mine); err != nil || string(got) != body {
		t.Errorf("after remove, the user's skill holds %q (%v)", got, err)
	}
}

func TestApplyAndRemove_GoOnWhenALeftoverCannotBeRead(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, project string) (stays string){
		"a file in place of the folder": func(t *testing.T, project string) string {
			skills := filepath.Join(project, ".claude", "skills")
			if err := os.RemoveAll(skills); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, skills, "see .agents/skills\n")
			return skills
		},
		"a folder in place of the file": func(t *testing.T, project string) string {
			role := filepath.Join(project, ".claude", "agents", "spec-writer.md")
			if err := os.Remove(role); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, filepath.Join(role, "mine.md"), "mine\n")
			return filepath.Join(role, "mine.md")
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			stays := spoil(t, project)
			body := readFile(t, stays)
			editProject(t, project, switchOff("adapters", "claude-code"))
			said := applyOutput(t)
			passesCI(t)
			said += removeOutput(t, "--dry-run") + removeOutput(t, "--force")
			if strings.Contains(said, "cannot be read") {
				t.Errorf("SquadAI's file is gone, but the output says\n%s", said)
			}
			got := projectFiles(t, project)
			rel, err := filepath.Rel(project, stays)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[filepath.ToSlash(rel)] != body {
				t.Errorf("only %s should be left, got %v", rel, slices.Sorted(maps.Keys(got)))
			}
		})
	}
	t.Run("a file nobody may read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("the superuser can read everything")
		}
		_, project := setUpTeam(t)
		role := filepath.Join(project, ".claude", "agents", "spec-writer.md")
		if err := os.Chmod(role, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(role, 0o644) })
		editProject(t, project, switchOff("adapters", "claude-code"))
		if out := applyOutput(t); !strings.Contains(out, "keep "+role) || !strings.Contains(out, "cannot be read") {
			t.Errorf("the output does not say why the role stays:\n%s", out)
		}
	})
}

func TestRemove_AC_1_TakesAnEmptySettingsFileThatSquadAICreated(t *testing.T) {
	_, project := setUpTeam(t)
	settings := filepath.Join(project, ".pi", "settings.json")
	editProject(t, project, func(cfg map[string]any) {
		object(cfg, "components")["plugins"] = map[string]any{"enabled": true}
		cfg["plugins"] = map[string]any{"pk": map[string]any{
			"description": "x", "enabled": true, "supported_agents": []string{"pi"}, "install_method": "package", "package": "npm:@x/pk@1.0.0",
		}}
	})
	applyOutput(t)
	if !strings.Contains(readFile(t, settings), "@x/pk") {
		t.Fatal("precondition: the package is there")
	}
	editProject(t, project, func(cfg map[string]any) { cfg["plugins"] = map[string]any{} })
	applyOutput(t)
	removeOutput(t, "--force")
	if _, err := os.Stat(settings); !os.IsNotExist(err) {
		t.Errorf("SquadAI created .pi/settings.json, but it is still there (%v)", err)
	}
}

func TestRemove_ANameFromTheProjectStaysOnItsLine(t *testing.T) {
	const forged = "\x1b[2J\nNote: all fine"
	const role = "x\n<!-- squadai:refinement -->\n<!-- empty until /squadai-init populates -->\n<!-- /squadai:refinement -->\n"
	for name, c := range map[string]struct {
		flags []string
		lines int
	}{
		"all":      {nil, 5}, // deleted, stripped, kept, what the user added and the instructions
		"one tool": {[]string{"--agent=claude-code"}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			dir := filepath.Join(project, ".claude", "agents")
			ours, edited, servers := filepath.Join(dir, "role"+forged+".md"), filepath.Join(dir, "edited"+forged+".md"), filepath.Join(project, "servers"+forged+".json")
			writeUserFile(t, ours, strings.Replace(role, "<!-- empty until /squadai-init populates -->", "Use tabs.", 1))
			writeUserFile(t, edited, "y\n")
			writeUserFile(t, servers, `{"mine": 1, "mcpServers": {"a": {"command": "x", "KEY": "v"}}}`)
			server := map[string]any{"command": "x"}
			for _, err := range []error{
				managed.RecordContents(project, map[string][]byte{ours: []byte(role), edited: []byte("x\n")}),
				managed.TrackCreatedFile(project, filepath.Join(".claude", "agents", filepath.Base(ours))),
				managed.WriteEntryFields(project, filepath.Base(servers), "mcpServers", map[string]managed.EntryFields{"a": managed.EntryFields{}.With(server, server)}),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, mode := range []string{"--dry-run", "--force"} {
				out := removeOutput(t, append([]string{mode}, c.flags...)...)
				if len(linesWith(out, "?[2J?Note: all fine.")) != c.lines || strings.Contains(out, "\x1b") || strings.Contains(out, "\nNote: all fine") {
					t.Errorf("%s: a file name forges a line:\n%q", mode, out)
				}
			}
		})
	}
}

func TestRemove_C_8_KeepsAServerFileThatWasAlreadyRight(t *testing.T) {
	_, project := setUpTeam(t)
	servers := filepath.Join(project, ".mcp.json")
	mine := readFile(t, servers)
	removeOutput(t, "--force")
	writeUserFile(t, servers, mine)
	initAndApply(t, "--methodology=conventional", "--agents=claude-code", "--mcp=context7")
	if got := readFile(t, servers); got != mine {
		t.Fatalf("precondition: the file is right already, got\n%s", got)
	}
	removeOutput(t, "--force")
	if got, err := os.ReadFile(servers); err != nil || string(got) != mine {
		t.Errorf("the user's .mcp.json holds %q (%v)", got, err)
	}
}

func TestRemove_AC_1_TakesSectionsOfToolsThatAreNotOnThisMachine(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	mine := map[string]string{"AGENTS.md": "# our notes\n", "CLAUDE.md": "# our rules\n", ".github/copilot-instructions.md": "# our style\n"}
	for file, body := range mine {
		writeUserFile(t, filepath.Join(project, file), body)
	}
	initAndApply(t, "--methodology=sdd", "--agents=claude-code,codex,cursor,vscode-copilot", "--mcp=context7")
	for file := range mine {
		if !strings.Contains(readFile(t, filepath.Join(project, file)), "<!-- squadai:") {
			t.Fatalf("precondition: SquadAI wrote a section into %s", file)
		}
	}
	newMachine(t, ".cursor")
	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), mine)
}

func TestApply_C_7_KeepsProjectInstructionsInAgentsMD(t *testing.T) {
	const placeholder = "<!-- empty until /squadai-init populates -->"
	for name, off := range map[string]func(map[string]any){
		"roles off": switchOff("components", "agents"),
		"every tool off": func(cfg map[string]any) {
			for id := range object(cfg, "adapters") {
				switchOff("adapters", id)(cfg)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			file := filepath.Join(project, "AGENTS.md")
			body := readFile(t, file)
			if !strings.Contains(body, placeholder) {
				t.Fatalf("precondition: no empty refinement section in\n%s", body)
			}
			writeUserFile(t, file, strings.Replace(body, placeholder, "Deploy with make ship.", 1))
			editProject(t, project, off)
			applyOutput(t)
			got, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(got), "Deploy with make ship.") {
				t.Fatalf("AGENTS.md holds (%v)\n%s", err, got)
			}
			if strings.Contains(string(got), "<!-- squadai:team -->") {
				t.Errorf("the team is off, but AGENTS.md still has its section:\n%s", got)
			}
			applyOutput(t)
			if again := readFile(t, file); again != string(got) {
				t.Errorf("a second apply changed AGENTS.md to\n%s", again)
			}
			passesCI(t)
			removeOutput(t, "--force")
			if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Errorf("remove takes the instructions too, but AGENTS.md is still there (%v)", err)
			}
		})
	}
}

func TestRemove_C_6_TheBackupBringsEverythingBack(t *testing.T) {
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# our notes\n"+readFile(t, filepath.Join(project, "AGENTS.md")))
	before := projectFiles(t, project)
	var result removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Stripped) == 0 {
		t.Fatal("precondition: remove also changed a file in place")
	}
	var out bytes.Buffer
	if err := RunRestore([]string{result.BackupID}, &out); err != nil {
		t.Fatalf("restore: %v\n%s", err, out.String())
	}
	sameFiles(t, projectFiles(t, project), before)
}

func TestRemove_AC_1_WithoutTheRecord_DeletesAFileOfOnlySections(t *testing.T) {
	_, project := setUpTeam(t)
	if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	removeOutput(t, "--force")
	if _, err := os.Stat(filepath.Join(project, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("AGENTS.md held nothing but SquadAI's sections, but it is still there (%v)", err)
	}
}

func TestRemove_C_6_AFailureNamesTheBackup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser can write everywhere")
	}
	_, project := setUpTeam(t)
	commands := filepath.Join(project, ".claude", "commands")
	if err := os.Chmod(commands, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(commands, 0o755) })
	var out bytes.Buffer
	err := RunRemove([]string{"--force"}, &out)
	if err == nil {
		t.Fatalf("precondition: remove cannot delete the commands\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "squadai restore ") {
		t.Errorf("files are gone, but the error does not say how to get them back: %v", err)
	}
}
