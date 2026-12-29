package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/config"
)

const userAdds = "\n[mcp_servers.mine]\ncommand = \"my-command\"\n\n[projects.\"/work\"]\ntrust_level = \"trusted\"\n"

// shared is a home with Codex and two projects that use it.
type shared struct {
	t                  *testing.T
	home, a, b, config string
}

func newShared(t *testing.T) *shared {
	t.Helper()
	home := newMachine(t, ".codex")
	return &shared{t: t, home: home, a: t.TempDir(), b: t.TempDir(), config: filepath.Join(home, ".codex", "config.toml")}
}

// apply sets a project up with context7 and one server of its own. It returns "" when
// there was nothing to do.
func (s *shared) apply(project, server string) (backupID string) {
	s.t.Helper()
	s.t.Chdir(project)
	if _, err := os.Stat(filepath.Join(project, ".squadai", "project.json")); err != nil {
		output(s.t, RunInit, "--json", "--methodology=conventional", "--agents=codex", "--mcp=context7")
	}
	editProject(s.t, project, func(cfg map[string]any) {
		for name := range object(cfg, "mcp") {
			if strings.HasPrefix(name, "srv") {
				delete(object(cfg, "mcp"), name)
			}
		}
		if server != "" {
			name, arg, _ := strings.Cut(server, " ")
			object(cfg, "mcp")[name] = map[string]any{"type": "local", "command": []any{"npx", arg}, "enabled": true}
		}
	})
	had := backupsOf(s.t, s.home, project)
	applyProject(s.t)
	if now := backupsOf(s.t, s.home, project); len(now) > len(had) {
		return now[0]
	}
	return ""
}

func (s *shared) add(text string) {
	s.t.Helper()
	writeUserFile(s.t, s.config, readFile(s.t, s.config)+text)
}

// files reads the files that all projects share.
func (s *shared) files() map[string]string {
	at := files(s.t, s.home)
	maps.DeleteFunc(at, func(path, _ string) bool {
		return path != s.config && filepath.Base(path) != "codex-servers.json" && filepath.Base(path) != "managed-home.json"
	})
	return at
}

func (s *shared) read() (doc, servers map[string]any) {
	s.t.Helper()
	text := readFile(s.t, s.config)
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		s.t.Fatalf("Codex cannot read its config: %v\n%s", err, text)
	}
	if text == "" {
		return nil, nil // Codex starts without a config
	}
	if _, err := codexconfig.Check(s.config, s.a); err != nil {
		s.t.Errorf("Codex does not start: %v\n%s", err, text)
	}
	servers, _ = doc["mcp_servers"].(map[string]any)
	return doc, servers
}

func (s *shared) wantServers(has []string, hasNot ...string) {
	s.t.Helper()
	_, servers := s.read()
	for _, name := range has {
		if servers[name] == nil {
			s.t.Errorf("the %s server is gone:\n%s", name, readFile(s.t, s.config))
		}
	}
	for _, name := range hasNot {
		if servers[name] != nil {
			s.t.Errorf("the %s server is still there:\n%s", name, readFile(s.t, s.config))
		}
	}
}

// wantRecord checks that SquadAI knows only projects as those that need servers in Codex.
func (s *shared) wantRecord(projects ...string) {
	s.t.Helper()
	for _, project := range []string{s.a, s.b} {
		if got, want := codexconfig.Asks(s.config, project), slices.Contains(projects, project); got != want {
			s.t.Errorf("%s has servers on record: %v, want %v", project, got, want)
		}
	}
}

// changeManifest changes the files that the manifest of a backup names.
func (s *shared) changeManifest(id string, change func(m *backup.Manifest)) {
	s.t.Helper()
	path := filepath.Join(s.home, ".squadai", "backups", id, "manifest.json")
	var m backup.Manifest
	if err := json.Unmarshal([]byte(readFile(s.t, path)), &m); err != nil {
		s.t.Fatal(err)
	}
	change(&m)
	data, err := json.Marshal(m)
	if err != nil {
		s.t.Fatal(err)
	}
	writeUserFile(s.t, path, string(data))
}

