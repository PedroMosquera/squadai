package managed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func object(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return out
}

// declare puts want on record as what the settings wrote into s.json.
func declare(t *testing.T, project, want string) {
	t.Helper()
	m, err := MergeSettings(project, "s.json", nil, object(t, want), nil, SettingsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordSettings(project, "s.json", m); err != nil {
		t.Fatal(err)
	}
}

func TestForgetKeys_LeavesADeclaredKeyOnRecord(t *testing.T) {
	project := t.TempDir()
	declare(t, project, `{"plugin":["declared"],"model":"x"}`)
	if err := WriteManagedEntries(project, "s.json", "plugin", []string{"p"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedEntries(project, "s.json", "mcp", []string{"m"}); err != nil {
		t.Fatal(err)
	}
	if err := ForgetKeys(project, "s.json", "plugin", "mcp"); err != nil {
		t.Fatal(err)
	}
	if keys, err := ReadManagedKeys(project, "s.json"); err != nil || !slices.Equal(keys, []string{"model", "plugin"}) {
		t.Errorf("keys = %v, %v, want model and plugin", keys, err)
	}
	if _, tracked, _ := ReadManagedEntries(project, "s.json", "plugin"); tracked {
		t.Error("the entries of plugin are still on record")
	}
}

func TestInspectStaleParts_LeavesTheRestOfADeclaredKey(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "s.json")
	if err := os.WriteFile(path, []byte(`{"plugin":["declared","p"],"model":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	declare(t, project, `{"plugin":["declared"],"model":"x"}`)
	if err := WriteManagedEntries(project, path, "plugin", []string{"p"}); err != nil {
		t.Fatal(err)
	}
	stale, _, err := InspectStaleParts(project, path, "plugin")
	if err != nil {
		t.Fatal(err)
	}
	if got := object(t, string(stale.Stripped)); !reflect.DeepEqual(got, object(t, `{"plugin":["declared"],"model":"x"}`)) {
		t.Errorf("stripped = %v", got)
	}
}
