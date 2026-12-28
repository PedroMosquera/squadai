package cli

import (
	"github.com/PedroMosquera/squadai/internal/domain"
)

// DefaultMCPServers returns the MCP servers of SquadAI's catalog, switched on.
func DefaultMCPServers() map[string]domain.MCPServerDef { return domain.DefaultMCPServers() }

// AvailablePlugins returns the plugins of SquadAI's catalog.
func AvailablePlugins() map[string]domain.PluginDef { return domain.DefaultPlugins() }

// FilterPlugins filters the plugin catalog based on detected agents and selected methodology.
// Plugins are excluded if:
//   - Their ExcludesMethodology matches the selected methodology
//   - None of their SupportedAgents are among the detected adapters
func FilterPlugins(all map[string]domain.PluginDef, detectedAgents []domain.Adapter, methodology domain.Methodology) map[string]domain.PluginDef {
	// Build set of detected agent IDs
	agentIDs := make(map[string]bool)
	for _, a := range detectedAgents {
		agentIDs[string(a.ID())] = true
	}

	result := make(map[string]domain.PluginDef)
	for name, plugin := range all {
		// Check methodology exclusion
		if plugin.ExcludesMethodology != "" && plugin.ExcludesMethodology == string(methodology) {
			continue
		}
		// Check agent support
		hasAgent := false
		for _, agentID := range plugin.SupportedAgents {
			if agentIDs[agentID] {
				hasAgent = true
				break
			}
		}
		if !hasAgent {
			continue
		}
		result[name] = plugin
	}
	return result
}
