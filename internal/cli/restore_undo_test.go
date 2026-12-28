package cli

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var undoLine = regexp.MustCompile(`(?m)^To undo: squadai restore (\S+)$`)

func restoreOutput(t *testing.T, id string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunRestore([]string{id}, &out); err != nil {
		t.Fatalf("RunRestore: %v\n%s", err, out.String())
	}
	return out.String()
}

func TestRestore_AC_1_CanBeUndone(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	notes, role, gone := filepath.Join(project, "AGENTS.md"), filepath.Join(project, ".claude", "agents", "verifier.md"), filepath.Join(project, ".mcp.json")
	writeUserFile(t, notes, "# Mine\n")
	writeUserFile(t, gone, `{"mcpServers":{"mine":{"command":"x"}}}`)
	initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7")
	first := newestBackup(t)

	writeUserFile(t, notes, readFile(t, notes)+"\nA day of work\n")
	writeUserFile(t, role, readFile(t, role)+"\nMy own step\n")
	if err := os.Chmod(role, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	before := everyFile(t, project)

	undo := undoLine.FindStringSubmatch(restoreOutput(t, first))
	if undo == nil {
		t.Fatal("restore does not say how to undo it")
	}
	if readFile(t, notes) != "# Mine\n" {
		t.Fatalf("precondition: the first restore brings back the old file, got %q", readFile(t, notes))
	}
	if _, err := os.Stat(role); !os.IsNotExist(err) {
		t.Fatalf("precondition: the first restore removes the role: %v", err)
	}

	restoreOutput(t, undo[1])
	sameFiles(t, everyFile(t, project), before)
	if readFile(t, notes) != before[notes] {
		t.Errorf("AGENTS.md = %q", readFile(t, notes))
	}
	wantMode(t, role, 0o600)
}

func TestRestore_AC_1_NamesTheUndoInJSONAndMakesNoneForADryRun(t *testing.T) {
	setUpTeam(t)
	first := newestBackup(t)
	var out bytes.Buffer
	if err := RunRestore([]string{first, "--dry-run"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := newestBackup(t); got != first {
		t.Errorf("a dry run made the backup %s", got)
	}
	out.Reset()
	if err := RunRestore([]string{first, "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	if got, want := parseJSON(t, out.String())["undo_id"], newestBackup(t); got != want || want == first {
		t.Errorf("undo_id = %v, want the new backup %s", got, want)
	}
}

func TestRestore_AC_2_ChangesNothingWithoutABackup(t *testing.T) {
	home, project := setUpTeam(t)
	first := newestBackup(t)
	before := everyFile(t, project)
	backups := filepath.Join(home, ".squadai", "backups")
	if err := os.Chmod(backups, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(backups, 0o700) })
	var out bytes.Buffer
	if err := RunRestore([]string{first}, &out); err == nil {
		t.Error("restore must fail when it cannot keep the current files")
	}
	sameFiles(t, everyFile(t, project), before)
}

func TestRestore_C_2_ThatFailsHalfwayNamesTheUndo(t *testing.T) {
	_, project := setUpTeam(t)
	first := newestBackup(t)
	dir := filepath.Join(project, ".cursor", "agents")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	var out bytes.Buffer
	err := RunRestore([]string{first}, &out)
	if err == nil {
		t.Fatal("precondition: a file cannot be removed")
	}
	if want := "squadai restore " + newestBackup(t); newestBackup(t) == first || !strings.Contains(err.Error(), want) {
		t.Errorf("the error does not say %q:\n%v", want, err)
	}
}

func TestRestore_AC_1_TheUndoBringsLinksBack(t *testing.T) {
	_, project := setUpTeam(t)
	first := newestBackup(t)
	notes, claude := filepath.Join(project, "AGENTS.md"), filepath.Join(project, "CLAUDE.md")
	writeUserFile(t, filepath.Join(project, "notes", "real.md"), "real\n")
	for path, to := range map[string]string{notes: "notes/real.md", claude: "notes/none.md"} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		link(t, to, path)
	}
	undo := undoLine.FindStringSubmatch(restoreOutput(t, first))
	if undo == nil {
		t.Fatal("restore does not say how to undo it")
	}
	if _, err := os.Lstat(notes); !os.IsNotExist(err) {
		t.Fatalf("precondition: the first restore takes the link: %v", err)
	}
	writeUserFile(t, filepath.Join(project, "notes", "real.md"), "real and newer\n")
	restoreOutput(t, undo[1])
	wantLink(t, notes, "notes/real.md")
	wantLink(t, claude, "notes/none.md")
	if got := readFile(t, notes); got != "real\n" {
		t.Errorf("the file behind the link = %q, want it as it was", got)
	}
	restoreOutput(t, newestBackup(t))
	if got := readFile(t, filepath.Join(project, "notes", "real.md")); got != "real and newer\n" {
		t.Errorf("the newer file behind the link is lost: %q", got)
	}
}

func TestRestore_AC_1_BringsBackTheFileBehindALink(t *testing.T) {
	for name, since := range map[string]func(t *testing.T, notes string){
		"link deleted":    func(t *testing.T, notes string) {},
		"a file in place": func(t *testing.T, notes string) { writeUserFile(t, notes, "mine now\n") },
		"another link": func(t *testing.T, notes string) {
			writeUserFile(t, filepath.Join(filepath.Dir(notes), "docs", "B.md"), "B\n")
			link(t, "docs/B.md", notes)
		},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			notes, behind := filepath.Join(project, "AGENTS.md"), filepath.Join(project, "docs", "A.md")
			writeUserFile(t, behind, "original\n")
			link(t, "docs/A.md", notes)
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
			if readFile(t, behind) == "original\n" {
				t.Fatal("precondition: apply writes through the link")
			}
			first := newestBackup(t)
			if err := os.Remove(notes); err != nil {
				t.Fatal(err)
			}
			since(t, notes)
			before := everyFile(t, project)

			out := restoreOutput(t, first)
			if !strings.Contains(out, "restored "+notes+", a link to docs/A.md\n") {
				t.Errorf("restore does not name the file behind the link:\n%s", out)
			}
			undo := undoLine.FindStringSubmatch(out)
			if undo == nil {
				t.Fatal("restore does not say how to undo it")
			}
			wantLink(t, notes, "docs/A.md")
			if got := readFile(t, behind); got != "original\n" {
				t.Errorf("the file behind the link = %q", got)
			}
			restoreOutput(t, undo[1])
			sameFiles(t, everyFile(t, project), before)
			if info, err := os.Lstat(notes); name == "a file in place" && (err != nil || !info.Mode().IsRegular()) {
				t.Errorf("the undo leaves a link where a file was: %v", err)
			}
		})
	}
}

