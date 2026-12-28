package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
)

func TestRemove_InTheHomeFolder_KeepsWhatIsNotOfTheProject(t *testing.T) {
	home := newMachineWithEveryTool(t)
	t.Chdir(home)
	own := map[string]string{
		"config.json":       `{"version":1,"mode":"personal"}`,
		"managed-home.json": `{"managed_files":{"/elsewhere/x.json":{"managed_keys":["mcp"]}}}`,
		"models.json":       `{"version":1}`,
		"updates/new":       "binary",
		"unknown.txt":       "mine",
		"backups/old/f":     "an older backup",
	}
	for name, body := range own {
		writeUserFile(t, filepath.Join(home, ".squadai", filepath.FromSlash(name)), body)
	}
	initAndApply(t, "--methodology=sdd", "--agents=claude-code", "--mcp=context7")
	settings := filepath.Join(home, ".squadai")
	setup := readFile(t, filepath.Join(settings, "project.json"))

	var planned, done removeResult
	for flag, into := range map[string]*removeResult{"--dry-run": &planned} {
		if err := json.Unmarshal([]byte(removeOutput(t, flag, "--json")), into); err != nil {
			t.Fatal(err)
		}
	}
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
		t.Fatal(err)
	}
	for _, r := range []removeResult{planned, done} {
		if slices.Contains(r.Deleted, settings) || !slices.Contains(r.Deleted, filepath.Join(settings, "project.json")) {
			t.Errorf("deleted = %v", r.Deleted)
		}
	}
	for name, body := range own {
		path := filepath.Join(settings, filepath.FromSlash(name))
		if got, err := os.ReadFile(path); err != nil || name != "managed-home.json" && string(got) != body {
			t.Errorf("%s holds %q (%v)", name, got, err)
		}
	}
	if !strings.Contains(readFile(t, filepath.Join(settings, "managed-home.json")), "/elsewhere/x.json") {
		t.Error("the record of another file is gone")
	}
	entries, err := os.ReadDir(settings)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if name := entry.Name(); !slices.Contains([]string{"config.json", "managed-home.json", "models.json", "updates", "unknown.txt", "backups", "state.json"}, name) {
			t.Errorf("%s of the project is still there", name)
		}
	}
	if err := RunRestore([]string{done.BackupID}, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(settings, "project.json")); got != setup {
		t.Errorf("project.json after a restore:\n%s", got)
	}
}

func TestRemove_InAHomeFolderWithALinkedSettingsFolder_FollowsNoLink(t *testing.T) {
	home := newMachineWithEveryTool(t)
	t.Chdir(home)
	initAndApply(t, "--methodology=conventional", "--agents=claude-code")
	settings, elsewhere := filepath.Join(home, ".squadai"), filepath.Join(t.TempDir(), "dotfiles")
	if err := os.Rename(settings, elsewhere); err != nil {
		t.Fatal(err)
	}
	link(t, elsewhere, settings)
	before := readFile(t, filepath.Join(elsewhere, "project.json"))
	out := removeOutput(t, "--force")
	if got := readFile(t, filepath.Join(home, ".squadai", "project.json")); got != before {
		t.Errorf("project.json holds\n%s", got)
	}
	if !strings.Contains(out, "kept:    "+filepath.Join(home, ".squadai")+" (") {
		t.Errorf("remove does not say that it leaves the folder:\n%s", out)
	}
}

func TestRemove_KeepsTheBackupsInTheProject(t *testing.T) {
	_, project := setUpTeam(t)
	backups := filepath.Join(project, ".squadai", "backups")
	editProject(t, project, func(cfg map[string]any) { cfg["paths"] = map[string]any{"backup_dir": backups} })
	writeUserFile(t, filepath.Join(os.Getenv("HOME"), ".squadai", "config.json"), `{"version":1,"mode":"personal","paths":{"backup_dir":"`+backups+`"}}`)
	older := filepath.Join(backups, "older", "file")
	writeUserFile(t, older, "from before")
	var done removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(backups, done.BackupID, "manifest.json")); err != nil {
		t.Errorf("the backup that remove made is gone: %v", err)
	}
	if got := readFile(t, older); got != "from before" {
		t.Errorf("the older backup holds %q", got)
	}
	if _, err := os.Stat(filepath.Join(project, ".squadai", "project.json")); !os.IsNotExist(err) {
		t.Errorf("project.json is still there (%v)", err)
	}
}

