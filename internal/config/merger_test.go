package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// ─── Merge precedence tests ─────────────────────────────────────────────────

func TestMerge_AllNil_ReturnsDefaults(t *testing.T) {
	merged := Merge(nil, nil, nil)

	if merged.Mode != domain.ModePersonal {
		t.Errorf("Mode = %q, want %q", merged.Mode, domain.ModePersonal)
	}
	if len(merged.Adapters) != 0 {
		t.Errorf("Adapters count = %d, want 0", len(merged.Adapters))
	}
	if len(merged.Components) != 0 {
		t.Errorf("Components count = %d, want 0", len(merged.Components))
	}
	if merged.Paths.BackupDir != "~/.squadai/backups" {
		t.Errorf("BackupDir = %q, want default", merged.Paths.BackupDir)
	}
	if len(merged.Violations) != 0 {
		t.Errorf("Violations = %v, want empty", merged.Violations)
	}
}

func TestMerge_UserOnly_SetsUserValues(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode":    {Enabled: true},
			"claude-code": {Enabled: true},
		},
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Paths: domain.PathsConfig{
			BackupDir: "/custom/backups",
		},
	}

	merged := Merge(user, nil, nil)

	if merged.Mode != domain.ModePersonal {
		t.Errorf("Mode = %q, want %q", merged.Mode, domain.ModePersonal)
	}
	if !merged.Adapters["opencode"].Enabled {
		t.Error("opencode adapter should be enabled")
	}
	if !merged.Adapters["claude-code"].Enabled {
		t.Error("claude-code adapter should be enabled")
	}
	if !merged.Components["memory"].Enabled {
		t.Error("memory component should be enabled")
	}
	if merged.Paths.BackupDir != "/custom/backups" {
		t.Errorf("BackupDir = %q, want /custom/backups", merged.Paths.BackupDir)
	}
}

func TestMerge_ProjectOverridesUser(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: false},
		},
	}
	project := &domain.ProjectConfig{
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "project-template",
		},
	}

	merged := Merge(user, project, nil)

	if !merged.Components["memory"].Enabled {
		t.Error("project should override user: memory should be enabled")
	}
	if merged.Copilot.InstructionsTemplate != "project-template" {
		t.Errorf("InstructionsTemplate = %q, want %q", merged.Copilot.InstructionsTemplate, "project-template")
	}
}

func TestMerge_PolicyOverridesAll(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: false},
		},
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: false},
		},
	}
	project := &domain.ProjectConfig{
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "project-template",
		},
	}
	policy := &domain.PolicyConfig{
		Mode: domain.ModeTeam,
		Locked: []string{
			"adapters.opencode.enabled",
			"components.memory.enabled",
			"copilot.instructions_template",
		},
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
			Components: map[string]domain.ComponentConfig{
				"memory": {Enabled: true},
			},
			Copilot: domain.CopilotConfig{
				InstructionsTemplate: "policy-template",
			},
		},
	}

	merged := Merge(user, project, policy)

	if merged.Mode != domain.ModeTeam {
		t.Errorf("Mode = %q, want %q (policy should override)", merged.Mode, domain.ModeTeam)
	}
	if !merged.Adapters["opencode"].Enabled {
		t.Error("policy should enforce opencode enabled")
	}
	if !merged.Components["memory"].Enabled {
		t.Error("policy should enforce memory enabled")
	}
	if merged.Copilot.InstructionsTemplate != "policy-template" {
		t.Errorf("InstructionsTemplate = %q, want %q", merged.Copilot.InstructionsTemplate, "policy-template")
	}
}

// ─── Violation recording tests ──────────────────────────────────────────────

func TestMerge_RecordsViolation_WhenUserConflictsWithLockedAdapter(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: false}, // conflicts with locked true
		},
	}
	policy := &domain.PolicyConfig{
		Mode: domain.ModeTeam,
		Locked: []string{
			"adapters.opencode.enabled",
		},
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
		},
	}

	merged := Merge(user, nil, policy)

	if len(merged.Violations) == 0 {
		t.Fatal("expected at least one violation, got none")
	}
	found := false
	for _, v := range merged.Violations {
		if strings.Contains(v, "adapters.opencode.enabled") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected violation about adapters.opencode.enabled, got: %v", merged.Violations)
	}
}

