package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOlderRecord_KeepsWhatTheUserAddedToDeclaredSettings(t *testing.T) {
	rel := filepath.Join(".claude", "settings.json")
	setAdapter := func(project string, on bool) {
		editProjectConfig(t, project, func(cfg map[string]any) {
			cfg["components"].(map[string]any)["settings"] = map[string]any{"enabled": true}
			cfg["adapters"].(map[string]any)["claude-code"] = map[string]any{"enabled": on, "settings": map[string]any{
				"env":     map[string]any{"DECLARED": "1"},
				"sandbox": map[string]any{"enabled": true},
			}}
		})
	}
	for name, remove := range map[string]func(project string){
		"remove":              func(string) { mustRun(t, runRemove, "--force") },
		"remove for the tool": func(string) { mustRun(t, runRemove, "--agent=claude-code", "--force") },
		"tool switched off": func(project string) {
			setAdapter(project, false)
			mustRun(t, runApply, "--no-review", "--json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := setupHooksProject(t, nil)
			setAdapter(project, true)
			mustRun(t, runApply, "--no-review", "--json")

			settings := readExact(t, filepath.Join(project, rel)).(map[string]any)
			settings["env"].(map[string]any)["MINE"] = "x"
			settings["sandbox"].(map[string]any)["mine"] = true
			data, err := json.Marshal(settings)
			if err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, filepath.Join(project, rel), string(data))

			// The record as versions up to 0.11.0 wrote it.
			path := filepath.Join(project, ".squadai", "managed.json")
			record := readExact(t, path).(map[string]any)
			entry := record["managed_files"].(map[string]any)[rel].(map[string]any)
			delete(entry, "settings")
			delete(object(entry, "managed_entries"), "env")
			entry["managed_keys"] = append(entry["managed_keys"].([]any), "env", "sandbox")
			if data, err = json.Marshal(record); err != nil {
				t.Fatal(err)
			}
			writeUserFile(t, path, string(data))

			remove(project)
			if data, err = os.ReadFile(filepath.Join(project, rel)); err != nil {
				t.Fatal(err)
			}
			left := parseJSON(t, string(data))
			if env := object(left, "env"); env["MINE"] != "x" || env["DECLARED"] != nil {
				t.Errorf("env = %v, want only what the user added", env)
			}
			if sandbox := object(left, "sandbox"); sandbox["mine"] != true || sandbox["enabled"] != nil {
				t.Errorf("sandbox = %v, want only what the user added", sandbox)
			}
		})
	}
}
