package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/backup"
)

const everyTool = "--agents=opencode,claude-code,codex,cursor,windsurf,pi,vscode-copilot"

// newMachine points HOME at an empty home folder where the given tools have
// their config folder, which is how SquadAI detects them.
func newMachine(t *testing.T, configDirs ...string) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, dir := range configDirs {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func newMachineWithEveryTool(t *testing.T) (home string) {
	t.Helper()
	return newMachine(t, ".claude", ".config/opencode", ".codex", ".cursor", ".codeium/windsurf", ".pi/agent", "Library/Application Support/Code/User", ".config/Code/User")
}

// setUpTeam applies a setup with a team, a server and a plugin.
func setUpTeam(t *testing.T, flags ...string) (home, project string) {
	t.Helper()
	home, project = newMachineWithEveryTool(t), t.TempDir()
	t.Chdir(project)
	initAndApply(t, append([]string{"--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers"}, flags...)...)
	if tools := object(parseJSON(t, readFile(t, filepath.Join(project, ".squadai", "project.json"))), "adapters"); len(tools) != 7 {
		t.Fatalf("precondition: all seven tools are in the setup, got %v", slices.Sorted(maps.Keys(tools)))
	}
	return home, project
}

func initAndApply(t *testing.T, flags ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := RunInit(append(flags, "--json"), &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	applyProject(t)
}

// projectFiles reads every file outside .squadai and docs/memory.
func projectFiles(t *testing.T, project string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(project, path)
		if d.IsDir() {
			if rel == ".squadai" || rel == filepath.Join("docs", "memory") {
				return filepath.SkipDir
			}
			return nil
		}
		switch info, err := os.Stat(path); {
		case os.IsNotExist(err): // a link to a file or folder that is gone
			files[filepath.ToSlash(rel)] = ""
			return nil
		case err == nil && info.IsDir(): // a link to a folder
			return nil
		}
		body, err := os.ReadFile(path)
		files[filepath.ToSlash(rel)] = string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// freshProject applies the setup of project in an empty folder.
func freshProject(t *testing.T, project string) map[string]string {
	t.Helper()
	fresh := t.TempDir()
	if err := os.CopyFS(filepath.Join(fresh, ".squadai"), os.DirFS(filepath.Join(project, ".squadai"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(fresh, ".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(fresh)
	applyProject(t)
	t.Chdir(project)
	return projectFiles(t, fresh)
}

var blankLines = regexp.MustCompile(`\n\n+`)

// sameFiles ignores blank lines, which a removed section may leave.
func sameFiles(t *testing.T, got, want map[string]string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if body, ok := want[name]; !ok {
			t.Errorf("left behind: %s", name)
		} else if blankLines.ReplaceAllString(strings.TrimSpace(body), "\n") != blankLines.ReplaceAllString(strings.TrimSpace(got[name]), "\n") {
			t.Errorf("%s differs\n--- got\n%s\n--- want\n%s", name, got[name], body)
		}
	}
	for name := range want {
		if _, ok := got[name]; !ok {
			t.Errorf("missing: %s", name)
		}
	}
}

func object(cfg map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		next, ok := cfg[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cfg[k] = next
		}
		cfg = next
	}
	return cfg
}

func switchOff(section, name string) func(map[string]any) {
	return func(cfg map[string]any) { object(cfg, section, name)["enabled"] = false }
}

func drop(section, name string) func(map[string]any) {
	return func(cfg map[string]any) { delete(object(cfg, section), name) }
}

func TestApply_AC_2_AC_3_AC_4_AC_5_LeavesWhatAFreshProjectWouldHave(t *testing.T) {
	tests := map[string]func(map[string]any){
		"claude code off":  switchOff("adapters", "claude-code"),
		"opencode off":     switchOff("adapters", "opencode"),
		"codex off":        switchOff("adapters", "codex"),
		"cursor off":       switchOff("adapters", "cursor"),
		"windsurf off":     switchOff("adapters", "windsurf"),
		"pi off":           switchOff("adapters", "pi"),
		"vs code off":      switchOff("adapters", "vscode-copilot"),
		"skills off":       switchOff("components", "skills"),
		"agents off":       switchOff("components", "agents"),
		"commands off":     switchOff("components", "commands"),
		"workflows off":    switchOff("components", "workflows"),
		"memory off":       switchOff("components", "memory"),
		"efficiency off":   switchOff("components", "efficiency"),
		"plugins off":      switchOff("components", "plugins"),
		"servers off":      switchOff("components", "mcp"),
		"last server off":  switchOff("mcp", "context7"),
		"last server gone": drop("mcp", "context7"),
		"last plugin off":  switchOff("plugins", "superpowers"),
		"one skill gone":   drop("skills", "find-skills"),
		"no team":          func(cfg map[string]any) { cfg["methodology"] = "conventional"; cfg["team"] = map[string]any{} },
		"two tools off": func(cfg map[string]any) {
			switchOff("adapters", "claude-code")(cfg)
			switchOff("adapters", "codex")(cfg)
		},
		"every tool off": func(cfg map[string]any) {
			for id := range object(cfg, "adapters") {
				switchOff("adapters", id)(cfg)
			}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			editProject(t, project, change)
			applyProject(t)
			sameFiles(t, projectFiles(t, project), freshProject(t, project))
			left := projectFiles(t, project)
			applyProject(t)
			sameFiles(t, projectFiles(t, project), left)
		})
	}
}

func TestApply_AC_3_ChangedWayOfWorking_LeavesNoOldRoles(t *testing.T) {
	_, project := setUpTeam(t)
	if _, had := projectFiles(t, project)[".claude/agents/spec-writer.md"]; !had {
		t.Fatalf("precondition: spec-driven work has a spec writer, got %v", slices.Sorted(maps.Keys(projectFiles(t, project))))
	}
	initAndApply(t, "--merge", "--methodology=tdd")
	sameFiles(t, projectFiles(t, project), freshProject(t, project))
}

func TestRemove_AC_1_ProjectWithATeam_LeavesOnlyTheUsersFiles(t *testing.T) {
	for _, flags := range [][]string{{"--force"}, {"--force", "--json"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# My rules\n")
			writeUserFile(t, filepath.Join(project, ".claude", "agents", "mine.md"), "my own role\n")
			writeUserFile(t, filepath.Join(project, ".mcp.json"), userMCPJSON)
			before := projectFiles(t, project)
			initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")

			var out bytes.Buffer
			if err := RunRemove(flags, &out); err != nil {
				t.Fatalf("remove: %v\n%s", err, out.String())
			}
			after := projectFiles(t, project)
			for _, files := range []map[string]string{before, after} {
				files["AGENTS.md"] = strings.TrimSpace(files["AGENTS.md"])
				files[".mcp.json"] = canonicalJSON(t, files[".mcp.json"])
			}
			sameFiles(t, after, before)
			if _, err := os.Stat(filepath.Join(project, ".squadai")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf(".squadai is still there (stat: %v)", err)
			}
		})
	}
}

func canonicalJSON(t *testing.T, body string) string {
	t.Helper()
	out, err := json.Marshal(parseJSON(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRemove_AC_1_AfterAToolWasSwitchedOffWithoutApply_TakesItsFilesToo(t *testing.T) {
	_, project := setUpTeam(t)
	editProject(t, project, switchOff("adapters", "claude-code"))
	removeProject(t)
	sameFiles(t, projectFiles(t, project), nil)
}

func TestRemove_AC_1_OnAMachineWithoutTheTools_TakesTheirFilesToo(t *testing.T) {
	_, project := setUpTeam(t)
	newMachine(t)
	removeProject(t)
	sameFiles(t, projectFiles(t, project), nil)
}

func TestApplyAndRemove_C_2_KeepFilesTheUserChanged(t *testing.T) {
	const role, skill = ".claude/agents/spec-writer.md", ".claude/skills/find-skills/SKILL.md"
	runs := map[string]func(t *testing.T, project string) string{
		"apply": func(t *testing.T, project string) string {
			editProject(t, project, switchOff("adapters", "claude-code"))
			applyProject(t)
			var out bytes.Buffer
			if err := RunApply([]string{"--no-review"}, &out); err != nil {
				t.Fatalf("second apply: %v\n%s", err, out.String())
			}
			_, summary, _ := strings.Cut(out.String(), "Applied ")
			return summary
		},
		"remove": func(t *testing.T, project string) string {
			var out bytes.Buffer
			if err := RunRemove([]string{"--force"}, &out); err != nil {
				t.Fatalf("remove: %v\n%s", err, out.String())
			}
			return out.String()
		},
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			want := map[string]string{}
			for _, file := range []string{role, skill} {
				want[file] = projectFiles(t, project)[file] + "\nMy own addition.\n"
				writeUserFile(t, filepath.Join(project, file), want[file])
			}
			out := run(t, project)
			got := projectFiles(t, project)
			for file, body := range want {
				if got[file] != body {
					t.Errorf("%s lost the user's change, got:\n%s", file, got[file])
				}
				if !strings.Contains(out, file) {
					t.Errorf("the output does not name %s:\n%s", file, out)
				}
			}
			for file := range got {
				if _, mine := want[file]; !mine && strings.HasPrefix(file, ".claude/") {
					t.Errorf("left behind: %s", file)
				}
			}
		})
	}
}

func TestApply_C_1_KeepsFilesItHasNoRecordOf(t *testing.T) {
	_, project := setUpTeam(t)
	mine := map[string]string{
		".claude/agents/mine.md":           "my role\n",
		".claude/skills/mine/SKILL.md":     "my skill\n",
		".claude/commands/mine.md":         "my command\n",
		".agents/skills/sdd-mine/SKILL.md": "my other skill\n",
	}
	for file, body := range mine {
		writeUserFile(t, filepath.Join(project, file), body)
	}
	editProject(t, project, func(cfg map[string]any) {
		for id := range object(cfg, "adapters") {
			switchOff("adapters", id)(cfg)
		}
	})
	applyProject(t)
	got := projectFiles(t, project)
	delete(got, ".github/copilot-instructions.md") // the setup still asks for it
	sameFiles(t, got, mine)
}

func TestApply_C_3_KeepsFilesOfAToolThatIsNotInstalledHere(t *testing.T) {
	_, project := setUpTeam(t)
	before := projectFiles(t, project)
	newMachine(t, ".claude")
	editProject(t, project, switchOff("components", "brand"))
	applyProject(t)
	after := projectFiles(t, project)
	for file, body := range before {
		if strings.HasPrefix(file, ".cursor/") || strings.HasPrefix(file, ".windsurf/") || strings.HasPrefix(file, ".codex/") || strings.HasPrefix(file, ".agents/") {
			if after[file] != body {
				t.Errorf("%s belongs to a tool that is on, but is not as it was", file)
			}
		}
	}
	if !strings.Contains(after["AGENTS.md"], "<!-- squadai:team -->") {
		t.Error("AGENTS.md lost the team section that Codex and Windsurf need")
	}
}

func TestApply_C_4_KeepsWhatTheProjectDoesNotMention(t *testing.T) {
	off := map[string]any{"enabled": false}
	for _, name := range []string{"cursor", "claude-code"} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			keepsEverything(t, project, func() { editProject(t, project, drop("adapters", name)) })
		})
	}
	t.Run("off in the personal settings", func(t *testing.T) {
		home, project := setUpTeam(t)
		keepsEverything(t, project, func() {
			editProject(t, project, func(cfg map[string]any) {
				for _, name := range []string{"cursor", "windsurf"} {
					drop("adapters", name)(cfg)
				}
				for _, name := range []string{"skills", "brand", "mcp", "commands", "agents", "workflows"} {
					drop("components", name)(cfg)
				}
			})
			body, err := json.Marshal(map[string]any{
				"version": 1, "mode": "personal",
				"adapters":   map[string]any{"cursor": off, "windsurf": off},
				"components": map[string]any{"skills": off, "brand": off, "mcp": off, "commands": off, "agents": off, "workflows": off},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), string(body))
		})
	})
	t.Run("off for one run", func(t *testing.T) {
		_, project := setUpTeam(t)
		editProject(t, project, func(cfg map[string]any) { object(cfg, "components", "brand")["enabled"] = true })
		applyProject(t)
		before := projectFiles(t, project)
		var out bytes.Buffer
		if err := RunApply([]string{"--no-review", "--no-brand"}, &out); err != nil {
			t.Fatalf("apply: %v\n%s", err, out.String())
		}
		sameFiles(t, projectFiles(t, project), before)
	})
}

// keepsEverything checks that an apply after change deletes no file and no
// part of one.
func keepsEverything(t *testing.T, project string, change func()) {
	t.Helper()
	before := projectFiles(t, project)
	change()
	applyProject(t)
	sameFiles(t, projectFiles(t, project), before)
}

func TestApplyAndRemove_C_5_LeaveTheNotesAlone(t *testing.T) {
	_, project := setUpTeam(t)
	note := filepath.Join(project, "docs", "memory", "decisions", "mine.md")
	writeUserFile(t, note, "we chose Go\n")
	editProject(t, project, switchOff("components", "memory"))
	applyProject(t)
	removeProject(t)
	if body, err := os.ReadFile(note); err != nil || string(body) != "we chose Go\n" {
		t.Errorf("the note changed: %q (%v)", body, err)
	}
}

func TestApplyAndRemove_C_6_TheBackupBringsEverythingBack(t *testing.T) {
	runs := map[string]func(t *testing.T, project string){
		"apply": func(t *testing.T, project string) {
			editProject(t, project, switchOff("adapters", "claude-code"))
			applyProject(t)
		},
		"remove": func(t *testing.T, project string) { removeProject(t) },
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			home, project := setUpTeam(t)
			before := projectFiles(t, project)
			run(t, project)
			if len(projectFiles(t, project)) == len(before) {
				t.Fatal("precondition: nothing was deleted")
			}
			store := backup.NewStore(filepath.Join(home, ".squadai", "backups"))
			backups, err := store.List()
			if err != nil || len(backups) == 0 {
				t.Fatalf("no backup: %v", err)
			}
			if err := store.Restore(backups[0].ID); err != nil {
				t.Fatal(err)
			}
			sameFiles(t, projectFiles(t, project), before)
		})
	}
}