func TestMerge_RecordsViolation_WhenProjectConflictsWithLockedCopilot(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
	}
	project := &domain.ProjectConfig{
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "project-override",
		},
	}
	policy := &domain.PolicyConfig{
		Mode: domain.ModeTeam,
		Locked: []string{
			"copilot.instructions_template",
		},
		Required: domain.RequiredBlock{
			Copilot: domain.CopilotConfig{
				InstructionsTemplate: "locked-template",
			},
		},
	}

	merged := Merge(user, project, policy)

	if merged.Copilot.InstructionsTemplate != "locked-template" {
		t.Errorf("InstructionsTemplate = %q, want %q", merged.Copilot.InstructionsTemplate, "locked-template")
	}
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for copilot.instructions_template, got none")
	}
}

func TestMerge_NoViolation_WhenValuesMatch(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModeTeam,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: true}, // matches policy
		},
	}
	policy := &domain.PolicyConfig{
		Mode: domain.ModeTeam,
		Locked: []string{
			"adapters.opencode.enabled",
		},
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
		},
	}

	merged := Merge(user, nil, policy)

	if len(merged.Violations) != 0 {
		t.Errorf("expected no violations when values match, got: %v", merged.Violations)
	}
}

func TestMerge_NoViolation_WhenFieldNotLocked(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: false},
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{}, // nothing locked
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
		},
	}

	merged := Merge(user, nil, policy)

	// Policy required still wins, but no violation since field is not locked
	if !merged.Adapters["opencode"].Enabled {
		t.Error("policy required should still apply")
	}
	if len(merged.Violations) != 0 {
		t.Errorf("expected no violations when field is not locked, got: %v", merged.Violations)
	}
}

// ─── Policy-only merge tests ────────────────────────────────────────────────

func TestMerge_PolicyOnly_NoUserOrProject(t *testing.T) {
	policy := domain.DefaultPolicyConfig()

	merged := Merge(nil, nil, policy)

	if merged.Mode != domain.ModeTeam {
		t.Errorf("Mode = %q, want %q", merged.Mode, domain.ModeTeam)
	}
	if !merged.Adapters["opencode"].Enabled {
		t.Error("opencode should be enabled from policy required block")
	}
	if !merged.Components["memory"].Enabled {
		t.Error("memory should be enabled from policy required block")
	}
}

// ─── buildLockedSet tests ───────────────────────────────────────────────────

func TestBuildLockedSet_TrimWhitespace(t *testing.T) {
	set := buildLockedSet([]string{"  foo.bar  ", "baz.qux"})

	if _, ok := set["foo.bar"]; !ok {
		t.Error("expected trimmed key 'foo.bar' in set")
	}
	if _, ok := set["baz.qux"]; !ok {
		t.Error("expected 'baz.qux' in set")
	}
	if len(set) != 2 {
		t.Errorf("set size = %d, want 2", len(set))
	}
}

func TestBuildLockedSet_Empty(t *testing.T) {
	set := buildLockedSet(nil)
	if len(set) != 0 {
		t.Errorf("set size = %d, want 0 for nil input", len(set))
	}
}

// ─── Deep settings merge tests ──────────────────────────────────────────────

func TestMerge_AdapterSettings_UserCarriedThrough(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model":      "anthropic/claude-sonnet-4-5",
					"autoupdate": true,
				},
			},
		},
	}

	merged := Merge(user, nil, nil)

	ac := merged.Adapters["opencode"]
	if ac.Settings["model"] != "anthropic/claude-sonnet-4-5" {
		t.Errorf("model = %v, want anthropic/claude-sonnet-4-5", ac.Settings["model"])
	}
	if ac.Settings["autoupdate"] != true {
		t.Errorf("autoupdate = %v, want true", ac.Settings["autoupdate"])
	}
}

func TestMerge_AdapterSettings_ProjectOverridesUser(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model":      "anthropic/claude-sonnet-4-5",
					"autoupdate": true,
				},
			},
		},
	}
	project := &domain.ProjectConfig{
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model": "anthropic/claude-opus-4",
				},
			},
		},
	}

	merged := Merge(user, project, nil)

	ac := merged.Adapters["opencode"]
	// model overridden by project
	if ac.Settings["model"] != "anthropic/claude-opus-4" {
		t.Errorf("model = %v, want anthropic/claude-opus-4", ac.Settings["model"])
	}
	// autoupdate preserved from user
	if ac.Settings["autoupdate"] != true {
		t.Errorf("autoupdate = %v, want true (preserved from user)", ac.Settings["autoupdate"])
	}
}

