package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/managed"
)

var allTools = strings.Split(strings.TrimPrefix(everyTool, "--agents="), ",")

func setupOf(t *testing.T, project string) map[string]any {
	t.Helper()
	return parseJSON(t, readFile(t, filepath.Join(project, ".squadai", "project.json")))
}

// setupFiles reads the files in .squadai, except the record.
func setupFiles(t *testing.T, project string) map[string]string {
	t.Helper()
	files := map[string]string{}
	paths, err := settingsFiles(filepath.Join(project, ".squadai"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if filepath.Base(path) != "managed.json" {
			files[path] = readFile(t, path)
		}
	}
	return files
}

func TestRemoveOneTool_TakesOutOnlyThatToolAndSwitchesItOff(t *testing.T) {
	for _, tool := range allTools {
		t.Run(tool, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# My rules\n")
			writeUserFile(t, filepath.Join(project, ".claude", "agents", "mine.md"), "my own role\n")
			writeUserFile(t, filepath.Join(project, ".mcp.json"), userMCPJSON)
			mine := projectFiles(t, project)
			initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")
			editProject(t, project, func(cfg map[string]any) {
				cfg["from_a_newer_version"] = map[string]any{"keep": []any{"<this>", nil}}
				object(cfg, "adapters", tool)["note"] = "typed"
			})
			replaceIn(t, filepath.Join(project, ".squadai", "project.json"), `"typed"`, `"<typed>"`)
			want, setup := setupOf(t, project), setupFiles(t, project)
			object(want, "adapters", tool)["enabled"] = false

			out := removeOutput(t, "--force", "--agent="+tool)
			if !strings.Contains(out, ".squadai/project.json") || !strings.Contains(out, tool) {
				t.Errorf("remove does not say that it changed the setup:\n%s", out)
			}
			if got := setupOf(t, project); !reflect.DeepEqual(got, want) {
				t.Errorf("project.json = %v\nwant %v", got, want)
			}
			if !strings.Contains(readFile(t, filepath.Join(project, ".squadai", "project.json")), "<typed>") {
				t.Error("project.json does not hold <typed> as it was typed")
			}
			for path, body := range setupFiles(t, project) {
				if filepath.Base(path) != "project.json" && body != setup[path] {
					t.Errorf("%s changed", path)
				}
			}
			for path := range setup {
				if _, err := os.Stat(path); err != nil {
					t.Error(err)
				}
			}

			left := projectFiles(t, project)
			t.Chdir(project)
			fresh := freshProject(t, project)
			for name, body := range mine {
				if name != "AGENTS.md" && name != ".mcp.json" {
					fresh[name] = body
				}
			}
			for _, files := range []map[string]string{left, fresh} {
				files["AGENTS.md"] = strings.TrimSpace(strings.TrimPrefix(files["AGENTS.md"], "# My rules\n"))
				delete(files, ".mcp.json")
			}
			sameFiles(t, left, fresh)
			passesEveryVerify(t)

			before := projectFiles(t, project)
			applyProject(t)
			sameFiles(t, projectFiles(t, project), before)
			passesEveryVerify(t)

			removeProject(t)
			after := projectFiles(t, project)
			for _, files := range []map[string]string{mine, after} {
				files["AGENTS.md"] = strings.TrimSpace(files["AGENTS.md"])
				files[".mcp.json"] = canonicalJSON(t, files[".mcp.json"])
			}
			sameFiles(t, after, mine)
			if _, err := os.Stat(filepath.Join(project, ".squadai")); !os.IsNotExist(err) {
				t.Errorf(".squadai is still there after a full remove (%v)", err)
			}
		})
	}
}

func TestRemoveOneTool_AfterAnother_ToTheLast(t *testing.T) {
	_, project := setUpTeam(t)
	removeOutput(t, "--force", "--agent= codex, cursor")
	passesEveryVerify(t)
	for _, tool := range allTools {
		if tool == "codex" || tool == "cursor" {
			continue
		}
		out := removeOutput(t, "--force", "--agent="+tool)
		if last := strings.Contains(out, "No tool is on"); last != (tool == allTools[len(allTools)-1]) {
			t.Errorf("remove %s says that no tool is on: %v\n%s", tool, last, out)
		}
		passesEveryVerify(t)
	}
	for id, tool := range object(setupOf(t, project), "adapters") {
		if tool.(map[string]any)["enabled"] != false {
			t.Errorf("%s is still on", id)
		}
	}
	sameFiles(t, projectFiles(t, project), freshProject(t, project))
	removeProject(t)
	if left := projectFiles(t, project); len(left) > 0 {
		t.Errorf("a full remove leaves %v", slices.Sorted(maps.Keys(left)))
	}
}

