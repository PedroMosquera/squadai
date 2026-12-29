package mcp

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
)

const tomlPrefix = "mcp:toml:"

// UserConfigPath returns the file in the home folder where tool looks for MCP
// servers, or "" when it reads them from the project.
func UserConfigPath(tool domain.Adapter, homeDir string) string {
	if t, ok := tool.(tomlMCPConfigurer); ok {
		return t.MCPTOMLConfigPath(homeDir)
	}
	return ""
}

// tomlPlan returns what the TOML config at path should be, and what the user
// should know about servers that are not there as the setup has them.
func (i *Installer) tomlPlan(agent domain.AgentID, path string) (codexconfig.Plan, []string, error) {
	tables := map[string]string{}
	var notes []string
	for _, name := range slices.Sorted(maps.Keys(i.servers)) {
		def := i.servers[name]
		if def.URL == "" && len(def.Command) == 0 {
			notes = append(notes, fmt.Sprintf("Codex does not get the %s server: the setup gives neither a command nor a URL for it.", name))
			continue
		}
		if def.URL != "" && len(def.Environment)+len(def.ForwardEnv) > 0 {
			notes = append(notes, fmt.Sprintf("Codex gets the %s server without its environment variables: it takes none for a remote server.", name))
		}
		tables[name] = renderTOMLServers(i.rootKeyForAgent(agent), map[string]domain.MCPServerDef{name: def})
	}
	p, err := codexconfig.PlanFor(path, i.agentConfigs[agent].projectDir, tables)
	return p, append(notes, planNotes(p)...), err
}

// RestoreNotes says which servers of its project the plan of a restore leaves out or
// changes, and which settings of the user go.
func RestoreNotes(p codexconfig.Plan) []string { return append(otherNotes(p), planNotes(p)...) }

func planNotes(p codexconfig.Plan) (notes []string) {
	for _, name := range p.Kept {
		notes = append(notes, fmt.Sprintf("Codex keeps your own %s server from %s, so SquadAI left its own out.", name, p.Path))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Clashes)) {
		notes = append(notes, fmt.Sprintf("%s. SquadAI left its own out, for all projects. To have it, give the one there another name and run 'squadai apply' again.", codexconfig.Clash(name, p.Clashes[name])))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Replaced)) {
		notes = append(notes, fmt.Sprintf("Codex has one %s server for all projects: SquadAI's own one replaces the one that %s set up. Settings that you add to it in %s stay.", name, p.Replaced[name], p.Path))
	}
	for _, name := range slices.Sorted(slices.Values(p.Adopted)) {
		notes = append(notes, fmt.Sprintf("Another project, or an older version of SquadAI, set up the %s server in %s. It is now as this project asks, for all projects.", name, p.Path))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Stayed)) {
		notes = append(notes, fmt.Sprintf("This project gives the %s server other values now. Your settings for it stay in %s: %s.", name, p.Path, strings.Join(p.Stayed[name], ", ")))
	}
	went := p.UserFields()
	for _, name := range slices.Sorted(maps.Keys(went)) {
		notes = append(notes, wentNote(name, p.Path, went[name]))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Unknown)) {
		notes = append(notes, fmt.Sprintf("SquadAI has no record of who set these on the %s server in %s, so they stay: %s. Take out what is not yours, it could be from another project.", name, p.Path, strings.Join(p.Unknown[name], ", ")))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Dropped)) {
		settings := strings.Join(p.Dropped[name], ", ")
		if !p.Asked(name) {
			notes = append(notes, fmt.Sprintf("Codex does not start with settings for a server that it does not have, and there is no %s server in %s. SquadAI took these out: %s.", name, p.Path, settings))
			continue
		}
		if p.StartsAsBefore(name) {
			notes = append(notes, fmt.Sprintf("The %s server in %s has other values now, and this project did not set it up before, so these settings were left out: %s. Add them again if it needs them.", name, p.Path, settings))
			continue
		}
		notes = append(notes, leftOutNote(name, p.Path, p.Dropped[name]))
	}
	return notes
}

func otherNotes(p codexconfig.Plan) (notes []string) {
	for _, name := range slices.Sorted(maps.Keys(p.Shared)) {
		notes = append(notes, fmt.Sprintf("Codex has one %s server for all projects, and keeps the one that %s set up. To change it, change the setup of both projects and run 'squadai apply' in each. Settings that you add to it in %s stay.", name, p.Shared[name], p.Path))
	}
	for _, name := range slices.Sorted(maps.Keys(p.Stuck)) {
		notes = append(notes, stuckNote(p, name))
	}
	return notes
}