func TestRemove_AC_5_ItsBackupSurvivesInTheFolderItDeletes(t *testing.T) {
	for name, folder := range map[string]string{
		"below":                  "PROJECT/.squadai/backups",
		"itself":                 "PROJECT/.squadai",
		"relative":               ".squadai/backups",
		"deeper":                 ".squadai/a/b",
		"in the templates":       ".squadai/templates/backups",
		"in other letters":       "PROJECT/.SquadAI/backups",
		"through a link outside": "OUTSIDE/link/backups",
		"through a link deeper":  "OUTSIDE/deeper/backups",
	} {
		t.Run(name, func(t *testing.T) {
			home, project := setUpTeam(t)
			if _, err := os.Stat(filepath.Join(project, ".SquadAI")); err != nil && name == "in other letters" {
				t.Skip("this disk tells upper from lower case")
			}
			outside := t.TempDir()
			link(t, filepath.Join(project, ".squadai"), filepath.Join(outside, "link"))
			writeUserFile(t, filepath.Join(project, ".squadai", "templates", "more", "x"), "mine\n")
			link(t, filepath.Join(project, ".squadai", "templates", "more"), filepath.Join(outside, "deeper"))
			folder = strings.NewReplacer("PROJECT", project, "OUTSIDE", outside).Replace(folder)
			writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), `{"version":1,"paths":{"backup_dir":"`+folder+`"}}`)
			writeUserFile(t, filepath.Join(project, ".squadai", "templates", "team-standards.md"), "a day of work\n")
			before := files(t, project)
			var done removeResult
			if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(config.ProjectConfigPath(project)); !os.IsNotExist(err) {
				t.Fatalf("precondition: remove deletes the setup (%v)", err)
			}
			if err := RunRestore([]string{done.BackupID}, io.Discard); err != nil {
				t.Fatalf("the backup that remove made: %v", err)
			}
			after := files(t, project)
			for path, was := range before {
				if after[path] != was {
					t.Errorf("%s is not as it was", path)
				}
			}
		})
	}
}

func TestRemove_AC_5_NamesALinkThatLeadsToTheBackups(t *testing.T) {
	home, project := setUpTeam(t)
	links := map[string]string{"home": home, "global": filepath.Join(home, ".squadai")}
	for name, target := range links {
		link(t, target, filepath.Join(project, ".squadai", name))
	}
	var done removeResult
	if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
		t.Fatal(err)
	}
	for name, target := range links {
		path := filepath.Join(project, ".squadai", name)
		if got, err := os.Readlink(path); err != nil || got != target {
			t.Errorf("the link %s is gone: %q %v", path, got, err)
		}
		if !slices.Contains(done.Kept, path) {
			t.Errorf("kept lacks %s: %v", path, done.Kept)
		}
	}
}

func TestRemove_AC_5_KeepsALinkOnTheWayToItsBackup(t *testing.T) {
	for name, links := range map[string]map[string]string{
		"one link":                {"templates": "../tpl"},
		"a link to a link":        {"templates": "skills", "skills": "plugins", "plugins": "../tpl"},
		"through a link to setup": {"templates": "../.squadai/skills", "skills": "../tpl"},
		"up from behind a link":   {"templates": "skills/../tpl", "skills": "../x/y"},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := setUpTeam(t)
			setup, folder := filepath.Join(project, ".squadai"), ".squadai/templates/b"
			if name == "through a link to setup" {
				elsewhere := filepath.Join(t.TempDir(), "setup")
				link(t, setup, elsewhere)
				folder = elsewhere + "/templates/b"
			}
			if err := os.Rename(filepath.Join(setup, "templates"), filepath.Join(project, "tpl")); err != nil {
				t.Fatal(err)
			}
			for from, to := range links {
				if err := os.RemoveAll(filepath.Join(setup, from)); err != nil {
					t.Fatal(err)
				}
				link(t, to, filepath.Join(setup, from))
			}
			writeUserFile(t, filepath.Join(home, ".squadai", "config.json"), `{"version":1,"paths":{"backup_dir":"`+folder+`"}}`)
			if name == "up from behind a link" {
				if err := os.MkdirAll(filepath.Join(project, "x", "y"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(filepath.Join(project, "tpl"), filepath.Join(project, "x", "tpl")); err != nil {
					t.Fatal(err)
				}
			}
			mine := filepath.Join(setup, "mine.txt")
			writeUserFile(t, mine, "a day of work\n")
			var done removeResult
			if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(mine); !os.IsNotExist(err) {
				t.Fatalf("precondition: remove deletes the rest of the setup (%v)", err)
			}
			for from := range links {
				if !slices.Contains(done.Kept, filepath.Join(setup, from)) {
					t.Errorf("kept lacks %s: %v", from, done.Kept)
				}
			}
			if err := RunRestore([]string{done.BackupID}, io.Discard); err != nil {
				t.Fatalf("the backup that remove made: %v", err)
			}
			if got := readFile(t, mine); got != "a day of work\n" {
				t.Errorf("mine.txt holds %q", got)
			}
		})
	}
}

