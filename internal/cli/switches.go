package cli

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// SetupSwitches says which named parts of a project's setup are on. Parts it
// does not name keep their state.
type SetupSwitches struct {
	Tools   map[string]bool
	Servers map[string]bool
	Plugins map[string]bool
	Memory  bool

	// Orchestrator says whether Claude Code starts with that role. It is
	// saved only while Claude Code is on.
	Orchestrator bool

	// Before is the setup that is being changed, nil for a new one.
	Before *domain.ProjectConfig
}

// SaveSwitches turns parts of an existing setup on or off. `init --merge` only
// adds parts, so it cannot carry an answer of "no", it brings back default parts
// that the user deleted, and it detects the project details again. A server or plugin that is off keeps its
// definition. A tool may be on without being installed here.
func SaveSwitches(projectDir string, s SetupSwitches) error {
	cfg, err := config.LoadProject(projectDir)
	if err != nil {
		return fmt.Errorf("load project config: %w", err)
	}
	for id, on := range s.Tools {
		tool, known := cfg.Adapters[id]
		if !known && !on {
			continue
		}
		if cfg.Adapters == nil {
			cfg.Adapters = make(map[string]domain.AdapterConfig)
		}
		tool.Enabled = on
		cfg.Adapters[id] = tool
	}
	serverOn, pluginOn := false, false
	for name, on := range s.Servers {
		if server, known := cfg.MCP[name]; known {
			server.Enabled = on
			cfg.MCP[name] = server
			serverOn = serverOn || on
		}
	}
	for name, on := range s.Plugins {
		if plugin, known := cfg.Plugins[name]; known {
			plugin.Enabled = on
			cfg.Plugins[name] = plugin
			pluginOn = pluginOn || on
		}
	}
	if cfg.Adapters[string(domain.AgentClaudeCode)].Enabled {
		cfg.Claude.StartWithOrchestrator = &s.Orchestrator
	}

	if s.Before != nil {
		var needed []domain.ComponentID
		if cfg.Methodology != s.Before.Methodology {
			needed = []domain.ComponentID{domain.ComponentAgents, domain.ComponentCommands}
		}
		dropRestored(cfg, s.Before, needed)
		if !reflect.DeepEqual(s.Before.Meta, domain.ProjectMeta{}) {
			cfg.Meta = s.Before.Meta
		}
	}
	setComponent(cfg, domain.ComponentMemory, s.Memory)
	if serverOn {
		setComponent(cfg, domain.ComponentMCP, true)
	}
	if pluginOn {
		setComponent(cfg, domain.ComponentPlugins, true)
	}
	return config.SaveProject(projectDir, cfg)
}

// dropRestored takes out the default skills and components that before did not
// have, except the components that the new answers need.
func dropRestored(cfg, before *domain.ProjectConfig, needed []domain.ComponentID) {
	for name := range cfg.Skills {
		if _, had := before.Skills[name]; !had {
			delete(cfg.Skills, name)
		}
	}
	for name := range cfg.Components {
		if _, had := before.Components[name]; !had && !slices.Contains(needed, domain.ComponentID(name)) {
			delete(cfg.Components, name)
		}
	}
}

func setComponent(cfg *domain.ProjectConfig, id domain.ComponentID, on bool) {
	component, known := cfg.Components[string(id)]
	if !known && !on {
		return
	}
	if cfg.Components == nil {
		cfg.Components = make(map[string]domain.ComponentConfig)
	}
	component.Enabled = on
	cfg.Components[string(id)] = component
}