func (i *Installer) planTOMLConfigFile(adapter domain.Adapter, targetPath string) ([]domain.PlannedAction, error) {
	p, notes, err := i.tomlPlan(adapter.ID(), targetPath)
	if err != nil {
		return nil, err
	}
	i.notes, i.blocked = otherNotes(p), nil
	action := domain.PlannedAction{
		ID:         fmt.Sprintf("%s-mcp", adapter.ID()),
		Agent:      adapter.ID(),
		Component:  domain.ComponentMCP,
		Action:     domain.ActionUpdate,
		TargetPath: targetPath,
	}
	without := withoutServers(p.Kept, "you have your own") + withoutServers(slices.Sorted(maps.Keys(p.Clashes)), "Codex would not start in a project with another one")
	switch {
	case p.Problem != nil:
		action.Action = domain.ActionSkip
		action.Description = tomlPrefix + "MCP server configuration left as it is: " + p.Problem.Error()
		i.notes = []string{fmt.Sprintf("Codex's MCP servers were not changed, because of a problem in %s: %v. Fix it and run 'squadai apply' again.", targetPath, p.Problem)}
		i.blocked = []string{targetPath}
		return []domain.PlannedAction{action}, nil
	case p.Next == p.Now && p.OnRecord():
		if len(i.servers) == 0 {
			return nil, nil
		}
		action.Action = domain.ActionSkip
		action.Description = tomlPrefix + "MCP server configuration already up to date" + without
		return []domain.PlannedAction{action}, nil
	case p.Next == p.Now:
		action.Description = tomlPrefix + "record the MCP servers that this project needs"
	case p.Now == "":
		action.Action = domain.ActionCreate
		fallthrough
	default:
		action.Description = tomlPrefix + "write the MCP server block" + without
	}
	i.notes = append(i.notes, notes...)
	return []domain.PlannedAction{action}, nil
}

func stuckNote(p codexconfig.Plan, name string) string {
	return fmt.Sprintf("%s. SquadAI left its own in %s, because you added settings to it, or another project only changes a setting of it. Give one of the two another name.", codexconfig.Clash(name, p.Stuck[name]), p.Path)
}

func (i *Installer) applyTOMLConfigFile(action domain.PlannedAction) error {
	p, _, err := i.tomlPlan(action.Agent, action.TargetPath)
	if err != nil {
		return err
	}
	if p.Problem != nil {
		return fmt.Errorf("change %s: %w", action.TargetPath, p.Problem)
	}
	return p.Write(action.ProjectDir, false)
}

func (i *Installer) verifyTOMLConfigFile(adapter domain.Adapter, targetPath string) ([]domain.VerifyResult, error) {
	p, _, err := i.tomlPlan(adapter.ID(), targetPath)
	if err != nil || len(i.servers) == 0 && p.Problem == nil && p.Current() {
		return nil, err
	}
	exists := domain.VerifyResult{Check: "mcp-toml-exists", Passed: p.Exists, Severity: domain.SeverityInfo, Component: "mcp"}
	if !p.Exists {
		exists.Severity, exists.Message = domain.SeverityError, "MCP TOML config not found: "+targetPath
		return []domain.VerifyResult{exists}, nil
	}
	current := domain.VerifyResult{Check: "mcp-toml-servers-current", Passed: true, Severity: domain.SeverityInfo, Component: "mcp"}
	switch {
	case p.Problem != nil:
		current.Message = fmt.Sprintf("Codex may not start, or lacks MCP servers, because of a problem in %s: %v", targetPath, p.Problem)
	case !p.Current():
		current.Message = "MCP server block does not match expected state: " + targetPath
		for _, name := range slices.Sorted(maps.Keys(p.Clashes)) {
			current.Message += ". " + codexconfig.Clash(name, p.Clashes[name])
		}
	}
	if current.Message != "" {
		current.Passed, current.Severity = false, domain.SeverityError
	}
	results := []domain.VerifyResult{exists, current}
	for _, name := range slices.Sorted(maps.Keys(p.Stuck)) {
		results = append(results, domain.VerifyResult{Check: "mcp-toml-clash", Passed: true, Severity: domain.SeverityWarning, Component: "mcp", Message: stuckNote(p, name)})
	}
	return results, nil
}
