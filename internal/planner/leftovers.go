package planner

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/brand"
	"github.com/PedroMosquera/squadai/internal/components/efficiency"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/legacyinstructions"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/components/memory"
	"github.com/PedroMosquera/squadai/internal/components/plugins"
	"github.com/PedroMosquera/squadai/internal/components/rules"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/scan"
)

// sectionComponents says which component writes each marker section of the
// shared instructions file. A section that is not named here stays.
var sectionComponents = map[string]domain.ComponentID{
	memory.SectionID:       domain.ComponentMemory,
	rules.SectionID:        domain.ComponentRules,
	brand.SectionID:        domain.ComponentBrand,
	efficiency.SectionID:   domain.ComponentEfficiency,
	agents.TeamSectionID:   domain.ComponentAgents,
	agents.MemorySectionID: domain.ComponentAgents,
	// Unless it holds instructions, see unwantedSections.
	agents.RefinementSectionID: domain.ComponentAgents,
}

// wantedFiles maps each file to the components that write it for the tools
// that are on.
type wantedFiles map[string]map[domain.ComponentID]bool

// leftovers plans the removal of what earlier runs wrote and the setup no
// longer asks for. The project is shared, so neither the tools on this machine
// nor personal settings decide what goes. Whatever the setup leaves open stays.
type leftovers struct {
	cfg                 *domain.MergedConfig
	homeDir, projectDir string

	// on and off are the tools by what the whole team uses.
	on, off []domain.Adapter
	// onHere and offHere are the tools by this user's settings, which decide
	// about the user's own files.
	onHere, offHere []domain.Adapter
	// unclear are the tools that are on, but whose files could not be read.
	unclear []domain.Adapter
	wanted  wantedFiles
	planned map[string]bool
	// inUse are the existing files among wanted and planned. A link or a name
	// in another case leads to the same file.
	inUse []os.FileInfo
	own   *wholeFiles
	// only limits the removal to these tools, when not empty.
	only []string
	// servers is Options.Servers.
	servers map[string]domain.MCPServerDef
}

func (p *Planner) planLeftovers(cfg *domain.MergedConfig, detected []domain.Adapter, actions []domain.PlannedAction, own *wholeFiles, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	l := leftovers{cfg: cfg, own: own, homeDir: homeDir, projectDir: projectDir, only: p.opts.OnlyAgents, servers: p.opts.Servers, wanted: wantedFiles{}, planned: map[string]bool{}}
	for _, a := range actions {
		l.planned[a.TargetPath] = true
	}

	teammates, err := managed.ListPersonalTools(projectDir)
	if err != nil {
		return nil, fmt.Errorf("read what earlier runs wrote: %w", err)
	}
	// A context profile narrows what a run writes, it switches nothing off.
	whole := *cfg
	whole.ActiveContextProfile = nil
	whole.Adapters = maps.Clone(cfg.Adapters)
	for _, tool := range scan.AllAdapters() {
		id := string(tool.ID())
		state, known := cfg.Adapters[id]
		personal := !known || cfg.PersonalAdapters[id]
		switch {
		case state.Enabled:
			l.onHere = append(l.onHere, tool)
		case known:
			l.offHere = append(l.offHere, tool)
		}
		switch {
		case state.Enabled:
		case personal && slices.Contains(teammates, id):
			whole.Adapters[id] = domain.AdapterConfig{Enabled: true, Settings: state.Settings}
		case personal:
			continue
		default:
			l.off = append(l.off, tool)
			continue
		}
		l.on = append(l.on, tool)
		wanted, err := New(p.opts).planWanted(&whole, tool, homeDir, projectDir)
		if err != nil {
			l.unclear = append(l.unclear, tool)
			continue
		}
		for _, a := range wanted {
			if l.wanted[a.TargetPath] == nil {
				l.wanted[a.TargetPath] = map[domain.ComponentID]bool{}
			}
			l.wanted[a.TargetPath][a.Component] = true
		}
	}
	for _, path := range slices.Concat(slices.Collect(maps.Keys(l.wanted)), slices.Collect(maps.Keys(l.planned))) {
		if info, err := os.Stat(path); err == nil {
			l.inUse = append(l.inUse, info)
		}
	}

	files, err := l.wholeFilesAndSwitchedOffTools(detected)
	if err != nil {
		return nil, err
	}
	parts, err := l.partsOfFilesInUse()
	if err != nil {
		return nil, err
	}
	return append(files, parts...), nil
}