func TestRemoveOneTool_DryRunShowsWhatHappensAndChangesNothing(t *testing.T) {
	_, project := setUpTeam(t)
	files, setup := projectFiles(t, project), setupFiles(t, project)

	if out := removeOutput(t, "--dry-run", "--agent=codex"); !strings.Contains(out, ".squadai/project.json") || strings.Contains(out, "delete:  "+filepath.Join(project, ".squadai")) {
		t.Errorf("dry run:\n%s", out)
	}
	run := func(flag string) (r removeResult) {
		t.Helper()
		if err := json.Unmarshal([]byte(removeOutput(t, flag, "--json", "--agent=codex")), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	planned := run("--dry-run")
	if !maps.Equal(projectFiles(t, project), files) || !maps.Equal(setupFiles(t, project), setup) {
		t.Fatal("the dry run changed something")
	}
	done := run("--force")
	if done.BackupID == "" || !planned.DryRun || done.DryRun {
		t.Errorf("planned = %+v\ndone = %+v", planned, done)
	}
	if want := []string{"codex"}; !slices.Equal(planned.SwitchedOff, want) || !slices.Equal(done.SwitchedOff, want) {
		t.Errorf("switched_off = %v, then %v, want %v", planned.SwitchedOff, done.SwitchedOff, want)
	}
	planned.BackupID, planned.DryRun, done.BackupID = "", false, ""
	if len(planned.Deleted) == 0 || !reflect.DeepEqual(planned, done) {
		t.Errorf("planned = %+v\ndone = %+v", planned, done)
	}
}

func TestRemoveOneTool_RestoreBringsEverythingBack(t *testing.T) {
	_, project := setUpTeam(t)
	files, setup := projectFiles(t, project), setupFiles(t, project)
	record := readFile(t, managed.SidecarPath(project))
	var r removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json", "--agent=claude-code")), &r); err != nil {
		t.Fatal(err)
	}
	if err := RunRestore([]string{r.BackupID}, io.Discard); err != nil {
		t.Fatal(err)
	}
	sameFiles(t, projectFiles(t, project), files)
	if !maps.Equal(setupFiles(t, project), setup) || readFile(t, managed.SidecarPath(project)) != record {
		t.Error("the setup or the record did not come back")
	}
	passesEveryVerify(t)
}

func TestRemoveOneTool_RefusesWithoutTouchingAnything(t *testing.T) {
	for name, tt := range map[string]struct {
		agent, want string
		prepare     func(t *testing.T, project string)
	}{
		"unknown tool":    {agent: "codexx", want: "codexx"},
		"no name":         {agent: "", want: "--agent"},
		"only separators": {agent: " , ", want: "--agent"},
		"required by policy": {agent: "codex", want: "policy", prepare: func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), `{"version":1,"mode":"team","required":{"adapters":{"codex":{"enabled":true}}}}`)
		}},
		"required by policy, no setup": {agent: "codex", want: "policy", prepare: func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, ".squadai", "policy.json"), `{"version":1,"mode":"team","required":{"adapters":{"codex":{"enabled":true}}}}`)
			if err := os.Remove(filepath.Join(project, ".squadai", "project.json")); err != nil {
				t.Fatal(err)
			}
		}},
		"setup is a link out of the project": {agent: "codex", want: "link", prepare: func(t *testing.T, project string) {
			setup := filepath.Join(project, ".squadai", "project.json")
			elsewhere := filepath.Join(t.TempDir(), "project.json")
			writeUserFile(t, elsewhere, readFile(t, setup))
			if err := os.Remove(setup); err != nil {
				t.Fatal(err)
			}
			link(t, elsewhere, setup)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			if tt.prepare != nil {
				tt.prepare(t, project)
			}
			files, setup := projectFiles(t, project), setupFiles(t, project)
			var out bytes.Buffer
			err := RunRemove([]string{"--force", "--agent=" + tt.agent}, &out)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one about %q\n%s", err, tt.want, out.String())
			}
			if !maps.Equal(projectFiles(t, project), files) || !maps.Equal(setupFiles(t, project), setup) {
				t.Error("something changed")
			}
		})
	}
}

