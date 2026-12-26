package managed

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// applyEnv writes the declared variables into have as one apply does, and
// returns the record it leaves.
func applyEnv(t *testing.T, declared, have map[string]any) string {
	t.Helper()
	project := t.TempDir()
	m, err := MergeSettings(project, "settings.json", []string{"env"}, map[string]any{"env": declared}, map[string]any{"env": have}, SettingsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordSettings(project, "settings.json", m); err != nil {
		t.Fatal(err)
	}
	if err := WriteEntryFields(project, "mcp.json", "mcpServers", map[string]EntryFields{
		"one": EntryFields{}.With(map[string]any{"command": "npx"}, map[string]any{"command": "npx", "env.A": declared["SAME"]}),
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(SidecarPath(project))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSettleConflict_KeepsWhatBothSidesKnowOfSettingsAndServers(t *testing.T) {
	ours := applyEnv(t, map[string]any{"OURS": "1", "SAME": "a", "FOUND": "x"}, map[string]any{"USER": "u"})
	theirs := applyEnv(t, map[string]any{"THEIRS": "2", "SAME": "b", "FOUND": "x"}, map[string]any{"FOUND": "x"})

	project := t.TempDir()
	path := SidecarPath(project)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<<<<<<< HEAD\n"+ours+"=======\n"+theirs+">>>>>>> theirs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SettleConflict(project); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || !json.Valid(data) {
		t.Fatalf("%v:\n%s", err, data)
	}

	have := map[string]any{"OURS": "1", "THEIRS": "2", "SAME": "a", "FOUND": "x", "USER": "u"}
	m, err := MergeSettings(project, "settings.json", []string{"env"}, nil, map[string]any{"env": have}, SettingsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"env": map[string]any{"FOUND": "x", "USER": "u"}}; !same(m.Values, want) {
		t.Errorf("after the setup drops every variable: %v, want %v", m.Values, want)
	}
	if !slices.Contains(m.Unsure, "env.FOUND") {
		t.Errorf("unsure = %v, want env.FOUND in it", m.Unsure)
	}

	fields, err := ReadEntryFields(project, "mcp.json", "mcpServers")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"a", "b"} {
		if !fields["one"].Wrote("env.A", value) {
			t.Errorf("the record no longer says that SquadAI wrote %q", value)
		}
	}
}

func TestSettleConflict_KeepsTheFilesThatOnlyOneSideWrote(t *testing.T) {
	side := func(own string) string {
		project := t.TempDir()
		for name, content := range map[string]string{"both.md": "both", own: own} {
			if err := TrackCreatedFile(project, name); err != nil {
				t.Fatal(err)
			}
			if err := RecordContents(project, map[string][]byte{filepath.Join(project, name): []byte(content)}); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(SidecarPath(project))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	project := t.TempDir()
	path := SidecarPath(project)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("<<<<<<< HEAD\n"+side("ours.md")+"=======\n"+side("theirs.md")+">>>>>>> theirs\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SettleConflict(project); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"both.md": "both", "ours.md": "ours.md", "theirs.md": "theirs.md"} {
		record, err := CompareContent(project, filepath.Join(project, name), []byte(content))
		if err != nil || !record.Created || !record.Same {
			t.Errorf("%s: record = %+v, %v; want it created with the same content", name, record, err)
		}
	}
}
