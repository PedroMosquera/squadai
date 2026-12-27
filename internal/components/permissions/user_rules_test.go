package permissions

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestMergeClaudePermissions_KeepsRulesBesideAnEntryThatIsNoText(t *testing.T) {
	user := []any{"Read(x)", map[string]any{"note": "mine"}, 1.0}
	overlay := overlayForAgent(domain.AgentClaudeCode)["permissions"]
	merged := mergeClaudePermissions(map[string]any{"deny": user}, overlay).(map[string]any)

	deny := merged["deny"].([]any)
	if len(deny) != len(user)+len(denyPaths) || deny[0] != "Read(x)" {
		t.Fatalf("deny = %v, want the user's %v first and SquadAI's %d rules after", deny, user, len(denyPaths))
	}
	if !slices.Contains(deny, any("Read("+denyPaths[0]+")")) {
		t.Errorf("deny = %v lacks SquadAI's rules", deny)
	}
}

func TestApply_OpenCodeRuleThatIsNoText_IsNotWrittenTwice(t *testing.T) {
	for _, value := range []string{"5", "null", `{"x":"ask"}`} {
		data := applyOpenCode(t, `{"permission":{"bash":{"git push -f*":`+value+`,"ls":"allow"}}}`)
		if n := strings.Count(string(data), `"git push -f*"`); n != 1 || !strings.Contains(string(data), `"sudo rm*": "ask"`) {
			t.Errorf("with %s the rule is there %d times, want once and the others added:\n%s", value, n, data)
		}
	}
}

func TestNoRoom_NamesTheValueInTheWay(t *testing.T) {
	list, word, none := []any{"rm *"}, "deny", ""
	for _, tc := range []struct {
		agent domain.AgentID
		doc   map[string]any
		want  string
	}{
		{domain.AgentClaudeCode, nil, none},
		{domain.AgentClaudeCode, map[string]any{"permissions": nil}, none},
		{domain.AgentClaudeCode, map[string]any{"permissions": map[string]any{"deny": nil, "ask": list}}, none},
		{domain.AgentClaudeCode, map[string]any{"permissions": map[string]any{"allow": word}}, none},
		{domain.AgentClaudeCode, map[string]any{"permissions": word}, `"permissions" is not an object`},
		{domain.AgentClaudeCode, map[string]any{"permissions": map[string]any{"deny": map[string]any{}}}, `"deny" under "permissions" is not a list`},
		{domain.AgentOpenCode, map[string]any{"permission": word}, none},
		{domain.AgentOpenCode, map[string]any{"permission": map[string]any{"bash": word, "read": map[string]any{}}}, none},
		{domain.AgentOpenCode, map[string]any{"permission": list}, `"permission" is not an object`},
		{domain.AgentOpenCode, map[string]any{"permission": map[string]any{"bash": list}}, `"bash" under "permission" is not an object`},
		{domain.AgentVSCodeCopilot, map[string]any{"files.readonlyInclude": map[string]any{"x": true}}, none},
		{domain.AgentVSCodeCopilot, map[string]any{"files.readonlyInclude": list}, `"files.readonlyInclude" is not an object`},
	} {
		if got := noRoom(tc.doc, tc.agent); got != tc.want {
			t.Errorf("%s with %v: %q, want %q", tc.agent, tc.doc, got, tc.want)
		}
	}
}

func TestApply_LeavesAValueThatCameAfterThePlan(t *testing.T) {
	project := t.TempDir()
	path := filepath.Join(project, "settings.json")
	content := `{"permissions":{"deny":"Bash(rm *)"}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	action := domain.PlannedAction{Agent: domain.AgentClaudeCode, Action: domain.ActionUpdate, TargetPath: path}
	if err := (&Installer{projectDir: project}).Apply(action); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != content {
		t.Errorf("the file holds %s, was %s", data, content)
	}
}
