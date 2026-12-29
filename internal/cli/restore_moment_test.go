package cli

import (
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/backup"
)

const twoTools = "--agents=claude-code,opencode"

// contents is files without docs/memory, which no backup has.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	at := files(t, dir)
	maps.DeleteFunc(at, func(path, _ string) bool { return strings.Contains(path, filepath.Join("docs", "memory")) })
	return at
}

// exactly fails for each file that is not byte for byte as in want.
func exactly(t *testing.T, when string, got, want map[string]string) {
	t.Helper()
	all := maps.Clone(want)
	maps.Copy(all, got)
	for _, path := range slices.Sorted(maps.Keys(all)) {
		is, there := got[path]
		was, before := want[path]
		switch {
		case !before:
			t.Errorf("%s: %s should not be there", when, path)
		case !there:
			t.Errorf("%s: %s is missing", when, path)
		case is != was:
			t.Errorf("%s: %s differs\n--- got\n%.300s\n--- want\n%.300s", when, path, is, was)
		}
	}
}

// goesOn checks that SquadAI goes on from the state in project: apply gives applied,
// verify passes, and remove leaves only what is in clean.
func goesOn(t *testing.T, project string, applied, clean map[string]string) {
	t.Helper()
	applyProject(t)
	exactly(t, "after the next apply", contents(t, project), applied)
	output(t, RunVerify, "--ci")
	removeProject(t)
	exactly(t, "after remove", contents(t, project), clean)
}

func newProject(t *testing.T, configDirs ...string) (home, project string, clean map[string]string) {
	t.Helper()
	home, project = newMachine(t, append(configDirs, ".claude", ".config/opencode")...), t.TempDir()
	t.Chdir(project)
	writeUserFile(t, filepath.Join(project, "CLAUDE.md"), "# Mine\n")
	writeUserFile(t, filepath.Join(project, "src", "main.go"), "package main\n")
	return home, project, contents(t, project)
}

func TestRestore_AC_3_ACheckpointBringsTheProjectBack(t *testing.T) {
	_, project, clean := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=context7")
	output(t, RunBackupCreate)
	checkpoint, was := newestBackup(t), contents(t, project)

	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["name"] = "changed by hand" })
	initAndApply(t, "--force", "--methodology=sdd", twoTools, "--mcp=none")
	if maps.Equal(contents(t, project), was) {
		t.Fatal("precondition: another way of working changes the project")
	}
	out := restoreOutput(t, checkpoint)
	exactly(t, "after the restore", contents(t, project), was)
	if !strings.Contains(out, "What SquadAI changed in this project since then goes back too (later backups: 2).") {
		t.Errorf("restore does not say that it takes back later runs:\n%.400s", out)
	}
	if entries, err := os.ReadDir(filepath.Join(project, ".agents", "skills")); err == nil {
		for _, dir := range entries {
			if left, _ := os.ReadDir(filepath.Join(project, ".agents", "skills", dir.Name())); len(left) == 0 {
				t.Errorf("the empty skill folder %s stays", dir.Name())
			}
		}
	}
	goesOn(t, project, was, clean)
}

func TestRestore_AC_4_EveryBackupBringsItsMomentBack(t *testing.T) {
	for k := range 3 {
		t.Run([]string{"first", "second", "third"}[k], func(t *testing.T) {
			_, project, clean := newProject(t)
			var before, after []map[string]string
			var ids []string
			for i, change := range []func(){
				func() { output(t, RunInit, "--methodology=tdd", twoTools, "--mcp=none", "--json") },
				func() {
					editProject(t, project, func(cfg map[string]any) {
						object(cfg, "mcp")["srv"] = map[string]any{"type": "local", "command": []any{"npx", "x"}, "enabled": true}
					})
				},
				func() { output(t, RunInit, "--force", "--methodology=sdd", twoTools, "--mcp=none", "--json") },
			} {
				change()
				before = append(before, contents(t, project))
				applyProject(t)
				after = append(after, contents(t, project))
				if ids = append(ids, newestBackup(t)); i > 0 && maps.Equal(after[i], after[i-1]) {
					t.Fatal("precondition: each apply changes the project")
				}
			}
			restoreOutput(t, ids[k])
			exactly(t, "after the restore", contents(t, project), before[k])
			goesOn(t, project, after[k], clean)
		})
	}
}

