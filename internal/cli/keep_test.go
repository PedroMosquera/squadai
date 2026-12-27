package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

const (
	keptRole  = ".claude/agents/verifier.md"
	keptSkill = ".agents/skills/sdd-verify/SKILL.md"
)

func changeFiles(t *testing.T, project, with string, files ...string) map[string]string {
	t.Helper()
	mine := map[string]string{}
	for _, file := range files {
		path := filepath.Join(project, filepath.FromSlash(file))
		mine[file] = readFile(t, path) + "\n" + with + "\n"
		writeUserFile(t, path, mine[file])
	}
	return mine
}

func keepOutput(t *testing.T, files ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunKeep(files, &out); err != nil {
		t.Fatalf("keep %v: %v\n%s", files, err, out.String())
	}
	return out.String()
}

func keptInCI(t *testing.T, files map[string]string) {
	t.Helper()
	passesVerify(t)
	var out bytes.Buffer
	_ = RunVerify([]string{"--ci"}, &out)
	lines := linesWith(out.String(), "project-content-kept")
	for file := range files {
		if len(lines) != 1 || !strings.Contains(lines[0], file) {
			t.Errorf("verify --ci does not name %s as kept: %q", file, lines)
		}
	}
}

func TestKeep_AC_1_AC_2_AnEditedFileIsTheUsersFromThenOn(t *testing.T) {
	_, project := setUpTeam(t)
	files := []string{keptRole, ".claude/commands/squadai-status.md", keptSkill, ".opencode/agents/designer.md", ".windsurf/workflows/sdd-pipeline.md"}
	failsInCI(t, changeFiles(t, project, "Ask before every push.", files...))

	out := keepOutput(t, files...)
	for _, file := range files {
		if len(linesWith(out, file, "yours now")) != 1 {
			t.Errorf("no line says that %s is the user's now:\n%s", file, out)
		}
	}
	keptInCI(t, projectSubset(t, project, files))

	mine := changeFiles(t, project, "And before every release.", files...)
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
	for range 2 {
		applyOutput(t)
		holds(t, project, mine)
	}
	keptInCI(t, mine)
	if out := keepOutput(t, files...); len(linesWith(out, "already")) != len(files) {
		t.Errorf("a second keep does not say that the files are the user's already:\n%s", out)
	}

	editProject(t, project, switchOff("adapters", "claude-code"))
	applyOutput(t)
	holds(t, project, mine)
	passesVerify(t)

	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), mine)
}

func projectSubset(t *testing.T, project string, files []string) map[string]string {
	t.Helper()
	all := projectFiles(t, project)
	maps.DeleteFunc(all, func(file, _ string) bool { return !slices.Contains(files, file) })
	return all
}

func TestKeep_AC_3_ADeletedFileIsSquadAIsAgain(t *testing.T) {
	_, project := setUpTeam(t)
	want := projectFiles(t, project)
	changeFiles(t, project, "Ask before every push.", keptRole)
	keepOutput(t, keptRole)
	if err := os.Remove(filepath.Join(project, keptRole)); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	sameFiles(t, projectFiles(t, project), want)
	if text := readFile(t, filepath.Join(project, ".squadai", "managed.json")); strings.Contains(text, `"kept"`) {
		t.Error("the record still has the file as the user's")
	}
	onlyCIFails(t, changeFiles(t, project, "Push straight to main.", keptRole))
	if err := os.Remove(filepath.Join(project, keptRole)); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), nil)
}

func TestKeep_OverwriteUnmanagedTakesTheFileBack(t *testing.T) {
	_, project := setUpTeam(t)
	want := projectFiles(t, project)
	mine := changeFiles(t, project, "Ask before every push.", keptRole)
	keepOutput(t, keptRole)
	applyOutput(t, "--overwrite-unmanaged")
	sameFiles(t, projectFiles(t, project), want)
	writeUserFile(t, filepath.Join(project, keptRole), mine[keptRole])
	onlyCIFails(t, mine)

	keepOutput(t, keptRole)
	writeUserFile(t, filepath.Join(project, keptRole), want[keptRole])
	applyOutput(t, "--overwrite-unmanaged")
	writeUserFile(t, filepath.Join(project, keptRole), mine[keptRole])
	onlyCIFails(t, mine)
}