func TestApply_C_7_KeepsProjectInstructionsInARole(t *testing.T) {
	_, project := setUpTeam(t)
	file := filepath.Join(project, ".claude", "agents", "orchestrator.md")
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	const tag = "<!-- squadai:refinement -->"
	start, end := strings.Index(string(body), tag), strings.Index(string(body), "<!-- /squadai:refinement -->")
	if start < 0 || end < 0 {
		t.Fatalf("precondition: no refinement section in\n%s", body)
	}
	refined := string(body[:start]) + tag + "\nDeploy with make ship.\n" + string(body[end:])
	writeUserFile(t, file, refined)
	applyProject(t)
	editProject(t, project, switchOff("adapters", "claude-code"))
	applyProject(t)
	if got, err := os.ReadFile(file); err != nil || !strings.Contains(string(got), "Deploy with make ship.") {
		t.Errorf("the project instructions are gone (%v):\n%s", err, got)
	}
}

func TestApply_AC_4_LastServerGone_KeepsTheUsersServers(t *testing.T) {
	project := setUpUserEntries(t)
	editProject(t, project, func(cfg map[string]any) { cfg["mcp"] = map[string]any{} })
	applyProject(t)
	for file, key := range map[string]string{"opencode.json": "mcp", ".mcp.json": "mcpServers"} {
		servers, _ := readProjectJSON(t, project, file)[key].(map[string]any)
		if got := slices.Sorted(maps.Keys(servers)); !slices.Equal(got, []string{"docs", "notes"}) {
			t.Errorf("%s holds the servers %v, want the user's docs and notes", file, got)
		}
	}
}