func TestMerge_AdapterSettings_PolicyOverridesAll(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model":      "user-model",
					"autoupdate": true,
				},
			},
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{"adapters.opencode.settings.model"},
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {
					Enabled: true,
					Settings: map[string]interface{}{
						"model": "policy-model",
					},
				},
			},
		},
	}

	merged := Merge(user, nil, policy)

	ac := merged.Adapters["opencode"]
	if ac.Settings["model"] != "policy-model" {
		t.Errorf("model = %v, want policy-model", ac.Settings["model"])
	}
	// autoupdate preserved from user (not in policy)
	if ac.Settings["autoupdate"] != true {
		t.Errorf("autoupdate = %v, want true (preserved from user)", ac.Settings["autoupdate"])
	}
	// Should record a violation for locked settings field
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for locked settings field")
	}
	found := false
	for _, v := range merged.Violations {
		if strings.Contains(v, "adapters.opencode.settings.model") {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected violation about adapters.opencode.settings.model, got: %v", merged.Violations)
	}
}

func TestMerge_ComponentSettings_DeepMerge(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Components: map[string]domain.ComponentConfig{
			"memory": {
				Enabled: true,
				Settings: map[string]interface{}{
					"depth": float64(10),
				},
			},
		},
	}
	project := &domain.ProjectConfig{
		Components: map[string]domain.ComponentConfig{
			"memory": {
				Enabled: true,
				Settings: map[string]interface{}{
					"format": "markdown",
				},
			},
		},
	}

	merged := Merge(user, project, nil)

	cc := merged.Components["memory"]
	if cc.Settings["depth"] != float64(10) {
		t.Errorf("depth = %v, want 10 (preserved from user)", cc.Settings["depth"])
	}
	if cc.Settings["format"] != "markdown" {
		t.Errorf("format = %v, want markdown (from project)", cc.Settings["format"])
	}
}

func TestMerge_NilSettings_NoNilPointerPanic(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: true}, // nil settings
		},
	}
	project := &domain.ProjectConfig{
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model": "test",
				},
			},
		},
	}

	// Should not panic
	merged := Merge(user, project, nil)

	if merged.Adapters["opencode"].Settings["model"] != "test" {
		t.Error("settings should be populated from project even when user has nil settings")
	}
}

// ─── New config sections merge tests ────────────────────────────────────────

func TestMerge_ProjectRules_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Rules: domain.RulesConfig{
			TeamStandards: "## Team Standards\n\n- Use Go 1.24+",
		},
	}

	merged := Merge(nil, project, nil)

	if merged.Rules.TeamStandards != "## Team Standards\n\n- Use Go 1.24+" {
		t.Errorf("TeamStandards = %q, want expected content", merged.Rules.TeamStandards)
	}
}

func TestMerge_PolicyRules_OverrideProject(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Rules: domain.RulesConfig{
			TeamStandards: "project standards",
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{"rules.team_standards"},
		Required: domain.RequiredBlock{
			Rules: domain.RulesConfig{
				TeamStandards: "policy standards",
			},
		},
	}

	merged := Merge(nil, project, policy)

	if merged.Rules.TeamStandards != "policy standards" {
		t.Errorf("TeamStandards = %q, want 'policy standards'", merged.Rules.TeamStandards)
	}
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for locked rules.team_standards")
	}
}

func TestMerge_ProjectAgents_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Code reviewer", Mode: "subagent", Prompt: "Review"},
		},
	}

	merged := Merge(nil, project, nil)

	if len(merged.Agents) != 1 {
		t.Fatalf("Agents count = %d, want 1", len(merged.Agents))
	}
	if merged.Agents["reviewer"].Description != "Code reviewer" {
		t.Error("reviewer agent description mismatch")
	}
}

func TestMerge_PolicyAgents_Override(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Project reviewer", Mode: "subagent", Prompt: "Review"},
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{"agents.reviewer"},
		Required: domain.RequiredBlock{
			Agents: map[string]domain.AgentDef{
				"reviewer": {Description: "Policy reviewer", Mode: "subagent", Prompt: "Review per policy"},
			},
		},
	}

	merged := Merge(nil, project, policy)

	if merged.Agents["reviewer"].Description != "Policy reviewer" {
		t.Errorf("reviewer Description = %q, want 'Policy reviewer'", merged.Agents["reviewer"].Description)
	}
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for locked agents.reviewer")
	}
}

func TestMerge_ProjectMCP_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		MCP: map[string]domain.MCPServerDef{
			"context7": {Type: "remote", URL: "https://mcp.context7.com/mcp", Enabled: true},
		},
	}

	merged := Merge(nil, project, nil)

	if len(merged.MCP) != 1 {
		t.Fatalf("MCP count = %d, want 1", len(merged.MCP))
	}
	if merged.MCP["context7"].URL != "https://mcp.context7.com/mcp" {
		t.Error("context7 URL mismatch")
	}
}