// tree returns what is at each path below dir, without following links.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	at := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		at[path] = d.Type().String()
		if target, err := os.Readlink(path); err == nil {
			at[path] += target
		} else if d.Type().IsRegular() {
			at[path] += readFile(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestRestore_AC_1_OfALinkThatDoesNotLeadToItsFileAnyMore(t *testing.T) {
	remove := func(t *testing.T, path string) {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	const day = "a day of work\n"
	for name, tt := range map[string]struct {
		target  string
		missing bool // the link led to no file when the backup was made
		since   func(t *testing.T, notes, behind string)
		want    string // AGENTS.md after the restore
	}{
		"swapped": {target: "CLAUDE.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, behind)
			writeUserFile(t, notes, day)
			link(t, "AGENTS.md", behind)
		}},
		"folder deleted": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, filepath.Dir(behind))
			writeUserFile(t, notes, day)
		}},
		"folder deleted and no file in place": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, filepath.Dir(behind))
		}},
		"a folder in place of the file": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, behind)
			writeUserFile(t, filepath.Join(behind, "x"), "x")
			writeUserFile(t, notes, day)
		}},
		"a file in place of the folder": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, filepath.Dir(behind))
			writeUserFile(t, filepath.Dir(behind), "x")
			writeUserFile(t, notes, day)
		}},
		"the file links back": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			remove(t, behind)
			link(t, "../AGENTS.md", behind)
			writeUserFile(t, notes, day)
		}},
		"the folder is read-only": {target: "docs/A.md", want: "----------original\n", since: func(t *testing.T, notes, behind string) {
			writeUserFile(t, behind, "newer\n")
			writeUserFile(t, notes, day)
			if err := os.Chmod(filepath.Dir(behind), 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Dir(behind), 0o755) })
			if err := os.WriteFile(filepath.Join(filepath.Dir(behind), "y"), nil, 0o644); err == nil {
				t.Skip("this user may write anywhere")
			}
		}},
		"no file at the time": {target: "docs/A.md", missing: true, want: "L---------docs/A.md", since: func(t *testing.T, notes, behind string) {
			writeUserFile(t, notes, day)
		}},
		"no file at the time and a file in place of the folder": {target: "docs/A.md", missing: true, want: "L---------docs/A.md", since: func(t *testing.T, notes, behind string) {
			remove(t, filepath.Dir(behind))
			writeUserFile(t, filepath.Dir(behind), day)
			writeUserFile(t, notes, day)
		}},
		"no file at the time and the folder deleted": {target: "docs/A.md", missing: true, want: "L---------docs/A.md", since: func(t *testing.T, notes, behind string) {
			remove(t, filepath.Dir(behind))
			writeUserFile(t, notes, day)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			notes, behind := filepath.Join(project, "AGENTS.md"), filepath.Join(project, filepath.FromSlash(tt.target))
			writeUserFile(t, behind, "original\n")
			if tt.missing {
				remove(t, behind)
			}
			link(t, tt.target, notes)
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
			if readFile(t, behind) == "original\n" {
				t.Fatal("precondition: apply writes through the link")
			}
			first := newestBackup(t)
			remove(t, notes)
			tt.since(t, notes, behind)
			before := tree(t, project)

			var plan bytes.Buffer
			if err := RunRestore([]string{first, "--dry-run"}, &plan); err != nil {
				t.Fatal(err)
			}
			if want := "  restore " + notes + ", a link to " + tt.target + " in the backup\n"; !strings.Contains(plan.String(), want) {
				t.Errorf("the dry run lacks %q:\n%s", want, plan.String())
			}
			out := restoreOutput(t, first)
			undo := undoLine.FindStringSubmatch(out)
			if undo == nil {
				t.Fatal("restore does not say how to undo it")
			}
			if says := strings.Contains(out, "  removed  "+notes+"\n"); says != (tt.want == "") {
				t.Errorf("restore says that it removed AGENTS.md: %v\n%s", says, out)
			}
			if got := tree(t, project)[notes]; got != tt.want {
				t.Errorf("AGENTS.md is %q after the restore, want %q", got, tt.want)
			}
			if name == "swapped" && readFile(t, behind) != "original\n" {
				t.Error("CLAUDE.md does not lead to the original")
			}
			restoreOutput(t, undo[1])
			sameFiles(t, tree(t, project), before)
		})
	}
}