func (p *Planner) planWanted(cfg *domain.MergedConfig, tool domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if err := p.build(cfg, projectDir); err != nil {
		return nil, err
	}
	return p.planComponents(cfg, []domain.Adapter{tool}, homeDir, projectDir)
}

func (l *leftovers) wholeFilesAndSwitchedOffTools(detected []domain.Adapter) ([]domain.PlannedAction, error) {
	recorded, err := managed.ListRecordedFiles(l.projectDir)
	if err != nil {
		return nil, fmt.Errorf("read what earlier runs wrote: %w", err)
	}
	var candidates []string
	for _, rel := range recorded {
		candidates = append(candidates, filepath.Join(l.projectDir, rel))
	}
	// Files that only got a section of SquadAI's are not all on record.
	for _, tool := range slices.Concat(l.off, l.offHere) {
		here := slices.ContainsFunc(detected, func(a domain.Adapter) bool { return a.ID() == tool.ID() })
		for _, path := range toolFiles(tool, l.homeDir, l.projectDir) {
			if here || l.inProject(path) {
				candidates = append(candidates, path)
			}
		}
	}
	slices.Sort(candidates)

	var actions []domain.PlannedAction
	for _, path := range slices.Compact(candidates) {
		if l.used(path) {
			continue
		}
		owner, why := l.unwanted(path)
		if owner == nil {
			continue
		}
		removal, err := cleanup.Inspect(l.projectDir, path)
		if err != nil {
			return nil, err
		}
		if a := l.action(owner.ID(), path, why, removal); a != nil {
			actions = append(actions, *a)
		}
	}
	return actions, nil
}

// used reports whether the setup writes the file at path, by this name or
// another one.
func (l *leftovers) used(path string) bool {
	if l.planned[path] || l.wanted[path] != nil {
		return true
	}
	info, err := os.Stat(path)
	return err == nil && slices.ContainsFunc(l.inUse, func(other os.FileInfo) bool { return os.SameFile(info, other) })
}

// unwanted returns the tool that the file at path was written for and why it
// may go, or nil when the setup does not say.
func (l *leftovers) unwanted(path string) (owner domain.Adapter, why string) {
	first := func(tools []domain.Adapter) domain.Adapter {
		for _, tool := range tools {
			if uses(tool, l.homeDir, l.projectDir, path) {
				return tool
			}
		}
		return nil
	}
	if first(l.unclear) != nil {
		return nil, ""
	}
	on, off := l.on, l.off
	if !l.inProject(path) {
		on, off = l.onHere, l.offHere
	}
	if tool := first(on); tool != nil {
		component := cleanup.WholeFileComponent(l.projectDir, path)
		if component == "" || !l.configured(component) || !l.selected(path) || isLeftOut(l.cfg, l.projectDir, path) {
			return nil, ""
		}
		return tool, "the setup no longer uses it"
	}
	if tool := first(off); tool != nil && l.selected(path) {
		return tool, fmt.Sprintf("%s is switched off", tool.ID())
	}
	return nil, ""
}

// isLeftOut reports whether the file at path belongs to an item that the setup
// has, but that cannot be used as it is.
func isLeftOut(cfg *domain.MergedConfig, projectDir, path string) bool {
	component := cleanup.WholeFileComponent(projectDir, path)
	return slices.ContainsFunc(cfg.LeftOut, func(item domain.LeftOutItem) bool {
		file := "/" + item.Name + ".md"
		if component == domain.ComponentSkills {
			file = "/" + item.Name + "/SKILL.md"
		}
		return item.Component == component && strings.HasSuffix(filepath.ToSlash(path), file)
	})
}

func (l *leftovers) inProject(path string) bool {
	return strings.HasPrefix(path, l.projectDir+string(filepath.Separator))
}

// configured reports whether the setup says anything about component. A
// teammate may have a component that it does not mention in their own settings.
func (l *leftovers) configured(component domain.ComponentID) bool {
	_, ok := l.cfg.Components[string(component)]
	return ok && !l.cfg.PersonalComponents[string(component)]
}

func (l *leftovers) enabled(component domain.ComponentID) bool {
	return l.cfg.Components[string(component)].Enabled
}

func (l *leftovers) selected(path string) bool {
	return len(l.only) == 0 || slices.ContainsFunc(slices.Concat(l.on, l.off, l.offHere), func(tool domain.Adapter) bool {
		return slices.Contains(l.only, string(tool.ID())) && uses(tool, l.homeDir, l.projectDir, path)
	})
}

