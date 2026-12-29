package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// ─── ResolveHybridMode tests ─────────────────────────────────────────────────

func TestValidator_HybridWithPolicy_ResolvesToTeam(t *testing.T) {
	dir := t.TempDir()
	// Write a policy.json to simulate team environment.
	if err := os.WriteFile(filepath.Join(dir, "policy.json"), []byte(`{}`), 0644); err != nil {
		t.Fatalf("write policy.json: %v", err)
	}

	resolved := ResolveHybridMode("hybrid", dir)
	if resolved != domain.ModeTeam {
		t.Errorf("ResolveHybridMode with policy.json = %q, want %q", resolved, domain.ModeTeam)
	}
}

func TestValidator_HybridWithoutPolicy_ResolvesToPersonal(t *testing.T) {
	dir := t.TempDir()
	// No policy.json in this directory.

	resolved := ResolveHybridMode("hybrid", dir)
	if resolved != domain.ModePersonal {
		t.Errorf("ResolveHybridMode without policy.json = %q, want %q", resolved, domain.ModePersonal)
	}
}

// ─── ValidateUser tests ─────────────────────────────────────────────────────

func TestValidateUser_ValidConfig_NoIssues(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	issues := ValidateUser(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues for valid config, got: %v", issues)
	}
}

func TestValidateUser_ZeroVersion(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Version = 0
	issues := ValidateUser(cfg)
	assertContainsIssue(t, issues, "version must be >= 1")
}

func TestValidateUser_EmptyMode(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Mode = ""
	issues := ValidateUser(cfg)
	assertContainsIssue(t, issues, "mode is required")
}

func TestValidateUser_UnknownMode(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Mode = "chaos"
	issues := ValidateUser(cfg)
	assertContainsIssue(t, issues, "unknown mode")
}

func TestValidateUser_AllValidModes(t *testing.T) {
	modes := []domain.OperationalMode{domain.ModeTeam, domain.ModePersonal, "hybrid"}
	for _, m := range modes {
		cfg := domain.DefaultUserConfig()
		cfg.Mode = m
		issues := ValidateUser(cfg)
		for _, issue := range issues {
			if issue == "mode is required" || contains(issue, "unknown mode") {
				t.Errorf("mode %q should be valid (hybrid is deprecated alias), got issue: %s", m, issue)
			}
		}
	}
}

func TestValidateUser_UnknownAdapter(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Adapters["unknown-agent"] = domain.AdapterConfig{Enabled: true}
	issues := ValidateUser(cfg)
	assertContainsIssue(t, issues, `unknown adapter "unknown-agent"`)
}

func TestValidateUser_UnknownComponent(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Components["unknown-comp"] = domain.ComponentConfig{Enabled: true}
	issues := ValidateUser(cfg)
	assertContainsIssue(t, issues, `unknown component "unknown-comp"`)
}

func TestValidateUser_KnownAdaptersPass(t *testing.T) {
	cfg := &domain.UserConfig{
		Version: 1,
		Mode:    domain.ModePersonal,
		Adapters: map[string]domain.AdapterConfig{
			"opencode":       {Enabled: true},
			"claude-code":    {Enabled: false},
			"vscode-copilot": {Enabled: false},
			"cursor":         {Enabled: false},
			"windsurf":       {Enabled: false},
		},
		Components: map[string]domain.ComponentConfig{},
	}
	issues := ValidateUser(cfg)
	if len(issues) != 0 {
		t.Errorf("all known adapters should pass, got: %v", issues)
	}
}

// ─── ValidateProject tests ──────────────────────────────────────────────────

func TestValidateProject_ValidConfig_NoIssues(t *testing.T) {
	cfg := domain.DefaultProjectConfig()
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues for valid config, got: %v", issues)
	}
}

func TestValidateProject_ZeroVersion(t *testing.T) {
	cfg := domain.DefaultProjectConfig()
	cfg.Version = 0
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, "version must be >= 1")
}

