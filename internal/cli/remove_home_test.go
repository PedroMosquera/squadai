package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