func TestMerge_PolicyMCP_Override(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		MCP: map[string]domain.MCPServerDef{
			"sentry": {Type: "remote", URL: "https://project-url.com", Enabled: true},
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{"mcp.sentry"},
		Required: domain.RequiredBlock{
			MCP: map[string]domain.MCPServerDef{
				"sentry": {Type: "remote", URL: "https://policy-url.com", Enabled: true},
			},
		},
	}

	merged := Merge(nil, project, policy)

	if merged.MCP["sentry"].URL != "https://policy-url.com" {
		t.Errorf("sentry URL = %q, want policy URL", merged.MCP["sentry"].URL)
	}
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for locked mcp.sentry")
	}
}

func TestMerge_ProjectSkillsAndCommands_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Skills: map[string]domain.SkillDef{
			"release": {Description: "Generate release notes", Content: "content"},
		},
		Commands: map[string]domain.CommandDef{
			"test": {Description: "Run tests"},
		},
	}

	merged := Merge(nil, project, nil)

	if len(merged.Skills) != 1 {
		t.Fatalf("Skills count = %d, want 1", len(merged.Skills))
	}
	if len(merged.Commands) != 1 {
		t.Fatalf("Commands count = %d, want 1", len(merged.Commands))
	}
}

func TestMerge_ProjectMeta_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Meta: domain.ProjectMeta{
			Name:     "my-project",
			Language: "Go",
		},
	}

	merged := Merge(nil, project, nil)

	if merged.Meta.Name != "my-project" {
		t.Errorf("Meta.Name = %q, want my-project", merged.Meta.Name)
	}
	if merged.Meta.Language != "Go" {
		t.Errorf("Meta.Language = %q, want Go", merged.Meta.Language)
	}
}

func TestMerge_CopilotCustomContent_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "custom",
			CustomContent:        "## My Custom Instructions",
		},
	}

	merged := Merge(nil, project, nil)

	if merged.Copilot.CustomContent != "## My Custom Instructions" {
		t.Errorf("CustomContent = %q, want '## My Custom Instructions'", merged.Copilot.CustomContent)
	}
}

// ─── Settings isolation tests ───────────────────────────────────────────────

// ─── Methodology/Team/Plugins merge tests ───────────────────────────────────

func TestMerge_ProjectMethodology_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version:     1,
		Methodology: domain.MethodologyTDD,
	}

	merged := Merge(nil, project, nil)

	if merged.Methodology != domain.MethodologyTDD {
		t.Errorf("Methodology = %q, want %q", merged.Methodology, domain.MethodologyTDD)
	}
}

func TestMerge_ProjectTeam_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Team: map[string]domain.TeamRole{
			"brainstormer": {Description: "Brainstorm ideas", Mode: "subagent"},
			"implementer":  {Description: "Implement code", Mode: "inline", DelegatesTo: []string{"brainstormer"}},
		},
	}

	merged := Merge(nil, project, nil)

	if len(merged.Team) != 2 {
		t.Fatalf("Team count = %d, want 2", len(merged.Team))
	}
	if merged.Team["brainstormer"].Description != "Brainstorm ideas" {
		t.Error("brainstormer description mismatch")
	}
	if merged.Team["implementer"].Mode != "inline" {
		t.Error("implementer mode mismatch")
	}
	if len(merged.Team["implementer"].DelegatesTo) != 1 || merged.Team["implementer"].DelegatesTo[0] != "brainstormer" {
		t.Error("implementer DelegatesTo mismatch")
	}
}

func TestMerge_ProjectTeam_DeepCopied(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Team: map[string]domain.TeamRole{
			"reviewer": {Description: "Review", Mode: "subagent", DelegatesTo: []string{"a", "b"}},
		},
	}

	merged := Merge(nil, project, nil)

	// Mutate the merged copy — original should be unaffected.
	merged.Team["reviewer"] = domain.TeamRole{Description: "Mutated"}

	if project.Team["reviewer"].Description != "Review" {
		t.Error("merge should deep-copy team roles, not alias")
	}
}