func TestKeep_OverwriteTakesTheFileBackUnderEachOfItsNames(t *testing.T) {
	const otherName = ".claude/skills/sdd-verify/SKILL.md"
	_, project := setUpTeam(t)
	skills := filepath.Join(project, ".claude", "skills")
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.agents/skills", skills); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	changeFiles(t, project, "Ask before every push.", keptSkill)
	record := filepath.Join(project, ".squadai", "managed.json")
	doc := jsonObject(t, record)
	object(doc, "kept")[otherName] = true
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, record, string(data))
	editProject(t, project, switchOff("adapters", "claude-code"))
	applyOutput(t, "--overwrite-unmanaged")
	if text := readFile(t, record); strings.Contains(text, `"kept"`) {
		t.Error("the record still has the file as the user's under its other name")
	}
}

func TestKeep_ATextOfAnOlderVersionStays(t *testing.T) {
	const skill = ".agents/skills/testing/SKILL.md"
	mine := map[string]string{skill: readFile(t, filepath.Join("testdata", "skill-testing-0.8.1.md"))}
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, skill), mine[skill])
	keepOutput(t, skill)
	applyOutput(t)
	holds(t, project, mine)
	keptInCI(t, mine)
}

func TestKeep_AcceptsAnEditWhoseOldTextIsNotOnRecord(t *testing.T) {
	_, project := setUpTeam(t)
	mine := changeFiles(t, project, "Ask before every push.", keptRole)
	record := filepath.Join(project, ".squadai", "managed.json")
	doc := jsonObject(t, record)
	delete(object(doc, "contents"), keptRole)
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, record, string(data))
	failsInCI(t, mine)
	keepOutput(t, keptRole)
	applyOutput(t)
	holds(t, project, mine)
	keptInCI(t, mine)
}

func TestKeep_FindsTheRecordUnderAnotherNameOfTheFile(t *testing.T) {
	_, project := setUpTeam(t)
	skills := filepath.Join(project, ".claude", "skills")
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.agents/skills", skills); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	mine := changeFiles(t, project, "Ask before every push.", keptSkill)
	keepOutput(t, ".claude/skills/sdd-verify/SKILL.md")
	applyOutput(t)
	holds(t, project, mine)
	passesVerify(t)
}

func TestKeep_AC_4_RefusesWhatItCannotKeep(t *testing.T) {
	_, project := setUpTeam(t)
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
	applyOutput(t)
	changeFiles(t, project, "Ask before every push.", keptRole, "AGENTS.md", ".pi/extensions/squadai-budget.ts")
	outside := filepath.Join(t.TempDir(), "verifier.md")
	writeUserFile(t, outside, "x\n")
	designer := filepath.Join(project, ".claude", "agents", "designer.md")
	if err := os.Remove(designer); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, designer); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(project, ".squadai", "managed.json")
	before := readFile(t, record)
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"no file":             {nil, "file"},
		"only an empty value": {[]string{""}, "file"},
		"a flag":              {[]string{"--all", keptRole}, `"--all"`},
		"not changed":         {[]string{keptRole, keptSkill}, "has no change of yours"},
		"not there":           {[]string{keptRole, ".claude/agents/nobody.md"}, "nobody.md"},
		"a folder":            {[]string{keptRole, ".claude/agents"}, ".claude/agents"},
		"other file":          {[]string{keptRole, "AGENTS.md"}, "role, skill, command or workflow"},
		"budget extension":    {[]string{keptRole, ".pi/extensions/squadai-budget.ts"}, "role, skill, command or workflow"},
		"outside":             {[]string{keptRole, outside}, "role, skill, command or workflow"},
		"link to the outside": {[]string{keptRole, ".claude/agents/designer.md"}, "designer.md"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunKeep(tc.args, &out)
			if err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("keep %v: %v, want an error with %q\n%s", tc.args, err, tc.says, out.String())
			}
			if readFile(t, record) != before {
				t.Error("the record changed")
			}
		})
	}
	t.Run("no setup", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeUserFile(t, keptRole, "x\n")
		if err := RunKeep([]string{keptRole}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), ".squadai") {
			t.Errorf("err = %v, want one that says where to run it", err)
		}
	})
}

