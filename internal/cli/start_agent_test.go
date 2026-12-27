package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func startAgentProject(t *testing.T, settings string) string {
	t.Helper()
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(dir)
	for _, folder := range []string{filepath.Join(home, ".claude"), filepath.Join(dir, ".claude")} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if settings != "" {
		if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runOK(t *testing.T, run func([]string, *bytes.Buffer) error, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := run(args, &out); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
}

func initCmd(args []string, out *bytes.Buffer) error   { return RunInit(args, out) }
func applyCmd(args []string, out *bytes.Buffer) error  { return RunApply(args, out) }
func removeCmd(args []string, out *bytes.Buffer) error { return RunRemove(args, out) }

func TestStartAgent_IsSavedAppliedAndTakenAwayAgain(t *testing.T) {
	dir := startAgentProject(t, `{"model":"mine"}`)
	runOK(t, initCmd, "--methodology=tdd", "--agents=opencode,claude-code", "--mcp=none", "--set-claude-default-agent")
	runOK(t, applyCmd)
	if got := ClaudeStartAgent(dir); got != "orchestrator" {
		t.Fatalf("start agent = %q after apply", got)
	}
	if files, err := PlanFiles(os.Getenv("HOME"), dir); err != nil || len(files.Pending) > 0 {
		t.Errorf("a second apply still wants to write %v (%v)", files.Pending, err)
	}

	runOK(t, removeCmd, "--force")
	raw, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if _, left := doc["agent"]; left || doc["model"] != "mine" {
		t.Errorf("remove must take only its own keys, left:\n%s", raw)
	}
}

func TestStartAgent_WithoutAnAnswerTheFileIsLeftAlone(t *testing.T) {
	for name, settings := range map[string]string{"set": `{"agent":"orchestrator"}`, "own": `{"agent":"mine"}`, "none": `{}`} {
		t.Run(name, func(t *testing.T) {
			dir := startAgentProject(t, settings)
			before := ClaudeStartAgent(dir)
			runOK(t, initCmd, "--methodology=tdd", "--agents=opencode,claude-code", "--mcp=none")
			runOK(t, applyCmd)
			if got := ClaudeStartAgent(dir); got != before {
				t.Errorf("start agent went from %q to %q", before, got)
			}
			runOK(t, applyCmd, "--set-claude-default-agent")
			want := "orchestrator"
			if name == "own" {
				want = "mine"
			}
			if got := ClaudeStartAgent(dir); got != want {
				t.Errorf("with the flag the start agent is %q, want %q", got, want)
			}
		})
	}
}

func TestStartAgent_FalseLeavesTheUsersOwn(t *testing.T) {
	dir := startAgentProject(t, `{"agent":"mine"}`)
	runOK(t, initCmd, "--methodology=tdd", "--agents=opencode,claude-code", "--mcp=none")
	cfg, err := config.LoadProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	off := false
	cfg.Claude.StartWithOrchestrator = &off
	if err := config.SaveProject(dir, cfg); err != nil {
		t.Fatal(err)
	}
	runOK(t, applyCmd)
	if got := ClaudeStartAgent(dir); got != "mine" {
		t.Errorf("start agent = %q", got)
	}
}

func TestStartAgent_OneTheUserChoseLaterIsNeverRemoved(t *testing.T) {
	for name, takeAway := range map[string]func(t *testing.T, dir string){
		"remove": func(t *testing.T, _ string) { runOK(t, removeCmd, "--force") },
		"the tool is switched off": func(t *testing.T, dir string) {
			cfg, err := config.LoadProject(dir)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Adapters["claude-code"] = domain.AdapterConfig{Enabled: false}
			if err := config.SaveProject(dir, cfg); err != nil {
				t.Fatal(err)
			}
			runOK(t, applyCmd)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := startAgentProject(t, `{"model":"x"}`)
			runOK(t, initCmd, "--methodology=tdd", "--agents=opencode,claude-code", "--mcp=none", "--set-claude-default-agent")
			runOK(t, applyCmd)
			path := filepath.Join(dir, ".claude", "settings.json")
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, bytes.Replace(raw, []byte(`"orchestrator"`), []byte(`"mine"`), 1), 0o644); err != nil {
				t.Fatal(err)
			}
			takeAway(t, dir)
			if got := ClaudeStartAgent(dir); got != "mine" {
				t.Errorf("the user's own start agent became %q", got)
			}
		})
	}
}

func TestClaudeStartAgent_LeavesALinkOutOfTheProjectAlone(t *testing.T) {
	project, outside := t.TempDir(), filepath.Join(t.TempDir(), "settings.json")
	writeUserFile(t, outside, `{"agent":"private"}`)
	if err := os.Mkdir(filepath.Join(project, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if got := ClaudeStartAgent(project); got != "" {
		t.Errorf("start agent = %q, want none", got)
	}
}
