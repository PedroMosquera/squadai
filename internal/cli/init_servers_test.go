package cli

import (
	"bytes"
	"maps"
	"path/filepath"
	"slices"
	"testing"
)

// setUpServers returns the servers that project.json has.
func setUpServers(t *testing.T, project string) []string {
	t.Helper()
	return slices.Sorted(maps.Keys(object(parseJSON(t, readFile(t, filepath.Join(project, ".squadai", "project.json"))), "mcp")))
}

var allServers = []string{"context7", "github", "memory", "sentry", "sequential-thinking", "squadai"}

func TestRunInit_AC_4_StartsWithTheServersThatWorkWithoutSetup(t *testing.T) {
	for _, flags := range [][]string{{"--methodology=tdd"}, {"--preset=full-squad"}, {"--preset=lean"}} {
		newMachineWithEveryTool(t)
		project := t.TempDir()
		t.Chdir(project)
		initAndApply(t, flags...)
		if got := setUpServers(t, project); !slices.Equal(got, []string{"context7", "squadai"}) {
			t.Errorf("%v: servers = %v, want context7 and squadai", flags, got)
		}
		if got := slices.Sorted(maps.Keys(object(parseJSON(t, readFile(t, filepath.Join(project, ".mcp.json"))), "mcpServers"))); !slices.Equal(got, []string{"context7", "squadai"}) {
			t.Errorf("%v: Claude Code gets %v", flags, got)
		}
		passesVerify(t)
	}
}

func TestRunInit_AC_4_OnAnExistingProject(t *testing.T) {
	for name, tc := range map[string]struct {
		flags []string
		want  []string
	}{
		"plain": {nil, allServers},
		"merge": {[]string{"--merge"}, allServers},
		"force": {[]string{"--force"}, []string{"context7", "squadai"}},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.11.1-conventional")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			var out bytes.Buffer
			if err := RunInit(append([]string{"--methodology=conventional"}, tc.flags...), &out); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}
			applyOutput(t)
			if got := setUpServers(t, project); !slices.Equal(got, tc.want) {
				t.Errorf("servers = %v, want %v", got, tc.want)
			}
			passesVerify(t)
		})
	}
}