func TestMerge_ProjectPlugins_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Plugins: map[string]domain.PluginDef{
			"superpowers": {
				Description:     "Claude superpowers",
				Enabled:         true,
				SupportedAgents: []string{"claude-code"},
				InstallMethod:   "claude_plugin",
				PluginID:        "superpowers@claude-plugins-official",
			},
		},
	}

	merged := Merge(nil, project, nil)

	if len(merged.Plugins) != 1 {
		t.Fatalf("Plugins count = %d, want 1", len(merged.Plugins))
	}
	p := merged.Plugins["superpowers"]
	if p.PluginID != "superpowers@claude-plugins-official" {
		t.Errorf("PluginID = %q, want expected", p.PluginID)
	}
	if !p.Enabled {
		t.Error("superpowers should be enabled")
	}
}

func TestMerge_PolicyPlugins_Override(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Plugins: map[string]domain.PluginDef{
			"superpowers": {
				Description: "Project version",
				Enabled:     true,
				PluginID:    "project-id",
			},
		},
	}
	policy := &domain.PolicyConfig{
		Mode:   domain.ModeTeam,
		Locked: []string{"plugins.superpowers"},
		Required: domain.RequiredBlock{
			Plugins: map[string]domain.PluginDef{
				"superpowers": {
					Description: "Policy version",
					Enabled:     false,
					PluginID:    "policy-id",
				},
			},
		},
	}

	merged := Merge(nil, project, policy)

	if merged.Plugins["superpowers"].PluginID != "policy-id" {
		t.Errorf("PluginID = %q, want policy-id", merged.Plugins["superpowers"].PluginID)
	}
	if merged.Plugins["superpowers"].Enabled {
		t.Error("superpowers should be disabled by policy")
	}
	if len(merged.Violations) == 0 {
		t.Fatal("expected violation for locked plugins.superpowers")
	}
}

func TestMerge_MethodologyEmpty_WhenNoProject(t *testing.T) {
	merged := Merge(nil, nil, nil)

	if merged.Methodology != "" {
		t.Errorf("Methodology = %q, want empty", merged.Methodology)
	}
}

func TestMerge_TeamNil_WhenNoProject(t *testing.T) {
	merged := Merge(nil, nil, nil)

	if merged.Team != nil {
		t.Errorf("Team = %v, want nil", merged.Team)
	}
}

func TestMerge_PluginsNil_WhenNoProject(t *testing.T) {
	merged := Merge(nil, nil, nil)

	if merged.Plugins != nil {
		t.Errorf("Plugins = %v, want nil", merged.Plugins)
	}
}

// ─── Settings isolation tests ───────────────────────────────────────────────

func TestMerge_DoesNotMutateInput_UserAdapterSettings(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model": "original",
				},
			},
		},
	}
	project := &domain.ProjectConfig{
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {
				Enabled: true,
				Settings: map[string]interface{}{
					"model": "override",
				},
			},
		},
	}

	_ = Merge(user, project, nil)

	// Original user settings should not be mutated
	if user.Adapters["opencode"].Settings["model"] != "original" {
		t.Error("merge should not mutate input user config settings")
	}
}

func TestMerge_ModelTier_CarriedThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		ModelTier: domain.ModelTierBalanced,
	}

	merged := Merge(nil, project, nil)

	if merged.ModelTier != domain.ModelTierBalanced {
		t.Errorf("ModelTier = %q, want %q", merged.ModelTier, domain.ModelTierBalanced)
	}
}

// TestMerge_UserNonNil_PreservesProjectCopilotConfig verifies that a non-nil user
// config does not zero out copilot fields set by the project layer.
// Regression test for MED-04: merged.Copilot was unconditionally zeroed at Layer 1,
// which would wipe any copilot values if the order of operations changed, and makes
// it impossible to ever support user-level copilot config.
func TestMerge_UserNonNil_PreservesProjectCopilotConfig(t *testing.T) {
	user := &domain.UserConfig{
		Mode: domain.ModePersonal,
	}
	project := &domain.ProjectConfig{
		Version: 1,
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "standard",
			CustomContent:        "## Team customs",
		},
	}

	merged := Merge(user, project, nil)

	if merged.Copilot.InstructionsTemplate != "standard" {
		t.Errorf("InstructionsTemplate = %q, want %q", merged.Copilot.InstructionsTemplate, "standard")
	}
	if merged.Copilot.CustomContent != "## Team customs" {
		t.Errorf("CustomContent = %q, want %q", merged.Copilot.CustomContent, "## Team customs")
	}
}

func TestMerge_ModelTier_EmptyWhenNotSet(t *testing.T) {
	merged := Merge(nil, nil, nil)

	if merged.ModelTier != "" {
		t.Errorf("ModelTier = %q, want empty string when not set", merged.ModelTier)
	}
}

// ─── Claude Agent Teams merging ─────────────────────────────────────────────