func TestApply_AC_5_MemoryOff_KeepsTheUsersTextInAgentsMD(t *testing.T) {
	_, project := setUpTeam(t)
	file := filepath.Join(project, "AGENTS.md")
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, file, "# My rules\n\n"+string(body)+"\nMy last word.\n")
	editProject(t, project, switchOff("components", "memory"))
	applyProject(t)
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "<!-- squadai:memory -->") {
		t.Error("the memory section is still there")
	}
	for _, mine := range []string{"# My rules", "My last word."} {
		if !strings.Contains(string(got), mine) {
			t.Errorf("AGENTS.md lost %q", mine)
		}
	}
}

func TestLeftovers_AC_6_AreShownBeforeTheyGoAndFailCI(t *testing.T) {
	_, project := setUpTeam(t)
	var out bytes.Buffer
	if err := RunVerify([]string{"--ci"}, &out); err != nil {
		t.Fatalf("precondition: a fresh setup passes: %v\n%s", err, out.String())
	}
	editProject(t, project, switchOff("adapters", "claude-code"))
	before := projectFiles(t, project)

	out.Reset()
	if err := RunDiff(nil, &out); err != nil {
		t.Fatal(err)
	}
	for file := range before {
		if strings.HasPrefix(file, ".claude/") && !strings.Contains(out.String(), "Would remove: "+filepath.Join(project, filepath.FromSlash(file))) {
			t.Errorf("diff does not say that %s will go", file)
		}
	}
	if err := RunVerify([]string{"--ci"}, &out); err == nil {
		t.Error("verify --ci passes although the project holds leftovers")
	}
	sameFiles(t, projectFiles(t, project), before)
	applyProject(t)
	out.Reset()
	if err := RunVerify([]string{"--ci"}, &out); err != nil {
		t.Errorf("verify --ci after apply: %v\n%s", err, out.String())
	}
}

