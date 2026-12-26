package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/vscode"
)

// userProject sets up a project that holds files, for the comma separated
// tools, in a new home where those tools are installed. It returns the home.
func userProject(t *testing.T, tools string, files map[string]string, initArgs ...string) string {
	t.Helper()
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	for tool, dir := range map[string]string{
		"claude-code":    filepath.Join(home, ".claude"),
		"codex":          filepath.Join(home, ".codex"),
		"cursor":         filepath.Join(home, ".cursor"),
		"opencode":       filepath.Join(home, ".config", "opencode"),
		"vscode-copilot": vscode.ConfigDir(home),
	} {
		if !strings.Contains(tools, tool) {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range files {
		writeUserFile(t, path, content)
	}
	var out bytes.Buffer
	if err := RunInit(append([]string{"--agents=" + tools, "--json"}, initArgs...), &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	setup := readProjectSetup(t)["adapters"].(map[string]any)
	for _, tool := range strings.Split(tools, ",") {
		if on, _ := setup[tool].(map[string]any); on["enabled"] != true {
			t.Fatalf("precondition: %s is not on in the setup: %v", tool, setup)
		}
	}
	return home
}

func TestMarkers_StrayMarkersInInstructionFilesStayText(t *testing.T) {
	const opening, closing = "<!-- squadai:team-standards -->", "<!-- /squadai:team-standards -->"
	files := map[string]string{
		"AGENTS.md": "# Mine\n\n" + opening + "\n\nKeep this text.\n",
		"CLAUDE.md": "# Mine\n\nSquadAI starts at `<!-- squadai:agents-md -->`.\n<!-- /squadai:agents-md -->\nKeep this text.\n",
		filepath.Join(".github", "copilot-instructions.md"): "# Mine\n```\n<!-- squadai:copilot-instructions -->\n```\nKeep this text.",
		filepath.Join("docs", "own.md"):                     "Between " + opening + " and " + closing + ".\n",
	}
	userProject(t, "claude-code,opencode,vscode-copilot", files)

	runApplyOutput(t)
	first := map[string]string{}
	for path, content := range files {
		first[path] = readFile(t, path)
		if !strings.HasPrefix(first[path], content) {
			t.Errorf("%s lost text of the user:\n%s", path, first[path])
		}
	}
	if first["AGENTS.md"] == files["AGENTS.md"] || first["CLAUDE.md"] == files["CLAUDE.md"] {
		t.Fatal("precondition: apply must write to AGENTS.md and CLAUDE.md")
	}
	runApplyOutput(t)
	for path := range files {
		if again := readFile(t, path); again != first[path] {
			t.Errorf("the second apply changed %s:\n%s", path, again)
		}
	}
	for _, args := range [][]string{nil, {"--ci"}} {
		var report bytes.Buffer
		if err := RunVerify(args, &report); err != nil {
			t.Errorf("RunVerify %v: %v\n%s", args, err, report.String())
		}
	}

	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for path, content := range files {
		if after := readFile(t, path); after != content {
			t.Errorf("remove did not give %s back:\n%q\nwant\n%q", path, after, content)
		}
	}
}

func TestMarkers_ApplyHealsAFileWithTwoBlocks(t *testing.T) {
	userProject(t, "opencode", map[string]string{"AGENTS.md": "# Mine\n"})
	runApplyOutput(t)
	good := readFile(t, "AGENTS.md")
	block := good[strings.Index(good, "<!-- squadai:"):]
	appendTo(t, "AGENTS.md", "\nBetween.\n\n"+block+"\nAfter.\n")

	if err := RunVerify([]string{"--ci"}, &bytes.Buffer{}); err == nil {
		t.Error("verify --ci finds nothing wrong with two blocks")
	}
	runApplyOutput(t)
	if healed, want := readFile(t, "AGENTS.md"), good+"\nBetween.\n\nAfter.\n"; healed != want {
		t.Errorf("AGENTS.md is\n%s\nwant\n%s", healed, want)
	}
	if err := RunVerify([]string{"--ci"}, &bytes.Buffer{}); err != nil {
		t.Errorf("verify --ci after apply: %v", err)
	}
}

func TestMarkers_PairOfTheUsersAroundABlockKeepsItsText(t *testing.T) {
	const memory = "<!-- squadai:memory -->\nSTALE-BLOCK\n<!-- /squadai:memory -->\n"
	content := "a\n<!-- squadai:x -->\nmine above\n" + memory + "mine below\n<!-- /squadai:x -->\nz\n"
	text := []string{"<!-- squadai:x -->", "mine above", "mine below", "<!-- /squadai:x -->", "z"}
	files := []string{"AGENTS.md", "CLAUDE.md", filepath.Join(".github", "copilot-instructions.md")}
	userProject(t, "claude-code,opencode,vscode-copilot", map[string]string{files[0]: content, files[1]: content, files[2]: content})
	check := func(when string) {
		t.Helper()
		for _, path := range files {
			got := readFile(t, path)
			for _, line := range text {
				if strings.Count("\n"+got, "\n"+line+"\n") != 1 {
					t.Errorf("%s: %s lost %q:\n%s", when, path, line, got)
				}
			}
			if strings.Contains(got, "STALE-BLOCK") || strings.Count(got, "<!-- squadai:memory -->") > 1 {
				t.Errorf("%s: %s still has the old block:\n%s", when, path, got)
			}
		}
	}
	runApplyOutput(t)
	check("after apply")
	runApplyOutput(t)
	check("after a second apply")
	if report, err := runVerifyOutput("--ci"); err != nil {
		t.Errorf("verify --ci: %v\n%s", err, report)
	}
	if err := RunRemove([]string{"--force"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	check("after remove")
}

func TestMarkers_RuleTextWithMarkersOfAnOldVersionHasNoSecondCopy(t *testing.T) {
	for _, id := range []string{"memory", "mine"} {
		t.Run(id, func(t *testing.T) {
			rules := "Rules\n<!-- squadai:" + id + " -->\ninner\n<!-- /squadai:" + id + " -->\nafter"
			userProject(t, "opencode", nil)
			changeProjectSetup(t, func(setup map[string]any) { setup["rules"] = map[string]any{"team_standards": rules} })
			runApplyOutput(t)
			want := readFile(t, "AGENTS.md")
			old := strings.NewReplacer("\n <!-- ", "\n<!-- ").Replace(want)
			if !strings.Contains(old, rules) {
				t.Fatalf("precondition: the rules are not in AGENTS.md:\n%s", want)
			}
			writeUserFile(t, "AGENTS.md", old)
			runApplyOutput(t)
			if got := readFile(t, "AGENTS.md"); got != want {
				t.Errorf("the old block became\n%s\nwant\n%s", got, want)
			}
		})
	}
}
