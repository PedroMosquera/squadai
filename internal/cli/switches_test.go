package cli

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestChangeSetup_AC_3_AC_6_IsOneChangeThatOneBackupUndoes(t *testing.T) {
	home, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, "go.mod"), "module example.com/found\n")
	editProject(t, project, func(cfg map[string]any) {
		cfg["meta"] = map[string]any{"name": "shop", "language": "Go"}
		delete(object(cfg, "skills"), "testing")
	})
	setup := filepath.Join(project, ".squadai", "project.json")
	mine := readFile(t, setup)
	before, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	backups := func() int {
		all, err := backupStore(home).List()
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	had := backups()

	answers := SetupSwitches{Tools: map[string]bool{"codex": false}, Servers: map[string]bool{"context7": false}, Memory: true, Before: before}
	var out bytes.Buffer
	notes, err := ChangeSetup([]string{"--merge"}, &out, answers)
	if err != nil {
		t.Fatal(err)
	}

	got, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	if got.Adapters["codex"].Enabled || got.MCP["context7"].Enabled {
		t.Error("the answers are not in project.json")
	}
	if got.Meta.Name != "shop" || got.Meta.TestCommand != "go test ./..." {
		t.Errorf("the name should stay and the missing command come in: %+v", got.Meta)
	}
	if _, back := got.Skills["testing"]; back {
		t.Error("a skill that the user deleted came back")
	}
	all := strings.Join(notes, "\n")
	if !strings.Contains(all, `name "shop" (found "found")`) || strings.Contains(all, "added") {
		t.Errorf("the notes should say what stayed, and not list the answers:\n%s", all)
	}
	id := regexp.MustCompile(`squadai restore (\S+)`).FindStringSubmatch(all)
	if id == nil || backups() != had+1 {
		t.Fatalf("one backup should be there and named, got %d more:\n%s", backups()-had, all)
	}
	restoreOutput(t, id[1])
	if now := readFile(t, setup); now != mine {
		t.Errorf("the backup does not bring back what was there:\n%s", now)
	}
}

func TestChangeSetup_AC_3_TheSameAnswersNeedNoBackup(t *testing.T) {
	home, project := setUpTeam(t)
	answers := SetupSwitches{Tools: map[string]bool{"codex": false}, Memory: true}
	if _, err := ChangeSetup([]string{"--merge"}, &bytes.Buffer{}, answers); err != nil {
		t.Fatal(err)
	}
	before, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	answers.Before = before
	mine := readFile(t, filepath.Join(project, ".squadai", "project.json"))
	noBackupsPossible(t, home)
	if notes, err := ChangeSetup([]string{"--merge"}, &bytes.Buffer{}, answers); err != nil || len(notes) > 0 {
		t.Errorf("notes %q, error %v", notes, err)
	}
	if got := readFile(t, filepath.Join(project, ".squadai", "project.json")); got != mine {
		t.Errorf("the same answers changed project.json:\n%s", got)
	}
}

func TestChangeSetup_AC_6_KeepsASetupThatCameInTheMeantime(t *testing.T) {
	_, project := setUpTeam(t)
	editProject(t, project, func(cfg map[string]any) { cfg["meta"] = map[string]any{"name": "shop"} })
	if _, err := ChangeSetup(nil, &bytes.Buffer{}, SetupSwitches{Tools: map[string]bool{"codex": false}, Memory: true}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Meta.Name != "shop" || cfg.Adapters["codex"].Enabled {
		t.Errorf("name %q, codex %v", cfg.Meta.Name, cfg.Adapters["codex"].Enabled)
	}
}

func TestChangeSetup_TurnsPartsOffAndOn(t *testing.T) {
	_, project := initProjectForSelection(t, "opencode")
	var out bytes.Buffer
	if err := RunInit([]string{"--force", "--mcp=context7,sentry", "--plugins=code-review"}, &out); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MCP["my-own"] = domain.MCPServerDef{Type: "local", Command: []string{"mine"}, Enabled: true}
	if err := config.SaveProject(project, cfg); err != nil {
		t.Fatal(err)
	}

	_, err = ChangeSetup([]string{"--merge", "--mcp=none"}, &out, SetupSwitches{
		Tools:   map[string]bool{"opencode": false, "pi": true, "cursor": false},
		Servers: map[string]bool{"sentry": false, "context7": true},
		Plugins: map[string]bool{"code-review": false},
		Memory:  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	for name, check := range map[string]struct{ got, want bool }{
		"opencode was switched off":              {got.Adapters["opencode"].Enabled, false},
		"pi was switched on without being found": {got.Adapters["pi"].Enabled, true},
		"sentry was switched off":                {got.MCP["sentry"].Enabled, false},
		"context7 stays on":                      {got.MCP["context7"].Enabled, true},
		"a server not named keeps its state":     {got.MCP["my-own"].Enabled, true},
		"code-review was switched off":           {got.Plugins["code-review"].Enabled, false},
		"memory was switched off":                {got.Components["memory"].Enabled, false},
	} {
		if check.got != check.want {
			t.Errorf("%s: enabled = %v", name, check.got)
		}
	}
	if _, added := got.Adapters["cursor"]; added {
		t.Error("a tool that is off and was never in the setup must not be added")
	}
	if len(got.MCP["sentry"].Command) == 0 {
		t.Error("a server that is off must keep its definition, so it can be switched on again")
	}

	out.Reset()
	if err := RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "memory section") {
		t.Errorf("memory is off, but apply still wrote it:\n%s", out.String())
	}
}