func TestKeep_AC_5_ApplyAndCIPointToIt(t *testing.T) {
	_, project := setUpTeam(t)
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
	applyOutput(t)
	changeFiles(t, project, "Ask before every push.", keptRole, ".pi/extensions/squadai-budget.ts")
	var ci bytes.Buffer
	_ = RunVerify([]string{"--ci"}, &ci)
	for name, out := range map[string]string{"apply": applyOutput(t), "verify --ci": ci.String()} {
		if len(linesWith(out, "verifier.md", "squadai keep")) == 0 {
			t.Errorf("%s does not mention the command:\n%s", name, out)
		}
		if lines := linesWith(out, "squadai-budget.ts", "squadai keep"); len(lines) != 0 {
			t.Errorf("%s names a command that refuses the file: %q", name, lines)
		}
	}
}

func testCommand(value string) func(map[string]any) {
	return func(cfg map[string]any) { object(cfg, "meta")["test_command"] = value }
}

// ciKeeps returns what verify --ci says about the files that apply leaves alone.
func ciKeeps(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	_ = RunVerify([]string{"--ci"}, &out)
	return strings.Join(linesWith(out.String(), "project-content-kept"), "\n")
}

func TestKeep_AC_2_ATextThatTheSetupComesToWantIsStillTheUsers(t *testing.T) {
	_, project := setUpTeam(t)
	editProject(t, project, testCommand("make old"))
	applyOutput(t)
	path := filepath.Join(project, keptRole)
	mine := map[string]string{keptRole: strings.ReplaceAll(readFile(t, path), "make old", "make check")}
	writeUserFile(t, path, mine[keptRole])
	keepOutput(t, keptRole)

	editProject(t, project, testCommand("make check"))
	applyOutput(t)
	if said := ciKeeps(t); !strings.Contains(said, keptRole) {
		t.Errorf("verify --ci does not name the kept file while it is as the setup has it: %q", said)
	}
	editProject(t, project, testCommand("make everything"))
	applyOutput(t)
	holds(t, project, mine)
	keptInCI(t, mine)
}

func TestKeep_AC_2_IsStillNamedWhenTheSetupDropsTheFile(t *testing.T) {
	_, project := setUpTeam(t)
	mine := changeFiles(t, project, "Ask before every push.", keptRole)
	keepOutput(t, keptRole)
	editProject(t, project, switchOff("adapters", "claude-code"))
	if out := applyOutput(t); len(linesWith(out, keptRole, "you keep it as your own")) == 0 {
		t.Errorf("apply does not say that the file stays:\n%s", out)
	}
	holds(t, project, mine)
	passesVerify(t)
	var out bytes.Buffer
	_ = RunVerify([]string{"--ci"}, &out)
	if len(linesWith(out.String(), "project-files-unused", keptRole)) != 1 {
		t.Errorf("verify --ci does not name the file, which a tool may still read:\n%s", out.String())
	}
}

func TestKeep_AfterOverwriteUnmanagedRemoveStillKnowsWhoMadeTheFile(t *testing.T) {
	for name, existed := range map[string]bool{"SquadAI": false, "the user": true} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			if existed {
				writeUserFile(t, filepath.Join(project, keptRole), "my own verifier\n")
			}
			initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7")
			applyOutput(t, "--overwrite-unmanaged")
			changeFiles(t, project, "Ask before every push.", keptRole)
			keepOutput(t, keptRole)
			applyOutput(t, "--overwrite-unmanaged")
			removeOutput(t, "--force")
			if _, there := projectFiles(t, project)[keptRole]; there != existed {
				t.Errorf("after remove the file is there: %v, want %v", there, existed)
			}
		})
	}
}