func TestRemoveOneTool_ToolFromPersonalSettingsIsOffForTheProject(t *testing.T) {
	home, project := setUpTeam(t)
	editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "adapters"), "codex") })
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), `{"version":1,"mode":"personal","adapters":{"codex":{"enabled":true}}}`)
	applyProject(t)

	removeOutput(t, "--force", "--agent=codex")
	if got := object(setupOf(t, project), "adapters")["codex"]; !reflect.DeepEqual(got, map[string]any{"enabled": false}) {
		t.Errorf("codex in project.json = %v", got)
	}
	left := projectFiles(t, project)
	applyProject(t)
	sameFiles(t, projectFiles(t, project), left)
	passesEveryVerify(t)
}

func TestRemoveOneTool_FileTheUserChangedStays(t *testing.T) {
	_, project := setUpTeam(t)
	role := filepath.Join(project, ".claude", "agents", "designer.md")
	writeUserFile(t, role, readFile(t, role)+"\nmy own line\n")
	changed := readFile(t, role)
	if out := removeOutput(t, "--force", "--agent=claude-code"); !strings.Contains(out, role+" (you changed it") {
		t.Errorf("remove does not name the file it leaves:\n%s", out)
	}
	if got := readFile(t, role); got != changed {
		t.Error("the file changed")
	}
	passesEveryVerify(t)
}

func TestRemoveOneTool_ThatIsOffAndLeftNothing_DoesNothing(t *testing.T) {
	_, project := setUpTeam(t)
	removeOutput(t, "--force", "--agent=codex")
	files, setup := projectFiles(t, project), readFile(t, filepath.Join(project, ".squadai", "project.json"))
	if out := removeOutput(t, "--force", "--agent=codex"); !strings.Contains(out, "Nothing to remove") {
		t.Errorf("output:\n%s", out)
	}
	if !maps.Equal(projectFiles(t, project), files) || readFile(t, filepath.Join(project, ".squadai", "project.json")) != setup {
		t.Error("something changed")
	}
}

func TestRemoveOneTool_NotInstalledHere_TakesItsFilesOut(t *testing.T) {
	_, project := setUpTeam(t)
	newMachine(t, ".claude")
	removeOutput(t, "--force", "--agent=codex,cursor")
	newMachineWithEveryTool(t)
	sameFiles(t, projectFiles(t, project), freshProject(t, project))
	passesEveryVerify(t)
}

func TestRemoveOneTool_RoleWithInstructionsGoesAndIsNamed(t *testing.T) {
	_, project := setUpTeam(t)
	role := filepath.Join(project, ".claude", "agents", "orchestrator.md")
	other := filepath.Join(project, ".opencode", "agents", "orchestrator.md")
	for _, path := range []string{role, other} {
		body := readFile(t, path)
		start, end := strings.Index(body, "<!-- squadai:refinement -->"), strings.Index(body, "<!-- /squadai:refinement -->")
		if start < 0 || end < 0 {
			t.Fatalf("precondition: no section for instructions in %s", path)
		}
		writeUserFile(t, path, body[:start]+"<!-- squadai:refinement -->\nUse tabs.\n"+body[end:])
	}
	kept := readFile(t, other)
	var r removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json", "--agent=claude-code")), &r); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Instructions, role) || slices.Contains(r.Instructions, other) {
		t.Errorf("instructions = %v", r.Instructions)
	}
	if _, err := os.Stat(role); !os.IsNotExist(err) {
		t.Errorf("the role of the removed tool is still there (%v)", err)
	}
	if readFile(t, other) != kept {
		t.Error("the instructions of another tool changed")
	}
	passesEveryVerify(t)
}