// partsOfFilesInUse plans the removal of sections and keys whose component is
// off, from files that other components still write.
func (l *leftovers) partsOfFilesInUse() ([]domain.PlannedAction, error) {
	parts := map[string][]string{}
	owners := map[string]domain.AgentID{}
	add := func(tool domain.Adapter, path string, names ...string) {
		if path != "" && len(names) > 0 && l.selected(path) {
			parts[path] = append(parts[path], names...)
			owners[path] = domain.BlockOwner(tool.ID(), l.projectDir, path)
		}
	}
	for _, tool := range l.on {
		if slices.ContainsFunc(l.unclear, func(a domain.Adapter) bool { return a.ID() == tool.ID() }) {
			continue
		}
		if l.noServers() {
			path := tool.MCPConfigPath(l.projectDir)
			if path == "" {
				path = tool.ProjectConfigFile(l.projectDir)
			}
			names, err := l.tracked(path, tool.MCPRootKey())
			if err != nil {
				return nil, err
			}
			add(tool, path, names...)
			add(tool, mcp.UserConfigPath(tool, l.homeDir), tool.MCPRootKey())
		}
		if tool.ID() == domain.AgentClaudeCode && l.configured(domain.ComponentAgents) {
			role := filepath.Join(tool.ProjectAgentsDir(l.projectDir), agents.OrchestratorAgent+".md")
			settings := filepath.Join(l.projectDir, ".claude", "settings.json")
			if l.wanted[role] == nil {
				names, err := l.tracked(settings, agents.StartAgentKey)
				if err != nil {
					return nil, err
				}
				add(tool, settings, names...)
			}
		}
		if l.configured(domain.ComponentPlugins) && !l.enabled(domain.ComponentPlugins) {
			for path, keys := range plugins.SettingsKeys(tool, l.projectDir) {
				names, err := l.tracked(path, keys...)
				if err != nil {
					return nil, err
				}
				add(tool, path, names...)
			}
		}
	}
	if len(l.on) > 0 && len(l.unclear) == 0 {
		shared := domain.SharedInstructionsFile(l.projectDir)
		sections, err := l.unwantedSections(shared)
		if err != nil {
			return nil, err
		}
		add(l.on[0], shared, sections...)
	}

	var actions []domain.PlannedAction
	for _, path := range slices.Sorted(maps.Keys(parts)) {
		names := parts[path]
		slices.Sort(names)
		names = slices.Compact(names)
		removal, err := cleanup.Inspect(l.projectDir, path, names...)
		if err != nil {
			return nil, err
		}
		if removal.Kind == cleanup.Delete && l.wanted[path] != nil {
			removal.Kind = cleanup.Strip
		}
		if a := l.action(owners[path], path, "the setup no longer uses it", removal); a != nil {
			a.Parts = names
			actions = append(actions, *a)
		}
	}
	return actions, nil
}

// noServers reports whether the setup asks for no MCP server at all. With a
// profile that filters servers, the MCP installer does the removal itself.
func (l *leftovers) noServers() bool {
	if !l.configured(domain.ComponentMCP) {
		return false
	}
	if !l.enabled(domain.ComponentMCP) {
		return true
	}
	servers := l.servers
	if servers == nil {
		if profile := l.cfg.ActiveContextProfile; profile != nil && profile.MCPServers != nil {
			return false
		}
		servers = l.cfg.MCP
	}
	for _, server := range servers {
		if server.Enabled {
			return false
		}
	}
	return true
}

