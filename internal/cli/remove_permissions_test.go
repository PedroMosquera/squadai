package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	userAllowRule  = "Bash(npm test)"
	userDenyKey    = "rm -rf *"
	opencodeSchema = "https://opencode.ai/config.json"
)

// removeAfterApply seeds user-owned permission files, runs init, apply twice
// and remove in an isolated home and project, and returns the project dir and
// the remove output.
func removeAfterApply(t *testing.T, claudeSettings, opencodeJSON string) (string, string) {
	t.Helper()
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".state"))
	t.Setenv("PATH", t.TempDir())
	t.Chdir(project)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if claudeSettings != "" {
		writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), claudeSettings)
	}
	if opencodeJSON != "" {
		writeUserFile(t, filepath.Join(project, "opencode.json"), opencodeJSON)
	}

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	for i := 1; i <= 2; i++ {
		out.Reset()
		if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
			t.Fatalf("RunApply #%d: %v\n%s", i, err, out.String())
		}
	}
	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	return project, jsonLines(out.String())
}

// jsonLines keeps only the remove output lines about the user-owned JSON
// files under test, so failure messages stay readable.
func jsonLines(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "settings.json") || strings.Contains(l, "opencode.json") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func readJSONMap(t *testing.T, path string) (map[string]any, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s is not valid JSON after remove: %v\n%s", path, err, data)
	}
	return doc, true
}

func TestApplyThenRemove_C_2_AC_4_UserPermissionsAllowSurvivesInUserCreatedSettings(t *testing.T) {
	const seed = `{
  "permissions": {
    "allow": ["` + userAllowRule + `"]
  }
}
`
	project, out := removeAfterApply(t, seed, "")
	path := filepath.Join(project, ".claude", "settings.json")

	doc, ok := readJSONMap(t, path)
	if !ok {
		t.Fatalf("user-created .claude/settings.json (a file squadai did not create) was deleted by remove\nremove output:\n%s", out)
	}
	want := map[string]any{"permissions": map[string]any{"allow": []any{userAllowRule}}}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf(".claude/settings.json must equal the user's original after remove (only squadai entries stripped)\n got: %v\nwant: %v", doc, want)
	}
}

func TestApplyThenRemove_C_2_AC_4_UserOpencodePermissionDenyRuleSurvives(t *testing.T) {
	const seed = `{
  "$schema": "` + opencodeSchema + `",
  "permission": {"bash": {"` + userDenyKey + `": "deny"}}
}
`
	project, out := removeAfterApply(t, "", seed)
	path := filepath.Join(project, "opencode.json")

	doc, ok := readJSONMap(t, path)
	if !ok {
		t.Fatalf("user-created opencode.json was deleted by remove\nremove output:\n%s", out)
	}
	want := map[string]any{
		"$schema":    opencodeSchema,
		"permission": map[string]any{"bash": map[string]any{userDenyKey: "deny"}},
	}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("opencode.json lost the user's deny rule after remove\n got: %v\nwant: %v\nremove output:\n%s", doc, want, out)
	}
}

// When squadai merges its own permission entries into the user's
// permissions object, remove strips exactly those and nothing else.
func TestApplyThenRemove_C_2_AC_4_StripsOnlySquadaiPermissionEntriesFromUserOwnedKey(t *testing.T) {
	const seed = `{
  "permissions": {
    "allow": ["` + userAllowRule + `", "Read(./docs/**)"],
    "deny": ["Bash(curl *)"]
  },
  "model": "sonnet"
}
`
	project, out := removeAfterApply(t, seed, "")
	doc, ok := readJSONMap(t, filepath.Join(project, ".claude", "settings.json"))
	if !ok {
		t.Fatalf(".claude/settings.json was deleted by remove\nremove output:\n%s", out)
	}
	want := map[string]any{
		"permissions": map[string]any{
			"allow": []any{userAllowRule, "Read(./docs/**)"},
			"deny":  []any{"Bash(curl *)"},
		},
		"model": "sonnet",
	}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("remove must leave user permissions equal in meaning and drop only squadai's\n got: %v\nwant: %v", doc, want)
	}
	if body, _ := os.ReadFile(filepath.Join(project, ".claude", "settings.json")); strings.Contains(string(body), "_squadai") {
		t.Errorf("squadai marker keys remain after remove:\n%s", body)
	}
}

func TestApplyThenRemove_C_2_AC_4_UserCreatedFilesAreNeverDeletedAndPreservedClaimIsTrue(t *testing.T) {
	const claudeSeed = `{"permissions": {"allow": ["` + userAllowRule + `"]}}`
	const ocSeed = `{"$schema": "` + opencodeSchema + `", "permission": {"bash": {"` + userDenyKey + `": "deny"}}}`
	project, out := removeAfterApply(t, claudeSeed, ocSeed)

	for _, rel := range []string{filepath.Join(".claude", "settings.json"), "opencode.json"} {
		if _, err := os.Stat(filepath.Join(project, rel)); err != nil {
			t.Errorf("%s was created by the user and must never be deleted: %v\nremove output:\n%s", rel, err, out)
		}
	}

	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "user content preserved") {
			continue
		}
		file := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "stripped:"))
		file = strings.TrimSpace(strings.TrimSuffix(file, "(user content preserved)"))
		body, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("output claims user content preserved in %s but it cannot be read: %v", file, err)
			continue
		}
		switch filepath.Base(file) {
		case "opencode.json":
			if !strings.Contains(string(body), userDenyKey) {
				t.Errorf("output claims user content preserved in opencode.json but the user's deny rule is gone:\n%s", body)
			}
		case "settings.json":
			if !strings.Contains(string(body), userAllowRule) {
				t.Errorf("output claims user content preserved in settings.json but the user's allow rule is gone:\n%s", body)
			}
		}
	}
}

func TestApplyThenRemove_C_2_AC_4_UserCreatedFileLeftEmptyIsKept(t *testing.T) {
	project, out := removeAfterApply(t, "{}\n", "")
	if _, ok := readJSONMap(t, filepath.Join(project, ".claude", "settings.json")); !ok {
		t.Fatalf("user-created .claude/settings.json was deleted although squadai did not create it\nremove output:\n%s", out)
	}
}