func TestValidateProject_UnknownComponent(t *testing.T) {
	cfg := domain.DefaultProjectConfig()
	cfg.Components["fancy-widget"] = domain.ComponentConfig{Enabled: true}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown component "fancy-widget"`)
}

func TestValidateProject_NewPresetsAreValid(t *testing.T) {
	for _, preset := range []domain.SetupPreset{
		domain.PresetSoloMinimal,
		domain.PresetSoloPower,
		domain.PresetTeamStandard,
		domain.PresetEnterpriseLock,
		domain.PresetFullSquad,
		domain.PresetLean,
		domain.PresetCustom,
	} {
		cfg := domain.DefaultProjectConfig()
		cfg.Preset = preset
		issues := ValidateProject(cfg)
		for _, issue := range issues {
			if contains(issue, "unknown preset") {
				t.Errorf("preset %q should be valid, got %q", preset, issue)
			}
		}
	}
}

func TestValidateProject_UnknownPreset(t *testing.T) {
	cfg := domain.DefaultProjectConfig()
	cfg.Preset = "chaos"
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown preset "chaos"`)
}

func TestValidateProject_InvalidRoadmapBlocks(t *testing.T) {
	cfg := domain.DefaultProjectConfig()
	cfg.Memory.Backend = "cloud-only"
	cfg.Memory.ProjectKeyStrategy = "random"
	cfg.Context.DefaultProfile = "missing"
	cfg.Context.Profiles = map[string]domain.ContextProfile{
		"default": {MemoryScope: "planet", MaxApproxTokens: -1},
	}
	cfg.Usage.Enforcement = "panic"
	cfg.Usage.SessionTokenBudget = -1
	cfg.Models.Profiles["weird"] = domain.ModelProfile{Tier: "gold"}

	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, "memory.backend")
	assertContainsIssue(t, issues, "memory.project_key_strategy")
	assertContainsIssue(t, issues, "context.default_profile")
	assertContainsIssue(t, issues, "max_approx_tokens")
	assertContainsIssue(t, issues, "memory_scope")
	assertContainsIssue(t, issues, "usage.enforcement")
	assertContainsIssue(t, issues, "usage.session_token_budget")
	assertContainsIssue(t, issues, `models profile "weird"`)
}

// ─── ValidatePolicy tests ───────────────────────────────────────────────────

func TestValidatePolicy_ValidConfig_NoIssues(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	issues := ValidatePolicy(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues for valid config, got: %v", issues)
	}
}

func TestValidatePolicy_ZeroVersion(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Version = 0
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, "version must be >= 1")
}

func TestValidatePolicy_EmptyMode(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Mode = ""
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, "mode is required")
}

func TestValidatePolicy_UnknownMode(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Mode = "yolo"
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, "unknown mode")
}

func TestValidatePolicy_LockedFieldWithoutRequired_ReportsIssue(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"adapters.opencode.enabled"},
		Required: domain.RequiredBlock{
			// No adapter values set — locked field has no corresponding value
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
		},
	}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, "locked field")
	assertContainsIssue(t, issues, "no corresponding value")
}

func TestValidatePolicy_LockedFieldWithRequired_NoIssue(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"adapters.opencode.enabled"},
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
			Components: map[string]domain.ComponentConfig{},
		},
	}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, "locked field") {
			t.Errorf("should not report locked field issue when required value exists, got: %s", issue)
		}
	}
}

func TestValidatePolicy_UnknownAdapter_InRequired(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Required.Adapters["ghost-agent"] = domain.AdapterConfig{Enabled: true}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, `unknown adapter "ghost-agent" in required block`)
}

func TestValidatePolicy_UnknownComponent_InRequired(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Required.Components["fantasy"] = domain.ComponentConfig{Enabled: true}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, `unknown component "fantasy" in required block`)
}

