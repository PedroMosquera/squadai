package permissions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/cursor"
	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/adapters/vscode"
	"github.com/PedroMosquera/squadai/internal/adapters/windsurf"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// ─── Interface compliance ───────────────────────────────────────────────────

func TestInstaller_ImplementsInterface(t *testing.T) {
	var _ domain.ComponentInstaller = (*Installer)(nil)
}

func TestInstaller_ID(t *testing.T) {
	inst := New()
	if inst.ID() != domain.ComponentPermissions {
		t.Errorf("ID() = %q, want %q", inst.ID(), domain.ComponentPermissions)
	}
}

// ─── Plan ───────────────────────────────────────────────────────────────────

func TestPlan_EmitsActionsForSupportedAdapters(t *testing.T) {
	tests := []struct {
		name       string
		adapter    domain.Adapter
		wantAction bool
	}{
		{"claude", claude.New(), true},
		{"opencode", opencode.New(), true},
		{"vscode", vscode.New(), true},
		{"cursor", cursor.New(), false},
		{"windsurf", windsurf.New(), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			projectDir := t.TempDir()
			inst := New()
			actions, err := inst.Plan(tc.adapter, "", projectDir)
			if err != nil {
				t.Fatalf("Plan() error: %v", err)
			}

			hasNonSkip := false
			for _, a := range actions {
				if a.Action != domain.ActionSkip {
					hasNonSkip = true
				}
			}

			if tc.wantAction && !hasNonSkip {
				t.Errorf("expected non-skip action for %s, got none", tc.name)
			}
			if !tc.wantAction && hasNonSkip {
				t.Errorf("expected no action for %s, got one", tc.name)
			}
		})
	}
}

func TestPlan_SkipsWhenAlreadyApplied(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	existing := overlayForAgent(domain.AgentClaudeCode)
	existing["someUserKey"], existing[metaKey] = "value", metaValue
	data, _ := json.MarshalIndent(existing, "", "  ")
	if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	inst := New()
	actions, err := inst.Plan(claude.New(), "", projectDir)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}

	if len(actions) == 0 {
		t.Fatal("expected at least one action")
	}
	if actions[0].Action != domain.ActionSkip {
		t.Errorf("expected ActionSkip, got %s", actions[0].Action)
	}
}

// ─── Apply ──────────────────────────────────────────────────────────────────

func TestApply_ClaudeMergesIntoExistingSettings(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Pre-seed with user keys.
	existing := map[string]interface{}{
		"model":      "claude-sonnet-4-5",
		"userCustom": true,
	}
	data, _ := json.MarshalIndent(existing, "", "  ")
	settingsFile := filepath.Join(settingsDir, "settings.json")
	if err := os.WriteFile(settingsFile, data, 0644); err != nil {
		t.Fatal(err)
	}

	inst := New()
	inst.projectDir = projectDir
	action := domain.PlannedAction{
		ID:         "claude-permissions",
		Agent:      domain.AgentClaudeCode,
		Component:  domain.ComponentPermissions,
		Action:     domain.ActionUpdate,
		TargetPath: settingsFile,
	}

	if err := inst.Apply(action); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	result := readJSON(t, settingsFile)

	// User keys preserved.
	if result["model"] != "claude-sonnet-4-5" {
		t.Error("user 'model' key was overwritten")
	}
	if result["userCustom"] != true {
		t.Error("user 'userCustom' key was overwritten")
	}

	// Permissions block present.
	perms, ok := result["permissions"].(map[string]interface{})
	if !ok {
		t.Fatal("expected 'permissions' key with object value")
	}
	deny, _ := perms["deny"].([]any)
	if len(deny) == 0 {
		t.Error("expected deny entries in permissions block")
	}
	ask, _ := perms["ask"].([]any)
	if len(ask) == 0 {
		t.Error("expected ask entries in permissions block")
	}

	// Marker present.
	if result[metaKey] != metaValue {
		t.Error("expected meta marker key to be set")
	}
}