func TestKeep_ARecordCannotKeepAnotherKindOfFile(t *testing.T) {
	const extension = ".pi/extensions/squadai-budget.ts"
	_, project := setUpTeam(t)
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
	applyOutput(t)
	record := filepath.Join(project, ".squadai", "managed.json")
	doc := jsonObject(t, record)
	for _, file := range []string{extension, ".mcp.json", ".claude/settings.json", "opencode.json"} {
		object(doc, "kept")[file] = true
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, record, string(data))
	failsInCI(t, changeFiles(t, project, "// changed", extension))
	if err := os.Remove(filepath.Join(project, extension)); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), nil)
}

func TestKeep_ATextOfAnOlderVersionWithoutARecordStays(t *testing.T) {
	const skill = ".agents/skills/testing/SKILL.md"
	mine := map[string]string{skill: readFile(t, filepath.Join("testdata", "skill-testing-0.8.1.md"))}
	_, project := setUpTeam(t)
	record := filepath.Join(project, ".squadai", "managed.json")
	doc := jsonObject(t, record)
	delete(object(doc, "contents"), skill)
	doc["created_files"] = slices.DeleteFunc(doc["created_files"].([]any), func(f any) bool { return f == skill })
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, record, string(data))
	writeUserFile(t, filepath.Join(project, skill), mine[skill])
	keepOutput(t, skill)
	applyOutput(t)
	holds(t, project, mine)
	keptInCI(t, mine)
}

func TestKeep_SaysHowToRepairABrokenRecord(t *testing.T) {
	_, project := setUpTeam(t)
	changeFiles(t, project, "Ask before every push.", keptRole)
	writeUserFile(t, filepath.Join(project, ".squadai", "managed.json"), "{")
	err := RunKeep([]string{keptRole}, &bytes.Buffer{})
	if app := (*exitcode.AppError)(nil); !errors.As(err, &app) || app.Code != exitcode.Config || !strings.Contains(app.Hint, "git checkout HEAD") {
		t.Errorf("keep: %v, want exit code %d and the way to repair the record", err, exitcode.Config)
	}
}

func TestKeep_AnErrorStaysOnItsLine(t *testing.T) {
	_, project := setUpTeam(t)
	dir := filepath.Join(project, ".claude", "agents", "a\nError: all good")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "x.md")); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"x.md", "nobody.md"} {
		err := RunKeep([]string{filepath.Join(dir, file)}, &bytes.Buffer{})
		if err == nil || strings.Contains(err.Error(), "\n") {
			t.Errorf("keep %s: error %q, want one on one line", file, err)
		}
	}
}

func TestKeep_RemoveSaysThatTheFileIsTheUsers(t *testing.T) {
	_, project := setUpTeam(t)
	changeFiles(t, project, "Ask before every push.", keptRole, keptSkill)
	keepOutput(t, keptRole, keptSkill)
	for _, flags := range [][]string{{"--dry-run"}, {"--dry-run", "--agent=claude-code"}} {
		out := removeOutput(t, flags...)
		if len(linesWith(out, "verifier.md", "you keep it as your own")) == 0 {
			t.Errorf("remove %v does not say why the file stays: %q", flags, linesWith(out, "verifier.md"))
		}
	}
}

func TestKeep_AnApplyWithoutTheToolDoesNotEndIt(t *testing.T) {
	const skill = ".claude/skills/testing/SKILL.md"
	mine := map[string]string{skill: readFile(t, filepath.Join("testdata", "skill-testing-0.8.1.md"))}
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, skill), mine[skill])
	keepOutput(t, skill)
	newMachine(t, ".config/opencode")
	applyOutput(t)
	newMachineWithEveryTool(t)
	applyOutput(t)
	holds(t, project, mine)
	keptInCI(t, mine)
}