// ─── hasRequiredValue tests ─────────────────────────────────────────────────

func TestHasRequiredValue_AdapterPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			Adapters: map[string]domain.AdapterConfig{
				"opencode": {Enabled: true},
			},
		},
	}
	if !hasRequiredValue(cfg, "adapters.opencode.enabled") {
		t.Error("should find required value for adapters.opencode.enabled")
	}
	if hasRequiredValue(cfg, "adapters.missing.enabled") {
		t.Error("should not find required value for adapters.missing.enabled")
	}
}

func TestHasRequiredValue_ComponentPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			Components: map[string]domain.ComponentConfig{
				"memory": {Enabled: true},
			},
		},
	}
	if !hasRequiredValue(cfg, "components.memory.enabled") {
		t.Error("should find required value for components.memory.enabled")
	}
}

func TestHasRequiredValue_CopilotPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			Copilot: domain.CopilotConfig{
				InstructionsTemplate: "standard",
			},
		},
	}
	if !hasRequiredValue(cfg, "copilot.instructions_template") {
		t.Error("should find required value for copilot.instructions_template")
	}
}

func TestHasRequiredValue_EmptyCopilot(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{},
	}
	if hasRequiredValue(cfg, "copilot.instructions_template") {
		t.Error("should not find required value when copilot template is empty")
	}
}

func TestHasRequiredValue_ShortPath(t *testing.T) {
	cfg := &domain.PolicyConfig{}
	if hasRequiredValue(cfg, "single") {
		t.Error("single-segment path should return false")
	}
}

func TestHasRequiredValue_UnknownPrefix(t *testing.T) {
	cfg := &domain.PolicyConfig{}
	if hasRequiredValue(cfg, "unknown.field.value") {
		t.Error("unknown prefix should return false")
	}
}

func TestHasRequiredValue_ShortAdapterPath(t *testing.T) {
	cfg := &domain.PolicyConfig{}
	if hasRequiredValue(cfg, "adapters.opencode") {
		t.Error("two-segment adapter path should return false (needs 3)")
	}
}

func TestHasRequiredValue_ShortComponentPath(t *testing.T) {
	cfg := &domain.PolicyConfig{}
	if hasRequiredValue(cfg, "components.memory") {
		t.Error("two-segment component path should return false (needs 3)")
	}
}

// ─── hasRequiredValue tests for new sections ────────────────────────────────

func TestHasRequiredValue_RulesPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			Rules: domain.RulesConfig{
				TeamStandards: "standards",
			},
		},
	}
	if !hasRequiredValue(cfg, "rules.team_standards") {
		t.Error("should find required value for rules.team_standards")
	}
}

func TestHasRequiredValue_RulesPath_Empty(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{},
	}
	if hasRequiredValue(cfg, "rules.team_standards") {
		t.Error("should not find required value when rules is empty")
	}
}

func TestHasRequiredValue_AgentsPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			Agents: map[string]domain.AgentDef{
				"reviewer": {Description: "test", Mode: "subagent", Prompt: "test"},
			},
		},
	}
	if !hasRequiredValue(cfg, "agents.reviewer") {
		t.Error("should find required value for agents.reviewer")
	}
	if hasRequiredValue(cfg, "agents.missing") {
		t.Error("should not find required value for agents.missing")
	}
}

func TestHasRequiredValue_MCPPath(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Required: domain.RequiredBlock{
			MCP: map[string]domain.MCPServerDef{
				"context7": {Type: "remote", URL: "https://example.com", Enabled: true},
			},
		},
	}
	if !hasRequiredValue(cfg, "mcp.context7") {
		t.Error("should find required value for mcp.context7")
	}
	if hasRequiredValue(cfg, "mcp.missing") {
		t.Error("should not find required value for mcp.missing")
	}
}

// ─── ValidateProject — new section validation ──────────────────────────────

