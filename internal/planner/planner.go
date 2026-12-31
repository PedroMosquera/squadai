package planner

import (
	"fmt"
	"slices"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/agent_teams"
	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/brand"
	"github.com/PedroMosquera/squadai/internal/components/bundle"
	"github.com/PedroMosquera/squadai/internal/components/commands"
	"github.com/PedroMosquera/squadai/internal/components/copilot"
	"github.com/PedroMosquera/squadai/internal/components/efficiency"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/legacyinstructions"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/components/memory"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/components/plugins"
	"github.com/PedroMosquera/squadai/internal/components/rules"
	"github.com/PedroMosquera/squadai/internal/components/settings"
	"github.com/PedroMosquera/squadai/internal/components/skills"
	"github.com/PedroMosquera/squadai/internal/components/workflows"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
)

// Planner computes the full action plan from merged config and detected adapters.
type Planner struct {
	memoryInstaller      *memory.Installer
	rulesInstaller       *rules.Installer
	settingsInstaller    *settings.Installer
	mcpInstaller         *mcp.Installer
	agentsInstaller      *agents.Installer
	skillsInstaller      *skills.Installer
	commandsInstaller    *commands.Installer
	pluginsInstaller     *plugins.Installer
	workflowsInstaller   *workflows.Installer
	permissionsInstaller *permissions.Installer
	agentTeamsInstaller  *agent_teams.Installer
	hooksInstaller       *hooks.Installer
	brandInstaller       *brand.Installer
	efficiencyInstaller  *efficiency.Installer
	legacyInstructions   *legacyinstructions.Installer
	copilotManager       *copilot.Manager
	copilotConfig        domain.CopilotConfig // of the last Plan
	opts                 Options
	whole                *wholeFiles // of the last Plan
}

// Options controls optional behavior passed to component installers.
type Options struct {
	// SetClaudeDefaultAgent passes the corresponding option to the agents installer.
	SetClaudeDefaultAgent bool
	// OnlyAgents limits the removal of leftovers to these tools, when not empty.
	OnlyAgents []string
	// OverwriteUserFiles replaces roles, skills, commands and workflows that the
	// user wrote or changed.
	OverwriteUserFiles bool
	// Servers and EverySkill are for the options of the same name in bundle.
	Servers    map[string]domain.MCPServerDef
	EverySkill bool
}

// New returns a Planner with default component installers.
func New(opts ...Options) *Planner {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &Planner{
		opts: o,
	}
}

// loadFromSet wires the built Set into the planner's installer fields. Kept
// private: callers should construct the planner via New() and let Plan build
// the set, or use FromSet for test doubles.
func (p *Planner) loadFromSet(s *bundle.Set) {
	p.memoryInstaller = s.Memory
	p.rulesInstaller = s.Rules
	p.settingsInstaller = s.Settings
	p.permissionsInstaller = s.Permissions
	p.mcpInstaller = s.MCP
	p.agentsInstaller = s.Agents
	p.skillsInstaller = s.Skills
	p.commandsInstaller = s.Commands
	p.pluginsInstaller = s.Plugins
	p.workflowsInstaller = s.Workflows
	p.agentTeamsInstaller = s.AgentTeams
	p.hooksInstaller = s.Hooks
	p.brandInstaller = s.Brand
	p.efficiencyInstaller = s.Efficiency
	p.legacyInstructions = s.LegacyInstructions
	p.copilotManager = s.Copilot
}