func TestRestore_AC_5_KeepsTheUsersOwnFilesAndCanBeUndone(t *testing.T) {
	_, project, _ := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	first := newestBackup(t)
	initAndApply(t, "--force", "--methodology=sdd", twoTools, "--mcp=none")
	mine := map[string]string{"src/main.go": "package main\n// more\n", "notes.md": "new\n", ".claude/agents/mine.md": "my role\n", ".claude/commands/mine.md": "my command\n"}
	for path, body := range mine {
		writeUserFile(t, filepath.Join(project, filepath.FromSlash(path)), body)
	}
	writeUserFile(t, filepath.Join(project, "CLAUDE.md"), readFile(t, filepath.Join(project, "CLAUDE.md"))+"more\n")
	before := contents(t, project)

	undo := undoLine.FindStringSubmatch(restoreOutput(t, first))
	if undo == nil {
		t.Fatal("restore does not say how to undo it")
	}
	for path, body := range mine {
		if got := readFile(t, filepath.Join(project, filepath.FromSlash(path))); got != body {
			t.Errorf("%s = %q, want the user's", path, got)
		}
	}
	if got := readFile(t, filepath.Join(project, "CLAUDE.md")); got != "# Mine\n" {
		t.Errorf("precondition: the restore changes CLAUDE.md, got %q", got)
	}
	restoreOutput(t, undo[1])
	exactly(t, "after the undo", contents(t, project), before)
}

func TestRestore_C_2_TakesBackWhatInitMadeAfterARemove(t *testing.T) {
	_, project, _ := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	if err := os.Remove(filepath.Join(project, ".squadai", "skills", "testing.md")); err != nil {
		t.Fatal(err)
	}
	was := contents(t, project)
	removeProject(t)
	removed := newestBackup(t)
	initAndApply(t, "--methodology=sdd", twoTools, "--mcp=none", "--with-policy")
	restoreOutput(t, removed)
	exactly(t, "after the restore", contents(t, project), was)
}

func TestRestore_AC_3_TakesBackThePolicyThatInitAdded(t *testing.T) {
	_, project, clean := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	output(t, RunBackupCreate)
	checkpoint, was := newestBackup(t), contents(t, project)
	initAndApply(t, "--with-policy")
	restoreOutput(t, checkpoint)
	exactly(t, "after the restore", contents(t, project), was)
	goesOn(t, project, was, clean)
}

func TestInit_AC_3_LeavesNoBackupWhenItChangesNothing(t *testing.T) {
	home, project, _ := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	backups, was := backupsOf(t, home, project), contents(t, project)
	output(t, RunInit, "--methodology=tdd", twoTools, "--mcp=none")
	exactly(t, "after the second init", contents(t, project), was)
	if got := backupsOf(t, home, project); !slices.Equal(got, backups) {
		t.Errorf("an init that changes nothing left a backup: %v, want %v", got, backups)
	}
}

func TestRestore_C_2_TakesBackTheBudgetOfAProfile(t *testing.T) {
	_, project, _ := newProject(t)
	initAndApply(t, "--methodology=tdd", twoTools, "--mcp=none")
	output(t, RunBackupCreate)
	checkpoint, was := newestBackup(t), contents(t, project)
	applyProject(t, "--max-tokens=3000")
	if _, err := os.Stat(filepath.Join(project, ".squadai", ".applied-budget.json")); err != nil {
		t.Fatalf("precondition: a budget is on record: %v", err)
	}
	restoreOutput(t, checkpoint)
	exactly(t, "after the restore", contents(t, project), was)
}

// life is a project that SquadAI and its user change in turn. runs has the state before
// each run of SquadAI, and the backup that the run made, if any.
type life struct {
	t             *testing.T
	home, project string
	rnd           *rand.Rand
	runs          []run
}

type run struct {
	backup string
	before map[string]string
	after  map[string]string
}

func (l *life) state() map[string]string { return contents(l.t, l.project) }

func (l *life) ids() []string { return backupsOf(l.t, l.home, l.project) }

// squadai runs a command in the project and notes what it did.
func (l *life) squadai(do func()) {
	l.t.Helper()
	had, r := l.ids(), run{before: l.state()}
	do()
	r.after = l.state()
	if now := l.ids(); len(now) > len(had) {
		r.backup = now[0]
	}
	l.runs = append(l.runs, r)
}