func TestValidateProject_ValidAgents(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Reviews code", Mode: "subagent", Prompt: "Review this"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues, got: %v", issues)
	}
}

func TestValidateProject_AgentMissingDescription(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Mode: "subagent", Prompt: "Review"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `agent "reviewer" must have a description`)
}

func TestValidateProject_AgentMissingMode(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Code reviewer", Prompt: "Review"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `agent "reviewer" must have a mode`)
}

func TestValidateProject_AgentUnknownMode(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Code reviewer", Mode: "unknown", Prompt: "Review"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown mode "unknown"`)
}

func TestValidateProject_AgentMissingPrompt(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Code reviewer", Mode: "subagent"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `agent "reviewer" must have prompt or prompt_file`)
}

func TestValidateProject_AgentWithPromptFile(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Agents: map[string]domain.AgentDef{
			"reviewer": {Description: "Code reviewer", Mode: "subagent", PromptFile: "prompts/reviewer.md"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("prompt_file should satisfy prompt requirement, got: %v", issues)
	}
}

func TestValidateProject_ValidSkills(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Skills: map[string]domain.SkillDef{
			"release": {Description: "Generate release notes", Content: "content"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues, got: %v", issues)
	}
}

func TestValidateProject_SkillMissingDescription(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Skills: map[string]domain.SkillDef{
			"release": {Content: "content"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `skill "release" must have a description`)
}

func TestValidateProject_SkillMissingContent(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Skills: map[string]domain.SkillDef{
			"release": {Description: "Generate release notes"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `skill "release" must have content or content_file`)
}

func TestValidateProject_ValidCommands(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Commands: map[string]domain.CommandDef{
			"test": {Description: "Run tests"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues, got: %v", issues)
	}
}

func TestValidateProject_CommandMissingDescription(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		Commands: map[string]domain.CommandDef{
			"test": {},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `command "test" must have a description`)
}

func TestValidateProject_ValidMCP(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{
			"context7": {Type: "remote", URL: "https://mcp.context7.com/mcp", Enabled: true},
			"local-db": {Type: "local", Command: []string{"npx", "server-pg"}, Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("expected no issues, got: %v", issues)
	}
}

func TestValidateProject_MCPMissingType(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{
			"bad":  {Enabled: true},
			"good": {URL: "https://example.com", Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `MCP server "bad" must have a type`)
	if len(issues) != 1 {
		t.Errorf("the type of a server with a URL is known, got %v", issues)
	}
}

func TestValidateProject_MCPUnknownType(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{
			"bad": {Type: "hybrid", Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown type "hybrid"`)
}

func TestValidateProject_MCPLocalMissingCommand(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{
			"bad": {Type: "local", Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `(type=local) must have a command`)
}

func TestValidateProject_MCPRemoteMissingURL(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
		MCP: map[string]domain.MCPServerDef{
			"bad": {Type: "remote", Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `(type=remote) must have a url`)
}

func TestValidateProject_NewComponentsAccepted(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"memory":   {Enabled: true},
			"rules":    {Enabled: true},
			"settings": {Enabled: true},
			"mcp":      {Enabled: true},
			"agents":   {Enabled: true},
			"skills":   {Enabled: true},
			"commands": {Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("all new component names should be accepted, got: %v", issues)
	}
}

func TestValidateProject_UnknownAdapter(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Adapters: map[string]domain.AdapterConfig{
			"unknown-agent": {Enabled: true},
		},
		Components: map[string]domain.ComponentConfig{
			"memory": {Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown adapter "unknown-agent"`)
}

// ─── ValidatePolicy — new section validation ────────────────────────────────

func TestValidatePolicy_LockedRulesWithRequired(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"rules.team_standards"},
		Required: domain.RequiredBlock{
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
			Rules:      domain.RulesConfig{TeamStandards: "team rules"},
		},
	}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, "locked field") {
			t.Errorf("should not report issue for locked rules when required has value, got: %s", issue)
		}
	}
}

func TestValidatePolicy_LockedAgentWithRequired(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"agents.reviewer"},
		Required: domain.RequiredBlock{
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
			Agents: map[string]domain.AgentDef{
				"reviewer": {Description: "test", Mode: "subagent", Prompt: "test"},
			},
		},
	}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, "locked field") {
			t.Errorf("should not report issue for locked agent when required has value, got: %s", issue)
		}
	}
}