// Plan returns the ordered list of actions needed to reach the desired state.
// It iterates over enabled adapters and components, collecting actions from
// each component installer, then appends copilot instructions if configured.
func (p *Planner) Plan(cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if err := p.build(cfg, projectDir); err != nil {
		return nil, err
	}
	actions, err := p.planComponents(cfg, adapters, homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	// A built-in role or skill of the same name would replace the user's.
	actions = slices.DeleteFunc(actions, func(a domain.PlannedAction) bool { return isLeftOut(cfg, projectDir, a.TargetPath) })
	p.whole = &wholeFiles{cfg: cfg, homeDir: homeDir, projectDir: projectDir}
	leftovers, err := p.planLeftovers(cfg, adapters, actions, p.whole, homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	actions, err = p.whole.keepUserFiles(append(actions, leftovers...), p.opts.OverwriteUserFiles)
	if err != nil {
		return nil, err
	}
	return cleanup.LeaveLinks(projectDir, actions), nil
}

// build makes the full installer set via the shared bundle builder so the
// planner and verifier cannot drift in how they instantiate components.
func (p *Planner) build(cfg *domain.MergedConfig, projectDir string) error {
	set, err := bundle.Build(cfg, projectDir, bundle.Options{
		SetClaudeDefaultAgent: p.opts.SetClaudeDefaultAgent,
		Servers:               p.opts.Servers,
		EverySkill:            p.opts.EverySkill,
	})
	if err != nil {
		return err
	}
	p.loadFromSet(set)
	return nil
}

func (p *Planner) planComponents(cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	var actions []domain.PlannedAction

	// Collect component actions for each enabled adapter.
	for _, adapter := range adapters {
		adapterCfg, ok := cfg.Adapters[string(adapter.ID())]
		if !ok || !adapterCfg.Enabled {
			continue
		}

		// Memory component.
		if memCfg, ok := cfg.Components[string(domain.ComponentMemory)]; ok && memCfg.Enabled {
			memActions, err := p.memoryInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan memory for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, memActions...)
		}

		// Rules component.
		if rulesCfg, ok := cfg.Components[string(domain.ComponentRules)]; ok && rulesCfg.Enabled {
			rulesActions, err := p.rulesInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan rules for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, rulesActions...)
		}

		// Settings component.
		settled := make(map[string][]byte) // what a file holds once its settings are written
		if settingsCfg, ok := cfg.Components[string(domain.ComponentSettings)]; ok && settingsCfg.Enabled {
			settingsActions, err := p.settingsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan settings for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, settingsActions...)
			for _, a := range settingsActions {
				if a.Action == domain.ActionSkip {
					continue
				}
				if settled[a.TargetPath], err = p.settingsInstaller.RenderContent(a); err != nil {
					return nil, fmt.Errorf("plan settings for %s: %w", adapter.ID(), err)
				}
			}
		}

		// Permissions component (runs after settings so the file exists first).
		if permCfg, ok := cfg.Components[string(domain.ComponentPermissions)]; ok && permCfg.Enabled {
			permActions, err := p.permissionsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan permissions for %s: %w", adapter.ID(), err)
			}
			for i, a := range permActions {
				if content := settled[a.TargetPath]; content != nil {
					if permActions[i], err = p.permissionsInstaller.After(a, content); err != nil {
						return nil, fmt.Errorf("plan permissions for %s: %w", adapter.ID(), err)
					}
					permissions.HoldSettings(actions, permActions[i])
				}
			}
			actions = append(actions, permActions...)
		} else {
			for _, a := range actions {
				if content := settled[a.TargetPath]; content != nil && a.Component == domain.ComponentSettings {
					rules, err := p.permissionsInstaller.AfterSettingsOnly(a, homeDir, projectDir, content)
					if err != nil {
						return nil, fmt.Errorf("plan settings for %s: %w", adapter.ID(), err)
					}
					permissions.HoldSettings(actions, rules)
				}
			}
		}

		// MCP component.
		if mcpCfg, ok := cfg.Components[string(domain.ComponentMCP)]; ok && mcpCfg.Enabled {
			mcpActions, err := p.mcpInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan mcp for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, mcpActions...)
		}

		// Agents component.
		if agentsCfg, ok := cfg.Components[string(domain.ComponentAgents)]; ok && agentsCfg.Enabled {
			agentsActions, err := p.agentsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan agents for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, agentsActions...)
		}

		// Skills component.
		if skillsCfg, ok := cfg.Components[string(domain.ComponentSkills)]; ok && skillsCfg.Enabled {
			skillsActions, err := p.skillsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan skills for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, skillsActions...)
		}

		// Commands component.
		if cmdsCfg, ok := cfg.Components[string(domain.ComponentCommands)]; ok && cmdsCfg.Enabled {
			cmdsActions, err := p.commandsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan commands for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, cmdsActions...)
		}

		// Plugins component.
		if pluginsCfg, ok := cfg.Components[string(domain.ComponentPlugins)]; ok && pluginsCfg.Enabled {
			pluginsActions, err := p.pluginsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plugins plan: %w", err)
			}
			actions = append(actions, pluginsActions...)
		}

		// Workflows component.
		if workflowsCfg, ok := cfg.Components[string(domain.ComponentWorkflows)]; ok && workflowsCfg.Enabled {
			workflowsActions, err := p.workflowsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("workflows plan: %w", err)
			}
			actions = append(actions, workflowsActions...)
		}

		// Agent Teams (Claude Code only). The installer's Plan no-ops for
		// other adapters, so the loop visits it once per pass without harm.
		if p.agentTeamsInstaller != nil {
			atActions, err := p.agentTeamsInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("agent_teams plan: %w", err)
			}
			actions = append(actions, atActions...)
		}

		// Hooks: Claude hooks plus Codex and Pi budget enforcement. Plan no-ops for other adapters.
		if p.hooksInstaller != nil {
			hooksActions, err := p.hooksInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("hooks plan: %w", err)
			}
			actions = append(actions, hooksActions...)
		}

		// Brand component (ASCII banner injection). Runs for any adapter that
		// supports it. The installer's Plan no-ops for unsupported adapters.
		if p.brandInstaller != nil {
			if brandCfg, ok := cfg.Components[string(domain.ComponentBrand)]; ok && brandCfg.Enabled {
				brandActions, err := p.brandInstaller.Plan(adapter, homeDir, projectDir)
				if err != nil {
					return nil, fmt.Errorf("brand plan for %s: %w", adapter.ID(), err)
				}
				actions = append(actions, brandActions...)
			}
		}

		// Efficiency component (session-efficiency protocol). Defaults to ON
		// when the config key is absent so pre-existing projects gain it.
		if p.efficiencyInstaller != nil && bundle.EfficiencyEnabled(cfg) {
			effActions, err := p.efficiencyInstaller.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan efficiency for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, effActions...)
		}

		if p.legacyInstructions != nil {
			legacyActions, err := p.legacyInstructions.Plan(adapter, homeDir, projectDir)
			if err != nil {
				return nil, fmt.Errorf("plan legacy instructions for %s: %w", adapter.ID(), err)
			}
			actions = append(actions, legacyActions...)
		}
	}

	// Copilot instructions (project-level, not adapter-specific).
	p.copilotConfig = cfg.Copilot
	if cfg.Copilot.InstructionsTemplate != "" {
		copilotAction, err := p.copilotManager.Plan(projectDir, cfg.Copilot)
		if err != nil {
			return nil, fmt.Errorf("plan copilot instructions: %w", err)
		}
		actions = append(actions, copilotAction)
	}

	managed.LeaveUnwritable(actions)
	return dedupeSharedInstructions(actions, projectDir), nil
}