func TestApply_OpenCodeWritesPermissionStructure(t *testing.T) {
	projectDir := t.TempDir()
	settingsFile := filepath.Join(projectDir, "opencode.json")

	inst := New()
	inst.projectDir = projectDir
	action := domain.PlannedAction{
		Agent:      domain.AgentOpenCode,
		Component:  domain.ComponentPermissions,
		Action:     domain.ActionCreate,
		TargetPath: settingsFile,
	}

	if err := inst.Apply(action); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	result := readJSON(t, settingsFile)

	permission, ok := result["permission"].(map[string]interface{})
	if !ok {
		t.Fatal("expected 'permission' key with object value")
	}

	bash, ok := permission["bash"].(map[string]interface{})
	if !ok || len(bash) == 0 {
		t.Error("expected non-empty permission.bash")
	}

	read, ok := permission["read"].(map[string]interface{})
	if !ok || len(read) == 0 {
		t.Error("expected non-empty permission.read")
	}

	for _, cmd := range confirmCommands {
		if bash[cmd] != "ask" {
			t.Errorf("expected bash[%q] = ask", cmd)
		}
	}
	for _, path := range []string{".env*", "**/.env*", "secrets/**", "**/secrets/**", ".aws/credentials", "**/.aws/credentials", ".ssh/id_*", "**/.ssh/id_*"} {
		if read[path] != "deny" {
			t.Errorf("expected read[%q] = deny", path)
		}
	}
}

func TestApply_VSCodeMergesReadonlyInclude(t *testing.T) {
	projectDir := t.TempDir()
	vscodeDir := filepath.Join(projectDir, ".vscode")
	if err := os.MkdirAll(vscodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	settingsFile := filepath.Join(vscodeDir, "settings.json")

	inst := New()
	inst.projectDir = projectDir
	action := domain.PlannedAction{
		Agent:      domain.AgentVSCodeCopilot,
		Component:  domain.ComponentPermissions,
		Action:     domain.ActionCreate,
		TargetPath: settingsFile,
	}

	if err := inst.Apply(action); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	result := readJSON(t, settingsFile)

	if result["chat.tools.autoApprove"] != false {
		t.Error("expected chat.tools.autoApprove = false")
	}

	readonlyInclude, ok := result["files.readonlyInclude"].(map[string]interface{})
	if !ok || len(readonlyInclude) == 0 {
		t.Error("expected non-empty files.readonlyInclude")
	}
	for _, p := range denyPaths {
		if readonlyInclude[p] != true {
			t.Errorf("expected files.readonlyInclude[%q] = true", p)
		}
	}
}

func TestApply_DoesNotOverwriteUserPermissions(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// User already has a custom deny entry.
	existing := map[string]interface{}{
		"permissions": map[string]interface{}{
			"deny": []interface{}{"Read(./custom-secret)"},
			"ask":  []interface{}{"Bash(custom-danger*)"},
		},
	}
	data, _ := json.MarshalIndent(existing, "", "  ")
	settingsFile := filepath.Join(settingsDir, "settings.json")
	if err := os.WriteFile(settingsFile, data, 0644); err != nil {
		t.Fatal(err)
	}

	inst := New()
	inst.projectDir = projectDir
	action := domain.PlannedAction{
		Agent:      domain.AgentClaudeCode,
		Component:  domain.ComponentPermissions,
		Action:     domain.ActionUpdate,
		TargetPath: settingsFile,
	}

	if err := inst.Apply(action); err != nil {
		t.Fatalf("Apply() error: %v", err)
	}

	result := readJSON(t, settingsFile)
	perms, ok := result["permissions"].(map[string]interface{})
	if !ok {
		t.Fatal("expected permissions block")
	}

	deny, _ := perms["deny"].([]any)
	hasUser := false
	for _, d := range deny {
		if d == "Read(./custom-secret)" {
			hasUser = true
		}
	}
	if !hasUser {
		t.Error("user deny entry 'Read(./custom-secret)' was removed")
	}

	// Also has our managed entries.
	hasManagedEntry := false
	for _, d := range deny {
		if d == "Read(./.env*)" {
			hasManagedEntry = true
		}
	}
	if !hasManagedEntry {
		t.Error("managed deny entry 'Read(./.env*)' is missing")
	}
}

// ─── Verify ─────────────────────────────────────────────────────────────────

func TestVerify_DetectsManaged(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	existing := overlayForAgent(domain.AgentClaudeCode)
	existing[metaKey] = metaValue
	for _, missing := range []string{"", "Read(**/secrets/**)"} {
		if missing != "" {
			rules := existing["permissions"].(map[string]any)
			rules["deny"] = slices.DeleteFunc(rules["deny"].([]any), func(r any) bool { return r == missing })
		}
		data, _ := json.MarshalIndent(existing, "", "  ")
		if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), data, 0644); err != nil {
			t.Fatal(err)
		}
		results, err := New().Verify(claude.New(), "", projectDir)
		if err != nil || len(results) != 1 {
			t.Fatalf("Verify() = %+v, %v, want one result", results, err)
		}
		if r := results[0]; r.Passed != (missing == "") || !strings.Contains(r.Message, missing) {
			t.Errorf("without rule %q: %+v", missing, r)
		}
	}
}