func TestRestore_AC_1_BringsBackLinksThatLeadThroughEachOther(t *testing.T) {
	for name, links := range map[string][][2]string{ // path and target
		"a chain":        {{"CLAUDE.md", "docs/A.md"}, {"AGENTS.md", "CLAUDE.md"}},
		"the other way":  {{"AGENTS.md", "docs/A.md"}, {"CLAUDE.md", "AGENTS.md"}},
		"to a real file": {{"AGENTS.md", "CLAUDE.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			for _, file := range []string{"AGENTS.md", "CLAUDE.md"} {
				writeUserFile(t, filepath.Join(project, file), "original\n")
			}
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
			first := newestBackup(t)
			writeUserFile(t, filepath.Join(project, "docs", "A.md"), "a day of work\n")
			for _, l := range links {
				if err := os.Remove(filepath.Join(project, l[0])); err != nil {
					t.Fatal(err)
				}
				link(t, l[1], filepath.Join(project, l[0]))
			}
			before := tree(t, project)
			undo := undoLine.FindStringSubmatch(restoreOutput(t, first))
			if undo == nil {
				t.Fatal("restore does not say how to undo it")
			}
			if at := tree(t, project)[filepath.Join(project, links[0][0])]; at != "----------original\n" {
				t.Fatalf("precondition: the restore replaces the links, got %q", at)
			}
			restoreOutput(t, undo[1])
			sameFiles(t, tree(t, project), before)
		})
	}
}