func TestValidatePolicy_LockedMCPWithRequired(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"mcp.context7"},
		Required: domain.RequiredBlock{
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
			MCP: map[string]domain.MCPServerDef{
				"context7": {Type: "remote", URL: "https://mcp.context7.com/mcp", Enabled: true},
			},
		},
	}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, "locked field") {
			t.Errorf("should not report issue for locked mcp when required has value, got: %s", issue)
		}
	}
}

func TestValidatePolicy_InvalidAgentInRequired(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Required: domain.RequiredBlock{
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
			Agents: map[string]domain.AgentDef{
				"bad-agent": {}, // missing description, mode, prompt
			},
		},
	}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, `agent "bad-agent" must have a description`)
	assertContainsIssue(t, issues, `agent "bad-agent" must have a mode`)
	assertContainsIssue(t, issues, `agent "bad-agent" must have prompt or prompt_file`)
}

func TestValidatePolicy_InvalidMCPInRequired(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Required: domain.RequiredBlock{
			Adapters:   map[string]domain.AdapterConfig{},
			Components: map[string]domain.ComponentConfig{},
			MCP: map[string]domain.MCPServerDef{
				"bad-server": {Enabled: true}, // missing type
			},
		},
	}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, `MCP server "bad-server" must have a type`)
}

// ─── V2 component acceptance tests ─────────────────────────────────────────

func TestValidateUser_PluginsComponent_Accepted(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Components[string(domain.ComponentPlugins)] = domain.ComponentConfig{Enabled: true}
	issues := ValidateUser(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "plugins"`) {
			t.Errorf(`"plugins" should be a known component, got issue: %s`, issue)
		}
	}
}

func TestValidateUser_WorkflowsComponent_Accepted(t *testing.T) {
	cfg := domain.DefaultUserConfig()
	cfg.Components[string(domain.ComponentWorkflows)] = domain.ComponentConfig{Enabled: true}
	issues := ValidateUser(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "workflows"`) {
			t.Errorf(`"workflows" should be a known component, got issue: %s`, issue)
		}
	}
}

func TestValidateProject_PluginsComponent_Accepted(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"plugins": {Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "plugins"`) {
			t.Errorf(`"plugins" should be a known component, got issue: %s`, issue)
		}
	}
}

func TestValidateProject_WorkflowsComponent_Accepted(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			"workflows": {Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "workflows"`) {
			t.Errorf(`"workflows" should be a known component, got issue: %s`, issue)
		}
	}
}