func TestVerify_DetectsMissing(t *testing.T) {
	projectDir := t.TempDir()
	// No settings file created.
	results, err := New().Verify(claude.New(), "", projectDir)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if len(results) == 0 {
		t.Fatal("expected verify results")
	}
	if results[0].Passed {
		t.Error("expected Passed=false when file missing")
	}
}

func TestVerify_DetectsMissingMarker(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// File exists but no marker.
	existing := map[string]interface{}{"someKey": "someVal"}
	data, _ := json.MarshalIndent(existing, "", "  ")
	if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), data, 0644); err != nil {
		t.Fatal(err)
	}

	results, err := New().Verify(claude.New(), "", projectDir)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if results[0].Passed {
		t.Error("expected Passed=false when marker absent")
	}
}

// ─── Strip ──────────────────────────────────────────────────────────────────

func TestStrip_RemovesPermissionsBlock(t *testing.T) {
	projectDir := t.TempDir()
	settingsDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(settingsDir, 0755); err != nil {
		t.Fatal(err)
	}
	settingsFile := filepath.Join(settingsDir, "settings.json")

	existing := map[string]interface{}{
		"userKey":     "kept",
		"permissions": map[string]interface{}{"deny": []interface{}{}},
		metaKey:       metaValue,
	}
	data, _ := json.MarshalIndent(existing, "", "  ")
	if err := os.WriteFile(settingsFile, data, 0644); err != nil {
		t.Fatal(err)
	}

	if err := Strip("", settingsFile, domain.AgentClaudeCode); err != nil {
		t.Fatalf("Strip() error: %v", err)
	}

	result := readJSON(t, settingsFile)
	if _, ok := result["permissions"]; ok {
		t.Error("expected 'permissions' key to be removed")
	}
	if _, ok := result[metaKey]; ok {
		t.Error("expected meta key to be removed")
	}
	if result["userKey"] != "kept" {
		t.Error("user key 'userKey' was removed")
	}
}

// ─── Cursor/Windsurf graceful handling ─────────────────────────────────────

func TestPlan_CursorReturnsNoAction(t *testing.T) {
	projectDir := t.TempDir()
	actions, err := New().Plan(cursor.New(), "", projectDir)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	for _, a := range actions {
		if a.Action != domain.ActionSkip {
			t.Errorf("expected no non-skip actions for cursor, got %s", a.Action)
		}
	}
}

