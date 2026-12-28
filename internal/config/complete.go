package config

import (
	"maps"
	"slices"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// completeFromCatalog fills in the servers and plugins that the setup only switches
// on or off. Without it a tool gets a server with nothing to start.
func completeFromCatalog(cfg *domain.MergedConfig) {
	servers, plugins := domain.DefaultMCPServers(), domain.DefaultPlugins()
	for name, def := range cfg.MCP {
		def = completeServer(def, servers[name])
		switch {
		case def.Type != "":
		case def.URL != "":
			def.Type = "remote"
		case len(def.Command) > 0:
			def.Type = "local"
		}
		cfg.MCP[name] = def
	}
	for name, def := range cfg.Plugins {
		cfg.Plugins[name] = completePlugin(def, plugins[name])
	}
}

func shortServer(def domain.MCPServerDef) bool { return len(def.Command) == 0 && def.URL == "" }

// completeServer returns def, or base with what def adds when def does not say how
// to start the server.
func completeServer(def, base domain.MCPServerDef) domain.MCPServerDef {
	if !shortServer(def) || shortServer(base) || def.Type != "" && def.Type != base.Type {
		return def
	}
	base.Enabled = def.Enabled
	base.Environment = with(base.Environment, def.Environment)
	base.Headers = with(base.Headers, def.Headers)
	for _, name := range def.ForwardEnv {
		if !slices.Contains(base.ForwardEnv, name) {
			base.ForwardEnv = append(slices.Clone(base.ForwardEnv), name)
		}
	}
	return base
}

func with(base, more map[string]string) map[string]string {
	if len(more) == 0 {
		return base
	}
	all := map[string]string{}
	maps.Copy(all, base)
	maps.Copy(all, more)
	return all
}

func shortPlugin(def domain.PluginDef) bool {
	return def.InstallMethod == "" && def.PluginID == "" && def.Package == ""
}

// completePlugin returns def, or base switched like def when def does not say how to
// install the plugin.
func completePlugin(def, base domain.PluginDef) domain.PluginDef {
	if !shortPlugin(def) || shortPlugin(base) {
		return def
	}
	base.Enabled = def.Enabled
	if len(def.SupportedAgents) > 0 {
		base.SupportedAgents = def.SupportedAgents
	}
	return base
}