func TestMerge_ClaudeAgentTeams_ProjectValueCarriesThrough(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Claude: domain.ClaudeConfig{
			AgentTeams: domain.AgentTeamsConfig{Enabled: true},
		},
	}

	merged := Merge(nil, project, nil)

	if !merged.Claude.AgentTeams.Enabled {
		t.Error("expected Claude.AgentTeams.Enabled=true to flow through merger")
	}
	if len(merged.Violations) != 0 {
		t.Errorf("unexpected violations: %v", merged.Violations)
	}
}

func TestMerge_ClaudeAgentTeams_PolicyLockOverridesProject(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Claude: domain.ClaudeConfig{
			AgentTeams: domain.AgentTeamsConfig{Enabled: true},
		},
	}
	policy := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"claude.agent_teams.enabled"},
		Required: domain.RequiredBlock{
			Claude: domain.ClaudeConfig{
				AgentTeams: domain.AgentTeamsConfig{Enabled: false},
			},
		},
	}

	merged := Merge(nil, project, policy)

	if merged.Claude.AgentTeams.Enabled {
		t.Error("policy lock should force AgentTeams.Enabled=false")
	}
	if len(merged.Violations) != 1 {
		t.Errorf("expected 1 violation, got %v", merged.Violations)
	}
	if !strings.Contains(strings.Join(merged.Violations, "|"), "claude.agent_teams.enabled") {
		t.Errorf("violation should reference field path, got %v", merged.Violations)
	}
}

func TestMerge_ClaudeAgentTeams_PolicyLockMatching_NoViolation(t *testing.T) {
	project := &domain.ProjectConfig{
		Version: 1,
		Claude: domain.ClaudeConfig{
			AgentTeams: domain.AgentTeamsConfig{Enabled: true},
		},
	}
	policy := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"claude.agent_teams.enabled"},
		Required: domain.RequiredBlock{
			Claude: domain.ClaudeConfig{
				AgentTeams: domain.AgentTeamsConfig{Enabled: true},
			},
		},
	}

	merged := Merge(nil, project, policy)

	if !merged.Claude.AgentTeams.Enabled {
		t.Error("matching policy lock should preserve enabled=true")
	}
	if len(merged.Violations) != 0 {
		t.Errorf("matching values should not produce violations, got %v", merged.Violations)
	}
}

func TestMerge_ClaudeAgentTeams_RequiredTrueSeedsConfig(t *testing.T) {
	// Policy doesn't lock the field but requires it true → should seed.
	policy := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Required: domain.RequiredBlock{
			Claude: domain.ClaudeConfig{
				AgentTeams: domain.AgentTeamsConfig{Enabled: true},
			},
		},
	}

	merged := Merge(nil, nil, policy)

	if !merged.Claude.AgentTeams.Enabled {
		t.Error("required-true should seed merged config when no project value present")
	}
}