func TestPlan_WindsurfReturnsNoAction(t *testing.T) {
	projectDir := t.TempDir()
	actions, err := New().Plan(windsurf.New(), "", projectDir)
	if err != nil {
		t.Fatalf("Plan() error: %v", err)
	}
	for _, a := range actions {
		if a.Action != domain.ActionSkip {
			t.Errorf("expected no non-skip actions for windsurf, got %s", a.Action)
		}
	}
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func readJSON(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("readJSON: %v", err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("readJSON unmarshal: %v", err)
	}
	return out
}

func TestApply_KeepsOtherComponentsOwnershipInSharedFile(t *testing.T) {
	projectDir := t.TempDir()
	if err := managed.WriteManagedEntries(projectDir, "opencode.json", "mcp", []string{"context7"}); err != nil {
		t.Fatal(err)
	}

	inst := New()
	actions, err := inst.Plan(opencode.New(), "", projectDir)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	for _, a := range actions {
		if err := inst.Apply(a); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}

	names, tracked, err := managed.ReadManagedEntries(projectDir, "opencode.json", "mcp")
	if err != nil {
		t.Fatal(err)
	}
	if !tracked || len(names) != 1 || names[0] != "context7" {
		t.Errorf("permissions apply dropped MCP ownership in opencode.json: tracked=%v names=%v", tracked, names)
	}
	keys, err := managed.ReadManagedKeys(projectDir, "opencode.json")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(keys, "permission") || !slices.Contains(keys, "mcp") {
		t.Errorf("managed keys = %v, want both permission and mcp", keys)
	}
}

func applyThenInspect(t *testing.T, adapter domain.Adapter, rel, seed string) map[string]any {
	t.Helper()
	return applyThenEditThenInspect(t, adapter, rel, seed, "")
}

// applyThenEditThenInspect is applyThenInspect with the file replaced by edited
// in between, unless edited is empty.
func applyThenEditThenInspect(t *testing.T, adapter domain.Adapter, rel, seed, edited string) map[string]any {
	t.Helper()
	projectDir := t.TempDir()
	path := filepath.Join(projectDir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := New()
	actions, err := inst.Plan(adapter, "", projectDir)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	for _, a := range actions {
		if err := inst.Apply(a); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}
	if edited != "" {
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stale, _, err := managed.InspectStale(projectDir, path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(stale.Stripped, &out); err != nil {
		t.Fatalf("stripped content is not JSON: %v\n%s", err, stale.Stripped)
	}
	return out
}

func TestApplyThenStrip_C_2_AC_4_UserEntryEqualToOverlayIsNotClaimed(t *testing.T) {
	got := applyThenInspect(t, claude.New(), filepath.Join(".claude", "settings.json"),
		`{"permissions": {"deny": ["Read(./.env*)", "Read(./mine)"]}}`)
	want := map[string]any{"permissions": map[string]any{"deny": []any{"Read(./.env*)", "Read(./mine)"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("strip after apply must return the user's own entries, including one equal to an overlay entry\n got: %v\nwant: %v", got, want)
	}
}

func TestApplyThenStrip_C_2_AC_4_VSCodeUserReadonlyIncludeSurvives(t *testing.T) {
	got := applyThenInspect(t, vscode.New(), filepath.Join(".vscode", "settings.json"),
		`{"files.readonlyInclude": {"**/vendor/**": true}, "editor.fontSize": 14}`)
	want := map[string]any{"files.readonlyInclude": map[string]any{"**/vendor/**": true}, "editor.fontSize": float64(14)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("strip after apply must keep the user's readonlyInclude entries\n got: %v\nwant: %v", got, want)
	}
}

func TestApplyThenStrip_C_2_AC_4_OpenCodeUserRuleInOverlaySectionSurvives(t *testing.T) {
	got := applyThenInspect(t, opencode.New(), "opencode.json",
		`{"permission": {"bash": {"rm -rf *": "deny"}}}`)
	want := map[string]any{"permission": map[string]any{"bash": map[string]any{"rm -rf *": "deny"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("strip after apply must keep the user's permission rules\n got: %v\nwant: %v", got, want)
	}
}

func TestWeakens(t *testing.T) {
	type rules = map[string]any
	for name, tt := range map[string]struct {
		section          string
		rules, bash, own any
		want             bool
	}{
		"allow after a deny of the user":          {"shell", rules{"git *": "allow"}, rules{"git *": "allow", "git push*": "deny"}, rules{"git *": "allow"}, true},
		"ask after a deny of the user":            {"shell", rules{"git push --force*": "ask"}, rules{"git push*": "deny"}, nil, true},
		"allow for everything":                    {"shell", "allow", rules{"git push*": "deny"}, nil, true},
		"nothing in common":                       {"shell", rules{"ls *": "allow"}, rules{"git push*": "deny"}, nil, false},
		"a deny that SquadAI set itself":          {"shell", rules{"git *": "allow"}, rules{"git push*": "deny"}, rules{"git push*": "deny"}, false},
		"another tool":                            {"webfetch", "allow", rules{"git push*": "deny"}, nil, false},
		"its own deny, which bash also has":       {"shell", rules{"git *": "allow", "rm *": "deny"}, rules{"git push*": "deny", "rm *": "deny", "rm x*": "allow"}, nil, true},
		"its own deny, which bash would override": {"shell", rules{"git push -f*": "ask", "ls*": "deny"}, rules{"git push*": "deny", "ls*": "allow"}, rules{"ls*": "allow"}, false},
	} {
		if got := Weakens(tt.section, tt.rules, "bash", tt.bash, tt.own); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestLifts(t *testing.T) {
	const deny, all = `{"permission":{"bash":{"git *":"deny"}}}`, `{}`
	for name, tt := range map[string]struct {
		before, after, own string // the file and, behind a line break, a role in it
		want               bool
	}{
		"weaker behind it":        {deny, `{"permission":{"bash":{"git *":"deny","git log*":"allow"}}}`, all, true},
		"weaker ahead of it":      {deny, `{"permission":{"bash":{"git log*":"allow","git *":"deny"}}}`, all, false},
		"under the other name":    {deny, `{"permission":{"bash":{"git *":"deny"},"shell":"ask"}}`, all, true},
		"a rule for every tool":   {`{"permission":{"*":"ask"}}`, `{"permission":{"*":"ask","webfetch":"allow"}}`, all, true},
		"a word for all":          {`{"permission":"deny"}`, `{"permission":{"*":"deny","webfetch":"allow"}}`, all, true},
		"another tool":            {`{"permission":{"bash":"deny"}}`, `{"permission":{"bash":"deny","webfetch":"allow"}}`, all, false},
		"other commands":          {deny, `{"permission":{"bash":{"git *":"deny","ls":"allow"}}}`, all, false},
		"a rule that is not mine": {deny, `{"permission":{"bash":{"git *":"deny","git log*":"allow"}}}`, deny, false},
		"lost before":             {`{"permission":{"bash":{"git *":"deny","git log*":"allow"}}}`, `{"permission":{"bash":{"git *":"deny","git log*":"allow","ls":"allow"}}}`, all, false},

		"in a role":                      {deny + "\n{}", deny + "\n" + `{"permission":{"bash":"allow"}}`, "{}\n{}", true},
		"in a role before":               {deny + "\n" + `{"permission":{"bash":"allow"}}`, deny + "\n" + `{"permission":{"bash":"allow"}}`, "{}\n{}", false},
		"in a role, over one not mine":   {deny + "\n{}", deny + "\n" + `{"permission":{"bash":"allow"}}`, deny + "\n{}", false},
		"for all, seen from a role":      {deny + "\n{}", `{"permission":{"bash":{"git *":"deny","git log*":"allow"}}}` + "\n{}", "{}\n{}", false},
		"a switch":                       {`{"tools":{"bash":false}}`, `{"tools":{"bash":false},"permission":{"shell":{"ls":"allow"}}}`, all, true},
		"a switch for all, in a role":    {`{"tools":{"*":false}}` + "\n{}", `{"tools":{"*":false}}` + "\n" + `{"permission":{"bash":"ask"}}`, "{}\n{}", true},
		"a switch that is on":            {`{"tools":{"bash":true}}`, `{"tools":{"bash":true},"permission":{"bash":"ask"}}`, all, false},
		"a switch that is not mine":      {`{"tools":{"bash":false}}`, `{"tools":{"bash":false},"permission":{"bash":{"ls":"allow"}}}`, `{"tools":{"bash":false}}`, false},
		"a switch replaced by a deny":    {`{"tools":{"bash":false}}`, `{"tools":{"bash":false},"permission":{"bash":{"rm *":"deny"}}}`, all, true},
		"a switch and the same as rule":  {`{"tools":{"bash":false}}`, `{"tools":{"bash":false},"permission":{"bash":{"*":"deny","rm *":"deny"}}}`, all, false},
		"a switch replaced before":       {`{"tools":{"bash":false},"permission":{"bash":{"rm *":"deny"}}}`, `{"tools":{"bash":false},"permission":{"bash":{"rm *":"deny","dd *":"deny"}}}`, all, false},
		"a switch behind it before":      {`{"tools":{"*":false,"edit":true}}`, `{"tools":{"*":false,"edit":true}}`, all, false},
		"weaker in its place before":     {`{"tools":{"*":false},"permission":{"bash":{"rm *":"allow"}}}`, `{"tools":{"*":false},"permission":{"bash":{"rm *":"ask"}}}`, all, false},
		"stricter in its place before":   {`{"tools":{"*":false},"permission":{"bash":{"rm *":"ask"}}}`, `{"tools":{"*":false},"permission":{"bash":{"rm *":"allow"}}}`, all, true},
		"a switch for another name":      {`{"tools":{"write":false}}`, `{"tools":{"write":false},"permission":{"edit":{"*.md":"deny"}}}`, all, true},
		"a switch, not in the same role": {`{"tools":{"bash":false}}` + "\n{}", `{"tools":{"bash":false}}` + "\n" + `{"permission":{"bash":{"rm *":"deny"}}}`, "{}\n{}", false},
	} {
		t.Run(name, func(t *testing.T) {
			read := func(text string) (sets []RuleSet) {
				for _, object := range strings.Split(text, "\n") {
					doc, err := fileutil.DecodeJSONObject([]byte(object))
					if err != nil {
						t.Fatal(err)
					}
					sets = append(sets, RuleSet{Tools: doc["tools"], Rules: doc["permission"], Order: fileutil.ReadKeyOrder([]byte(object))})
				}
				return sets
			}
			before, after := read(tt.before), read(tt.after)
			for i, own := range read(tt.own) {
				after[i].OwnTools, after[i].OwnRules = []any{own.Tools}, []any{own.Rules}
			}
			if got := Lifts(before, after); got != tt.want {
				t.Errorf("Lifts = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestApplyThenStrip_OpenCodeScalarSectionSurvives(t *testing.T) {
	got := applyThenInspect(t, opencode.New(), "opencode.json",
		`{"permission": {"bash": "ask", "edit": "deny"}}`)
	// Sections the overlay extends are spelled out as "*" rules; sections the
	// overlay leaves alone keep their scalar.
	want := map[string]any{"permission": map[string]any{"bash": map[string]any{"*": "ask"}, "edit": "deny"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("strip after apply must preserve opencode scalar permission sections\n got: %v\nwant: %v", got, want)
	}
}

func TestApplyThenStrip_VSCodeAutoApproveOfTheUserStays(t *testing.T) {
	projectDir := t.TempDir()
	path := filepath.Join(projectDir, ".vscode", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"chat.tools.autoApprove": true}`), 0o644); err != nil {
		t.Fatal(err)
	}

	inst := New()
	actions, err := inst.Plan(vscode.New(), "", projectDir)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(actions))
	}
	if !strings.Contains(actions[0].Description, "true") {
		t.Errorf("plan Description should name previous value 'true', got %q", actions[0].Description)
	}
	if err := inst.Apply(actions[0]); err != nil {
		t.Fatalf("apply: %v", err)
	}

	applied := readJSON(t, path)
	if applied["chat.tools.autoApprove"] != true {
		t.Errorf("after apply: chat.tools.autoApprove = %v, want the user's true", applied["chat.tools.autoApprove"])
	}

	stale, _, err := managed.InspectStale(projectDir, path)
	if err != nil {
		t.Fatal(err)
	}
	var stripped map[string]any
	if err := json.Unmarshal(stale.Stripped, &stripped); err != nil {
		t.Fatalf("stripped content is not JSON: %v\n%s", err, stale.Stripped)
	}
	want := map[string]any{"chat.tools.autoApprove": true}
	if !reflect.DeepEqual(stripped, want) {
		t.Errorf("strip after apply must leave the user's chat.tools.autoApprove=true\n got: %v\nwant: %v", stripped, want)
	}
}

func TestApplyThenStrip_VSCodeNoPriorAutoApproveRemovesKey(t *testing.T) {
	got := applyThenInspect(t, vscode.New(), filepath.Join(".vscode", "settings.json"),
		`{"editor.fontSize": 14}`)
	if _, exists := got["chat.tools.autoApprove"]; exists {
		t.Errorf("expected chat.tools.autoApprove to be removed when user had no prior value, got %v", got)
	}
	want := map[string]any{"editor.fontSize": float64(14)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("strip after apply must leave only user keys\n got: %v\nwant: %v", got, want)
	}
}

func TestPlan_DescriptionNamesKeptValues(t *testing.T) {
	t.Run("vscode autoApprove kept", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, ".vscode", "settings.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{"chat.tools.autoApprove": true}`), 0o644); err != nil {
			t.Fatal(err)
		}

		actions, err := New().Plan(vscode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if len(actions) != 1 {
			t.Fatalf("expected 1 action, got %d", len(actions))
		}
		desc := actions[0].Description
		if !strings.Contains(desc, "chat.tools.autoApprove=true kept") {
			t.Errorf("vscode Description = %q, want it to say that chat.tools.autoApprove=true stays", desc)
		}
	})

	t.Run("opencode scalar section kept", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, "opencode.json")
		if err := os.WriteFile(path, []byte(`{"permission": {"bash": "ask", "edit": "deny"}}`), 0o644); err != nil {
			t.Fatal(err)
		}

		actions, err := New().Plan(opencode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if len(actions) != 1 {
			t.Fatalf("expected 1 action, got %d", len(actions))
		}
		desc := actions[0].Description
		if !strings.Contains(desc, "bash") || !strings.Contains(desc, "ask") {
			t.Errorf("opencode Description = %q, want it to name bash and ask", desc)
		}
	})
}

func TestJSONNote_EscapesWhatATerminalActsOn(t *testing.T) {
	if got, want := jsonNote("a\u001b[31m\n\u009b\u202e\u00e9"), `"a\u001b[31m\n\u009b\u202e`+"\u00e9\""; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// OpenCode reads a bare word as a rule for "*".
func TestApply_OpenCodeStringPermissionKeepsSafetyRules(t *testing.T) {
	applyPlan := func(t *testing.T, projectDir string) {
		inst := New()
		actions, err := inst.Plan(opencode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		for _, a := range actions {
			if err := inst.Apply(a); err != nil {
				t.Fatalf("apply: %v", err)
			}
		}
	}

	t.Run("allow word keeps the safety rules", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, "opencode.json")
		if err := os.WriteFile(path, []byte(`{"permission": {"bash": "allow"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		applyPlan(t, projectDir)
		perm := readJSON(t, path)["permission"]
		sections, _ := perm.(map[string]interface{})
		if len(sections) == 0 {
			t.Fatalf("permission = %v, want a rule map", perm)
		}
		keys := map[string]bool{}
		for _, value := range sections {
			if rules, isMap := value.(map[string]interface{}); isMap {
				for rule := range rules {
					keys[rule] = true
				}
			}
		}
		if !keys["git push --force*"] || !keys[".env*"] {
			t.Errorf("safety rules missing after apply: %v", sections)
		}
	})

	t.Run("deny word does not get weaker ask rules", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, "opencode.json")
		if err := os.WriteFile(path, []byte(`{"permission": "deny"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		applyPlan(t, projectDir)
		perm, err := json.Marshal(readJSON(t, path)["permission"])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(perm), "ask") {
			t.Errorf("an ask rule must not follow a deny: %s", perm)
		}
	})
}

func TestPlan_DescriptionEscapesMultiLineValues(t *testing.T) {
	t.Run("opencode section value", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, "opencode.json")
		// The JSON escape \n in the seed is a real newline in the value.
		seed := `{"permission": {"bash": "ask\n  update   run: some command"}}`
		if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
			t.Fatal(err)
		}
		actions, err := New().Plan(opencode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		desc := actions[0].Description
		if strings.Contains(desc, "\n") {
			t.Errorf("Description must stay one line, got %q", desc)
		}
		if !strings.Contains(desc, `\n`) {
			t.Errorf("Description must escape the newline, got %q", desc)
		}
	})

	t.Run("vscode scalar value", func(t *testing.T) {
		projectDir := t.TempDir()
		path := filepath.Join(projectDir, ".vscode", "settings.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		seed := `{"chat.tools.autoApprove": "a\nb"}`
		if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
			t.Fatal(err)
		}
		actions, err := New().Plan(vscode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		if strings.Contains(actions[0].Description, "\n") {
			t.Errorf("Description must stay one line, got %q", actions[0].Description)
		}
	})
}

func TestApplyThenStrip_VSCodeReapplyDoesNotClaimSquadAIValue(t *testing.T) {
	projectDir := t.TempDir()
	rel := filepath.Join(".vscode", "settings.json")
	path := filepath.Join(projectDir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"editor.fontSize": 14}`), 0o644); err != nil {
		t.Fatal(err)
	}

	inst := New()
	applyPlan := func() {
		actions, err := inst.Plan(vscode.New(), "", projectDir)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		for _, a := range actions {
			if err := inst.Apply(a); err != nil {
				t.Fatalf("apply: %v", err)
			}
		}
	}
	applyPlan()

	// Delete only the marker, keep the rest of the file, then apply again.
	doc := readJSON(t, path)
	delete(doc, "_squadai_permissions")
	updated, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, updated, 0o644); err != nil {
		t.Fatal(err)
	}
	applyPlan()

	stale, _, err := managed.InspectStale(projectDir, path)
	if err != nil {
		t.Fatal(err)
	}
	var stripped map[string]any
	if err := json.Unmarshal(stale.Stripped, &stripped); err != nil {
		t.Fatalf("stripped content is not JSON: %v\n%s", err, stale.Stripped)
	}
	if _, exists := stripped["chat.tools.autoApprove"]; exists {
		t.Errorf("strip must not rewrite SquadAI's value as the user's: %v", stripped)
	}
}

func TestPermissions_OnlyTheRuleThatTheSetupAsksForStaysBesideASwitch(t *testing.T) {
	for effect, stays := range map[string]bool{"ask": true, "allow": false} {
		t.Run(effect, func(t *testing.T) {
			project := t.TempDir()
			path := filepath.Join(project, "opencode.json")
			inst := New()
			inst.Declared(map[string]domain.AdapterConfig{"opencode": {Settings: map[string]any{
				"permission": map[string]any{"bash": map[string]any{"sudo rm*": effect}},
			}}})
			apply := func() (doc map[string]any) {
				t.Helper()
				actions, err := inst.Plan(opencode.New(), "", project)
				if err != nil {
					t.Fatal(err)
				}
				for _, action := range actions {
					action.ProjectDir = project
					if err := inst.Apply(action); err != nil {
						t.Fatal(err)
					}
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				return doc
			}
			doc := apply()
			doc["tools"] = map[string]any{"*": false}
			data, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			permission, _ := apply()["permission"].(map[string]any)
			rules, _ := permission["bash"].(map[string]any)
			if _, there := rules["sudo rm*"]; there != stays || len(rules) > 1 {
				t.Errorf("the setup asks for %q, bash has %v", effect, rules)
			}
		})
	}
}