func TestApply_AC_7_CleansUpAfterAnOlderVersion(t *testing.T) {
	_, project := setUpTeam(t)
	sidecar := filepath.Join(project, ".squadai", "managed.json")
	doc := parseJSON(t, readFile(t, sidecar))
	delete(doc, "contents")
	old, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, sidecar, string(old))
	editProject(t, project, switchOff("adapters", "claude-code"))
	applyProject(t)
	sameFiles(t, projectFiles(t, project), freshProject(t, project))
}

func TestRemove_C_8_KeepsTheUsersFilesWhenApplyNeverRan(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	for file, body := range map[string]string{
		"AGENTS.md":                       "# My own rules\n",
		"CLAUDE.md":                       "mine\n",
		".claude/agents/spec-writer.md":   "my own writer\n",
		".github/copilot-instructions.md": "my own instructions\n",
		".mcp.json":                       userMCPJSON,
	} {
		writeUserFile(t, filepath.Join(project, file), body)
	}
	before := projectFiles(t, project)
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=sdd", everyTool, "--mcp=context7", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	removeProject(t)
	sameFiles(t, projectFiles(t, project), before)
}

func TestRemove_C_8_KeepsATextFileTheUserTookOver(t *testing.T) {
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# I rewrote this\n")
	removeProject(t)
	sameFiles(t, projectFiles(t, project), map[string]string{"AGENTS.md": "# I rewrote this\n"})
}

