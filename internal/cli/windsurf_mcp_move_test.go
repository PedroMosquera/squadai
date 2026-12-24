package cli

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

const (
	oldWindsurfMCP = ".windsurf/mcp_config.json"
	devinMCP       = ".devin/mcp_config.json"
)

// setupOldWindsurfInstall leaves a project as an earlier release would: the
// docs server recorded as SquadAI's in the old file, next to a hand-added one.
func setupOldWindsurfInstall(t *testing.T) string {
	t.Helper()
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GITHUB_ACTIONS", "")
	if err := os.MkdirAll(filepath.Join(home, ".codeium", "windsurf"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProjectFile(t, project, &domain.ProjectConfig{
		Version:    1,
		Adapters:   map[string]domain.AdapterConfig{string(domain.AgentWindsurf): {Enabled: true}},
		Components: map[string]domain.ComponentConfig{string(domain.ComponentMCP): {Enabled: true}},
		MCP: map[string]domain.MCPServerDef{
			"docs": {Type: "remote", URL: "https://example.invalid/mcp", Enabled: true},
		},
	})
	seedOwnedServers(t, project, oldWindsurfMCP,
		`{"mcpServers": {"docs": {"serverUrl": "https://example.invalid/mcp"}, "mine": {"command": "my-mcp"}}}`)
	t.Chdir(project)
	return project
}

func seedOwnedServers(t *testing.T, project, rel, content string) {
	t.Helper()
	path := filepath.Join(project, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := managed.WriteManagedEntries(project, filepath.FromSlash(rel), "mcpServers", []string{"docs"}); err != nil {
		t.Fatal(err)
	}
}

// mcpServerNames returns nil when the file does not exist.
func mcpServerNames(t *testing.T, project, rel string) []string {
	t.Helper()
	path := filepath.Join(project, rel)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	var doc struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	readJSONInto(t, path, &doc)
	return slices.Sorted(maps.Keys(doc.MCPServers))
}

func snapshotProject(t *testing.T, project string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		out[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRunApply_WindsurfMCPMoveConvergesAndPassesVerifyCI_C_2(t *testing.T) {
	project := setupOldWindsurfInstall(t)

	runApplyOutput(t)
	if got := mcpServerNames(t, project, devinMCP); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("%s servers = %v, want [docs]", devinMCP, got)
	}
	if got := mcpServerNames(t, project, oldWindsurfMCP); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("%s servers = %v, want [mine]", oldWindsurfMCP, got)
	}

	first := snapshotProject(t, project)
	runApplyOutput(t)
	if second := snapshotProject(t, project); !maps.Equal(first, second) {
		for path := range second {
			if first[path] != second[path] {
				t.Errorf("second apply changed %s:\n%s", path, second[path])
			}
		}
		t.Errorf("second apply changed the file set: %d files, then %d", len(first), len(second))
	}

	if out, err := runVerifyCIForTest(t); err != nil {
		t.Errorf("verify --ci after the move: %v\n%s", err, out)
	}
}

func TestRunRemove_CleansOldAndNewWindsurfMCP_C_3(t *testing.T) {
	project := setupOldWindsurfInstall(t)
	seedOwnedServers(t, project, devinMCP,
		`{"mcpServers": {"docs": {"url": "https://example.invalid/mcp"}, "team": {"command": "team-mcp"}}}`)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}

	if got := mcpServerNames(t, project, oldWindsurfMCP); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("%s servers = %v, want [mine]\n%s", oldWindsurfMCP, got, out.String())
	}
	if got := mcpServerNames(t, project, devinMCP); !slices.Equal(got, []string{"team"}) {
		t.Errorf("%s servers = %v, want [team]\n%s", devinMCP, got, out.String())
	}
}
