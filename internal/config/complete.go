package config

import (
	"maps"
	"reflect"
	"slices"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// completeFromCatalog fills in the servers and plugins that the setup only switches
// on or off. Without it a tool gets a server with nothing to start.
func completeFromCatalog(cfg *domain.MergedConfig) {
	servers, plugins := domain.DefaultMCPServers(), domain.DefaultPlugins()
	for name, def := range cfg.MCP {
		cfg.MCP[name] = withType(completeServer(def, servers[name]))
	}
	for name, def := range cfg.Plugins {
		cfg.Plugins[name] = def.From(plugins[name])
	}
}

func withType(def domain.MCPServerDef) domain.MCPServerDef {
	switch {
	case def.Type != "":
	case def.URL != "":
		def.Type = "remote"
	case len(def.Command) > 0:
		def.Type = "local"
	}
	return def
}

// completeServer returns def, or base with what def adds when def does not say how
// to start the server.
func completeServer(def, base domain.MCPServerDef) domain.MCPServerDef {
	if !def.Short() || def.Type != "" && base.Type != "" && def.Type != base.Type {
		return def
	}
	if base.Type == "" {
		base.Type = def.Type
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

// CompletedPolicy returns policy with its required servers as they are together with
// project, which may be nil.
func CompletedPolicy(policy *domain.PolicyConfig, project *domain.ProjectConfig) *domain.PolicyConfig {
	if project == nil {
		return policy
	}
	full := *policy
	full.Required.MCP = maps.Clone(policy.Required.MCP)
	for name, def := range full.Required.MCP {
		full.Required.MCP[name] = completeServer(def, project.MCP[name])
	}
	return &full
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

// lockedServer returns the server that a locked entry of the policy stands for, and
// whether the project's says the same. A short entry stands for the server in the
// catalog: with the project's, a lock would not hold its command or variables. The
// project can choose the version.
func lockedServer(def, mine, known domain.MCPServerDef) (domain.MCPServerDef, bool) {
	switch {
	case known.Short():
		known = mine
	case !mine.Short() && sameServer(mine, known):
		known.Command = mine.Command
	}
	want := completeServer(def, known)
	fits := mine.Enabled == want.Enabled && (mine.Type == "" || want.Type == "" || mine.Type == want.Type) &&
		(mine.Short() || slices.Equal(mine.Command, want.Command) && mine.URL == want.URL) &&
		within(mine.Environment, want.Environment) && within(mine.Headers, want.Headers) &&
		!slices.ContainsFunc(mine.ForwardEnv, func(name string) bool { return !slices.Contains(want.ForwardEnv, name) })
	return want, fits
}

func sameServer(a, b domain.MCPServerDef) bool {
	return a.URL == b.URL && slices.Equal(codexconfig.AnyVersion(a.Command), codexconfig.AnyVersion(b.Command))
}

func within(part, all map[string]string) bool {
	for name, value := range part {
		if v, there := all[name]; !there || v != value {
			return false
		}
	}
	return true
}

// lockedPlugin is lockedServer for plugins.
func lockedPlugin(def, mine, known domain.PluginDef) (domain.PluginDef, bool) {
	if known.Short() {
		known = mine
	}
	want := def.From(known)
	return want, mine.Enabled == want.Enabled && (mine.Short() || reflect.DeepEqual(mine, want))
}