// files is tree without the folders: an undo leaves those that a restore made.
func files(t *testing.T, dir string) map[string]string {
	at := tree(t, dir)
	maps.DeleteFunc(at, func(_, what string) bool { return strings.HasPrefix(what, "d") })
	return at
}

func TestRestore_AC_1_HandlesLinksIntoAMissingFolder(t *testing.T) {
	remove := func(t *testing.T, paths ...string) {
		for _, path := range paths {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		notes, behind, link string // link is empty for a plain file
		change              func(t *testing.T, notes string)
	}{
		"the folder is gone": {"CLAUDE.md", ".claude/CLAUDE.md", ".claude/CLAUDE.md", func(t *testing.T, _ string) {
			remove(t, ".claude")
		}},
		"the folder of the shared notes is gone": {"AGENTS.md", ".claude/A.md", ".claude/A.md", func(t *testing.T, _ string) {
			remove(t, ".claude")
		}},
		"a link leads there now": {"AGENTS.md", "docs/A.md", "docs/A.md", func(t *testing.T, notes string) {
			remove(t, ".claude", notes)
			link(t, ".claude/mine.md", notes)
		}},
		"a link in the place of a file leads there now": {"AGENTS.md", "AGENTS.md", "", func(t *testing.T, notes string) {
			remove(t, ".claude", notes)
			link(t, ".claude/mine.md", notes)
		}},
		"a link leads through a file": {"AGENTS.md", "AGENTS.md", "", func(t *testing.T, notes string) {
			remove(t, notes)
			writeUserFile(t, "taken", "a day of work\n")
			link(t, "taken/mine.md", notes)
		}},
		"a link leads into one that stays missing": {"AGENTS.md", "AGENTS.md", "", func(t *testing.T, notes string) {
			remove(t, notes)
			link(t, "nowhere/mine.md", notes)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			writeUserFile(t, filepath.Join(project, filepath.FromSlash(c.behind)), "original\n")
			if c.link != "" {
				link(t, c.link, c.notes)
			}
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
			var out bytes.Buffer
			if err := RunBackupCreate(nil, &out); err != nil {
				t.Fatal(err)
			}
			whole := newestBackup(t)
			notes := filepath.Join(project, c.notes)
			was := tree(t, project)[notes] + readFile(t, notes)
			c.change(t, c.notes)
			changed := files(t, project)
			restoreOutput(t, whole)
			if is := tree(t, project)[notes] + readFile(t, notes); is != was {
				t.Errorf("one restore must bring back %q, got %q", was, is)
			}
			restoreOutput(t, newestBackup(t))
			sameFiles(t, files(t, project), changed)
		})
	}
}

func TestRestore_AC_1_KeepsAFileThatALinkIntoAMissingFolderHidFromTheBackup(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", everyTool, "--mcp=none")
	notes := filepath.Join(project, "AGENTS.md")
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	link(t, "notes/A.md", notes)
	var out bytes.Buffer
	if err := RunBackupCreate(nil, &out); err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(project, "notes", "A.md"), "a day of work\n")
	restoreOutput(t, newestBackup(t))
	if text := readFile(t, notes); text != "a day of work\n" {
		t.Errorf("AGENTS.md holds %q", text)
	}
}

func TestRestore_AC_1_OfABackupWithoutAProjectCanBeUndone(t *testing.T) {
	home, project := setUpTeam(t)
	first := newestBackup(t)
	makeOldBackup(t, filepath.Join(home, ".squadai", "backups", first, "manifest.json"), true)
	writeUserFile(t, filepath.Join(project, "AGENTS.md"), "A day of work\n")
	before := everyFile(t, project)
	undo := undoLine.FindStringSubmatch(restoreOutput(t, first))
	if undo == nil {
		t.Fatal("restore does not say how to undo it")
	}
	restoreOutput(t, undo[1])
	sameFiles(t, everyFile(t, project), before)
}

