package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRunInit_AC_8_ForceKeepsACopyOfWhatItReplaces(t *testing.T) {
	_, project := setUpTeam(t)
	setup, standards := filepath.Join(project, ".squadai", "project.json"), filepath.Join(project, ".squadai", "templates", "team-standards.md")
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["name"] = "my own name" })
	writeUserFile(t, standards, "Our standards\n")
	mine := map[string]string{setup: readFile(t, setup), standards: "Our standards\n"}

	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=tdd", "--force"}, &out); err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`(?m)squadai restore (\S+)$`).FindStringSubmatch(out.String())
	if id == nil {
		t.Fatalf("init --force does not name a backup:\n%s", out.String())
	}
	if readFile(t, setup) == mine[setup] || readFile(t, standards) == mine[standards] {
		t.Fatal("precondition: init --force replaces both files")
	}
	restoreOutput(t, id[1])
	for path, want := range mine {
		if got := readFile(t, path); got != want {
			t.Errorf("%s = %q, want the user's", path, got)
		}
	}
}

func TestRunInit_AC_8_MakesNoBackupWithoutNeed(t *testing.T) {
	setUpTeam(t)
	var out bytes.Buffer
	for i, args := range [][]string{{"--methodology=tdd", "--force"}, {"--methodology=tdd", "--force"}, {"--methodology=tdd"}, {"--merge"}} {
		before := newestBackup(t)
		out.Reset()
		if err := RunInit(append(args, "--json"), &out); err != nil {
			t.Fatal(err)
		}
		id, _ := parseJSON(t, out.String())["backup_id"].(string)
		if made := newestBackup(t) != before; made != (i == 0) || made != (id != "") {
			t.Errorf("%d %v: backup made: %v, backup_id %q", i, args, made, id)
		}
	}
	project := t.TempDir()
	t.Chdir(project)
	out.Reset()
	if err := RunInit([]string{"--methodology=tdd", "--force"}, &out); err != nil || strings.Contains(out.String(), "squadai restore") {
		t.Errorf("a new project has nothing to back up: %v\n%s", err, out.String())
	}
}

func TestRunInit_AC_8_ForceNeedsNoBackupFolderInANewProject(t *testing.T) {
	home := newMachineWithEveryTool(t)
	writeUserFile(t, filepath.Join(home, ".squadai", "backups"), "no folder\n")
	project := t.TempDir()
	t.Chdir(project)
	if err := RunInit([]string{"--methodology=tdd", "--force"}, &bytes.Buffer{}); err != nil {
		t.Errorf("there is nothing to back up: %v", err)
	}
	readFile(t, filepath.Join(project, ".squadai", "project.json"))
	if err := RunInit([]string{"--methodology=sdd", "--force"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("a setup that cannot be backed up must stay, got %v", err)
	}
}

func TestRunInit_AC_8_AddsFilesWhenTheHomeCannotBeWritten(t *testing.T) {
	home, project, _ := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	backups := filepath.Join(home, ".squadai", "backups")
	if err := os.Chmod(backups, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(backups, 0o755) })
	if os.WriteFile(filepath.Join(backups, "x"), nil, 0o600) == nil {
		t.Skip("this user can write everywhere")
	}
	output(t, RunInit, "--with-policy")
	if _, err := os.Stat(filepath.Join(project, ".squadai", "policy.json")); err != nil {
		t.Errorf("init only adds a file here: %v", err)
	}
}

func TestRunInit_AC_8_ForceGoesOnPastAFolderInThePlaceOfAFile(t *testing.T) {
	_, project := setUpTeam(t)
	skill := filepath.Join(project, ".squadai", "skills", "testing.md")
	if err := os.Remove(skill); err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(skill, "mine.md"), "mine\n")
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=tdd", "--force"}, &out); err != nil || !strings.Contains(out.String(), "error   .squadai/skills/testing.md") {
		t.Errorf("want the folder named and the rest written: %v\n%s", err, out.String())
	}
	if readFile(t, filepath.Join(skill, "mine.md")) != "mine\n" {
		t.Error("the user's file changed")
	}
}

func TestRunInit_AC_8_NamesTheBackupWhenItFailsHalfway(t *testing.T) {
	_, project := setUpTeam(t)
	link(t, filepath.Join(t.TempDir(), "policy.json"), filepath.Join(project, ".squadai", "policy.json"))
	setup := filepath.Join(project, ".squadai", "project.json")
	mine := readFile(t, setup)
	err := RunInit([]string{"--methodology=tdd", "--force", "--with-policy"}, &bytes.Buffer{})
	if err == nil || readFile(t, setup) == mine {
		t.Fatalf("precondition: init replaces the setup and then fails, got %v", err)
	}
	id := regexp.MustCompile(`squadai restore ([^\s)]+)`).FindStringSubmatch(err.Error())
	if id == nil {
		t.Fatalf("the error names no backup: %v", err)
	}
	restoreOutput(t, id[1])
	if readFile(t, setup) != mine {
		t.Error("the backup does not have the setup")
	}
}

func TestRunInit_AC_8_ForceBacksUpEveryFileThatItWrites(t *testing.T) {
	_, project := setUpTeam(t)
	written := func() string {
		var out bytes.Buffer
		if err := RunInit([]string{"--force"}, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	mine := map[string]string{}
	for line := range strings.Lines(written()) {
		if file, ok := strings.CutPrefix(strings.TrimSpace(line), "overwritten "); ok {
			mine[filepath.Join(project, file)] = "mine\n"
		}
	}
	if len(mine) < 6 {
		t.Fatalf("precondition: init --force writes the templates and skills, got %v", mine)
	}
	mine[filepath.Join(project, ".squadai", "project.json")] = `{"version":1}`
	for path, text := range mine {
		writeUserFile(t, path, text)
	}
	written()
	if err := RunRestore([]string{newestBackup(t)}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for path, want := range mine {
		if got := readFile(t, path); got != want {
			t.Errorf("%s was not in the backup, it holds %.40q", path, got)
		}
	}
}