func TestRemoveOneTool_LinkOutOfTheProject_StaysAndIsNamed(t *testing.T) {
	_, project := setUpTeam(t)
	dir, elsewhere := filepath.Join(project, ".claude"), filepath.Join(t.TempDir(), "claude")
	if err := os.Rename(dir, elsewhere); err != nil {
		t.Fatal(err)
	}
	link(t, elsewhere, dir)
	before := projectFiles(t, elsewhere)
	named := "kept:    " + dir + " ("
	if out := removeOutput(t, "--dry-run", "--agent=claude-code"); !strings.Contains(out, named) {
		t.Errorf("the dry run does not name what it would leave:\n%s", out)
	}
	if out := removeOutput(t, "--force", "--agent=claude-code"); !strings.Contains(out, named) {
		t.Errorf("remove does not name what it leaves:\n%s", out)
	}
	if !maps.Equal(projectFiles(t, elsewhere), before) {
		t.Error("remove changed files outside the project")
	}
}

func TestRemove_LeavesEmptyFoldersOutsideTheProject(t *testing.T) {
	for name, args := range map[string][]string{"one tool": {"--agent=codex"}, "everything": nil} {
		t.Run(name, func(t *testing.T) {
			home, _ := setUpTeam(t)
			theirs := filepath.Join(home, ".codex")
			for _, flag := range []string{"--dry-run", "--force"} {
				var r removeResult
				if err := json.Unmarshal([]byte(removeOutput(t, append(args, flag, "--json")...)), &r); err != nil {
					t.Fatal(err)
				}
				if slices.Contains(r.Deleted, theirs) {
					t.Errorf("%s lists %s", flag, theirs)
				}
			}
			if _, err := os.Stat(theirs); err != nil {
				t.Errorf("the user's own folder is gone: %v", err)
			}
		})
	}
}

func TestRemoveOneTool_OnOnlyInATeammatesSettings_IsOffForTheTeam(t *testing.T) {
	home, project := setUpTeam(t)
	editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "adapters"), "pi") })
	own := `{"version":1,"mode":"personal","adapters":{"pi":{"enabled":true}}}`
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), own)
	applyProject(t)

	if err := os.Remove(filepath.Join(home, ".squadai", "config.json")); err != nil {
		t.Fatal(err)
	}
	out := removeOutput(t, "--force", "--agent=pi")
	if !strings.Contains(out, "pi is now off") {
		t.Errorf("remove does not say that pi is off:\n%s", out)
	}
	if got := object(setupOf(t, project), "adapters")["pi"]; !reflect.DeepEqual(got, map[string]any{"enabled": false}) {
		t.Errorf("pi in project.json = %v", got)
	}
	passesEveryVerify(t)
	left := projectFiles(t, project)

	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), own)
	applyProject(t)
	sameFiles(t, projectFiles(t, project), left)
}

func TestRemoveOneTool_WithoutASetup_SaysWhatRemainsToBeDone(t *testing.T) {
	home, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), `{"version":1,"mode":"personal","adapters":{"pi":{"enabled":true},"codex":{"enabled":true}}}`)
	if err := os.Remove(filepath.Join(project, ".squadai", "project.json")); err != nil {
		t.Fatal(err)
	}
	out := removeOutput(t, "--force", "--agent=pi")
	if !strings.Contains(out, "squadai init") || !strings.Contains(out, "bring pi back") {
		t.Errorf("remove does not say that the next apply brings pi back:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(project, ".squadai", "project.json")); !os.IsNotExist(err) {
		t.Errorf("remove made a setup (%v)", err)
	}
}

func TestRemove_NamesWhatTheUserAddedToAServer(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=cursor,claude-code", "--mcp=context7")
	path := filepath.Join(project, ".cursor", "mcp.json")
	doc := jsonObject(t, path)
	server := object(object(doc, "mcpServers"), "context7")
	server["env"], server["timeout"] = map[string]any{"K": "1"}, 5
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, path, string(data))

	for _, flags := range [][]string{{"--dry-run"}, {"--dry-run", "--agent=cursor"}, {"--force", "--agent=cursor"}} {
		out := mustRun(t, runRemove, flags...)
		if len(linesWith(out, filepath.Join(".cursor", "mcp.json"), "context7 (env.K, timeout)")) != 1 || strings.Contains(out, ".mcp.json: ") {
			t.Errorf("remove %v does not name the fields that go too:\n%s", flags, out)
		}
	}
}