// dedupeSharedInstructions keeps the first action per component on the shared
// AGENTS.md. Every adapter plans the same block there; the first enabled one in
// adapter order wins, so the team orchestrator for solo adapters is rendered
// once rather than rewritten by each.
func dedupeSharedInstructions(actions []domain.PlannedAction, projectDir string) []domain.PlannedAction {
	seen := make(map[domain.ComponentID]bool)
	out := actions[:0]
	for _, a := range actions {
		if domain.IsSharedInstructionsFile(projectDir, a.TargetPath) {
			if seen[a.Component] {
				continue
			}
			seen[a.Component] = true
		}
		out = append(out, a)
	}
	return out
}

// sanitizePath converts a file path to a string safe for use in an action ID
// by replacing path separators with dashes.
func sanitizePath(path string) string {
	result := make([]byte, len(path))
	for i := 0; i < len(path); i++ {
		if path[i] == '/' || path[i] == '\\' || path[i] == ':' {
			result[i] = '-'
		} else {
			result[i] = path[i]
		}
	}
	return string(result)
}

// ComponentInstallers returns the installers used by this planner.
// This is used by the executor to delegate Apply calls.
func (p *Planner) ComponentInstallers() map[domain.ComponentID]domain.ComponentInstaller {
	installers := map[domain.ComponentID]domain.ComponentInstaller{
		domain.ComponentMemory: p.memoryInstaller,
	}
	if p.rulesInstaller != nil {
		installers[domain.ComponentRules] = p.rulesInstaller
	}
	if p.settingsInstaller != nil {
		installers[domain.ComponentSettings] = p.settingsInstaller
	}
	if p.mcpInstaller != nil {
		installers[domain.ComponentMCP] = p.mcpInstaller
	}
	if p.agentsInstaller != nil {
		installers[domain.ComponentAgents] = p.agentsInstaller
	}
	if p.skillsInstaller != nil {
		installers[domain.ComponentSkills] = p.skillsInstaller
	}
	if p.commandsInstaller != nil {
		installers[domain.ComponentCommands] = p.commandsInstaller
	}
	if p.pluginsInstaller != nil {
		installers[domain.ComponentPlugins] = p.pluginsInstaller
	}
	if p.workflowsInstaller != nil {
		installers[domain.ComponentWorkflows] = p.workflowsInstaller
	}
	if p.permissionsInstaller != nil {
		installers[domain.ComponentPermissions] = p.permissionsInstaller
	}
	if p.agentTeamsInstaller != nil {
		installers[domain.ComponentAgentTeams] = p.agentTeamsInstaller
	}
	if p.hooksInstaller != nil {
		installers[domain.ComponentHooks] = p.hooksInstaller
	}
	if p.brandInstaller != nil {
		installers[domain.ComponentBrand] = p.brandInstaller
	}
	if p.efficiencyInstaller != nil {
		installers[domain.ComponentEfficiency] = p.efficiencyInstaller
	}
	if p.legacyInstructions != nil {
		installers[domain.ComponentInstructions] = p.legacyInstructions
	}
	return installers
}

