package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestApply_AC_6_NamesTheFilesOfTheUserThatItReplaces(t *testing.T) {
	_, project := setUpTeam(t)
	mine := map[string]string{
		filepath.Join(project, ".claude", "agents", "verifier.md"):            "my own verifier\n",
		filepath.Join(project, ".agents", "skills", "sdd-verify", "SKILL.md"): "my own skill\n",
		filepath.Join(project, ".claude", "agents", "implementer.md"):         "not text \xff\xfe\n",
	}
	for path, text := range mine {
		if readFile(t, path) == "" {
			t.Fatalf("precondition: SquadAI writes %s", path)
		}
		writeUserFile(t, path, text)
	}
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
	updated := filepath.Join(project, ".claude", "agents", "orchestrator.md")

	planned := applyOutput(t, "--overwrite-unmanaged", "--dry-run")
	if out := applyOutput(t, "--dry-run"); strings.Contains(out, "files of yours") {
		t.Errorf("without the flag nothing of the user's is replaced:\n%s", out)
	}
	done := applyOutput(t, "--overwrite-unmanaged")
	note := func(out string) string {
		_, after, found := strings.Cut(out, "files of yours")
		if !found {
			t.Fatalf("no note about the files that go:\n%s", out)
		}
		text, _, _ := strings.Cut(after, "\nNote:")
		return text
	}
	id := newestBackup(t)
	if !strings.Contains(note(done), "squadai restore "+id) {
		t.Errorf("the note must name the backup %s:\n%s", id, note(done))
	}
	for _, out := range []string{planned, done} {
		for path := range mine {
			if got := strings.Count(note(out), "\n  "+path); got != 1 {
				t.Errorf("%s is named %d times:\n%s", path, got, note(out))
			}
		}
		if strings.Contains(note(out), updated) {
			t.Errorf("%s is SquadAI's and only updated:\n%s", updated, note(out))
		}
	}
	if got := readFile(t, updated); !strings.Contains(got, "make check") {
		t.Fatalf("precondition: the role is updated:\n%s", got)
	}
	if out := applyOutput(t, "--overwrite-unmanaged"); strings.Contains(out, "files of yours") {
		t.Errorf("nothing of the user's is left to replace:\n%s", out)
	}
	restoreOutput(t, id)
	for path, want := range mine {
		if got := readFile(t, path); got != want {
			t.Errorf("%s = %q, want the user's", path, got)
		}
	}
}