func TestValidatePolicy_PluginsComponent_Accepted(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Required.Components[string(domain.ComponentPlugins)] = domain.ComponentConfig{Enabled: true}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "plugins"`) {
			t.Errorf(`"plugins" should be a known component in required block, got issue: %s`, issue)
		}
	}
}

func TestValidatePolicy_WorkflowsComponent_Accepted(t *testing.T) {
	cfg := domain.DefaultPolicyConfig()
	cfg.Required.Components[string(domain.ComponentWorkflows)] = domain.ComponentConfig{Enabled: true}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, `unknown component "workflows"`) {
			t.Errorf(`"workflows" should be a known component in required block, got issue: %s`, issue)
		}
	}
}

func TestValidateProject_AllNineV2Components_Accepted(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version: 1,
		Components: map[string]domain.ComponentConfig{
			string(domain.ComponentMemory):    {Enabled: true},
			string(domain.ComponentRules):     {Enabled: true},
			string(domain.ComponentSettings):  {Enabled: true},
			string(domain.ComponentMCP):       {Enabled: true},
			string(domain.ComponentAgents):    {Enabled: true},
			string(domain.ComponentSkills):    {Enabled: true},
			string(domain.ComponentCommands):  {Enabled: true},
			string(domain.ComponentPlugins):   {Enabled: true},
			string(domain.ComponentWorkflows): {Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	for _, issue := range issues {
		if contains(issue, "unknown component") {
			t.Errorf("all 9 V2 components should be known, got issue: %s", issue)
		}
	}
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func assertContainsIssue(t *testing.T, issues []string, substr string) {
	t.Helper()
	for _, issue := range issues {
		if contains(issue, substr) {
			return
		}
	}
	t.Errorf("expected issue containing %q, got: %v", substr, issues)
}

// ─── Methodology validation ─────────────────────────────────────────────────

func TestValidateProject_ValidMethodology(t *testing.T) {
	for _, m := range []domain.Methodology{domain.MethodologyTDD, domain.MethodologySDD, domain.MethodologyConventional} {
		cfg := &domain.ProjectConfig{
			Version:     1,
			Components:  map[string]domain.ComponentConfig{"memory": {Enabled: true}},
			Methodology: m,
		}
		issues := ValidateProject(cfg)
		if len(issues) != 0 {
			t.Errorf("methodology %q should be valid, got: %v", m, issues)
		}
	}
}

func TestValidateProject_EmptyMethodology_NoIssue(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("empty methodology should be valid, got: %v", issues)
	}
}

func TestValidateProject_UnknownMethodology(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:     1,
		Components:  map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Methodology: "waterfall",
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown methodology "waterfall"`)
}

// ─── Team role validation ───────────────────────────────────────────────────