// CopilotManager returns the copilot manager for the executor.
func (p *Planner) CopilotManager() *copilot.Manager {
	return p.copilotManager
}

// RenderAction returns the old and new content for a planned action.
// This enables diff display without writing files.
// Must be called AFTER Plan() (which initializes the component installers).
func (p *Planner) RenderAction(action domain.PlannedAction, homeDir, projectDir string) (oldContent, newContent []byte, err error) {
	// Read existing file content (old state).
	existing, readErr := fileutil.ReadTarget(projectDir, action.TargetPath)
	if readErr != nil {
		return nil, nil, fmt.Errorf("read existing file: %w", readErr)
	}
	oldContent = existing

	// For delete actions there is no new content.
	if action.Action == domain.ActionDelete {
		return oldContent, nil, nil
	}
	if action.Action == domain.ActionSkip {
		return oldContent, oldContent, nil
	}

	// Copilot instructions are handled by the copilot manager.
	if action.ID == "copilot-instructions" {
		return oldContent, []byte(p.copilotManager.Render(projectDir, p.copilotConfig, string(oldContent))), nil
	}

	// Route by component.
	switch action.Component {
	case domain.ComponentMemory:
		return p.renderMemory(action, oldContent)

	case domain.ComponentBrand:
		return p.renderBrand(action, oldContent)

	case domain.ComponentRules:
		return p.renderRules(action, oldContent)

	case domain.ComponentSkills:
		return p.renderSkills(action, oldContent)

	case domain.ComponentCommands:
		return p.renderCommands(action, oldContent)

	case domain.ComponentAgents:
		return p.renderAgents(action, oldContent)

	case domain.ComponentMCP:
		return p.renderMCP(action, oldContent)

	case domain.ComponentSettings:
		return p.renderSettings(action, oldContent)

	case domain.ComponentPlugins:
		return p.renderPlugins(action, oldContent)

	case domain.ComponentWorkflows:
		return p.renderWorkflows(action, oldContent)

	case domain.ComponentPermissions:
		return p.renderPermissions(action, oldContent)

	case domain.ComponentAgentTeams:
		return p.renderAgentTeams(action, oldContent)

	case domain.ComponentHooks:
		return p.renderHooks(action, oldContent)

	case domain.ComponentEfficiency:
		return p.renderEfficiency(action, oldContent)

	case domain.ComponentInstructions:
		if p.legacyInstructions == nil {
			return oldContent, oldContent, nil
		}
		rendered, err := p.legacyInstructions.RenderContent(action)
		return oldContent, rendered, err

	case domain.ComponentCleanup:
		removal, err := cleanup.Inspect(projectDir, action.TargetPath, action.Parts...)
		if err != nil {
			return oldContent, nil, err
		}
		if removal.Kind == cleanup.Strip || removal.Kind == cleanup.Delete {
			return oldContent, removal.Content, nil
		}
		return oldContent, oldContent, nil

	default:
		return oldContent, []byte("[content preview not available for " + string(action.Component) + "]"), nil
	}
}

// renderAgentTeams computes what the agent_teams installer would write.
func (p *Planner) renderAgentTeams(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.agentTeamsInstaller == nil {
		return existing, []byte("[agent_teams installer not initialized]"), nil
	}
	rendered, err := p.agentTeamsInstaller.RenderContent(action)
	if err != nil {
		return existing, nil, err
	}
	return existing, rendered, nil
}

// renderHooks computes what the hooks installer would write.
func (p *Planner) renderHooks(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.hooksInstaller == nil {
		return existing, []byte("[hooks installer not initialized]"), nil
	}
	rendered, err := p.hooksInstaller.RenderContent(action)
	if err != nil {
		return existing, nil, err
	}
	return existing, rendered, nil
}

