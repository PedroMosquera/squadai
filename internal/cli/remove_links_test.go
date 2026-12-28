package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRemove_AC_5_KeepsTheLinksOfTheUserInTheSetup(t *testing.T) {
	_, project := setUpTeam(t)
	squadai := filepath.Join(project, ".squadai")
	writeUserFile(t, filepath.Join(project, "shared", "team.md"), "team\n")
	file, folder := filepath.Join(squadai, "templates", "mine.md"), filepath.Join(squadai, "extra")
	link(t, filepath.Join("..", "..", "shared", "team.md"), file)
	link(t, filepath.Join("..", "shared"), folder)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force", "--dry-run", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	planned := parseJSON(t, out.String())
	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatal(err)
	}
	wantLink(t, file, filepath.Join("..", "..", "shared", "team.md"))
	wantLink(t, folder, filepath.Join("..", "shared"))
	if got := readFile(t, file); got != "team\n" {
		t.Errorf("the file behind the link = %q", got)
	}
	for _, path := range []string{file, folder} {
		if !strings.Contains(out.String(), "kept:    "+path+" (") {
			t.Errorf("remove does not name %s:\n%s", path, out.String())
		}
		if !slices.Contains(planned["kept"].([]any), any(path)) {
			t.Errorf("the dry run does not name %s: %v", path, planned["kept"])
		}
	}
	for _, gone := range []string{"project.json", "managed.json", "skills", filepath.Join("templates", "team-standards.md")} {
		if _, err := os.Lstat(filepath.Join(squadai, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
		if gone != "skills" && !slices.Contains(planned["deleted"].([]any), any(filepath.Join(squadai, gone))) {
			t.Errorf("the dry run does not list %s as deleted", gone)
		}
	}
}

func TestRemove_AC_5_TakesALinkInThePlaceOfTheSetup(t *testing.T) {
	_, project := setUpTeam(t)
	squadai, shared := filepath.Join(project, ".squadai"), filepath.Join(project, "conf", "squadai.json")
	writeUserFile(t, shared, readFile(t, filepath.Join(squadai, "project.json")))
	if err := os.Remove(filepath.Join(squadai, "project.json")); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join("..", "conf", "squadai.json"), filepath.Join(squadai, "project.json"))
	want := readFile(t, shared)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(squadai); !os.IsNotExist(err) {
		t.Errorf(".squadai is still there: %v", err)
	}
	if got := readFile(t, shared); got != want {
		t.Errorf("the shared setup = %q", got)
	}
	if !strings.Contains(out.String(), filepath.Join(squadai, "project.json")+" led to it") || !strings.Contains(out.String(), "kept:    "+shared) {
		t.Errorf("remove must name the link and what it led to:\n%s", out.String())
	}
	restoreOutput(t, newestBackup(t))
	wantLink(t, filepath.Join(squadai, "project.json"), filepath.Join("..", "conf", "squadai.json"))
	passesVerify(t)
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatal(err)
	}
	initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
	passesVerify(t)
}

func TestRemove_AC_5_ADanglingLinkLedToNothingThatStays(t *testing.T) {
	_, project := setUpTeam(t)
	path := filepath.Join(project, ".squadai", "policy.json")
	link(t, "none.json", path)
	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "none.json") {
		t.Errorf("remove says that a file stays which does not exist:\n%s", out.String())
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("the link is still there: %v", err)
	}
}

func TestRemove_C_2_NamesTheBackupWhenTheSetupCannotGo(t *testing.T) {
	_, project := setUpTeam(t)
	templates := filepath.Join(project, ".squadai", "templates")
	if err := os.Chmod(templates, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(templates, 0o755) })
	err := RunRemove([]string{"--force"}, &bytes.Buffer{})
	if err == nil {
		t.Skip("this user may delete from a read-only folder")
	}
	if want := "squadai restore " + newestBackup(t); !strings.Contains(err.Error(), want) {
		t.Errorf("the error does not say %q: %v", want, err)
	}
}