func (s *shared) undo(out string) {
	s.t.Helper()
	undo := undoLine.FindStringSubmatch(out)
	if undo == nil {
		s.t.Fatalf("restore does not say how to undo it:\n%s", out)
	}
	restoreOutput(s.t, undo[1])
}

func TestRestore_AC_6_TakesOnlyTheProjectsServersOutOfCodex(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"one\"\n")
	first := s.apply(s.a, "srva x")
	s.apply(s.b, "srvb x")
	s.add(userAdds)
	writeUserFile(t, s.config, strings.Replace(readFile(t, s.config), `"one"`, `"two"`, 1))
	before := s.files()

	t.Chdir(s.a)
	if plan := output(t, RunRestore, first, "--dry-run"); !strings.Contains(plan, "  change  "+s.config+", only what is of this project\n") {
		t.Errorf("the dry run does not say what happens to the config:\n%s", plan)
	}
	out := restoreOutput(t, first)
	doc, _ := s.read()
	s.wantServers([]string{"srvb", "context7", "mine"}, "srva")
	if doc["model"] != "two" || !reflect.DeepEqual(doc["projects"], map[string]any{"/work": map[string]any{"trust_level": "trusted"}}) {
		t.Errorf("the settings of the user changed:\n%s", readFile(t, s.config))
	}
	note := "Only the servers of this project went back, the rest stays as it was. The whole file at the time of the backup is in "
	_, copied, found := strings.Cut(out, note)
	if copied, _, _ = strings.Cut(copied, ".\n"); !found || readFile(t, copied) != "model = \"one\"\n" {
		t.Errorf("restore does not name the copy of the config:\n%s", out)
	}
	s.wantRecord(s.b)
	t.Chdir(s.b)
	output(t, RunVerify)
	t.Chdir(s.a)
	s.undo(out)
	exactly(t, "after the undo", s.files(), before)
}

func TestRestore_AC_6_KeepsServersThatAnotherProjectNeedsToo(t *testing.T) {
	s := newShared(t)
	first := s.apply(s.a, "")
	config := readFile(t, s.config)
	s.apply(s.b, "")
	if readFile(t, s.config) != config {
		t.Fatal("precondition: the second project needs nothing else in the config")
	}
	t.Chdir(s.a)
	restoreOutput(t, first)
	s.wantServers([]string{"context7"})
	t.Chdir(s.b)
	output(t, RunVerify)
	removeProject(t)
	if _, err := os.Stat(s.config); !os.IsNotExist(err) {
		t.Errorf("no project needs the config any more: %v\n%s", err, readFile(t, s.config))
	}
}

func TestRestore_AC_6_KeepsWhatTheUserAddedBetweenTwoRuns(t *testing.T) {
	s := newShared(t)
	first := s.apply(s.a, "")
	s.add(userAdds)
	s.apply(s.a, "srva x")
	restoreOutput(t, first)
	s.wantServers([]string{"mine"}, "srva", "context7")
}

func TestRestore_AC_6_GivesTheServersOfThatTimeBack(t *testing.T) {
	s := newShared(t)
	s.apply(s.a, "srva one")
	second := s.apply(s.a, "srva two")
	s.apply(s.b, "srvb x")
	s.add(userAdds)
	t.Chdir(s.a)
	removeProject(t)
	s.wantServers([]string{"srvb", "mine", "context7"}, "srva")
	restoreOutput(t, second)
	s.wantServers([]string{"srvb", "mine", "context7", "srva"})
	if _, servers := s.read(); !reflect.DeepEqual(servers["srva"].(map[string]any)["args"], []any{"one"}) {
		t.Errorf("srva = %v, want the one of that time", servers["srva"])
	}
}