// renderMemory computes what the memory installer would write, honoring the
// action's render mode (summary vs full) and the active memory scope.
func (p *Planner) renderMemory(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.memoryInstaller == nil {
		return existing, []byte("[memory installer not initialized]"), nil
	}
	content := p.memoryInstaller.ContentForAgentID(action.Agent, action.Mode)
	updated := memory.InjectContent(string(existing), action.Agent, content)
	return existing, []byte(updated), nil
}

// renderEfficiency computes what the efficiency installer would write.
func (p *Planner) renderEfficiency(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.efficiencyInstaller == nil {
		return existing, []byte("[efficiency installer not initialized]"), nil
	}
	content, err := p.efficiencyInstaller.ContentForAgentID(action.Agent)
	if err != nil {
		return existing, nil, err
	}
	updated := efficiency.InjectContent(string(existing), action.Agent, content)
	return existing, []byte(updated), nil
}

// renderBrand computes what the brand installer would write.
func (p *Planner) renderBrand(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.brandInstaller == nil {
		return existing, []byte("[brand installer not initialized]"), nil
	}
	banner := brand.TemplateForAgentID(action.Agent)
	updated := brand.InjectContent(string(existing), action.Agent, "```text\n"+banner+"\n```\n")
	return existing, []byte(updated), nil
}

// renderRules computes what the rules installer would write, honoring the
// action's render mode (summary vs full standards).
func (p *Planner) renderRules(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.rulesInstaller == nil {
		return existing, []byte("[rules installer not initialized]"), nil
	}
	content := p.rulesInstaller.ContentForMode(action.Mode)
	if content == "" {
		return existing, existing, nil
	}
	updated := injectSection(string(existing), rules.SectionID, content)
	return existing, []byte(updated), nil
}

// renderSkills computes what the skills installer would write.
func (p *Planner) renderSkills(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.skillsInstaller == nil {
		return existing, []byte("[skills installer not initialized]"), nil
	}
	newContent, err := p.skillsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for skills: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderCommands computes what the commands installer would write.
func (p *Planner) renderCommands(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.commandsInstaller == nil {
		return existing, []byte("[commands installer not initialized]"), nil
	}
	newContent, err := p.commandsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for commands: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderAgents computes what the agents installer would write.
func (p *Planner) renderAgents(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.agentsInstaller == nil {
		return existing, []byte("[agents installer not initialized]"), nil
	}
	newContent, err := p.agentsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for agents: " + err.Error() + "]"), nil
	}
	if newContent == "" {
		return existing, existing, nil
	}
	return existing, []byte(newContent), nil
}

// renderMCP computes what the MCP installer would write.
func (p *Planner) renderMCP(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.mcpInstaller == nil {
		return existing, []byte("[mcp installer not initialized]"), nil
	}
	newContent, err := p.mcpInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for mcp: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderSettings computes what the settings installer would write.
func (p *Planner) renderSettings(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.settingsInstaller == nil {
		return existing, []byte("[settings installer not initialized]"), nil
	}
	newContent, err := p.settingsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for settings: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderPlugins computes what the plugins installer would write.
func (p *Planner) renderPlugins(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.pluginsInstaller == nil {
		return existing, []byte("[plugins installer not initialized]"), nil
	}
	newContent, err := p.pluginsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for plugins: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderWorkflows computes what the workflows installer would write.
func (p *Planner) renderWorkflows(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.workflowsInstaller == nil {
		return existing, []byte("[workflows installer not initialized]"), nil
	}
	newContent, err := p.workflowsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for workflows: " + err.Error() + "]"), nil
	}
	return existing, []byte(newContent), nil
}

// renderPermissions computes what the permissions installer would write.
func (p *Planner) renderPermissions(action domain.PlannedAction, existing []byte) ([]byte, []byte, error) {
	if p.permissionsInstaller == nil {
		return existing, []byte("[permissions installer not initialized]"), nil
	}
	newContent, err := p.permissionsInstaller.RenderContent(action)
	if err != nil {
		return existing, []byte("[content preview not available for permissions: " + err.Error() + "]"), nil
	}
	if newContent == nil {
		return existing, existing, nil
	}
	return existing, newContent, nil
}

// injectSection delegates to marker.InjectSection for inserting or replacing
// managed content between squadai marker tags in a document.
func injectSection(document, sectionID, content string) string {
	return marker.InjectSection(document, sectionID, content)
}
