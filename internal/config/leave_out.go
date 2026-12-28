package config

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// namesFiles are the sections whose keys become the name of a file or folder.
var namesFiles = map[string]bool{"skills": true, "commands": true, "agents": true, "plugins": true}

const copilot = domain.ComponentID("copilot")

// LeaveOut moves items that cannot be used to cfg.LeftOut: those that would write
// outside their folder or read outside the project, since a cloned repository can
// bring them, and servers with nothing to start, which tools refuse.
func LeaveOut(cfg *domain.MergedConfig, projectDir string) {
	leaveOutNames(cfg, domain.ComponentSkills, "skill", cfg.Skills, func(domain.SkillDef) (on, file bool) { return true, true })
	leaveOutNames(cfg, domain.ComponentCommands, "command", cfg.Commands, func(domain.CommandDef) (on, file bool) { return true, true })
	leaveOutNames(cfg, domain.ComponentAgents, "agent", cfg.Agents, func(domain.AgentDef) (on, file bool) { return true, true })
	leaveOutNames(cfg, domain.ComponentPlugins, "plugin", cfg.Plugins, func(p domain.PluginDef) (on, file bool) { return p.Enabled, p.InstallMethod == "skill_files" })

	for _, name := range slices.Sorted(maps.Keys(cfg.MCP)) {
		if def := cfg.MCP[name]; def.Enabled && shortServer(def) && cfg.Components[string(domain.ComponentMCP)].Enabled {
			delete(cfg.MCP, name)
			cfg.LeftOut = append(cfg.LeftOut, domain.LeftOutItem{Component: domain.ComponentMCP, Name: name, Why: fmt.Sprintf("MCP server %q has no command and no url", name)})
		}
	}

	unreadable := func(component domain.ComponentID, name, label, field, file string) bool {
		if component != copilot && !cfg.Components[string(component)].Enabled {
			return false
		}
		_, err := fileutil.ReadInside(projectDir, path.Join(ProjectConfigDir, file))
		if err == nil {
			return false
		}
		cfg.LeftOut = append(cfg.LeftOut, domain.LeftOutItem{Component: component, Name: name, Why: fmt.Sprintf("%s: %s %q cannot be used: %v", label, field, file, err)})
		return true
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Skills)) {
		if def := cfg.Skills[name]; def.Content == "" && def.ContentFile != "" && unreadable(domain.ComponentSkills, name, fmt.Sprintf("skill %q", name), "content_file", def.ContentFile) {
			delete(cfg.Skills, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Agents)) {
		if def := cfg.Agents[name]; def.Prompt == "" && def.PromptFile != "" && unreadable(domain.ComponentAgents, name, fmt.Sprintf("agent %q", name), "prompt_file", def.PromptFile) {
			delete(cfg.Agents, name)
		}
	}
	if file := cfg.Rules.TeamStandardsFile; cfg.Rules.TeamStandards == "" && file != "" && unreadable(domain.ComponentRules, "", "rules", "team_standards_file", file) {
		cfg.Rules.TeamStandardsFile = ""
	}
	if file, ok := strings.CutPrefix(cfg.Copilot.InstructionsTemplate, "file:"); ok && unreadable(copilot, "", "copilot", "instructions_template", file) {
		cfg.Copilot.InstructionsTemplate = ""
	}
}

// leaveOutNames checks the names of items. uses says whether an item is on, and
// whether SquadAI names a file after it.
func leaveOutNames[Def any](cfg *domain.MergedConfig, component domain.ComponentID, kind string, items map[string]Def, uses func(Def) (on, file bool)) {
	for _, name := range slices.Sorted(maps.Keys(items)) {
		on, file := uses(items[name])
		on = on && cfg.Components[string(component)].Enabled
		unprintable := strings.ContainsFunc(name, unicode.IsControl)
		if !unprintable && (!on || !file || !leadsOut(name)) {
			continue
		}
		delete(items, name)
		if on {
			cfg.LeftOut = append(cfg.LeftOut, domain.LeftOutItem{Component: component, Name: name, Why: fmt.Sprintf(
				"%s %q: its name could lead out of its folder. It must not hold \"..\" as a folder, a drive letter, a backslash or a control character, or start with a slash", kind, name)})
		}
	}
}

// drive is a Windows path, not a name such as "a:b".
var drive = regexp.MustCompile(`^[A-Za-z]:(/|$)`)

// leadsOut reports whether a file of this name could be outside its folder on
// any system.
func leadsOut(name string) bool {
	if strings.HasPrefix(name, "/") || strings.Contains(name, `\`) || drive.MatchString(name) {
		return true
	}
	// Windows drops dots and spaces at the end, which turns ".. " into "..".
	return slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool {
		return strings.HasPrefix(part, "..") && strings.Trim(part, ". ") == ""
	})
}