func TestRestore_AC_6_OfARemoveKnowsThatTheProjectNeedsItsServers(t *testing.T) {
	s := newShared(t)
	s.apply(s.b, "")
	s.apply(s.a, "")
	removeProject(t)
	restoreOutput(t, newestBackup(t))
	t.Chdir(s.b)
	removeProject(t)
	s.wantServers([]string{"context7"})
}

func TestRestore_AC_7_GivesTheConfigBackByteForByte(t *testing.T) {
	for name, text := range map[string]string{
		"no config":       "",
		"no last newline": "model = \"x\"",
		"blank lines":     "model = \"x\"\n\n\n",
		"windows":         "model = \"x\"\r\n\r\n[tui]\r\ntheme = \"y\"\r\n",
		"own server":      "# mine\n[mcp_servers.mine]\ncommand = \"x\" # here\n",
	} {
		t.Run(name, func(t *testing.T) {
			s := newShared(t)
			if text != "" {
				writeUserFile(t, s.config, text)
			}
			before := s.files()
			first := s.apply(s.a, "srva x")
			second := s.apply(s.a, "srva y")
			applied := s.files()
			if out := restoreOutput(t, second); strings.Contains(out, "Note:") {
				t.Errorf("nobody else changed the config:\n%s", out)
			}
			restoreOutput(t, first)
			exactly(t, "after the restore", s.files(), before)
			s.apply(s.a, "srva y")
			exactly(t, "after the next apply", s.files(), applied)
		})
	}
}

func TestRestore_AC_7_OfACheckpoint(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"x\"")
	s.apply(s.a, "srva x")
	output(t, RunBackupCreate)
	checkpoint, was := newestBackup(t), s.files()
	s.apply(s.a, "srva y")
	removeProject(t)
	if out := restoreOutput(t, checkpoint); strings.Contains(out, "Note:") {
		t.Errorf("nobody else changed the config:\n%s", out)
	}
	exactly(t, "after the restore", s.files(), was)
}

func TestRestore_AC_7_AfterCodexWasSwitchedOff(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"x\"")
	s.apply(s.a, "srva x")
	second, was := s.apply(s.a, "srva y"), s.files()
	restoreOutput(t, second)
	applied := s.files()
	s.apply(s.a, "srva y")
	exactly(t, "precondition", s.files(), was)
	output(t, RunRemove, "--force", "--agent=codex")
	if out := restoreOutput(t, second); strings.Contains(out, "Note:") {
		t.Errorf("nobody else changed the config:\n%s", out)
	}
	exactly(t, "after the restore", s.files(), applied)
}

func TestRestore_AC_6_WithoutANoteOfWhatARunLeft(t *testing.T) {
	s := newShared(t)
	first := s.apply(s.a, "")
	s.changeManifest(first, func(m *backup.Manifest) {
		for i := range m.AffectedFiles {
			m.AffectedFiles[i].Left = ""
		}
	})
	s.add(userAdds)
	s.apply(s.a, "srva x")
	restoreOutput(t, first)
	s.wantServers([]string{"mine"}, "srva", "context7")
}

func TestRestore_AC_7_TakesTheFileAwayOnlyIfItWasNotThere(t *testing.T) {
	for name, before := range map[string]bool{"no config": false, "empty config": true} {
		t.Run(name, func(t *testing.T) {
			s := newShared(t)
			if before {
				writeUserFile(t, s.config, "")
			}
			first := s.apply(s.a, "")
			s.add("\n\n")
			restoreOutput(t, first)
			if _, err := os.Stat(s.config); before != (err == nil) {
				t.Errorf("the config is there: %v, want %v", err == nil, before)
			}
			if text := readFile(t, s.config); strings.TrimSpace(text) != "" {
				t.Errorf("the config is %q", text)
			}
		})
	}
}

