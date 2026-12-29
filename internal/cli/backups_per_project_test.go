package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/backup"
)

// backupsOf returns the ids of the backups of project, newest first.
func backupsOf(t *testing.T, home, project string) []string {
	t.Helper()
	all, err := backup.NewStore(filepath.Join(home, ".squadai", "backups")).List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range all {
		if m.Project == project {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// twoProjects makes a home with two projects and one backup in each, and leaves the
// test in the second.
func twoProjects(t *testing.T) (home, a, b string) {
	t.Helper()
	home, a, b = newMachine(t, ".claude"), t.TempDir(), t.TempDir()
	for _, dir := range []string{a, b} {
		t.Chdir(dir)
		initAndApply(t, "--methodology=conventional", "--agents=claude-code", "--mcp=none")
	}
	return home, a, b
}

func TestBackup_AC_1_TakesNoPathAsID(t *testing.T) {
	home, _, _ := twoProjects(t)
	outside, id := filepath.Join(home, "ext"), newestBackup(t)
	writeUserFile(t, filepath.Join(outside, "manifest.json"), `{"name":"my extension"}`)
	writeUserFile(t, filepath.Join(outside, "main.js"), "code")
	link(t, outside, filepath.Join(home, ".squadai", "backups", "linked"))
	before := tree(t, home)
	for _, bad := range []string{"../../ext", outside, "linked", ".", "..", "./" + id, id + "/", id + "/.", "x/../" + id, id + "/files"} {
		for name, run := range map[string]func([]string, *bytes.Buffer) error{
			"delete":  func(args []string, out *bytes.Buffer) error { return RunBackupDelete(args, out) },
			"restore": func(args []string, out *bytes.Buffer) error { return RunRestore(args, out) },
			"dry run": func(args []string, out *bytes.Buffer) error { return RunRestore(append(args, "--dry-run"), out) },
		} {
			var out bytes.Buffer
			if err := run([]string{bad}, &out); err == nil || !strings.Contains(err.Error(), "not found") {
				t.Errorf("%s %q: got %v, want not found\n%s", name, bad, err, out.String())
			}
		}
	}
	sameFiles(t, tree(t, home), before)
}

func TestBackupPrune_AC_2_LeavesOtherProjectsAlone(t *testing.T) {
	home, a, b := twoProjects(t)
	for range 3 {
		applyProject(t)
	}
	ofA, ofB := backupsOf(t, home, a), backupsOf(t, home, b)
	if len(ofA) != 1 || len(ofB) != 4 {
		t.Fatalf("precondition: %d backups of a and %d of b", len(ofA), len(ofB))
	}
	out := output(t, RunBackupPrune, "--keep=2")
	if got := backupsOf(t, home, a); len(got) != 1 {
		t.Errorf("prune in b deleted the backup of a:\n%s", out)
	}
	if got := backupsOf(t, home, b); strings.Join(got, " ") != strings.Join(ofB[:2], " ") {
		t.Errorf("b has %v, want its newest two of %v", got, ofB)
	}
	for _, want := range []string{"Pruned 2 backups (kept 2 most recent).", "Other backups stay. Of other folders: 1.\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("prune does not say %q:\n%s", want, out)
		}
	}

	t.Chdir(t.TempDir())
	out = output(t, RunBackupPrune, "--keep=1")
	if got := len(backupsOf(t, home, a)) + len(backupsOf(t, home, b)); got != 3 || !strings.Contains(out, "Other backups stay. Of other folders: 3.\n") {
		t.Errorf("prune in a folder without backups left %d of 3:\n%s", got, out)
	}
}

func TestBackupPrune_AC_2_KeepsWhatNamesNoProject(t *testing.T) {
	home, _, b := twoProjects(t)
	store := backup.NewStore(filepath.Join(home, ".squadai", "backups"))
	unknown, err := store.SnapshotFiles("", []string{filepath.Join(b, "CLAUDE.md")}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	applyProject(t)
	if out := output(t, RunBackupPrune, "--help"); !strings.Contains(out, "squadai backup delete <id>") {
		t.Errorf("the help does not say how to delete the others:\n%s", out)
	}
	out := output(t, RunBackupPrune, "--keep=1")
	if _, err := store.Get(unknown.ID); err != nil || !strings.Contains(out, "Other backups stay. Of other folders: 1. Without a known project: 1.\n") {
		t.Errorf("a backup without a project: %v\n%s", err, out)
	}
}

func TestBackupList_AC_2_NamesTheProjects(t *testing.T) {
	home, a, b := twoProjects(t)
	store := backup.NewStore(filepath.Join(home, ".squadai", "backups"))
	unknown, err := store.SnapshotFiles("", []string{filepath.Join(home, "x")}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	out := output(t, RunBackupList)
	for id, project := range map[string]string{backupsOf(t, home, a)[0]: a, backupsOf(t, home, b)[0]: "this project", unknown.ID: "unknown"} {
		found := false
		for _, line := range strings.Split(out, "\n") {
			found = found || strings.HasPrefix(line, "  "+id) && strings.HasSuffix(line, "  "+project)
		}
		if !found {
			t.Errorf("no line with %s and %q:\n%s", id, project, out)
		}
	}
	if !strings.Contains(out, "Backups (3, 1 of this project):") {
		t.Errorf("the list does not count those of this project:\n%s", out)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(output(t, RunBackupList, "--json")), &list); err != nil || len(list) != 3 {
		t.Errorf("--json: %v, %d backups", err, len(list))
	}
}

func TestRestore_AC_2_SaysFirstWhichOtherProjectItChanges(t *testing.T) {
	home, a, b := twoProjects(t)
	ofA, ofB := backupsOf(t, home, a)[0], backupsOf(t, home, b)[0]
	before := everyFile(t, b)
	for _, flags := range [][]string{{ofA, "--dry-run"}, {ofA}} {
		if out := output(t, RunRestore, flags...); !strings.HasPrefix(out, "This backup is of another project: "+a+"\n") {
			t.Errorf("restore %v does not say first that it changes %s:\n%s", flags, a, out)
		}
	}
	sameFiles(t, everyFile(t, b), before)
	if _, err := os.Stat(filepath.Join(a, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Errorf("the restore did not reach the other project: %v", err)
	}
	if out := restoreOutput(t, ofB); strings.Contains(out, "another project") {
		t.Errorf("a backup of this project is called one of another:\n%s", out)
	}
}