// aFile returns one of the files that SquadAI wrote, or "".
func (l *life) aFile() string {
	var names []string
	for name := range l.state() {
		if strings.HasSuffix(name, ".md") && !strings.Contains(name, "/src/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[l.rnd.Intn(len(names))]
}

func (l *life) step() {
	t := l.t
	setup := filepath.Join(l.project, ".squadai", "project.json")
	_, err := os.Stat(setup)
	if err != nil || l.rnd.Intn(5) == 0 {
		flags := []string{"--json", twoTools, "--methodology=" + []string{"tdd", "sdd", "conventional"}[l.rnd.Intn(3)], "--mcp=" + []string{"none", "context7"}[l.rnd.Intn(2)]}
		if err == nil {
			flags = append(flags, "--force")
		}
		l.squadai(func() { output(t, RunInit, flags...) })
	}
	switch l.rnd.Intn(8) {
	case 0:
		if name := l.aFile(); name != "" {
			writeUserFile(t, name, readFile(t, name)+"\nmine "+string(rune('a'+l.rnd.Intn(26)))+"\n")
		}
	case 1:
		if name := l.aFile(); name != "" {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		}
	case 2:
		writeUserFile(t, filepath.Join(l.project, "src", string(rune('a'+l.rnd.Intn(3)))+".txt"), string(rune('a'+l.rnd.Intn(26))))
	case 3:
		editProject(t, l.project, func(cfg map[string]any) {
			object(cfg, "mcp")["srv"] = map[string]any{"type": "local", "command": []any{"npx", string(rune('a' + l.rnd.Intn(3)))}, "enabled": l.rnd.Intn(3) > 0}
		})
	case 4:
		l.squadai(func() { output(t, RunBackupCreate) })
	case 5:
		if l.rnd.Intn(2) == 0 {
			l.squadai(func() { removeProject(t) })
			return
		}
	}
	if l.rnd.Intn(4) > 0 {
		l.squadai(func() { applyProject(t) })
	}
}

// held returns the files that the backups from the one of run k on hold, and those that
// this one holds itself.
func (l *life) held(k int) (some, own map[string]bool) {
	all, err := backup.NewStore(filepath.Join(l.home, ".squadai", "backups")).List()
	if err != nil {
		l.t.Fatal(err)
	}
	some, own = map[string]bool{}, map[string]bool{}
	for i, r := range l.runs {
		for _, m := range all {
			if m.ID != r.backup || i < k {
				continue
			}
			for _, f := range m.AffectedFiles {
				some[f.Path] = true
				own[f.Path] = own[f.Path] || i == k
			}
		}
	}
	return some, own
}

func TestRestore_C_1_C_2_OfRandomLives(t *testing.T) {
	for seed := range int64(4) {
		l := &life{t: t, rnd: rand.New(rand.NewSource(seed))}
		l.home, l.project, _ = newProject(t)
		for range 9 {
			l.step()
		}
		for range 3 {
			l.checkRestore(seed)
			if t.Failed() {
				return
			}
		}
	}
}

// checkRestore restores a random backup, checks each file, and undoes it.
func (l *life) checkRestore(seed int64) {
	t := l.t
	var backups []int
	for i, r := range l.runs {
		if r.backup != "" {
			backups = append(backups, i)
		}
	}
	k := backups[l.rnd.Intn(len(backups))]
	some, own := l.held(k)
	now, runs := l.state(), l.runs
	var out string
	l.squadai(func() { out = restoreOutput(t, runs[k].backup) })
	got := l.state()

	all := maps.Clone(got)
	maps.Copy(all, now)
	for _, r := range runs[k:] {
		maps.Copy(all, r.before)
	}
	for _, path := range slices.Sorted(maps.Keys(all)) {
		if !some[path] {
			if got[path] != now[path] {
				t.Errorf("seed %d, run %d: no backup has %s, and the restore changed it", seed, k, path)
			}
			continue
		}
		// Until a run changed the file, only the user did, and either state is right.
		var right []string
		for i, r := range runs[k:] {
			right = append(right, r.before[path])
			if own[path] && i == 0 || r.before[path] != r.after[path] {
				break
			}
			if i == len(runs[k:])-1 {
				right = append(right, now[path])
			}
		}
		if !slices.Contains(right, got[path]) {
			t.Errorf("seed %d, run %d of %d: %s is not as it was\n--- got\n%.200s\n--- want\n%.200s", seed, k, len(runs), path, got[path], right[0])
		}
	}
	undo := undoLine.FindStringSubmatch(out)
	if undo == nil {
		t.Fatalf("no undo line:\n%s", out)
	}
	l.squadai(func() { restoreOutput(t, undo[1]) })
	exactly(t, "after the undo", l.state(), now)
}