func TestValidateProject_ValidTeamRoles(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Team: map[string]domain.TeamRole{
			"orchestrator": {Description: "TDD orchestrator", Mode: "subagent"},
			"implementer":  {Description: "Implements code", Mode: "inline"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("valid team roles should pass, got: %v", issues)
	}
}

func TestValidateProject_TeamRole_MissingMode(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Team: map[string]domain.TeamRole{
			"reviewer": {Description: "Reviews code"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `team role "reviewer" must have a mode`)
}

func TestValidateProject_TeamRole_UnknownMode(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Team: map[string]domain.TeamRole{
			"reviewer": {Description: "Reviews code", Mode: "autonomous"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown mode "autonomous"`)
}

// ─── Plugin validation ──────────────────────────────────────────────────────

func TestValidateProject_ValidPlugins(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{
			"superpowers": {
				Description:   "Cross-agent skills",
				Enabled:       true,
				InstallMethod: "claude_plugin",
			},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("valid plugins should pass, got: %v", issues)
	}
}

func TestValidateProject_Plugin_MissingInstallMethod(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{
			"bad-plugin": {Description: "Bad", Enabled: true},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `plugin "bad-plugin" must have an install_method`)
}

func TestValidateProject_Plugin_UnknownInstallMethod(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{
			"bad-plugin": {Description: "Bad", Enabled: true, InstallMethod: "magic"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `unknown install_method "magic"`)
}

func TestValidateProject_Plugin_Marketplace(t *testing.T) {
	plugin := func(id string, m domain.PluginMarketplace) domain.PluginDef {
		return domain.PluginDef{Enabled: true, InstallMethod: "claude_plugin", PluginID: id, Marketplace: &m}
	}
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{
			"good":     plugin("good@tools", domain.PluginMarketplace{Source: "github", Repo: "example-org/tools"}),
			"no-repo":  plugin("no-repo@other", domain.PluginMarketplace{Source: "github"}),
			"odd":      plugin("odd@odd", domain.PluginMarketplace{Source: "ftp", URL: "ftp://example.invalid"}),
			"no-at":    plugin("no-at", domain.PluginMarketplace{Source: "directory", Path: "./plugins"}),
			"rehomed":  plugin("rehomed@tools", domain.PluginMarketplace{Source: "github", Repo: "someone/tools"}),
			"skillish": {Enabled: true, InstallMethod: "skill_files", PluginID: "s@x", Marketplace: &domain.PluginMarketplace{Source: "github", Repo: "a/b"}},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `plugin "no-repo" marketplace source "github" needs repo`)
	assertContainsIssue(t, issues, `plugin "odd" marketplace has unknown source "ftp"`)
	assertContainsIssue(t, issues, `plugin "no-at" declares a marketplace, so plugin_id must be <plugin>@<marketplace>`)
	assertContainsIssue(t, issues, `plugin "rehomed" declares marketplace "tools" with a different source`)
	assertContainsIssue(t, issues, `plugin "skillish" declares a marketplace, which needs install_method claude_plugin`)
	for _, issue := range issues {
		if contains(issue, `"good"`) {
			t.Errorf("a well-formed marketplace should pass, got %q", issue)
		}
	}
}

func TestValidateProject_Plugin_PackageMustBePinnedAndTargetPiOrOpenCode(t *testing.T) {
	pkg := func(spec string, agents ...string) domain.PluginDef {
		return domain.PluginDef{Enabled: true, InstallMethod: "package", Package: spec, SupportedAgents: agents}
	}
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Plugins: map[string]domain.PluginDef{
			"good-npm":    pkg("npm:@example-org/tools@1.2.3", "pi", "opencode"),
			"good-git":    pkg("git:github.com/example-org/tools@v1.0.0", "pi"),
			"no-version":  pkg("npm:@example-org/tools", "pi"),
			"range":       pkg("npm:loose-tools@^1.2.0", "opencode"),
			"dist-tag":    pkg("npm:tagged-tools@latest", "pi"),
			"no-ref":      pkg("git:github.com/example-org/unpinned", "pi"),
			"no-prefix":   pkg("@example-org/tools@1.2.3", "pi"),
			"missing":     pkg("", "pi"),
			"claude":      pkg("npm:claude-tools@1.0.0", "claude-code"),
			"git-on-oc":   pkg("git:github.com/example-org/oc@v1", "opencode"),
			"no-agents":   pkg("npm:nowhere-tools@1.0.0"),
			"dup-version": pkg("npm:@example-org/tools@1.3.0", "pi"),
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `plugin "no-version" package "npm:@example-org/tools" must pin an exact version`)
	assertContainsIssue(t, issues, `plugin "range" package "npm:loose-tools@^1.2.0" must pin an exact version`)
	assertContainsIssue(t, issues, `plugin "dist-tag" package "npm:tagged-tools@latest" must pin an exact version`)
	assertContainsIssue(t, issues, `plugin "no-ref" package "git:github.com/example-org/unpinned" must pin a ref`)
	assertContainsIssue(t, issues, `plugin "no-prefix" package "@example-org/tools@1.2.3" must start with npm: or git:`)
	assertContainsIssue(t, issues, `plugin "missing" needs a package`)
	assertContainsIssue(t, issues, `plugin "claude" lists "claude-code", but packages install only for pi and opencode`)
	assertContainsIssue(t, issues, `plugin "git-on-oc" is a git package, which opencode cannot load`)
	assertContainsIssue(t, issues, `plugin "no-agents" needs supported_agents (pi, opencode)`)
	assertContainsIssue(t, issues, `plugin "dup-version" and plugin "good-npm" both declare package "npm:@example-org/tools"`)
	for _, issue := range issues {
		if contains(issue, `"good-git"`) || contains(issue, `"good-npm"`) && !contains(issue, `"dup-version"`) {
			t.Errorf("a pinned package should pass, got %q", issue)
		}
	}
}

func TestValidateProject_Plugin_ExcludesMethodology(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:     1,
		Components:  map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Methodology: domain.MethodologyTDD,
		Plugins: map[string]domain.PluginDef{
			"superpowers": {
				Description:         "Cross-agent skills",
				Enabled:             true,
				InstallMethod:       "claude_plugin",
				ExcludesMethodology: "tdd",
			},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, `plugin "superpowers" is incompatible with methodology "tdd"`)
}

func TestValidateProject_Plugin_ExcludesMethodology_DisabledPlugin_NoIssue(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:     1,
		Components:  map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Methodology: domain.MethodologyTDD,
		Plugins: map[string]domain.PluginDef{
			"superpowers": {
				Description:         "Cross-agent skills",
				Enabled:             false,
				InstallMethod:       "claude_plugin",
				ExcludesMethodology: "tdd",
			},
		},
	}
	issues := ValidateProject(cfg)
	// Disabled plugin should not trigger methodology exclusion.
	for _, issue := range issues {
		if contains(issue, "incompatible") {
			t.Errorf("disabled plugin should not trigger exclusion, got: %s", issue)
		}
	}
}

func TestValidator_NonHybridMode_PassedThrough(t *testing.T) {
	dir := t.TempDir()
	for _, m := range []domain.OperationalMode{domain.ModeTeam, domain.ModePersonal} {
		resolved := ResolveHybridMode(m, dir)
		if resolved != m {
			t.Errorf("ResolveHybridMode(%q) = %q, want unchanged", m, resolved)
		}
	}
}

// ─── TeamRole model tier validation ─────────────────────────────────────────

func TestValidateProject_TeamRole_ValidModelTier(t *testing.T) {
	for _, tier := range []string{"premium", "standard", "cheap"} {
		cfg := &domain.ProjectConfig{
			Version:    1,
			Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
			Team: map[string]domain.TeamRole{
				"orchestrator": {Description: "Orchestrator", Mode: "subagent", Model: tier},
			},
		}
		issues := ValidateProject(cfg)
		if len(issues) != 0 {
			t.Errorf("tier %q should be valid, got issues: %v", tier, issues)
		}
	}
}

func TestValidateProject_TeamRole_EmptyModelTier_Valid(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Team: map[string]domain.TeamRole{
			"orchestrator": {Description: "Orchestrator", Mode: "subagent"},
		},
	}
	issues := ValidateProject(cfg)
	if len(issues) != 0 {
		t.Errorf("empty model tier should be valid (uses default), got: %v", issues)
	}
}

func TestValidateProject_TeamRole_InvalidModelTier(t *testing.T) {
	cfg := &domain.ProjectConfig{
		Version:    1,
		Components: map[string]domain.ComponentConfig{"memory": {Enabled: true}},
		Team: map[string]domain.TeamRole{
			"orchestrator": {Description: "Orchestrator", Mode: "subagent", Model: "balanced"},
		},
	}
	issues := ValidateProject(cfg)
	assertContainsIssue(t, issues, "unknown_model_tier")
}

// ─── Policy lock for claude.agent_teams.enabled ─────────────────────────────

func TestValidatePolicy_LockedClaudeAgentTeams_Valid(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"claude.agent_teams.enabled"},
		Required: domain.RequiredBlock{
			Claude: domain.ClaudeConfig{
				AgentTeams: domain.AgentTeamsConfig{Enabled: true},
			},
		},
	}
	issues := ValidatePolicy(cfg)
	for _, issue := range issues {
		if contains(issue, "claude.agent_teams") {
			t.Errorf("unexpected issue for valid locked field: %v", issue)
		}
	}
}

func TestValidatePolicy_LockedUnknownClaudeField_Issue(t *testing.T) {
	cfg := &domain.PolicyConfig{
		Version: 1,
		Mode:    domain.ModeTeam,
		Locked:  []string{"claude.unknown_subkey"},
	}
	issues := ValidatePolicy(cfg)
	assertContainsIssue(t, issues, "claude.unknown_subkey")
}
