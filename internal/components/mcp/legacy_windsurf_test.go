package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/windsurf"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

var (
	legacyWindsurfRel = filepath.Join(".windsurf", "mcp_config.json")
	devinRel          = filepath.Join(".devin", "mcp_config.json")
	oldContext7       = map[string]any{"serverUrl": "https://mcp.context7.com/mcp"}
	userPG            = map[string]any{"command": "pg-mcp", "args": []any{"--ro"}}
)

// seedLegacyWindsurf writes the old file. A nil owned list is the sidecar of an
// install that recorded only the root key.
func seedLegacyWindsurf(t *testing.T, project string, servers map[string]any, owned []string) string {
	t.Helper()
	path := filepath.Join(project, legacyWindsurfRel)
	writeTestJSON(t, path, map[string]any{"mcpServers": servers})
	var err error
	if owned == nil {
		err = managed.WriteManagedKeys(project, legacyWindsurfRel, []string{"mcpServers"})
	} else {
		err = managed.WriteManagedEntries(project, legacyWindsurfRel, "mcpServers", owned)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func legacyServers(t *testing.T, path string) map[string]any {
	t.Helper()
	servers, _ := readTestJSON(t, path)["mcpServers"].(map[string]any)
	return servers
}

func TestLegacyMigration_Windsurf_WritesDevinFileWithURL_AC_5(t *testing.T) {
	project := t.TempDir()

	planAndApply(t, newTestInstaller(), windsurf.New(), project)

	servers := legacyServers(t, filepath.Join(project, devinRel))
	want := map[string]any{"url": "https://mcp.context7.com/mcp"}
	if !reflect.DeepEqual(servers["context7"], want) {
		t.Errorf("context7 = %v, want %v", servers["context7"], want)
	}
	if _, err := os.Stat(filepath.Join(project, legacyWindsurfRel)); !os.IsNotExist(err) {
		t.Errorf("fresh apply must not write %s, stat err = %v", legacyWindsurfRel, err)
	}
}

func TestLegacyMigration_Windsurf_RemovesOnlyOwnedServers_C_1(t *testing.T) {
	for _, tc := range []struct {
		name     string
		owned    []string
		started  map[string]any
		servers  map[string]any
		wantLeft []string
	}{
		{
			name:     "per server record",
			owned:    []string{"context7", "dropped"},
			servers:  map[string]any{"context7": oldContext7, "dropped": userPG, "my-db": userPG},
			wantLeft: []string{"dropped", "my-db"},
		},
		{
			name:     "per server record with what it started",
			owned:    []string{"context7", "dropped", "changed"},
			started:  map[string]any{"context7": oldContext7, "dropped": userPG, "changed": oldContext7},
			servers:  map[string]any{"context7": oldContext7, "dropped": userPG, "changed": userPG, "my-db": userPG},
			wantLeft: []string{"changed", "my-db"},
		},
		{
			name:     "another server under a name on record",
			owned:    []string{"context7"},
			servers:  map[string]any{"context7": userPG},
			wantLeft: []string{"context7"},
		},
		{
			name:     "root key record only, another server under a configured name",
			servers:  map[string]any{"context7": userPG},
			wantLeft: []string{"context7"},
		},
		{
			name:     "user server sharing a configured name",
			owned:    []string{},
			servers:  map[string]any{"context7": userPG, "my-db": userPG},
			wantLeft: []string{"context7", "my-db"},
		},
		{
			name:     "root key record only",
			servers:  map[string]any{"context7": oldContext7, "my-db": userPG},
			wantLeft: []string{"my-db"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			path := seedLegacyWindsurf(t, project, tc.servers, tc.owned)
			if tc.started != nil {
				entries := map[string]managed.EntryFields{}
				for name, server := range tc.started {
					entries[name] = managed.EntryFields{}.With(server.(map[string]any), nil)
				}
				if err := managed.WriteEntryFields(project, legacyWindsurfRel, "mcpServers", entries); err != nil {
					t.Fatal(err)
				}
			}
			inst := newTestInstaller()

			planAndApply(t, inst, windsurf.New(), project)

			left := legacyServers(t, path)
			var names []string
			for name, v := range left {
				names = append(names, name)
				if !reflect.DeepEqual(v, tc.servers[name]) {
					t.Errorf("user server %s changed: %v", name, v)
				}
			}
			slices.Sort(names)
			if !slices.Equal(names, tc.wantLeft) {
				t.Errorf("left in %s: %v, want %v", legacyWindsurfRel, names, tc.wantLeft)
			}
			if keys, _ := managed.ReadManagedKeys(project, legacyWindsurfRel); len(keys) != 0 {
				t.Errorf("still managing %v in the old file", keys)
			}
			assertVerifyPasses(t, inst, windsurf.New(), project)
		})
	}
}

func TestLegacyMigration_Windsurf_CreatedFileLeftEmptyIsDeleted_C_1(t *testing.T) {
	project := t.TempDir()
	path := seedLegacyWindsurf(t, project, map[string]any{"context7": oldContext7}, []string{"context7"})
	if err := managed.TrackCreatedFile(project, legacyWindsurfRel); err != nil {
		t.Fatal(err)
	}

	planAndApply(t, newTestInstaller(), windsurf.New(), project)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("old file should be gone, stat err = %v", err)
	}
	created, _ := managed.ListCreatedFiles(project)
	if slices.Contains(created, legacyWindsurfRel) {
		t.Errorf("deleted file still tracked as created: %v", created)
	}
}

// A context profile that filters every server out leaves nothing to write to
// the new file, which must not strand the old one.
func TestLegacyMigration_Windsurf_EmptyProfileStillCleansOldFile_C_1(t *testing.T) {
	project := t.TempDir()
	path := seedLegacyWindsurf(t, project,
		map[string]any{"context7": oldContext7, "my-db": userPG}, []string{"context7"})
	writeTestJSON(t, filepath.Join(project, ".squadai", "project.json"), map[string]any{
		"mcp": map[string]any{"context7": map[string]any{"type": "remote", "url": oldContext7["serverUrl"], "enabled": true}},
	})
	inst := New(map[string]domain.MCPServerDef{}, Options{PruneWhenEmpty: true})

	planAndApply(t, inst, windsurf.New(), project)

	left := legacyServers(t, path)
	if _, ok := left["context7"]; ok || len(left) != 1 {
		t.Errorf("old file = %v, want only my-db", left)
	}
}

func TestLegacyMigration_Windsurf_UserCreatedFileLeftEmptyIsKept_C_1(t *testing.T) {
	project := t.TempDir()
	path := seedLegacyWindsurf(t, project, map[string]any{"context7": oldContext7}, []string{"context7"})
	inst := newTestInstaller()
	actions, err := inst.Plan(windsurf.New(), "", project)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		if a.TargetPath != path {
			continue
		}
		preview, err := inst.RenderContent(a)
		if err != nil || string(preview) != "{}\n" {
			t.Errorf("preview of the old file = %q (%v), want an empty document", preview, err)
		}
	}

	planAndApply(t, inst, windsurf.New(), project)

	data, err := os.ReadFile(path)
	if err != nil || string(data) != "{}\n" {
		t.Errorf("old file = %q (%v), want it kept as an empty document", data, err)
	}
	if keys, _ := managed.ReadManagedKeys(project, legacyWindsurfRel); len(keys) != 0 {
		t.Errorf("still managing %v in the old file", keys)
	}
	assertVerifyPasses(t, inst, windsurf.New(), project)
}

func TestLegacyMigration_Windsurf_AC_1_KeepsUserKeyOrder(t *testing.T) {
	project := t.TempDir()
	path := seedLegacyWindsurf(t, project, nil, []string{"context7"})
	seed := `{"z":1,"mcpServers":{"pg":{"command":"pg","args":[]},"context7":{"serverUrl":"https://mcp.context7.com/mcp"},"a-db":{"url":"u"}},"b":2}`
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	planAndApply(t, newTestInstaller(), windsurf.New(), project)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := json.Compact(&got, data); err != nil {
		t.Fatal(err)
	}
	if want := `{"z":1,"mcpServers":{"pg":{"command":"pg","args":[]},"a-db":{"url":"u"}},"b":2}`; got.String() != want {
		t.Errorf("got  %s\nwant %s", got.String(), want)
	}
}