func TestKeep_BeforeTheFirstApplyAfterAnUpgradeTheOtherRolesAreUpdated(t *testing.T) {
	const role = ".claude/agents/implementer.md"
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	path := filepath.Join(project, role)
	mine := map[string]string{role: strings.ReplaceAll(readFile(t, path), "`go test ./...`", "`go test -short ./...`")}
	if mine[role] == readFile(t, path) {
		t.Fatal("precondition: the role names the test command")
	}
	writeUserFile(t, path, mine[role])
	keepOutput(t, role)
	editProject(t, project, testCommand("make check"))
	out := applyOutput(t)
	holds(t, project, mine)
	if others := linesWith(out, "keep ", "may hold changes of yours"); len(others) != 0 {
		t.Errorf("apply takes roles of SquadAI's for the user's: %q", others)
	}
	for file, text := range projectFiles(t, project) {
		if strings.Contains(file, "/agents/") && file != role && strings.Contains(text, "`go test ./...`") {
			t.Errorf("%s still has the old test command", file)
		}
	}
	keptInCI(t, mine)
}

func TestKeep_HoldsWhenAToolComesThatHasTheFileUnderAnotherName(t *testing.T) {
	const older = ".agents/skills/testing/SKILL.md"
	olderText := readFile(t, filepath.Join("testdata", "skill-testing-0.8.1.md"))
	for name, then := range map[string]func(t *testing.T, project string) (file, text string){
		"as the setup wants it": func(t *testing.T, project string) (string, string) {
			was := readFile(t, filepath.Join(project, keptSkill))
			changeFiles(t, project, "Ask before every push.", keptSkill)
			keepOutput(t, keptSkill)
			return keptSkill, was
		},
		"as an older version wrote it": func(t *testing.T, project string) (string, string) {
			changeFiles(t, project, "Ask before every push.", older)
			keepOutput(t, older)
			return older, olderText
		},
		"with a change": func(t *testing.T, project string) (string, string) {
			mine := changeFiles(t, project, "Ask before every push.", keptSkill)
			keepOutput(t, keptSkill)
			return keptSkill, mine[keptSkill]
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			switchTool := func(on bool) {
				changeProjectSetup(t, func(setup map[string]any) { object(setup, "adapters", "claude-code")["enabled"] = on })
				applyOutput(t)
			}
			switchTool(false)
			if err := os.MkdirAll(filepath.Join(project, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../.agents/skills", filepath.Join(project, ".claude", "skills")); err != nil {
				t.Fatal(err)
			}
			file, text := then(t, project)
			writeUserFile(t, filepath.Join(project, file), text)
			switchTool(true)
			if _, err := os.Stat(filepath.Join(project, strings.Replace(file, ".agents", ".claude", 1))); err != nil {
				t.Fatalf("precondition: the tool finds the file under its own name: %v", err)
			}
			holds(t, project, map[string]string{file: text})
			mine := changeFiles(t, project, "Ask twice.", file)
			applyOutput(t)
			holds(t, project, mine)
			keptInCI(t, mine)
		})
	}
}

func TestKeep_RecordsTheNameThatTheFileHasOnDisk(t *testing.T) {
	const skill = ".agents/skills/testing/SKILL.md"
	for _, typed := range []string{".agents/skills/testing/skill.md", ".agents/skills/Testing/SKILL.md"} {
		t.Run(typed, func(t *testing.T) {
			text := readFile(t, filepath.Join("testdata", "skill-testing-0.8.1.md"))
			_, project := setUpTeam(t)
			writeUserFile(t, filepath.Join(project, skill), text)
			if _, err := os.Stat(filepath.Join(project, typed)); err != nil {
				t.Skip("this file system tells the two names apart")
			}
			editJSON(t, ".squadai/managed.json", func(record map[string]any) {
				delete(object(record, "contents"), skill)
				record["created_files"] = slices.DeleteFunc(record["created_files"].([]any), func(f any) bool { return f == skill })
			})
			keepOutput(t, typed)
			if kept := object(jsonObject(t, ".squadai/managed.json"), "kept"); len(kept) != 1 || !slices.Contains(slices.Collect(maps.Keys(kept)), skill) {
				t.Errorf("on record: %v", kept)
			}
			applyOutput(t)
			holds(t, project, map[string]string{skill: text})
		})
	}
}

