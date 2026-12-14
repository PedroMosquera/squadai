package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

const settingsOwnedAllowRule = "Bash(team-tool)"

func settingsOwnedPermissions() map[string]interface{} {
	return map[string]interface{}{
		"allow":       []interface{}{settingsOwnedAllowRule},
		"deny":        []interface{}{"Read(./.env*)"},
		"defaultMode": "plan",
	}
}

// applyThenRemoveWithSettingsOwnedPermissions installs at head with the
// permissions component off, so only the settings component or team policy
// can write the permissions key.
func applyThenRemoveWithSettingsOwnedPermissions(t *testing.T, viaPolicy bool, seed string) (project, removeOut string) {
	t.Helper()
	home := t.TempDir()
	project = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if seed != "" {
		writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), seed)
	}

	adapter := domain.AdapterConfig{Enabled: true}
	if !viaPolicy {
		adapter.Settings = map[string]interface{}{"permissions": settingsOwnedPermissions()}
	}
	writeProjectFile(t, project, &domain.ProjectConfig{
		Version:  1,
		Adapters: map[string]domain.AdapterConfig{string(domain.AgentClaudeCode): adapter},
		Components: map[string]domain.ComponentConfig{
			string(domain.ComponentSettings):    {Enabled: true},
			string(domain.ComponentPermissions): {Enabled: false},
		},
	})
	if viaPolicy {
		writePolicyFile(t, project, &domain.PolicyConfig{
			Version: 1,
			Mode:    domain.ModeTeam,
			Required: domain.RequiredBlock{Adapters: map[string]domain.AdapterConfig{
				string(domain.AgentClaudeCode): {Enabled: true, Settings: map[string]interface{}{"permissions": settingsOwnedPermissions()}},
			}},
		})
	}

	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}
	written, err := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
	if err != nil || !strings.Contains(string(written), settingsOwnedAllowRule) {
		t.Fatalf("precondition: apply must write the settings-owned permissions; err=%v file=%s", err, written)
	}
	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	return project, out.String()
}

func assertSettingsOwnedPermissionsGone(t *testing.T, project, removeOut string, wantFileDeleted bool) {
	t.Helper()
	path := filepath.Join(project, ".claude", "settings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if !wantFileDeleted {
			t.Fatalf("file held user content and must survive: %v\n%s", err, removeOut)
		}
		return
	}
	if wantFileDeleted {
		t.Errorf("squadai created settings.json and only squadai content is left, want it deleted; got %s\n%s", data, removeOut)
	}
	if strings.Contains(string(data), settingsOwnedAllowRule) {
		t.Errorf("squadai's allow rule survived remove; got %s\n%s", data, removeOut)
	}
	if strings.Contains(removeOut, "user content preserved") && !strings.Contains(string(data), "dark") {
		t.Errorf("claims user content preserved but none is left; got %s\n%s", data, removeOut)
	}
}

func TestRemove_C_2_AC_4_SettingsWrittenPermissionsRecordIsNotLegacy_SquadaiCreatedFileDeleted(t *testing.T) {
	project, out := applyThenRemoveWithSettingsOwnedPermissions(t, false, "")
	assertSettingsOwnedPermissionsGone(t, project, out, true)
}

func TestRemove_C_2_AC_4_SettingsWrittenPermissionsRecordIsNotLegacy_UserKeysKeptSquadaiEntriesStripped(t *testing.T) {
	project, out := applyThenRemoveWithSettingsOwnedPermissions(t, false, `{"theme": "dark"}`)
	assertSettingsOwnedPermissionsGone(t, project, out, false)
	data, _ := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
	if !strings.Contains(string(data), `"theme"`) {
		t.Errorf("user theme key lost; got %s", data)
	}
}

func TestRemove_C_2_AC_4_PolicyWrittenPermissionsRecordIsNotLegacy_SquadaiCreatedFileDeleted(t *testing.T) {
	project, out := applyThenRemoveWithSettingsOwnedPermissions(t, true, "")
	assertSettingsOwnedPermissionsGone(t, project, out, true)
}
