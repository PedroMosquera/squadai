package domain

import "slices"

// DefaultMCPServers returns all MCP server configurations from the curated catalog.
// Each catalog entry is converted to an MCPServerDef with Enabled=true.
// This is the single source of truth — the catalog defines what's available.
func DefaultMCPServers() map[string]MCPServerDef {
	catalog := DefaultMCPCatalog()
	servers := make(map[string]MCPServerDef, len(catalog))
	for _, s := range catalog {
		def := MCPServerDef{
			Type:       s.Type,
			Enabled:    true,
			ForwardEnv: slices.Clone(s.RequiredEnvVars),
		}
		if s.URL != "" {
			def.URL = s.URL
		}
		if s.Command != "" {
			def.Command = append([]string{s.Command}, s.Args...)
		}
		servers[s.Name] = def
	}
	return servers
}

// Short reports whether d only switches a server on or off and does not say how to
// start it.
func (d MCPServerDef) Short() bool { return len(d.Command) == 0 && d.URL == "" }

// Short reports whether d does not say how to install the plugin.
func (d PluginDef) Short() bool {
	return d.InstallMethod == "" && d.PluginID == "" && d.Package == ""
}

// From returns d, or base switched like d when d is short.
func (d PluginDef) From(base PluginDef) PluginDef {
	if !d.Short() || base.Short() {
		return d
	}
	base.Enabled = d.Enabled
	if len(d.SupportedAgents) > 0 {
		base.SupportedAgents = d.SupportedAgents
	}
	return base
}

// DefaultPlugins returns the full catalog of available plugins.
func DefaultPlugins() map[string]PluginDef {
	return map[string]PluginDef{
		"superpowers": {
			Description:         "Advanced AI coding capabilities with autonomous workflows",
			Enabled:             false,
			SupportedAgents:     []string{"claude-code", "opencode", "cursor"},
			InstallMethod:       "claude_plugin",
			PluginID:            "superpowers@claude-plugins-official",
			ExcludesMethodology: "tdd",
		},
		"code-simplifier": {
			Description:     "Simplifies and refactors complex code",
			Enabled:         false,
			SupportedAgents: []string{"claude-code"},
			InstallMethod:   "claude_plugin",
			PluginID:        "code-simplifier@claude-plugins-official",
		},
		"code-review": {
			Description:     "Automated code review with actionable feedback",
			Enabled:         false,
			SupportedAgents: []string{"claude-code"},
			InstallMethod:   "claude_plugin",
			PluginID:        "code-review@claude-plugins-official",
		},
		"frontend-design": {
			Description:     "AI-assisted frontend design and component generation",
			Enabled:         false,
			SupportedAgents: []string{"claude-code"},
			InstallMethod:   "claude_plugin",
			PluginID:        "frontend-design@claude-plugins-official",
		},
	}
}