func TestRestore_AC_2_GoesOnPastWhatItCannotChange(t *testing.T) {
	_, project := setUpTeam(t)
	first := newestBackup(t)
	role := filepath.Join(project, ".claude", "agents", "verifier.md")
	if err := os.Remove(role); err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(role, "x"), "mine\n")
	var out bytes.Buffer
	err := RunRestore([]string{first, "--json"}, &out)
	if err == nil || !strings.Contains(err.Error(), role) {
		t.Errorf("restore must name the folder, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("the rest must be restored: %v", err)
	}
	if readFile(t, filepath.Join(role, "x")) != "mine\n" {
		t.Error("the user's folder changed")
	}
	if got := parseJSON(t, out.String()); got["undo_id"] != newestBackup(t) || got["status"] != "failed" || got["restored"] != nil {
		t.Errorf("C-2: the output of a restore that fails halfway is %v", got)
	}
}

func TestRestore_AC_2_GoesOnPastAFolderThatIsAFileNow(t *testing.T) {
	for _, existed := range []bool{false, true} {
		t.Run(fmt.Sprintf("file existed %v", existed), func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			cursor, notes := filepath.Join(project, ".cursor"), filepath.Join(project, "AGENTS.md")
			writeUserFile(t, notes, "original\n")
			if existed {
				writeUserFile(t, filepath.Join(cursor, "mcp.json"), `{"mcpServers":{"mine":{"command":"x"}}}`)
			}
			initAndApply(t, "--methodology=tdd", everyTool, "--mcp=context7")
			first := newestBackup(t)
			if err := os.RemoveAll(cursor); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, cursor, "a file of mine\n")
			err := RunRestore([]string{first}, &bytes.Buffer{})
			if (err != nil) != existed || existed && !strings.Contains(err.Error(), filepath.Join(cursor, "mcp.json")) {
				t.Errorf("err = %v, want one for the file that cannot come back = %v", err, existed)
			}
			if got := readFile(t, notes); got != "original\n" {
				t.Errorf("AGENTS.md = %q, want it restored", got)
			}
			if got := readFile(t, cursor); got != "a file of mine\n" {
				t.Errorf(".cursor = %q, want the user's", got)
			}
		})
	}
}

func TestRestore_AC_2_NamesTheFileThatItCannotSave(t *testing.T) {
	_, project := setUpTeam(t)
	first := newestBackup(t)
	role := filepath.Join(project, ".claude", "agents", "verifier.md")
	if err := os.Chmod(role, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(role, 0o600) })
	if err := RunRestore([]string{first}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), role) || !strings.Contains(err.Error(), "nothing was restored") {
		t.Errorf("restore must name the file and stop, got %v", err)
	}
	readFile(t, filepath.Join(project, "AGENTS.md"))
}

func TestRestore_C_4_FollowsNoLinkOutOfTheProject(t *testing.T) {
	home, project := setUpTeam(t)
	first := newestBackup(t)
	outside := filepath.Join(t.TempDir(), "private.txt")
	writeUserFile(t, outside, "private\n")
	notes := filepath.Join(project, "AGENTS.md")
	if err := os.Remove(notes); err != nil {
		t.Fatal(err)
	}
	link(t, outside, notes)
	if err := RunRestore([]string{first}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), notes) {
		t.Errorf("restore must name the link that leads out, got %v", err)
	}
	wantLink(t, notes, outside)
	if got := readFile(t, outside); got != "private\n" {
		t.Errorf("the file outside = %q", got)
	}
	undo := newestBackup(t)
	if undo == first {
		t.Fatal("precondition: the rest was backed up and restored")
	}
	for path, text := range everyFile(t, filepath.Join(home, ".squadai", "backups", undo)) {
		if strings.Contains(text, "private\n") {
			t.Errorf("the backup has the file outside, as %s", path)
		}
	}
}
