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