func TestRestore_AC_6_WithoutARecordOfWhoseServersAreThere(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"x\"\n")
	first := s.apply(s.a, "")
	s.add(userAdds)
	if err := os.Remove(filepath.Join(s.home, ".squadai", "codex-servers.json")); err != nil {
		t.Fatal(err)
	}
	before := s.files()
	out := restoreOutput(t, first)
	if got := readFile(t, s.config); got != "model = \"x\"\n" || !strings.Contains(out, "went back as a whole, because SquadAI has no record of whose servers were in it") {
		t.Errorf("the config is %q\n%s", got, out)
	}
	s.undo(out)
	exactly(t, "after the undo", s.files(), before)
}

func TestRestore_AC_6_OfAConfigThatNobodyCanRead(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"x\"\n")
	first := s.apply(s.a, "")
	s.add("oops = = 1\n")
	before := s.files()
	out := restoreOutput(t, first)
	if got := readFile(t, s.config); got != "model = \"x\"\n" {
		t.Errorf("the config is %q", got)
	}
	_, copied, _ := strings.Cut(out, "What you, Codex or other projects changed there since is in ")
	if copied, _, _ = strings.Cut(copied, ".\n"); !strings.Contains(out, "went back as a whole, because it cannot be read now (line ") || readFile(t, copied) != strings.TrimPrefix(before[s.config], "----------") {
		t.Errorf("restore does not say what it took away:\n%s", out)
	}
	s.undo(out)
	exactly(t, "after the undo", s.files(), before)
}

func TestRestore_AC_6_OfAConfigThatIsGone(t *testing.T) {
	s := newShared(t)
	writeUserFile(t, s.config, "model = \"x\"\n")
	first := s.apply(s.a, "")
	if err := os.Remove(s.config); err != nil {
		t.Fatal(err)
	}
	if out := restoreOutput(t, first); strings.Contains(out, "Note:") {
		t.Errorf("the restore took nothing away:\n%s", out)
	}
	if got := readFile(t, s.config); got != "model = \"x\"\n" {
		t.Errorf("the config is %q", got)
	}
}

func TestRestore_AC_6_LeavesAConfigThatItCannotChange(t *testing.T) {
	s := newShared(t)
	s.apply(s.a, "srva x")
	second := s.apply(s.a, "")
	const mine = "mcp_servers = { mine = { command = \"x\" } }\n"
	writeUserFile(t, s.config, mine)
	var out bytes.Buffer
	if err := RunRestore([]string{second}, &out); err == nil || !strings.Contains(err.Error(), s.config+": it stays as it is") {
		t.Errorf("restore must name the config, got %v\n%s", err, out.String())
	}
	if got := readFile(t, s.config); got != mine {
		t.Errorf("the config is %q", got)
	}
}

func TestRestore_AC_6_KeepsLinksThatTheUserMade(t *testing.T) {
	for name, move := range map[string]func(s *shared) string{
		"file":   func(s *shared) string { return s.config },
		"folder": func(s *shared) string { return filepath.Dir(s.config) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShared(t)
			writeUserFile(t, s.config, "model = \"x\"\n")
			first := s.apply(s.a, "")
			moved, to := move(s), filepath.Join(s.home, "dotfiles")
			if err := os.Rename(moved, to); err != nil {
				t.Fatal(err)
			}
			link(t, to, moved)
			restoreOutput(t, first)
			wantLink(t, moved, to)
			if got := readFile(t, s.config); got != "model = \"x\"\n" {
				t.Errorf("the config is %q", got)
			}
		})
	}
}

// older turns a backup into one of a version without a record of the servers.
func (s *shared) older(id string) {
	s.t.Helper()
	s.changeManifest(id, func(m *backup.Manifest) {
		m.Project = ""
		kept := m.AffectedFiles[:0]
		for _, f := range m.AffectedFiles {
			if base := filepath.Base(f.Path); base != "codex-servers.json" && base != "managed-home.json" && base != "project.json" {
				kept = append(kept, backup.FileSnapshot{Path: f.Path, ChecksumBefore: f.ChecksumBefore, ExistedBefore: f.ExistedBefore, BackupFile: f.BackupFile})
			}
		}
		m.AffectedFiles = kept
	})
}