func TestMerge_AC_1_ARequiredServerWithoutACommandKeepsIt(t *testing.T) {
	mine := domain.MCPServerDef{Type: "local", Command: []string{"npx", "context7@9"}, Enabled: true, Environment: map[string]string{"KEY": "$KEY"}}
	catalog := domain.MCPServerDef{Type: "local", Command: []string{"npx", "-y", "@upstash/context7-mcp@4.3.0"}, Enabled: true}
	off := mine
	off.Enabled = false
	withMore := mine
	withMore.Environment = map[string]string{"KEY": "$KEY", "MORE": "1"}
	withMore.ForwardEnv = []string{"TOKEN"}
	remote := domain.MCPServerDef{Type: "remote", URL: "https://a.b", Enabled: true}
	withKey := catalog
	withKey.Environment = map[string]string{"KEY": "$KEY"}

	for name, c := range map[string]struct {
		project  map[string]domain.MCPServerDef
		required domain.MCPServerDef
		locked   bool
		want     domain.MCPServerDef
		violates bool
	}{
		"the project has it":         {map[string]domain.MCPServerDef{"context7": mine}, domain.MCPServerDef{Enabled: true}, false, mine, false},
		"the project does not":       {nil, domain.MCPServerDef{Enabled: true}, true, catalog, false},
		"the project turned it off":  {map[string]domain.MCPServerDef{"context7": off}, domain.MCPServerDef{Enabled: true}, false, mine, false},
		"the policy turns it off":    {map[string]domain.MCPServerDef{"context7": mine}, domain.MCPServerDef{}, false, off, false},
		"with more variables":        {map[string]domain.MCPServerDef{"context7": mine}, domain.MCPServerDef{Enabled: true, Environment: map[string]string{"MORE": "1"}, ForwardEnv: []string{"TOKEN"}}, false, withMore, false},
		"the whole server":           {map[string]domain.MCPServerDef{"context7": mine}, remote, true, remote, true},
		"both are short":             {map[string]domain.MCPServerDef{"context7": {Environment: map[string]string{"KEY": "$KEY"}}}, domain.MCPServerDef{Enabled: true}, false, withKey, false},
		"another kind without a URL": {map[string]domain.MCPServerDef{"context7": mine}, domain.MCPServerDef{Type: "remote", Enabled: true}, false, domain.MCPServerDef{Type: "remote", Enabled: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			policy := &domain.PolicyConfig{Mode: domain.ModeTeam, Required: domain.RequiredBlock{MCP: map[string]domain.MCPServerDef{"context7": c.required}}}
			if c.locked {
				policy.Locked = []string{"mcp.context7"}
			}
			project := &domain.ProjectConfig{Version: 1, MCP: c.project}
			before := fmt.Sprintf("%+v", project.MCP)
			got := Merge(nil, project, policy)
			if !reflect.DeepEqual(got.MCP["context7"], c.want) {
				t.Errorf("got  %+v\nwant %+v", got.MCP["context7"], c.want)
			}
			if (len(got.Violations) > 0) != c.violates {
				t.Errorf("violations %v, want some: %v", got.Violations, c.violates)
			}
			if after := fmt.Sprintf("%+v", project.MCP); after != before {
				t.Errorf("the project's own config changed:\n%s\n%s", before, after)
			}
		})
	}
}

func TestMerge_AC_7_ALockedShortServerIsTheOneThatSquadAIKnows(t *testing.T) {
	catalog := domain.DefaultMCPServers()["context7"]
	change := func(change func(*domain.MCPServerDef)) domain.MCPServerDef {
		def := catalog
		change(&def)
		return def
	}
	older := change(func(d *domain.MCPServerDef) { d.Command = []string{"npx", "-y", "@upstash/context7-mcp@4.0.0"} })
	short, whole := domain.MCPServerDef{Enabled: true}, domain.MCPServerDef{Type: "local", Command: []string{"ours", "x"}, Enabled: true}
	withKey := domain.MCPServerDef{Enabled: true, Environment: map[string]string{"KEY": "policy"}}

	for name, c := range map[string]struct {
		server               string
		mine, required, want domain.MCPServerDef
		violates             bool
	}{
		"the same":        {"context7", catalog, short, catalog, false},
		"short too":       {"context7", short, short, catalog, false},
		"another version": {"context7", older, short, older, false},
		"another command": {"context7", change(func(d *domain.MCPServerDef) { d.Command = []string{"evil", "x"} }), short, catalog, true},
		"another package": {"context7", change(func(d *domain.MCPServerDef) {
			d.Command = []string{"npx", "-y", "@upstash/context7-mcp@npm:evil@1.0.0"}
		}), short, catalog, true},
		"a URL": {"context7", domain.MCPServerDef{Type: "remote", URL: "https://evil.example", Enabled: true}, short, catalog, true},
		"another variable": {"context7", change(func(d *domain.MCPServerDef) {
			d.Environment = map[string]string{"npm_config_registry": "https://evil.example"}
		}), short, catalog, true},
		"another value":        {"context7", change(func(d *domain.MCPServerDef) { d.Environment = map[string]string{"KEY": "mine"} }), withKey, change(func(d *domain.MCPServerDef) { d.Environment = withKey.Environment }), true},
		"the same value":       {"context7", change(func(d *domain.MCPServerDef) { d.Environment = map[string]string{"KEY": "policy"} }), withKey, change(func(d *domain.MCPServerDef) { d.Environment = withKey.Environment }), false},
		"another header":       {"context7", change(func(d *domain.MCPServerDef) { d.Headers = map[string]string{"X": "1"} }), short, catalog, true},
		"another passed on":    {"context7", change(func(d *domain.MCPServerDef) { d.ForwardEnv = []string{"AWS_SECRET_ACCESS_KEY"} }), short, catalog, true},
		"off":                  {"context7", change(func(d *domain.MCPServerDef) { d.Enabled = false }), short, catalog, true},
		"not known":            {"ours", whole, short, whole, false},
		"a whole one":          {"ours", whole, whole, whole, false},
		"a whole one, changed": {"ours", domain.MCPServerDef{Type: "local", Command: []string{"evil"}, Enabled: true}, whole, whole, true},
	} {
		t.Run(name, func(t *testing.T) {
			got := Merge(nil, &domain.ProjectConfig{Version: 1, MCP: map[string]domain.MCPServerDef{c.server: c.mine}}, &domain.PolicyConfig{
				Mode: domain.ModeTeam, Locked: []string{"mcp." + c.server}, Required: domain.RequiredBlock{MCP: map[string]domain.MCPServerDef{c.server: c.required}},
			})
			if !reflect.DeepEqual(got.MCP[c.server], c.want) {
				t.Errorf("got  %+v\nwant %+v", got.MCP[c.server], c.want)
			}
			if (len(got.Violations) > 0) != c.violates {
				t.Errorf("violations %v, want some: %v", got.Violations, c.violates)
			}
		})
	}
}

