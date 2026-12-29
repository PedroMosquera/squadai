package tui

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/governance"
)

func (a *app) openHistory() {
	a.t.Helper()
	a.press("5")
	a.wait("the history", func(m Model) bool { return m.history != nil })
}

func TestHistory_AC_5_RestoresTheBackupOfThisProject(t *testing.T) {
	a := newAppliedApp(t)
	path := filepath.Join(a.project, "AGENTS.md")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	a.applyAll()
	other := filepath.Join(t.TempDir(), "other.md")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.NewStore(filepath.Join(a.home, ".squadai", "backups")).SnapshotFiles("", []string{other}, "apply"); err != nil {
		t.Fatal(err)
	}

	a.press("enter")
	a.openHistory()
	if n := len(a.m.history.backups); n != 2 {
		t.Fatalf("want the two backups of this project and not the other one, got %d", n)
	}
	a.shows("just now", "before apply")
	a.press("enter")
	a.shows("Written back", "AGENTS.md")
	a.press("y")
	a.wait("the restore", on(screenResult))
	a.shows("Backup restored", "To undo: squadai restore")
	if data, _ := os.ReadFile(path); string(data) != "mine\n" {
		t.Errorf("the newest backup holds the edited file, got %q", data)
	}
}

func TestHistory_AC_5_ShowsWhatARestoreTakesBackSinceThen(t *testing.T) {
	a := newAppliedApp(t)
	store := backup.NewStore(filepath.Join(a.home, ".squadai", "backups"))
	path := filepath.Join(a.project, "docs", "later.md")
	if _, err := store.SnapshotFiles(a.project, []string{path}, "apply"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openHistory()
	a.press("down")
	a.press("enter")
	a.press("pgdown", "pgdown", "pgdown", "pgdown", "pgdown")
	a.shows("- " + filepath.Join("docs", "later.md"))
}

func TestHistory_AC_6_SaysWhatHappensToCodexsConfig(t *testing.T) {
	for name, tc := range map[string]struct{ added, want string }{
		"user added a server": {"\n[mcp_servers.mine]\ncommand = \"x\"\n", "Only the part of this project goes back: 2 files"},
		"nobody can read it":  {"\noops = = 1\n", "! All of ~/.codex/config.toml goes back"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppliedApp(t)
			path := filepath.Join(a.home, ".codex", "config.toml")
			text, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(text, tc.added...), 0o600); err != nil {
				t.Fatal(err)
			}
			a.openHistory()
			a.press("enter")
			a.shows(tc.want)
		})
	}
}

func TestHistory_AC_10_SaysWhatARestoreCannotBringBack(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		wants  []string
		not    string
	}{
		"the user has a server of that name": {"[mcp_servers.context7]\ncommand = \"mine\"\n",
			[]string{"! Codex keeps your own context7 server", "Only the part of this project goes back: 2 files"}, "stays as it is"},
		"SquadAI cannot change the file": {"mcp_servers = { mine = { command = \"x\" } }\n",
			[]string{"! ~/.codex/config.toml stays as it is: SquadAI cannot add its servers"}, "Only the part of this project"},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAppliedApp(t)
			a.edit(func(cfg *domain.ProjectConfig) { delete(cfg.MCP, "context7") })
			if err := cli.RunApply([]string{"--no-review"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(a.home, ".codex", "config.toml"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			a.openHistory()
			a.press("enter")
			body := strings.Join(strings.Fields(a.body()), " ")
			for _, want := range tc.wants {
				if !strings.Contains(body, want) {
					t.Errorf("the screen does not say %q:\n%s", want, body)
				}
			}
			if strings.Contains(body, tc.not) {
				t.Errorf("the screen must not say %q:\n%s", tc.not, body)
			}
		})
	}
}

func TestHistory_AC_10_SaysWhenCodexWouldNotStart(t *testing.T) {
	a := newAppliedApp(t)
	a.edit(func(cfg *domain.ProjectConfig) { delete(cfg.MCP, "context7") })
	if err := cli.RunApply([]string{"--no-review"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	a.write(".codex/config.toml", "[mcp_servers.context7]\nurl = \"https://example.com\"\n")
	a.openHistory()
	a.press("enter")
	if body := strings.Join(strings.Fields(a.body()), " "); !strings.Contains(body, "of that time needs a look before you start Codex") {
		t.Errorf("the screen does not say that Codex would not start:\n%s", body)
	}
}

func TestHistory_AC_5_LooksAtTheFilesWhenABackupIsOpened(t *testing.T) {
	a := newAppliedApp(t)
	a.openHistory()
	path := filepath.Join(a.home, ".codex", "config.toml")
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(text, "\n[mcp_servers.mine]\ncommand = \"x\"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	a.press("enter")
	a.shows("Only the part of this project goes back: 2 files")
}

func TestHistory_AC_6_WarnsAboutABackupWithoutAProject(t *testing.T) {
	a := newAppliedApp(t)
	store := backup.NewStore(filepath.Join(a.home, ".squadai", "backups"))
	path := filepath.Join(a.home, ".codex", "config.toml")
	if _, err := store.SnapshotFiles("", []string{filepath.Join(a.project, "AGENTS.md"), path}, "apply"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("model = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.openHistory()
	a.press("enter")
	a.shows("! All of ~/.codex/config.toml goes back")
}

func TestHistory_AC_12_NamesALaterBackupThatItCannotRead(t *testing.T) {
	a := newAppliedApp(t)
	store := backup.NewStore(filepath.Join(a.home, ".squadai", "backups"))
	later, err := store.SnapshotFiles(a.project, []string{filepath.Join(a.project, "AGENTS.md")}, "apply")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.home, ".squadai", "backups", later.ID, "manifest.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.openHistory()
	a.press("enter")
	a.shows("! Backup " + later.ID + " was made after this one and cannot be")
}

func TestHistory_EmptyAndUnreadable(t *testing.T) {
	a := newSetUpApp(t)
	a.press("5")
	a.shows("Reading the history")
	a.wait("the history", func(m Model) bool { return m.history != nil })
	a.shows("No backups for this project yet.")
	a.press("enter")
	if a.m.screen != screenHistory {
		t.Error("there is no backup to open")
	}
	a.press("tab")
	a.shows("No events recorded yet.")

	a.m.history = &historyMsg{backupsErr: errors.New("bad backups"), eventsErr: errors.New("bad events")}
	a.shows("bad events")
	a.press("tab")
	a.shows("bad backups")
}

func TestHistory_EventsAreReadableOnNarrowTerminals(t *testing.T) {
	a := newSetUpApp(t)
	a.openHistory()
	a.press("tab")
	at := time.Date(2026, 12, 25, 10, 30, 0, 0, time.Local)
	a.m.history.events = []governance.Event{{Timestamp: at, Kind: governance.KindDriftDeleted, Path: ".claude/agents/squadai-manager.md", Detail: "file deleted"}}
	for _, width := range []int{120, 80, 44} {
		a.m.width = width
		joined := strings.Join(strings.Fields(a.view()), "")
		for _, want := range []string{"25Dec10:30", "drift:deleted", ".claude/agents/squadai-manager.md", "filedeleted"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%d columns: missing %q in:\n%s", width, want, a.view())
			}
		}
	}
}