func TestRemove_AC_5_ALinkToTheBackupsDoesNotStopIt(t *testing.T) {
	for _, place := range []string{"in a project", "in the home folder"} {
		t.Run(place, func(t *testing.T) {
			home, project := setUpTeam(t)
			if place == "in the home folder" {
				home = newMachineWithEveryTool(t)
				project = home
				t.Chdir(home)
				if err := RunInit([]string{"--methodology=tdd"}, io.Discard); err != nil {
					t.Fatal(err)
				}
				if err := RunApply([]string{"--no-review"}, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			plugins := filepath.Join(project, ".squadai", "plugins")
			link(t, filepath.Join(home, ".squadai"), plugins)
			link(t, home, filepath.Join(project, ".squadai", "own"))
			var done removeResult
			if err := json.Unmarshal([]byte(removeOutput(t, "--force", "--json")), &done); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(plugins); !os.IsNotExist(err) {
				t.Errorf("the link of the setup is still there (%v)", err)
			}
			if err := RunRestore([]string{done.BackupID}, io.Discard); err != nil {
				t.Error(err)
			}
		})
	}
}

// The system decides: a path leads through an entry when it is gone once the entry is
// moved away.
func TestLeadsThrough_AC_5_SaysWhatTheSystemDoes(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	through, not := 0, 0
	for range 300 {
		root := t.TempDir()
		var entries []string
		for _, name := range []string{"a", "b", "a/c", "b/d", "a/c/e"} {
			if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
				t.Fatal(err)
			}
			entries = append(entries, filepath.Join(root, name))
		}
		words := []string{"a", "b", "c", "d", "e", "l0", "l1", "l2", "l3", "..", "..", "."}
		for i := range 6 {
			names := make([]string, 1+rnd.IntN(4))
			for j := range names {
				names[j] = words[rnd.IntN(len(words))]
			}
			target := strings.Join(names, "/")
			if rnd.IntN(4) == 0 {
				target = root + "/" + target
			}
			at := filepath.Join(entries[rnd.IntN(len(entries))], fmt.Sprintf("l%d", i%4))
			if rnd.IntN(2) == 0 {
				at = filepath.Join(root, filepath.Base(at))
			}
			if err := os.Symlink(target, at); err == nil {
				entries = append(entries, at)
			}
		}
		for _, start := range entries {
			path := filepath.Join(start, words[rnd.IntN(9)])
			if _, err := os.Stat(path); err != nil {
				continue
			}
			for _, entry := range entries {
				got := leadsThrough(path, entry)
				if err := os.Rename(entry, entry+".away"); err != nil {
					t.Fatal(err)
				}
				_, err := os.Stat(path)
				if err := os.Rename(entry+".away", entry); err != nil {
					t.Fatal(err)
				}
				if want := err != nil; got != want {
					t.Errorf("%s leads through %s: %v, want %v, with %v", path, entry, got, want, files(t, root))
				}
				if err != nil {
					through++
				} else {
					not++
				}
			}
		}
		if t.Failed() {
			break
		}
	}
	if through < 200 || not < 200 {
		t.Errorf("too few cases of each kind: %d and %d", through, not)
	}
}
