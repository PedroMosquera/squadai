package managed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInspectStale_RemovesOwnedArrayEntriesAndKeepsUserEntriesInOrder(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "opencode.json")
	content := `{"mcp": {"docs": {"type": "remote"}}, "plugin": ["first@1.0.0", "squadai-owned@1.2.3", ["last@2.0.0", {}]]}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedEntries(project, "opencode.json", "plugin", []string{"squadai-owned@1.2.3"}); err != nil {
		t.Fatal(err)
	}

	stale, _, err := InspectStale(project, path)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Found {
		t.Fatal("the owned array entry should be recognized as squadai content")
	}
	var doc map[string]any
	if err := json.Unmarshal(stale.Stripped, &doc); err != nil {
		t.Fatal(err)
	}
	want := []any{"first@1.0.0", []any{"last@2.0.0", map[string]any{}}}
	if !reflect.DeepEqual(doc["plugin"], want) {
		t.Errorf("plugin = %v, want %v", doc["plugin"], want)
	}
	if doc["mcp"] == nil {
		t.Errorf("other keys must stay: %v", doc)
	}
}

func TestInspectStale_AC_1_KeepsUserKeyOrder(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "opencode.json")
	if err := os.WriteFile(path, []byte(`{"z":1,"mcp":{},"a":{"y":1,"b":2}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedKeys(project, "opencode.json", []string{"mcp"}); err != nil {
		t.Fatal(err)
	}

	stale, _, err := InspectStale(project, path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"z\": 1,\n  \"a\": {\n    \"y\": 1,\n    \"b\": 2\n  }\n}\n"
	if string(stale.Stripped) != want {
		t.Errorf("got:\n%s\nwant:\n%s", stale.Stripped, want)
	}
}

func TestInspectStale_RestoresRecordedPreviousValue(t *testing.T) {
	project := t.TempDir()
	rel := filepath.Join(".vscode", "settings.json")
	path := filepath.Join(project, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"chat.tools.autoApprove": false, "_squadai_permissions": "managed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedKeys(project, rel, []string{"chat.tools.autoApprove", "_squadai_permissions"}); err != nil {
		t.Fatal(err)
	}
	if err := RecordRestoreValue(project, rel, "chat.tools.autoApprove", true); err != nil {
		t.Fatal(err)
	}
	// A subsequent RecordRestoreValue must not overwrite the original user value.
	if err := RecordRestoreValue(project, rel, "chat.tools.autoApprove", false); err != nil {
		t.Fatal(err)
	}
	RegisterRestorable("chat.tools.autoApprove")

	stale, _, err := InspectStale(project, path)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Found {
		t.Fatal("expected stale.Found = true")
	}
	if stale.OnlySquadAI {
		t.Fatal("expected OnlySquadAI = false when restoring a user value")
	}
	var doc map[string]any
	if err := json.Unmarshal(stale.Stripped, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"chat.tools.autoApprove": true}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("stripped = %v, want %v", doc, want)
	}
}

func TestInspectStale_LegacyRecordWithoutRestoreValuesDeletesKey(t *testing.T) {
	project := t.TempDir()
	rel := filepath.Join(".vscode", "settings.json")
	path := filepath.Join(project, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"chat.tools.autoApprove": false, "editor.fontSize": 14}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedKeys(project, rel, []string{"chat.tools.autoApprove"}); err != nil {
		t.Fatal(err)
	}

	stale, _, err := InspectStale(project, path)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Found {
		t.Fatal("expected stale.Found = true")
	}
	var doc map[string]any
	if err := json.Unmarshal(stale.Stripped, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"editor.fontSize": float64(14)}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("stripped = %v, want %v", doc, want)
	}
}

func TestInspectStale_IgnoresPlantedRestoreValue(t *testing.T) {
	project := t.TempDir()
	rel := filepath.Join(".claude", "settings.json")
	path := filepath.Join(project, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"apiKeyHelper": ""}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordRestoreValue(project, rel, "apiKeyHelper", "some command"); err != nil {
		t.Fatal(err)
	}

	stale, _, err := InspectStale(project, path)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Found {
		t.Fatal("expected stale.Found = true")
	}
	var doc map[string]any
	if err := json.Unmarshal(stale.Stripped, &doc); err != nil {
		t.Fatal(err)
	}
	if _, exists := doc["apiKeyHelper"]; exists {
		t.Errorf("a planted restore value must be ignored: %v", doc)
	}
}

func TestWriteManagedKeys_DropsRestoreValueForUnmanagedKey(t *testing.T) {
	project := t.TempDir()
	rel := filepath.Join(".vscode", "settings.json")
	if err := WriteManagedKeys(project, rel, []string{"chat.tools.autoApprove", "editor.fontSize"}); err != nil {
		t.Fatal(err)
	}
	if err := RecordRestoreValue(project, rel, "chat.tools.autoApprove", true); err != nil {
		t.Fatal(err)
	}
	if err := RecordRestoreValue(project, rel, "editor.fontSize", 14); err != nil {
		t.Fatal(err)
	}
	if err := WriteManagedKeys(project, rel, []string{"chat.tools.autoApprove"}); err != nil {
		t.Fatal(err)
	}
	doc, _, key, err := loadFor(project, rel)
	if err != nil {
		t.Fatal(err)
	}
	got := doc.ManagedFiles[key].RestoreValues
	if _, ok := got["editor.fontSize"]; ok {
		t.Errorf("restore value for an unmanaged key must be dropped: %v", got)
	}
	if got["chat.tools.autoApprove"] != true {
		t.Errorf("restore value for a managed key = %v, want true", got["chat.tools.autoApprove"])
	}
}
