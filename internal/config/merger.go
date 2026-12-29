package config

import (
	"fmt"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// Merge combines user, project, and policy configs with precedence:
//  1. Policy locked fields (highest priority, cannot be overridden)
//  2. Project config
//  3. User config (lowest priority)
//
// Any of the three inputs may be nil (absent). A nil policy means no locks.
// A nil user config means defaults are used. A nil project config means no
// project-level overrides.
//
// When a user or project value conflicts with a policy-locked field, the
// policy value wins and the conflict is recorded in MergedConfig.Violations.
func Merge(user *domain.UserConfig, project *domain.ProjectConfig, policy *domain.PolicyConfig) *domain.MergedConfig {
	merged := &domain.MergedConfig{
		Mode:       domain.ModePersonal,
		Adapters:   make(map[string]domain.AdapterConfig),
		Components: make(map[string]domain.ComponentConfig),
		Paths: domain.PathsConfig{
			BackupDir: "~/.squadai/backups",
		},
	}

	// Layer 1: user defaults.
	if user != nil {
		merged.Mode = user.Mode
		for k, v := range user.Adapters {
			merged.Adapters[k] = cloneAdapterConfig(v)
		}
		for k, v := range user.Components {
			merged.Components[k] = cloneComponentConfig(v)
		}
		if user.Paths.BackupDir != "" {
			merged.Paths.BackupDir = user.Paths.BackupDir
		}
	}

	// Layer 2: project overrides user.
	if project != nil {
		if project.Preset != "" {
			merged.Preset = project.Preset
		}

		// Merge project adapter settings into user adapter settings.
		for k, v := range project.Adapters {
			if existing, exists := merged.Adapters[k]; exists {
				merged.Adapters[k] = mergeAdapterConfig(existing, v)
			} else {
				merged.Adapters[k] = cloneAdapterConfig(v)
			}
		}

		// Merge project component settings into user component settings.
		for k, v := range project.Components {
			if existing, exists := merged.Components[k]; exists {
				merged.Components[k] = mergeComponentConfig(existing, v)
			} else {
				merged.Components[k] = cloneComponentConfig(v)
			}
		}

		if project.Copilot.InstructionsTemplate != "" {
			merged.Copilot.InstructionsTemplate = project.Copilot.InstructionsTemplate
		}
		if project.Copilot.CustomContent != "" {
			merged.Copilot.CustomContent = project.Copilot.CustomContent
		}

		// Merge project-only sections.
		merged.Rules = project.Rules
		if project.Agents != nil {
			merged.Agents = cloneAgentDefs(project.Agents)
		}
		if project.Skills != nil {
			merged.Skills = cloneSkillDefs(project.Skills)
		}
		if project.Commands != nil {
			merged.Commands = cloneCommandDefs(project.Commands)
		}
		if project.MCP != nil {
			merged.MCP = cloneMCPDefs(project.MCP)
		}
		if project.Methodology != "" {
			merged.Methodology = project.Methodology
		}
		if project.ModelTier != "" {
			merged.ModelTier = project.ModelTier
		}
		if project.Memory.Backend != "" || project.Memory.ProjectKeyStrategy != "" || project.Memory.ExportPath != "" || project.Memory.AutoCapture || project.Memory.CaptureOnStop {
			merged.Memory = project.Memory
		}
		if project.Context.DefaultProfile != "" || len(project.Context.Profiles) > 0 {
			merged.Context = project.Context
		}
		if project.Usage.Enforcement != "" || project.Usage.DailyTokenBudget > 0 || project.Usage.SessionTokenBudget > 0 || project.Usage.DailyCostBudget > 0 || project.Usage.SessionCostBudget > 0 {
			merged.Usage = project.Usage
		}
		if len(project.Models.Profiles) > 0 || len(project.Models.Overrides) > 0 {
			merged.Models = project.Models
		}
		if project.Team != nil {
			merged.Team = cloneTeamRoles(project.Team)
		}
		if project.Plugins != nil {
			merged.Plugins = clonePluginDefs(project.Plugins)
		}
		// Claude config — only AgentTeams.Enabled today; project layer wins
		// over user defaults (no Claude config exists at the user layer yet).
		merged.Claude = project.Claude
		merged.Meta = project.Meta
		merged.Copilot.Meta = project.Meta

		// Hooks are additive: project hooks seed the merged config.
		merged.Hooks = mergeHooksConfig(merged.Hooks, project.Hooks)
	}

	// Layer 3: policy locked fields override everything.
	if policy != nil {
		merged.Required = policy.Required
		if policy.Mode != "" {
			merged.Mode = policy.Mode
		}

		locked := buildLockedSet(policy.Locked)

		// Apply required adapter values, recording violations.
		for k, v := range policy.Required.Adapters {
			field := fmt.Sprintf("adapters.%s.enabled", k)
			if _, isLocked := locked[field]; isLocked {
				if existing, exists := merged.Adapters[k]; exists && existing.Enabled != v.Enabled {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked to %v, overriding %v", field, v.Enabled, existing.Enabled))
				}
			}
			// Merge settings: policy required settings override, but preserve
			// non-conflicting settings from lower layers.
			if existing, exists := merged.Adapters[k]; exists {
				result := mergeAdapterConfig(existing, v)
				// Check for locked settings fields.
				for sk := range v.Settings {
					settingsField := fmt.Sprintf("adapters.%s.settings.%s", k, sk)
					if _, isLocked := locked[settingsField]; isLocked {
						if existingVal, hasExisting := existing.Settings[sk]; hasExisting {
							if fmt.Sprintf("%v", existingVal) != fmt.Sprintf("%v", v.Settings[sk]) {
								merged.Violations = append(merged.Violations,
									fmt.Sprintf("field %q locked by policy", settingsField))
							}
						}
					}
				}
				merged.Adapters[k] = result
			} else {
				merged.Adapters[k] = cloneAdapterConfig(v)
			}
		}

		// Apply required component values, recording violations.
		for k, v := range policy.Required.Components {
			field := fmt.Sprintf("components.%s.enabled", k)
			if _, isLocked := locked[field]; isLocked {
				if existing, exists := merged.Components[k]; exists && existing.Enabled != v.Enabled {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked to %v, overriding %v", field, v.Enabled, existing.Enabled))
				}
			}
			if existing, exists := merged.Components[k]; exists {
				merged.Components[k] = mergeComponentConfig(existing, v)
			} else {
				merged.Components[k] = cloneComponentConfig(v)
			}
		}

		// Apply required copilot values, recording violations.
		if policy.Required.Copilot.InstructionsTemplate != "" {
			field := "copilot.instructions_template"
			if _, isLocked := locked[field]; isLocked {
				if merged.Copilot.InstructionsTemplate != "" &&
					merged.Copilot.InstructionsTemplate != policy.Required.Copilot.InstructionsTemplate {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked to %q, overriding %q",
							field,
							policy.Required.Copilot.InstructionsTemplate,
							merged.Copilot.InstructionsTemplate))
				}
			}
			merged.Copilot.InstructionsTemplate = policy.Required.Copilot.InstructionsTemplate
		}

		// Apply required rules, recording violations for locked fields.
		if policy.Required.Rules.TeamStandards != "" {
			field := "rules.team_standards"
			if _, isLocked := locked[field]; isLocked {
				if merged.Rules.TeamStandards != "" &&
					merged.Rules.TeamStandards != policy.Required.Rules.TeamStandards {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked by policy", field))
				}
			}
			merged.Rules.TeamStandards = policy.Required.Rules.TeamStandards
		}

		// Apply required agents, overriding project agents for locked definitions.
		for name, def := range policy.Required.Agents {
			field := fmt.Sprintf("agents.%s", name)
			if _, isLocked := locked[field]; isLocked {
				if _, exists := merged.Agents[name]; exists {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked by policy", field))
				}
			}
			if merged.Agents == nil {
				merged.Agents = make(map[string]domain.AgentDef)
			}
			merged.Agents[name] = def
		}

		servers, plugins := domain.DefaultMCPServers(), domain.DefaultPlugins()
		// Apply required MCP servers, overriding project MCP for locked definitions.
		for name, def := range policy.Required.MCP {
			field := fmt.Sprintf("mcp.%s", name)
			mine, exists := merged.MCP[name]
			want := completeServer(def, mine)
			if _, isLocked := locked[field]; isLocked {
				var fits bool
				if want, fits = lockedServer(def, mine, servers[name]); exists && !fits {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked by policy", field))
				}
			}
			if merged.MCP == nil {
				merged.MCP = make(map[string]domain.MCPServerDef)
			}
			merged.MCP[name] = want
		}

		// Apply required plugins, overriding project plugins for locked definitions.
		for name, def := range policy.Required.Plugins {
			field := fmt.Sprintf("plugins.%s", name)
			mine, exists := merged.Plugins[name]
			want := def.From(mine)
			if _, isLocked := locked[field]; isLocked {
				var fits bool
				if want, fits = lockedPlugin(def, mine, plugins[name]); exists && !fits {
					merged.Violations = append(merged.Violations,
						fmt.Sprintf("field %q locked by policy", field))
				}
			}
			if merged.Plugins == nil {
				merged.Plugins = make(map[string]domain.PluginDef)
			}
			merged.Plugins[name] = want
		}

		// Claude config locked-field handling. Currently only one knob is
		// supported (claude.agent_teams.enabled) — when the field is locked,
		// the required value wins and a violation is recorded if the project
		// layer disagreed.
		const agentTeamsField = "claude.agent_teams.enabled"
		if _, isLocked := locked[agentTeamsField]; isLocked {
			if merged.Claude.AgentTeams.Enabled != policy.Required.Claude.AgentTeams.Enabled {
				merged.Violations = append(merged.Violations,
					fmt.Sprintf("field %q locked to %v, overriding %v",
						agentTeamsField,
						policy.Required.Claude.AgentTeams.Enabled,
						merged.Claude.AgentTeams.Enabled))
			}
			merged.Claude.AgentTeams.Enabled = policy.Required.Claude.AgentTeams.Enabled
		} else if policy.Required.Claude.AgentTeams.Enabled {
			// Even when not strictly locked, a required-true value seeds the
			// merged config (project may still override).
			if !merged.Claude.AgentTeams.Enabled {
				merged.Claude.AgentTeams.Enabled = true
			}
		}

		// Policy hooks are always additive — they append required hooks on top
		// of project-level hooks. There is no "locked" semantics for individual
		// hook entries because additive merge is inherently policy-safe.
		if len(policy.Required.Hooks) > 0 {
			merged.Hooks = mergeHooksConfig(merged.Hooks, policy.Required.Hooks)
		}

		merged.Allowed = policy.Allowed
		emitClaudeAvailableModels(merged, policy)
	}

	completeFromCatalog(merged)
	merged.PersonalAdapters, merged.PersonalComponents = personalEntries(merged, project, policy)
	usePlainLineEndings(merged)
	return merged
}