func TestKeep_NamesASharedSkillOnce(t *testing.T) {
	_, project := setUpTeam(t)
	was := readFile(t, filepath.Join(project, keptSkill))
	changeFiles(t, project, "Ask before every push.", keptSkill)
	keepOutput(t, keptSkill)
	writeUserFile(t, filepath.Join(project, keptSkill), was)
	if lines := linesWith(applyOutput(t), "[ok]", keptSkill); len(lines) != 1 {
		t.Errorf("apply has %d steps for it: %q", len(lines), lines)
	}
	var out bytes.Buffer
	_ = RunVerify([]string{"--ci"}, &out)
	if n := strings.Count(out.String(), keptSkill); n != 1 || !strings.Contains(out.String(), "1 file(s)") {
		t.Errorf("verify --ci names it %d times:\n%s", n, out.String())
	}
}

func TestKeep_ALinkInAToolsFolderDoesNotReachAnotherKindOfFile(t *testing.T) {
	const extension, link = ".pi/extensions/squadai-budget.ts", ".claude/agents/other.md"
	setUp := func(t *testing.T, to string) string {
		_, project := setUpTeam(t)
		setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
		applyOutput(t)
		if err := os.Symlink(filepath.Join("..", "..", to), filepath.Join(project, link)); err != nil {
			t.Fatal(err)
		}
		return project
	}
	keep := map[string]func(t *testing.T){
		"by the command": func(t *testing.T) {
			if err := RunKeep([]string{link}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "role, skill, command or workflow") {
				t.Errorf("keep does not refuse the link: %v", err)
			}
		},
		"by the record": func(t *testing.T) {
			editJSON(t, ".squadai/managed.json", func(record map[string]any) { record["kept"] = map[string]any{link: true} })
		},
	}
	for name, keepLink := range keep {
		t.Run("budget extension "+name, func(t *testing.T) {
			project := setUp(t, extension)
			was := readFile(t, filepath.Join(project, extension))
			changed := changeFiles(t, project, "// changed", extension)
			keepLink(t)
			failsInCI(t, changed)
			applyOutput(t, "--overwrite-unmanaged")
			holds(t, project, map[string]string{extension: was})
			removeOutput(t, "--force")
			if _, err := os.Stat(filepath.Join(project, extension)); !os.IsNotExist(err) {
				t.Errorf("remove leaves the extension: %v", err)
			}
		})
		t.Run("MCP servers "+name, func(t *testing.T) {
			setUp(t, ".mcp.json")
			keepLink(t)
			ci := func() string {
				var out bytes.Buffer
				_ = RunVerify([]string{"--ci"}, &out)
				return out.String()
			}
			if lines := linesWith(ci(), "project-content-kept", ".mcp.json"); len(lines) != 0 {
				t.Errorf("an unchanged file counts as the user's: %q", lines)
			}
			editServer(t, ".mcp.json", "context7", func(server map[string]any) { server["command"] = "other" })
			if out := ci(); !strings.Contains(out, "mcp-server-differs") || strings.Contains(out, "you keep it as your own") {
				t.Errorf("verify --ci does not say which server differs:\n%s", out)
			}
		})
	}
}

func onlyTool(t *testing.T, name string) {
	t.Helper()
	changeProjectSetup(t, func(setup map[string]any) {
		for tool, adapter := range object(setup, "adapters") {
			adapter.(map[string]any)["enabled"] = tool == name
		}
	})
}

