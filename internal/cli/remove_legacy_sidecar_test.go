package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// legacyPermissionProject applies with user-owned permission files in place,
// then rewrites the sidecar and OpenCode's read rules to what 0.10 wrote: the
// whole permissions and permission keys with no managed_paths.
func legacyPermissionProject(t *testing.T) string {
	t.Helper()
	return legacyPermissionProjectWith(t,
		`{"permissions": {"allow": ["`+userAllowRule+`"], "defaultMode": "plan"}}`,
		`{"$schema": "`+opencodeSchema+`", "permission": {"bash": {"`+userDenyKey+`": "deny"}}}`)
}

func legacyPermissionProjectWith(t *testing.T, claudeSeed, opencodeSeed string) string {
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
	writeUserFile(t, filepath.Join(project, ".claude", "settings.json"), claudeSeed)
	writeUserFile(t, filepath.Join(project, "opencode.json"), opencodeSeed)

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, out.String())
	}

	sidecar := filepath.Join(project, ".squadai", "managed.json")
	raw, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	files := doc["managed_files"].(map[string]any)
	for _, name := range []string{".claude/settings.json", "opencode.json"} {
		entry, ok := files[name].(map[string]any)
		if !ok {
			t.Fatalf("sidecar has no entry for %s:\n%s", name, raw)
		}
		delete(entry, "managed_paths")
	}
	delete(doc, "created_files")
	config := parseJSON(t, readFile(t, "opencode.json"))
	object(config, "permission")["read"] = map[string]any{"**/.aws/credentials": "deny", "**/.ssh/id_*": "deny", "**/secrets/**": "deny", "./.env*": "deny"}
	older, _ := json.MarshalIndent(config, "", "  ")
	writeUserFile(t, filepath.Join(project, "opencode.json"), string(older))
	legacy, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(sidecar, legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	return project
}

func assertLegacyUserEntriesSurvive(t *testing.T, project, removeOut string) {
	t.Helper()
	claude, ok := readJSONMap(t, filepath.Join(project, ".claude", "settings.json"))
	if !ok {
		t.Fatalf(".claude/settings.json deleted\n%s", removeOut)
	}
	perms, _ := claude["permissions"].(map[string]any)
	allow, _ := perms["allow"].([]any)
	if len(allow) != 1 || allow[0] != userAllowRule || perms["defaultMode"] != "plan" {
		t.Errorf("user permissions lost after remove with a legacy record, got %v\n%s", claude, removeOut)
	}
	if _, has := perms["deny"]; has {
		t.Errorf("squadai deny entries were not stripped: %v", perms)
	}

	oc, ok := readJSONMap(t, filepath.Join(project, "opencode.json"))
	if !ok {
		t.Fatalf("opencode.json deleted\n%s", removeOut)
	}
	permission, _ := oc["permission"].(map[string]any)
	bash, _ := permission["bash"].(map[string]any)
	if bash[userDenyKey] != "deny" {
		t.Errorf("user opencode deny rule lost after remove with a legacy record, got %v\n%s", oc, removeOut)
	}
	if _, has := bash["sudo rm*"]; has {
		t.Errorf("squadai bash rules were not stripped: %v", bash)
	}
}

func TestRemove_C_2_AC_4_LegacyWholeKeyRecordKeepsUserPermissionEntries(t *testing.T) {
	project := legacyPermissionProject(t)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	assertLegacyUserEntriesSurvive(t, project, out.String())
}

func TestRemove_C_2_AC_4_LegacyWholeKeyRecordAfterReapplyKeepsUserPermissionEntries(t *testing.T) {
	project := legacyPermissionProject(t)

	var out bytes.Buffer
	if err := RunApply([]string{"--no-review", "--json"}, &out); err != nil {
		t.Fatalf("re-apply: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	assertLegacyUserEntriesSurvive(t, project, out.String())
}

func TestRemove_C_2_AC_4_LegacyWholeKeyRecordNeverClaimsPreservedWhenUserEntriesAreGone(t *testing.T) {
	project := legacyPermissionProject(t)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if !strings.Contains(line, "user content preserved") {
			continue
		}
		if strings.Contains(line, "opencode.json") {
			b, _ := os.ReadFile(filepath.Join(project, "opencode.json"))
			if !strings.Contains(string(b), userDenyKey) {
				t.Errorf("claims user content preserved but the deny rule is gone:\n%s\n%s", line, b)
			}
		}
		if strings.Contains(line, "settings.json") {
			b, _ := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
			if !strings.Contains(string(b), userAllowRule) {
				t.Errorf("claims user content preserved but the allow rule is gone:\n%s\n%s", line, b)
			}
		}
	}
}

// A user rule on a key the overlay also sets, with a different value, is not
// an overlay entry, so a legacy record must not strip it.
func TestRemove_C_2_AC_4_LegacyWholeKeyRecordKeepsUserValueOnAnOverlayKey(t *testing.T) {
	project := legacyPermissionProjectWith(t,
		`{"permissions": {"allow": ["`+userAllowRule+`"]}}`,
		`{"$schema": "`+opencodeSchema+`", "permission": {"bash": {"sudo rm*": "deny"}}}`)

	var out bytes.Buffer
	if err := RunRemove([]string{"--force"}, &out); err != nil {
		t.Fatalf("RunRemove: %v\n%s", err, out.String())
	}
	oc, ok := readJSONMap(t, filepath.Join(project, "opencode.json"))
	if !ok {
		t.Fatalf("opencode.json deleted\n%s", out.String())
	}
	permission, _ := oc["permission"].(map[string]any)
	bash, _ := permission["bash"].(map[string]any)
	if bash["sudo rm*"] != "deny" {
		t.Errorf("user's own value on an overlay key was stripped, got %v", oc)
	}
	if _, has := bash["git rebase*"]; has {
		t.Errorf("overlay-equal bash rule was not stripped: %v", bash)
	}
	if _, has := permission["read"]; has {
		t.Errorf("overlay read rules were not stripped: %v", permission)
	}
}