// usePlainLineEndings makes the texts of the setup equal to the files that hold
// them, which fileutil.ReadText reads.
func usePlainLineEndings(cfg *domain.MergedConfig) {
	plain := func(texts ...*string) {
		for _, text := range texts {
			*text = fileutil.PlainSource(*text)
		}
	}
	plain(&cfg.Rules.TeamStandards, &cfg.Copilot.CustomContent)
	for name, def := range cfg.Agents {
		plain(&def.Description, &def.Prompt)
		cfg.Agents[name] = def
	}
	for name, def := range cfg.Skills {
		plain(&def.Description, &def.Content)
		cfg.Skills[name] = def
	}
	for name, def := range cfg.Commands {
		plain(&def.Description, &def.Template)
		cfg.Commands[name] = def
	}
}

// personalEntries returns the adapters and components that neither the project
// nor its policy mentions. Without either of them, personal settings are the
// whole setup and nothing is returned.
func personalEntries(merged *domain.MergedConfig, project *domain.ProjectConfig, policy *domain.PolicyConfig) (adapters, components map[string]bool) {
	if project == nil && policy == nil {
		return nil, nil
	}
	adapters, components = make(map[string]bool), make(map[string]bool)
	for k := range merged.Adapters {
		adapters[k] = true
	}
	for k := range merged.Components {
		components[k] = true
	}
	mentioned := func(a map[string]domain.AdapterConfig, c map[string]domain.ComponentConfig) {
		for k := range a {
			delete(adapters, k)
		}
		for k := range c {
			delete(components, k)
		}
	}
	if project != nil {
		mentioned(project.Adapters, project.Components)
	}
	if policy != nil {
		mentioned(policy.Required.Adapters, policy.Required.Components)
	}
	return adapters, components
}