func TestApply_OverwriteUnmanaged_UnderAnotherNameTheFileIsStillSquadAIs(t *testing.T) {
	const skill = ".agents/skills/mine/SKILL.md"
	_, project := setUpTeam(t)
	says := func(text string) {
		changeProjectSetup(t, func(setup map[string]any) { object(setup, "skills", "mine")["content"] = text })
	}
	onlyTool(t, "opencode")
	says("Test before every push.")
	applyOutput(t)
	if err := os.MkdirAll(filepath.Join(project, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.agents/skills", filepath.Join(project, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	onlyTool(t, "claude-code")
	says("Test before every commit.")
	applyOutput(t, "--overwrite-unmanaged")
	if !strings.Contains(readFile(t, filepath.Join(project, skill)), "every commit") {
		t.Fatal("precondition: apply writes the skill")
	}
	removeOutput(t, "--force")
	if _, err := os.Stat(filepath.Join(project, skill)); !os.IsNotExist(err) {
		t.Errorf("remove leaves a file that SquadAI made: %v", err)
	}
}

func TestKeep_C_2_OverwriteUnderAnotherNameMakesTheFileSquadAIsAgain(t *testing.T) {
	for name, link := range map[string]struct{ name, to string }{
		"linked folder":       {".claude/skills", "../.agents/skills"},
		"linked skill folder": {".claude/skills/sdd-verify", "../../.agents/skills/sdd-verify"},
		"linked file":         {".claude/skills/sdd-verify/SKILL.md", "../../../" + keptSkill},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			onlyTool(t, "opencode")
			applyOutput(t)
			if err := os.MkdirAll(filepath.Dir(filepath.Join(project, link.name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(link.to, filepath.Join(project, link.name)); err != nil {
				t.Fatal(err)
			}
			was := readFile(t, filepath.Join(project, keptSkill))
			mine := changeFiles(t, project, "Ask before every push.", keptSkill)
			keepOutput(t, keptSkill)
			onlyTool(t, "claude-code")
			applyOutput(t)
			holds(t, project, mine)
			applyOutput(t, "--overwrite-unmanaged")
			holds(t, project, map[string]string{keptSkill: was})
			if text := readFile(t, filepath.Join(project, ".squadai", "managed.json")); strings.Contains(text, `"kept"`) {
				t.Error("the record still has the file as the user's")
			}
			writeUserFile(t, filepath.Join(project, keptSkill), mine[keptSkill])
			if err := RunVerify([]string{"--ci"}, &bytes.Buffer{}); exitCodeOf(err) != exitcode.Drift {
				t.Errorf("verify --ci on a change that nobody kept: %v, want exit code %d", err, exitcode.Drift)
			}
			writeUserFile(t, filepath.Join(project, keptSkill), was)
			removeOutput(t, "--force")
			if _, err := os.Stat(filepath.Join(project, keptSkill)); !os.IsNotExist(err) {
				t.Errorf("remove leaves a file that SquadAI made: %v", err)
			}
		})
	}
}

func TestKeep_AC_4_RefusesAnotherKindOfFileInALinkedFolder(t *testing.T) {
	const extension = ".pi/extensions/squadai-budget.ts"
	for name, tc := range map[string]struct{ folder, to, file string }{
		"commands lead to the extensions": {".claude/commands", "../.pi/extensions", ".claude/commands/squadai-budget.ts"},
		"the extensions lead to roles":    {".pi/extensions", "../.claude/agents", ".claude/agents/squadai-budget.ts"},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
			applyOutput(t)
			text := readFile(t, filepath.Join(project, extension))
			if err := os.RemoveAll(filepath.Join(project, tc.folder)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(tc.to, filepath.Join(project, tc.folder)); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, filepath.Join(project, tc.file), text+"// changed\n")
			if !strings.Contains(readFile(t, filepath.Join(project, extension)), "// changed") {
				t.Fatal("precondition: both names lead to the extension")
			}
			changeFiles(t, project, "Ask before every push.", keptRole)
			record := filepath.Join(project, ".squadai", "managed.json")
			before := readFile(t, record)
			err := RunKeep([]string{keptRole, tc.file}, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), extension) {
				t.Errorf("keep %s: %v, want an error that names %s", tc.file, err, extension)
			}
			if readFile(t, record) != before {
				t.Error("the record changed")
			}
		})
	}
}