func TestRemove_DryRunNamesWhatRemoveDoes(t *testing.T) {
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, ".claude", "agents", "spec-writer.md"), "changed\n")
	writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# My rules\n\n"+readFile(t, filepath.Join(project, "AGENTS.md")))
	results := map[string]removeResult{}
	for _, flag := range []string{"--dry-run", "--force"} {
		var out bytes.Buffer
		if err := RunRemove([]string{flag, "--json"}, &out); err != nil {
			t.Fatalf("remove %s: %v\n%s", flag, err, out.String())
		}
		var result removeResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("remove %s printed no JSON: %v\n%s", flag, err, out.String())
		}
		result.BackupID, result.DryRun = "", false
		slices.Sort(result.Deleted)
		results[flag] = result
	}
	if want, got := results["--dry-run"], results["--force"]; !reflect.DeepEqual(got, want) {
		t.Errorf("the dry run promised\n%+v\nbut remove did\n%+v", want, got)
	}
	if kept := results["--force"].Kept; len(kept) != 1 || filepath.Base(kept[0]) != "spec-writer.md" {
		t.Errorf("kept = %v, want the changed role", kept)
	}
}

func TestApply_AC_3_TeamGone_TakesTheStartRoleToo(t *testing.T) {
	noTeam := func(cfg map[string]any) { cfg["methodology"] = "conventional"; cfg["team"] = map[string]any{} }
	tests := map[string]struct {
		change func(map[string]any)
		own    string
		want   any
	}{
		"no team":                 {change: noTeam, want: nil},
		"roles off":               {change: switchOff("components", "agents"), want: nil},
		"team stays":              {change: switchOff("components", "brand"), want: "orchestrator"},
		"start role of the users": {change: noTeam, own: "reviewer", want: "reviewer"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			var out bytes.Buffer
			if err := RunApply([]string{"--no-review", "--set-claude-default-agent"}, &out); err != nil {
				t.Fatalf("apply: %v\n%s", err, out.String())
			}
			settings := readProjectJSON(t, project, ".claude/settings.json")
			if settings["agent"] != "orchestrator" {
				t.Fatalf("precondition: Claude Code starts with the orchestrator, got %v", settings["agent"])
			}
			if tt.own != "" {
				settings["agent"] = tt.own
				body, err := json.Marshal(settings)
				if err != nil {
					t.Fatal(err)
				}
				writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), string(body))
			}
			editProject(t, project, tt.change)
			applyProject(t)
			if got := readProjectJSON(t, project, ".claude/settings.json")["agent"]; got != tt.want {
				t.Errorf("start role = %v, want %v", got, tt.want)
			}
		})
	}
}