func TestRestore_AC_8_OfAnOlderBackupKeepsWhatItCan(t *testing.T) {
	s := newShared(t)
	first := s.apply(s.a, "srva x")
	second := s.apply(s.a, "srva y")
	s.apply(s.b, "srvb x")
	s.add(userAdds)
	s.older(first)
	s.older(second)
	before := s.files()
	t.Chdir(s.a)

	out := restoreOutput(t, first)
	s.wantServers([]string{"srvb", "mine", "context7"}, "srva")
	if !strings.Contains(out, "Note: this backup does not have the setup of that time. Look at "+config.ProjectConfigPath(s.a)+" before the next apply.\n") {
		t.Errorf("restore does not say that the setup is not from that time:\n%s", out)
	}
	s.undo(out)
	exactly(t, "after the undo", s.files(), before)

	out = restoreOutput(t, second)
	if !strings.Contains(out, "went back as a whole, because SquadAI has no record of whose servers were in it") {
		t.Errorf("restore does not say what it took away:\n%s", out)
	}
	s.undo(out)
	exactly(t, "after the undo", s.files(), before)
}

func TestRestore_C_2_CodexInRandomLives(t *testing.T) {
	for seed := range int64(6) {
		rnd := rand.New(rand.NewSource(seed))
		s := newShared(t)
		if rnd.Intn(2) == 0 {
			writeUserFile(t, s.config, "model = \"x\"\n")
		}
		type moment struct {
			backup string
			srva   any
		}
		var moments []moment
		pick := func(name string) string {
			return []string{"", name + " one", name + " two"}[rnd.Intn(3)]
		}
		srva := func() any { _, servers := s.read(); return servers["srva"] }
		for i := range 8 {
			now := srva()
			switch n := rnd.Intn(6); {
			case i == 0 || n < 2:
				if made := s.apply(s.a, pick("srva")); made != "" {
					moments = append(moments, moment{made, now})
				}
			case n == 2:
				s.apply(s.b, pick("srvb"))
			case n == 3:
				s.add("\n[mcp_servers.mine" + string(rune('a'+i)) + "]\ncommand = \"x\"\n")
			case n == 4:
				writeUserFile(t, s.config, "approval_"+string(rune('a'+i))+" = 1\n"+readFile(t, s.config))
			case n == 5:
				t.Chdir(s.a)
				had := backupsOf(t, s.home, s.a)
				removeProject(t)
				if all := backupsOf(t, s.home, s.a); len(all) > len(had) {
					moments = append(moments, moment{all[0], now})
				}
			}
		}
		for range 3 {
			at := moments[rnd.Intn(len(moments))]
			before := s.files()
			want, others := s.read()
			t.Chdir(s.a)
			out := restoreOutput(t, at.backup)
			got, servers := s.read()
			if !reflect.DeepEqual(servers["srva"], at.srva) {
				t.Errorf("seed %d: srva = %v, want %v as at the backup", seed, servers["srva"], at.srva)
			}
			for _, all := range []map[string]any{others, servers} {
				delete(all, "srva")
				delete(all, "context7")
			}
			if len(others) == 0 {
				delete(want, "mcp_servers")
			}
			if len(servers) == 0 {
				delete(got, "mcp_servers")
			}
			if len(want)+len(got) > 0 && !reflect.DeepEqual(got, want) {
				t.Errorf("seed %d: the config lost or got something that is not of the project\n--- got\n%v\n--- want\n%v", seed, got, want)
			}
			if _, err := os.Stat(filepath.Join(s.b, ".squadai")); err == nil {
				if !codexconfig.Asks(s.config, s.b) {
					t.Errorf("seed %d: the other project is no longer on record", seed)
				}
				t.Chdir(s.b)
				output(t, RunVerify)
			}
			s.undo(out)
			exactly(t, "after the undo", s.files(), before)
			if t.Failed() {
				t.Fatalf("seed %d\n%s", seed, out)
			}
		}
	}
}