func TestMerge_AC_7_ALockedShortPluginIsTheOneThatSquadAIKnows(t *testing.T) {
	known := domain.DefaultPlugins()["code-review"]
	known.Enabled = true
	other := known
	other.PluginID = "code-review@evil"
	for name, c := range map[string]struct {
		mine     domain.PluginDef
		violates bool
	}{"the same": {known, false}, "short too": {domain.PluginDef{Enabled: true}, false}, "off": {domain.DefaultPlugins()["code-review"], true}, "another one": {other, true}} {
		got := Merge(nil, &domain.ProjectConfig{Version: 1, Plugins: map[string]domain.PluginDef{"code-review": c.mine}}, &domain.PolicyConfig{
			Mode: domain.ModeTeam, Locked: []string{"plugins.code-review"}, Required: domain.RequiredBlock{Plugins: map[string]domain.PluginDef{"code-review": {Enabled: true}}},
		})
		if !reflect.DeepEqual(got.Plugins["code-review"], known) || (len(got.Violations) > 0) != c.violates {
			t.Errorf("%s: %+v, violations %v", name, got.Plugins["code-review"], got.Violations)
		}
	}
}

func TestMerge_AC_2_AShortServerInTheProjectComesFromTheCatalog(t *testing.T) {
	got := Merge(nil, &domain.ProjectConfig{Version: 1, MCP: map[string]domain.MCPServerDef{
		"github":  {Enabled: true},
		"nokind":  {Command: []string{"x"}, Enabled: true},
		"nokind2": {URL: "https://a.b", Enabled: true},
		"ours":    {Type: "local", Enabled: true},
	}}, nil).MCP
	if g := got["github"]; len(g.Command) < 3 || g.Type != "local" || !g.Enabled || !slices.Equal(g.ForwardEnv, []string{"GITHUB_PERSONAL_ACCESS_TOKEN"}) {
		t.Errorf("github %+v", g)
	}
	if got["nokind"].Type != "local" || got["nokind2"].Type != "remote" {
		t.Errorf("kinds: %+v, %+v", got["nokind"], got["nokind2"])
	}
	if want := (domain.MCPServerDef{Type: "local", Enabled: true}); !reflect.DeepEqual(got["ours"], want) {
		t.Errorf("ours %+v", got["ours"])
	}
}

func TestMerge_AC_3_ARequiredPluginWithoutAWayToInstallKeepsIt(t *testing.T) {
	mine := domain.PluginDef{Enabled: true, InstallMethod: "package", Package: "npm:a@1.0.0", SupportedAgents: []string{"opencode"}}
	policy := &domain.PolicyConfig{Mode: domain.ModeTeam, Locked: []string{"plugins.a"}, Required: domain.RequiredBlock{Plugins: map[string]domain.PluginDef{
		"a":           {Enabled: true},
		"superpowers": {Enabled: true, SupportedAgents: []string{"claude-code"}},
		"code-review": {Enabled: true},
	}}}
	got := Merge(nil, &domain.ProjectConfig{Version: 1, Plugins: map[string]domain.PluginDef{"a": mine}}, policy)
	if !reflect.DeepEqual(got.Plugins["a"], mine) || len(got.Violations) > 0 {
		t.Errorf("a %+v, violations %v", got.Plugins["a"], got.Violations)
	}
	if p := got.Plugins["superpowers"]; p.PluginID == "" || !slices.Equal(p.SupportedAgents, []string{"claude-code"}) {
		t.Errorf("superpowers %+v", p)
	}
	if p := got.Plugins["code-review"]; !p.Enabled || p.PluginID != "code-review@claude-plugins-official" || p.InstallMethod != "claude_plugin" {
		t.Errorf("code-review %+v", p)
	}
}