// The record of what SquadAI wrote comes with the repository, so a stranger
// may have written it.
func TestApplyAndRemove_C_9_TouchNothingOutsideTheProject(t *testing.T) {
	const record = `{"version":1,"created_files":[".claude/agents/one.md","../outside/two.md","linked.json"],
		"managed_files":{"linked.json":{"managed_keys":["secret"]}}}`
	runs := map[string]func(*testing.T){
		"apply":  func(t *testing.T) { applyProject(t) },
		"remove": func(t *testing.T) { removeProject(t) },
	}
	for name, run := range runs {
		t.Run(name, func(t *testing.T) {
			newMachine(t, ".claude")
			root := t.TempDir()
			project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
			for file, body := range map[string]string{
				"one.md": "private one\n", "two.md": "private two\n", "three.json": `{"secret": 1}`,
			} {
				writeUserFile(t, filepath.Join(outside, file), body)
			}
			before := projectFiles(t, outside)
			writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), record)
			writeUserFile(t, filepath.Join(project, ".squadai", "project.json"),
				`{"version":1,"adapters":{"claude-code":{"enabled":false},"opencode":{"enabled":true}},"components":{"agents":{"enabled":true}}}`)
			if err := os.Mkdir(filepath.Join(project, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
			for link, target := range map[string]string{".claude/agents": outside, "linked.json": filepath.Join(outside, "three.json")} {
				if err := os.Symlink(target, filepath.Join(project, link)); err != nil {
					t.Skipf("no symbolic links here: %v", err)
				}
			}
			t.Chdir(project)
			run(t)
			sameFiles(t, projectFiles(t, outside), before)
		})
	}
}

func TestApplyAndRemove_C_9_KeepTheUsersLinkToAFolder(t *testing.T) {
	runs := map[string]func(t *testing.T, project string){
		"apply": func(t *testing.T, project string) {
			editProject(t, project, switchOff("adapters", "claude-code"))
			applyProject(t)
		},
		"remove": func(t *testing.T, _ string) { removeProject(t) },
	}
	for _, own := range []string{"", "mine.md"} {
		for name, run := range runs {
			t.Run(name+" "+own, func(t *testing.T) { keepsLink(t, own, run) })
		}
	}
}

func keepsLink(t *testing.T, own string, run func(t *testing.T, project string)) {
	t.Helper()
	_, project := setUpTeam(t)
	roles, link := filepath.Join(project, "roles"), filepath.Join(project, ".claude", "agents")
	if err := os.Rename(link, roles); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(roles, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	var want []string
	if own != "" {
		writeUserFile(t, filepath.Join(roles, own), "my role\n")
		want = append(want, own)
	}
	run(t, project)
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the link is gone: %v", err)
	}
	if got := slices.Sorted(maps.Keys(projectFiles(t, roles))); !slices.Equal(got, want) {
		t.Errorf("the folder holds %v, want %v", got, want)
	}
}

func TestApply_C_3_KeepsFilesOfAToolWhoseSettingsCannotBeRead(t *testing.T) {
	_, project := setUpTeam(t)
	newMachine(t, ".claude")
	unreadable := filepath.Join(project, ".cursor", "mcp.json")
	if err := os.Remove(unreadable); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(unreadable, 0o755); err != nil {
		t.Fatal(err)
	}
	before := projectFiles(t, project)
	initAndApply(t, "--merge", "--methodology=tdd")
	after := projectFiles(t, project)
	for file, body := range before {
		if strings.HasPrefix(file, ".cursor/") && after[file] != body {
			t.Errorf("%s belongs to a tool that is on, but is not as it was", file)
		}
	}
	if _, left := after[".claude/agents/spec-writer.md"]; left {
		t.Error("precondition: the old roles of the other tools go")
	}
}