// tracked returns the keys under which SquadAI recorded its own entries. A
// record of the key alone, from an older version, may cover the user's too.
func (l *leftovers) tracked(path string, keys ...string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	rel, err := filepath.Rel(l.projectDir, path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, key := range keys {
		_, tracked, err := managed.ReadManagedEntries(l.projectDir, rel, key)
		if err != nil {
			return nil, fmt.Errorf("read what earlier runs wrote: %w", err)
		}
		if tracked {
			out = append(out, key)
		}
	}
	return out, nil
}

func (l *leftovers) unwantedSections(path string) ([]string, error) {
	data, err := fileutil.ReadTarget(l.projectDir, path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	text := string(data)
	var out []string
	for _, id := range marker.SectionIDs(text) {
		base, _, _ := strings.Cut(id, ":")
		if base == agents.RefinementSectionID && cleanup.HasInstructions(text) {
			continue
		}
		component, known := sectionComponents[base]
		leftOut := slices.ContainsFunc(l.cfg.LeftOut, func(item domain.LeftOutItem) bool { return item.Name == "" && item.Component == component })
		if known && l.configured(component) && !leftOut && !l.wanted[path][component] {
			out = append(out, id)
		}
	}
	return out, nil
}

// MayHold reports whether the file of a can have something from its component
// already. It is quick, and says yes when it takes a plan to know.
func MayHold(projectDir string, a domain.PlannedAction) bool {
	if a.Action == domain.ActionCreate {
		return false
	}
	if !domain.IsSharedInstructionsFile(projectDir, a.TargetPath) {
		return true
	}
	data, err := fileutil.ReadTarget(projectDir, a.TargetPath)
	return err != nil || slices.ContainsFunc(marker.SectionIDs(string(data)), func(id string) bool {
		base, _, _ := strings.Cut(id, ":")
		component, known := sectionComponents[base]
		return !known || component == a.Component
	})
}

func (l *leftovers) action(owner domain.AgentID, path, why string, removal cleanup.Removal) *domain.PlannedAction {
	a := &domain.PlannedAction{
		ID:         fmt.Sprintf("%s-stale-cleanup-%s", domain.BlockActionPrefix(owner), sanitizePath(path)),
		Agent:      owner,
		Component:  domain.ComponentCleanup,
		TargetPath: path,
	}
	if removal.Kind == cleanup.Unsure {
		removal.Kind = cleanup.Keep
		if data, err := fileutil.ReadText(path); err == nil && l.own.recognizes(path, data, true) {
			removal.Kind, a.Digest = cleanup.Delete, managed.Digest(data)
		}
	}
	switch removal.Kind {
	case cleanup.Delete:
		a.Action = domain.ActionDelete
		a.Description = fmt.Sprintf("delete %s: written by squadai, and %s", path, why)
	case cleanup.Strip:
		a.Action = domain.ActionUpdate
		a.Description = fmt.Sprintf("strip squadai content from %s: %s (file kept)", path, why)
		if len(removal.Left) > 0 {
			a.Description += domain.OneLine(fmt.Sprintf(", but %s stays: %s", strings.Join(removal.Left, ", "), cleanup.Unproven))
		}
	case cleanup.Keep:
		a.Action = domain.ActionSkip
		a.Mode = domain.ModeKeptForUser
		a.Description = fmt.Sprintf("keep %s: %s, but %s", path, why, removal.Why)
	default:
		return nil
	}
	return a
}

// toolFiles returns the single files that SquadAI may write parts of for tool,
// with the import file and the instruction files of older versions.
func toolFiles(tool domain.Adapter, homeDir, projectDir string) []string {
	files := []string{
		tool.SystemPromptFile(homeDir),
		tool.SettingsPath(homeDir),
		tool.ProjectRulesFile(projectDir),
		tool.ProjectConfigFile(projectDir),
		tool.MCPConfigPath(projectDir),
		legacyinstructions.ImportFile(tool, projectDir),
	}
	files = append(files, legacyinstructions.LegacyFiles(tool, homeDir, projectDir)...)
	switch tool.ID() {
	case domain.AgentCodex:
		files = append(files, hooks.CodexHooksPath(projectDir))
	case domain.AgentPi:
		files = append(files, hooks.PiBudgetExtensionPath(projectDir))
	}
	if path, _ := domain.PackageSettings(tool, projectDir); path != "" {
		files = append(files, path)
	}
	return slices.DeleteFunc(files, func(path string) bool { return path == "" })
}

// SharedFiles returns the single files of the project that SquadAI may write
// parts of, for any tool.
func SharedFiles(homeDir, projectDir string) []string {
	var files []string
	for _, tool := range scan.AllAdapters() {
		files = append(files, toolFiles(tool, homeDir, projectDir)...)
	}
	l := leftovers{projectDir: projectDir}
	files = slices.DeleteFunc(files, func(path string) bool { return !l.inProject(path) })
	slices.Sort(files)
	return slices.Compact(files)
}

// uses reports whether the file at path is one that SquadAI writes for tool.
func uses(tool domain.Adapter, homeDir, projectDir, path string) bool {
	return cleanup.ToolComponent(tool, projectDir, path) != "" || slices.Contains(toolFiles(tool, homeDir, projectDir), path)
}
