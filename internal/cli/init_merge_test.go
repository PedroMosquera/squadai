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

func mergeOutput(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunInit(append([]string{"--merge"}, args...), &out); err != nil {
		t.Fatalf("init --merge: %v\n%s", err, out.String())
	}
	return out.String()
}

func savedMeta(t *testing.T, project string) domain.ProjectMeta {
	t.Helper()
	cfg, err := config.LoadProject(project)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Meta
}

func TestInitMerge_AC_1_KeepsWhatTheUserSetAndSaysWhatItFound(t *testing.T) {
	_, project := setUpTeam(t)
	writeUserFile(t, filepath.Join(project, "go.mod"), "module example.com/found\n")
	editProject(t, project, func(cfg map[string]any) {
		cfg["meta"] = map[string]any{"name": "shop", "language": "Go", "test_command": "make test-all", "build_command": "go build ./...", "lint_command": "make lint"}
	})

	out := mergeOutput(t)

	got := savedMeta(t, project)
	if got.Name != "shop" || got.TestCommand != "make test-all" || got.LintCommand != "make lint" {
		t.Errorf("the merge replaced values of the user: %+v", got)
	}
	for _, want := range []string{`kept    name "shop" (found "found")`, `kept    test_command "make test-all" (found "go test ./...")`, `kept    lint_command "make lint"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "kept    build_command") || strings.Contains(out, "kept    language") {
		t.Errorf("the output names a value that is the same:\n%s", out)
	}
}

func TestInitMerge_AC_2_FillsInWhatIsMissing(t *testing.T) {
	for name, tc := range map[string]struct {
		meta map[string]any
		want domain.ProjectMeta
	}{
		"nothing yet":    {map[string]any{}, domain.ProjectMeta{Name: "found", Language: "Go", TestCommand: "go test ./..."}},
		"same language":  {map[string]any{"language": "go"}, domain.ProjectMeta{Name: "found", Language: "go", TestCommand: "go test ./..."}},
		"other language": {map[string]any{"language": "Python"}, domain.ProjectMeta{Name: "found", Language: "Python"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			writeUserFile(t, filepath.Join(project, "go.mod"), "module example.com/found\n")
			editProject(t, project, func(cfg map[string]any) { cfg["meta"] = tc.meta })
			mergeOutput(t)
			got := savedMeta(t, project)
			if got.Name != tc.want.Name || got.Language != tc.want.Language || got.TestCommand != tc.want.TestCommand {
				t.Errorf("meta = %+v, want %+v", got, tc.want)
			}
			if other := tc.want.TestCommand == ""; other && (got.BuildCommand != "" || got.LintCommand != "" || len(got.Languages) > 0) {
				t.Errorf("commands of another language came in: %+v", got)
			}
		})
	}
}

func TestInitMerge_AC_3_CanBeUndone(t *testing.T) {
	_, project := setUpTeam(t)
	setup := filepath.Join(project, ".squadai", "project.json")
	editProject(t, project, func(cfg map[string]any) { object(cfg, "team")["mine"] = map[string]any{"description": "my own role"} })
	mine := readFile(t, setup)

	out := mergeOutput(t, "--methodology=conventional")

	if readFile(t, setup) == mine {
		t.Fatal("precondition: another way of working replaces the team")
	}
	id := regexp.MustCompile(`(?m)squadai restore (\S+)$`).FindStringSubmatch(out)
	if id == nil {
		t.Fatalf("init --merge does not name a backup:\n%s", out)
	}
	restoreOutput(t, id[1])
	if got := readFile(t, setup); got != mine {
		t.Errorf("project.json = %s, want the user's", got)
	}
}

func TestInitMerge_AC_4_NamesTheToolsItAdds(t *testing.T) {
	_, project := setUpTeam(t)
	editProject(t, project, func(cfg map[string]any) {
		tools := object(cfg, "adapters")
		delete(tools, "claude-code")
		tools["opencode"] = map[string]any{"enabled": false}
	})
	out := mergeOutput(t)
	line := regexp.MustCompile(`(?m)^  added   .*$`).FindString(out)
	if !strings.Contains(line, "claude-code") || strings.Contains(line, "opencode") {
		t.Errorf("the output should name claude-code and nothing that was there, got %q:\n%s", line, out)
	}
	if out = mergeOutput(t); strings.Contains(out, "  added   ") {
		t.Errorf("a second merge adds nothing:\n%s", out)
	}
}