// mergeHooksConfig merges two HooksConfig values additively. For each event in
// incoming, matcher groups are matched by Matcher field; new entries are appended
// and existing ones are deduplicated by Command.
func mergeHooksConfig(base, incoming domain.HooksConfig) domain.HooksConfig {
	if len(incoming) == 0 {
		return base
	}
	result := make(domain.HooksConfig)
	for event, matchers := range base {
		cloned := make([]domain.HookMatcher, len(matchers))
		for i, m := range matchers {
			hooksCopy := make([]domain.HookEntry, len(m.Hooks))
			copy(hooksCopy, m.Hooks)
			cloned[i] = domain.HookMatcher{Matcher: m.Matcher, Hooks: hooksCopy}
		}
		result[event] = cloned
	}
	for event, wantMatchers := range incoming {
		for _, wm := range wantMatchers {
			existing := result[event]
			idx := -1
			for i, m := range existing {
				if m.Matcher == wm.Matcher {
					idx = i
					break
				}
			}
			if idx < 0 {
				result[event] = append(result[event], wm)
				continue
			}
			for _, wantEntry := range wm.Hooks {
				found := false
				for _, e := range existing[idx].Hooks {
					if e.Command == wantEntry.Command {
						found = true
						break
					}
				}
				if !found {
					result[event][idx].Hooks = append(result[event][idx].Hooks, wantEntry)
				}
			}
		}
	}
	return result
}

// buildLockedSet converts the locked field list into a set for O(1) lookups.
func buildLockedSet(locked []string) map[string]struct{} {
	set := make(map[string]struct{}, len(locked))
	for _, field := range locked {
		set[strings.TrimSpace(field)] = struct{}{}
	}
	return set
}

// mergeAdapterConfig combines two AdapterConfigs. The override takes precedence for
// Enabled. Settings maps are shallowly merged: override keys replace base keys.
func mergeAdapterConfig(base, override domain.AdapterConfig) domain.AdapterConfig {
	result := domain.AdapterConfig{
		Enabled:  override.Enabled,
		Settings: mergeSettingsMaps(base.Settings, override.Settings),
	}
	return result
}

// mergeComponentConfig combines two ComponentConfigs. Follows the same pattern as adapters.
func mergeComponentConfig(base, override domain.ComponentConfig) domain.ComponentConfig {
	result := domain.ComponentConfig{
		Enabled:  override.Enabled,
		Settings: mergeSettingsMaps(base.Settings, override.Settings),
	}
	return result
}

// mergeSettingsMaps merges two settings maps. Override keys replace base keys.
// Keys present only in base are preserved.
func mergeSettingsMaps(base, override map[string]interface{}) map[string]interface{} {
	if base == nil && override == nil {
		return nil
	}
	result := make(map[string]interface{})
	for k, v := range base {
		result[k] = v
	}
	for k, v := range override {
		result[k] = v
	}
	return result
}

// cloneAdapterConfig returns a deep copy of an AdapterConfig.
func cloneAdapterConfig(ac domain.AdapterConfig) domain.AdapterConfig {
	clone := domain.AdapterConfig{
		Enabled:  ac.Enabled,
		Settings: cloneSettingsMap(ac.Settings),
	}
	return clone
}

// cloneComponentConfig returns a deep copy of a ComponentConfig.
func cloneComponentConfig(cc domain.ComponentConfig) domain.ComponentConfig {
	clone := domain.ComponentConfig{
		Enabled:  cc.Enabled,
		Settings: cloneSettingsMap(cc.Settings),
	}
	return clone
}

// cloneSettingsMap returns a shallow copy of a settings map.
func cloneSettingsMap(m map[string]interface{}) map[string]interface{} {
	if m == nil {
		return nil
	}
	clone := make(map[string]interface{}, len(m))
	for k, v := range m {
		clone[k] = v
	}
	return clone
}

// cloneAgentDefs returns a copy of an agent definitions map.
func cloneAgentDefs(defs map[string]domain.AgentDef) map[string]domain.AgentDef {
	clone := make(map[string]domain.AgentDef, len(defs))
	for k, v := range defs {
		clone[k] = v
	}
	return clone
}

// cloneSkillDefs returns a copy of a skill definitions map.
func cloneSkillDefs(defs map[string]domain.SkillDef) map[string]domain.SkillDef {
	clone := make(map[string]domain.SkillDef, len(defs))
	for k, v := range defs {
		clone[k] = v
	}
	return clone
}

// cloneCommandDefs returns a copy of a command definitions map.
func cloneCommandDefs(defs map[string]domain.CommandDef) map[string]domain.CommandDef {
	clone := make(map[string]domain.CommandDef, len(defs))
	for k, v := range defs {
		clone[k] = v
	}
	return clone
}

// cloneMCPDefs returns a copy of an MCP server definitions map.
func cloneMCPDefs(defs map[string]domain.MCPServerDef) map[string]domain.MCPServerDef {
	clone := make(map[string]domain.MCPServerDef, len(defs))
	for k, v := range defs {
		clone[k] = v
	}
	return clone
}

// cloneTeamRoles returns a copy of a team roles map.
func cloneTeamRoles(defs map[string]domain.TeamRole) map[string]domain.TeamRole {
	clone := make(map[string]domain.TeamRole, len(defs))
	for k, v := range defs {
		role := domain.TeamRole{
			Description: v.Description,
			Mode:        v.Mode,
			SkillRef:    v.SkillRef,
		}
		if v.DelegatesTo != nil {
			role.DelegatesTo = make([]string, len(v.DelegatesTo))
			copy(role.DelegatesTo, v.DelegatesTo)
		}
		clone[k] = role
	}
	return clone
}

// clonePluginDefs returns a copy of a plugin definitions map.
func clonePluginDefs(defs map[string]domain.PluginDef) map[string]domain.PluginDef {
	clone := make(map[string]domain.PluginDef, len(defs))
	for k, v := range defs {
		plugin := v
		if v.Marketplace != nil {
			m := *v.Marketplace
			plugin.Marketplace = &m
		}
		if v.SupportedAgents != nil {
			plugin.SupportedAgents = make([]string, len(v.SupportedAgents))
			copy(plugin.SupportedAgents, v.SupportedAgents)
		}
		clone[k] = plugin
	}
	return clone
}
