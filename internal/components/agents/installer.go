package agents

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/model"
	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

const teamSectionID = "team"

// budgetModeSummary mirrors the budget fitter's ModeSummary value on
// domain.PlannedAction.Mode: the compact orchestrator digest is injected
// instead of the full orchestrator when the plan was budget-degraded.
const budgetModeSummary = "summary"
const refinementSectionID = "refinement"

// managerAgentName is SquadAI's own agent, shipped to Claude Code only because
// its frontmatter is in Claude's sub-agent format.
const managerAgentName = "squadai-manager"
const memorySectionID = "memory-protocol"
const refinementPlaceholder = "<!-- empty until /squadai-init populates -->"

// RefinementSectionID and RefinementPlaceholder let a migration tell a
// populated /squadai-init block, which must not be thrown away, from an empty one.
const (
	RefinementSectionID   = refinementSectionID
	TeamSectionID         = teamSectionID
	MemorySectionID       = memorySectionID
	RefinementPlaceholder = refinementPlaceholder
)

// memoryProtocolSubagentStub is the short memory-protocol block injected into
// subagent files. Subagents only need the two daily-use commands; the full
// protocol (promote, reindex, etc.) lives in the orchestrator.
const memoryProtocolSubagentStub = "## Project Memory Protocol\n\nBefore starting work, search memory: `squadai memory search \"<query>\"`.\nAfter significant work, capture decisions: `squadai memory add \"<note>\"`."

// Options controls optional behavior of the agents installer.
type Options struct {
	// SetClaudeDefaultAgent acts as if the setup had
	// claude.start_with_orchestrator, whatever it says.
	SetClaudeDefaultAgent bool
}

// Installer implements domain.ComponentInstaller for agent definitions.
// It writes .opencode/agents/<name>.md files with YAML frontmatter.
// When config.Team is non-empty, it also renders team orchestrator and sub-agent
// templates based on the adapter's delegation strategy.
type Installer struct {
	agents     map[string]domain.AgentDef // custom agents from config
	config     *domain.MergedConfig       // team config for template rendering (nil = V1 behavior)
	projectDir string
	adapters   map[domain.AgentID]domain.Adapter // adapters registered during Plan, used in Apply
	opts       Options
	catalog    *modelcatalog.Catalog // lazily loaded model catalog for role→model resolution
	earlier    *earlierForm          // see RenderEarlier
}

// modelCatalog returns the model catalog for role→model resolution, loading
// it once per installer from explicit homeDir/projectDir override layers.
// Load errors return nil, which makes ResolveRoleModelFor fall back to the
// process-default catalog.
func (i *Installer) modelCatalog(homeDir, projectDir string) *modelcatalog.Catalog {
	if i.catalog != nil {
		return i.catalog
	}
	c, err := modelcatalog.Load(homeDir, projectDir)
	if err != nil {
		return nil
	}
	i.catalog = c
	return i.catalog
}

// modelCatalogForApply resolves the catalog during Apply/render, where only
// the stored projectDir is available.
func (i *Installer) modelCatalogForApply() *modelcatalog.Catalog {
	homeDir, _ := os.UserHomeDir()
	return i.modelCatalog(homeDir, i.projectDir)
}

// New returns an agents installer configured from the merged agent definitions.
// cfg may be nil for backward compatibility (V1 behavior: only custom agents).
// An optional Options value controls extra behavior (e.g. SetClaudeDefaultAgent).
func New(agentDefs map[string]domain.AgentDef, cfg *domain.MergedConfig, projectDir string, opts ...Options) *Installer {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	resolved := make(map[string]domain.AgentDef)
	for name, def := range agentDefs {
		// Resolve prompt content from file if needed.
		if def.Prompt == "" && def.PromptFile != "" && projectDir != "" {
			data, err := fileutil.ReadInside(projectDir, filepath.Join(".squadai", def.PromptFile))
			if err == nil {
				def.Prompt = string(data)
			}
		}
		resolved[name] = def
	}
	return &Installer{
		agents:     resolved,
		config:     cfg,
		projectDir: projectDir,
		adapters:   make(map[domain.AgentID]domain.Adapter),
		opts:       o,
	}
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentAgents
}

// Plan determines what agent file actions are needed for the given adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	// Register adapter for use in Apply (which doesn't receive the adapter).
	i.adapters[adapter.ID()] = adapter

	var actions []domain.PlannedAction

	// Phase 1: Team-based agents (V2 behavior).
	// Prompt/solo delegation strategies write to the rules file rather than an
	// agents directory, so they bypass the SupportsComponent(ComponentAgents) guard.
	if i.config != nil && len(i.config.Team) > 0 && i.config.Methodology != "" {
		strategy := adapter.DelegationStrategy()
		if adapter.SupportsComponent(domain.ComponentAgents) ||
			strategy == domain.DelegationPromptBased ||
			strategy == domain.DelegationSoloAgent {
			teamActions, err := i.planTeamAgents(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			actions = append(actions, teamActions...)
		}
	}

	// Phase 2: Custom agents from config (V1 behavior).
	if !adapter.SupportsComponent(domain.ComponentAgents) {
		return actions, nil
	}

	agentsDir := adapter.ProjectAgentsDir(projectDir)
	if agentsDir == "" {
		return actions, nil
	}
	for _, name := range i.customAgentNames(adapter.ID()) {
		targetPath := filepath.Join(agentsDir, name+".md")
		content, err := i.customAgentContent(adapter.ID(), name)
		if err != nil {
			return nil, err
		}
		actionID := fmt.Sprintf("%s-agent-%s", adapter.ID(), name)

		existing, err := fileutil.ReadTarget(projectDir, targetPath)
		if err != nil {
			return nil, fmt.Errorf("read agent %s: %w", name, err)
		}

		if string(existing) == content {
			actions = append(actions, domain.PlannedAction{
				ID:          actionID,
				Agent:       adapter.ID(),
				Component:   domain.ComponentAgents,
				Action:      domain.ActionSkip,
				TargetPath:  targetPath,
				Description: fmt.Sprintf("agent %s already up to date", name),
			})
			continue
		}

		action := domain.ActionCreate
		if len(existing) > 0 {
			action = domain.ActionUpdate
		}

		actions = append(actions, domain.PlannedAction{
			ID:          actionID,
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgents,
			Action:      action,
			TargetPath:  targetPath,
			Description: fmt.Sprintf("%s agent %s", action, name),
		})
	}

	return actions, nil
}

// planTeamAgents dispatches to the appropriate delegation strategy planner.
func (i *Installer) planTeamAgents(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	switch adapter.DelegationStrategy() {
	case domain.DelegationNativeAgents:
		return i.planNativeAgents(adapter, homeDir, projectDir)
	case domain.DelegationPromptBased:
		return i.planPromptDelegation(adapter, homeDir, projectDir)
	case domain.DelegationSoloAgent:
		return i.planSoloAgent(adapter, homeDir, projectDir)
	default:
		return nil, nil
	}
}

// planNativeAgents plans file creation for each team role as a native agent .md file.
// Used for adapters like OpenCode and Cursor.
func (i *Installer) planNativeAgents(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	agentsDir := adapter.ProjectAgentsDir(projectDir)
	if agentsDir == "" {
		return nil, nil
	}

	methodology := string(i.config.Methodology)
	data := buildTemplateData(adapter, i.config, homeDir, projectDir)

	var actions []domain.PlannedAction

	// Orchestrator first.
	orchestratorContent, err := renderTemplate("orchestrator",
		assets.MustRead("teams/"+methodology+"/orchestrator-native.md"), data)
	if err != nil {
		return nil, fmt.Errorf("render orchestrator template: %w", err)
	}
	orchestratorContent = i.withModel(orchestratorContent, methodology, "orchestrator", adapter.ID(), i.modelCatalog(homeDir, projectDir))

	a, err := i.planNativeAgentFile(adapter, projectDir, agentsDir, "orchestrator", orchestratorContent)
	if err != nil {
		return nil, err
	}
	actions = append(actions, a)

	if adapter.ID() == domain.AgentClaudeCode {
		start, err := i.planStartAgent(projectDir)
		if err != nil {
			return nil, err
		}
		actions = append(actions, start...)
	}

	// Sub-agents for each non-orchestrator team role.
	roles := sortedTeamRoles(i.config.Team)
	for _, roleName := range roles {
		if roleName == "orchestrator" {
			continue
		}
		tmplContent, readErr := assets.Read("teams/" + methodology + "/" + roleName + ".md")
		if readErr != nil {
			// Some roles may not have a dedicated template; skip gracefully.
			continue
		}
		rendered, renderErr := renderTemplate(roleName, tmplContent, data)
		if renderErr != nil {
			return nil, fmt.Errorf("render sub-agent template %s: %w", roleName, renderErr)
		}
		rendered = i.withModel(rendered, methodology, roleName, adapter.ID(), i.modelCatalog(homeDir, projectDir))

		a, err := i.planNativeAgentFile(adapter, projectDir, agentsDir, roleName, rendered)
		if err != nil {
			return nil, err
		}
		actions = append(actions, a)
	}

	return actions, nil
}

// withModel returns the role with the model that the setup gives it, if any.
func (i *Installer) withModel(content, methodology, roleName string, id domain.AgentID, cat *modelcatalog.Catalog) string {
	role, ok := i.config.Team[roleName]
	if !ok {
		return content
	}
	resolve := model.ResolveRoleModelFor
	if i.earlier != nil {
		resolve = model.CatalogRoleModel
	}
	return injectModelIntoFrontmatter(content, resolve(i.config, methodology, roleName, role.Model, id, cat))
}

// planNativeAgentFile produces a single PlannedAction for a native agent file.
func (i *Installer) planNativeAgentFile(adapter domain.Adapter, projectDir, agentsDir, roleName, content string) (domain.PlannedAction, error) {
	translated, err := i.maybeTranslateContent(adapter.ID(), roleName, content)
	if err != nil {
		return domain.PlannedAction{}, fmt.Errorf("translate frontmatter for %s: %w", roleName, err)
	}
	content = translated

	targetPath := filepath.Join(agentsDir, roleName+".md")
	actionID := fmt.Sprintf("%s-team-%s", adapter.ID(), roleName)
	description := fmt.Sprintf("team:native:%s", roleName)

	existing, err := fileutil.ReadTarget(projectDir, targetPath)
	if err != nil {
		return domain.PlannedAction{}, fmt.Errorf("read team agent %s: %w", roleName, err)
	}

	// The memory-protocol block is compared separately: when the protocol asset
	// or the profile memory scope changes, the file needs a rewrite even though
	// the body is unchanged.
	memoryCurrent := hasOnly(string(existing), memorySectionID, i.desiredNativeMemoryContent(adapter.ID(), roleName))

	if isRole(string(existing), content) && memoryCurrent {
		return domain.PlannedAction{
			ID:          actionID,
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgents,
			Action:      domain.ActionSkip,
			TargetPath:  targetPath,
			Description: description,
		}, nil
	}

	action := domain.ActionCreate
	if len(existing) > 0 {
		action = domain.ActionUpdate
	}

	return domain.PlannedAction{
		ID:          actionID,
		Agent:       adapter.ID(),
		Component:   domain.ComponentAgents,
		Action:      action,
		TargetPath:  targetPath,
		Description: description,
	}, nil
}

// isRole reports whether text is the role content plus sections, which all stand
// behind its front matter: tools read that only at the start of a file.
func isRole(text, content string) bool {
	rest := marker.InjectSection(text, refinementSectionID, "")
	rest = marker.InjectSection(rest, memorySectionID, "")
	return strings.TrimRight(rest, "\n") == strings.TrimRight(content, "\n") && strings.HasPrefix(text, frontMatter(content))
}

// frontMatter returns the front matter that text starts with, "" when it has none.
func frontMatter(text string) string {
	const end = "\n---\n"
	at := strings.Index(text, end)
	if at < 0 || !strings.HasPrefix(text, "---\n") {
		return ""
	}
	return text[:at+len(end)]
}

// hasOnly reports whether document has the section once, with content, or not at all
// when that is empty. A second one would be text that nobody compares.
func hasOnly(document, sectionID, content string) bool {
	found := marker.ExtractSections(document, sectionID)
	if content == "" {
		return len(found) == 0
	}
	return len(found) == 1 && found[0] == content
}

// planPromptDelegation plans injection of the orchestrator template into the project rules file.
// Used for adapters like Claude Code that use the Task tool for delegation.
func (i *Installer) planPromptDelegation(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	targetPath := adapter.ProjectRulesFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	methodology := string(i.config.Methodology)
	data := buildTemplateData(adapter, i.config, homeDir, projectDir)

	rendered, err := renderTemplate("orchestrator",
		assets.MustRead("teams/"+methodology+"/orchestrator-prompt.md"), data)
	if err != nil {
		return nil, fmt.Errorf("render prompt orchestrator template: %w", err)
	}

	existing, err := fileutil.ReadTarget(projectDir, targetPath)
	if err != nil {
		return nil, fmt.Errorf("read rules file: %w", err)
	}

	// Use marker.InjectSection to compute the desired file content, including
	// the memory-protocol section (cleared when the memory component owns it).
	desired := marker.InjectSection(string(existing), teamSectionID, rendered)
	desired = i.injectRulesMemoryProtocol(desired, adapter.ID())

	if string(existing) == desired {
		return []domain.PlannedAction{{
			ID:          fmt.Sprintf("%s-team-orchestrator", adapter.ID()),
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgents,
			Action:      domain.ActionSkip,
			TargetPath:  targetPath,
			Description: "team:prompt:orchestrator",
		}}, nil
	}

	action := domain.ActionCreate
	if len(existing) > 0 {
		action = domain.ActionUpdate
	}

	return []domain.PlannedAction{{
		ID:          fmt.Sprintf("%s-team-orchestrator", adapter.ID()),
		Agent:       adapter.ID(),
		Component:   domain.ComponentAgents,
		Action:      action,
		TargetPath:  targetPath,
		Description: "team:prompt:orchestrator",
	}}, nil
}

// planSoloAgent plans injection of the orchestrator template into the project rules file.
// Used for adapters like VS Code Copilot and Windsurf that run all phases inline.
func (i *Installer) planSoloAgent(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	targetPath := adapter.ProjectRulesFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	methodology := string(i.config.Methodology)
	data := buildTemplateData(adapter, i.config, homeDir, projectDir)

	rendered, err := renderTemplate("orchestrator",
		assets.MustRead("teams/"+methodology+"/orchestrator-solo.md"), data)
	if err != nil {
		return nil, fmt.Errorf("render solo orchestrator template: %w", err)
	}

	existing, err := fileutil.ReadTarget(projectDir, targetPath)
	if err != nil {
		return nil, fmt.Errorf("read rules file: %w", err)
	}

	desired := marker.InjectSection(string(existing), teamSectionID, rendered)
	desired = i.injectRulesMemoryProtocol(desired, adapter.ID())

	if string(existing) == desired {
		return []domain.PlannedAction{{
			ID:          fmt.Sprintf("%s-team-orchestrator", adapter.ID()),
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgents,
			Action:      domain.ActionSkip,
			TargetPath:  targetPath,
			Description: "team:solo:orchestrator",
		}}, nil
	}

	action := domain.ActionCreate
	if len(existing) > 0 {
		action = domain.ActionUpdate
	}

	return []domain.PlannedAction{{
		ID:          fmt.Sprintf("%s-team-orchestrator", adapter.ID()),
		Agent:       adapter.ID(),
		Component:   domain.ComponentAgents,
		Action:      action,
		TargetPath:  targetPath,
		Description: "team:solo:orchestrator",
	}}, nil
}

// Apply executes a single planned action.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	if action.Action == domain.ActionDelete {
		if err := fileutil.Remove(action.ProjectDir, action.TargetPath); err != nil {
			return fmt.Errorf("delete agent: %w", err)
		}
		return nil
	}

	if action.Description == startAgentDescription {
		return i.applyStartAgent(action)
	}
	return i.applyContent(action)
}

// WritesPart reports whether action writes a part of a file that SquadAI shares
// with the user, not a role file.
func WritesPart(action domain.PlannedAction) bool {
	return strings.HasPrefix(action.Description, "team:prompt:") || strings.HasPrefix(action.Description, "team:solo:") || action.Description == startAgentDescription
}

// applyContent writes what RenderContent shows for the action.
func (i *Installer) applyContent(action domain.PlannedAction) error {
	content, err := i.RenderContent(action)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0755); err != nil {
		return fmt.Errorf("create folder for %s: %w", action.TargetPath, err)
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, []byte(content), 0644); err != nil {
		return fmt.Errorf("write %s: %w", action.TargetPath, err)
	}
	return nil
}

// keepRefinement carries what /squadai-init wrote into the file over to its
// new content.
func keepRefinement(content, existing string) string {
	refinement := ProjectInstructions(existing)
	if refinement == "" {
		refinement = refinementPlaceholder
	}
	return marker.InjectSection(content, refinementSectionID, refinement)
}

// ProjectInstructions returns what /squadai-init wrote into text, "" when it
// wrote nothing yet.
func ProjectInstructions(text string) string {
	var written []string
	for _, s := range marker.ExtractSections(fileutil.PlainText(text), refinementSectionID) {
		if strings.TrimSpace(s) != "" && strings.TrimSpace(s) != refinementPlaceholder && !slices.Contains(written, s) {
			written = append(written, s)
		}
	}
	return strings.Join(written, "\n\n")
}

// Verify checks post-apply state for the agents component.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	var results []domain.VerifyResult

	// Verify team agent files if team config is present.
	if i.config != nil && len(i.config.Team) > 0 && i.config.Methodology != "" {
		strategy := adapter.DelegationStrategy()
		if adapter.SupportsComponent(domain.ComponentAgents) ||
			strategy == domain.DelegationPromptBased ||
			strategy == domain.DelegationSoloAgent {
			teamResults, err := i.verifyTeamAgents(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			results = append(results, teamResults...)
		}
	}

	// Verify custom agent files.
	if !adapter.SupportsComponent(domain.ComponentAgents) {
		return results, nil
	}
	agentsDir := adapter.ProjectAgentsDir(projectDir)
	if agentsDir == "" {
		return results, nil
	}

	for _, name := range i.customAgentNames(adapter.ID()) {
		targetPath := filepath.Join(agentsDir, name+".md")
		data, err := fileutil.ReadText(targetPath)
		if err != nil {
			results = append(results, domain.VerifyResult{
				Check:   fmt.Sprintf("agent-%s-exists", name),
				Passed:  false,
				Path:    domain.ProjectPath(projectDir, targetPath),
				Message: fmt.Sprintf("agent file not found: %s", targetPath),
			})
			continue
		}

		expected, err := i.customAgentContent(adapter.ID(), name)
		if err != nil {
			return nil, err
		}
		if string(data) == expected {
			results = append(results, domain.VerifyResult{
				Check:  fmt.Sprintf("agent-%s-current", name),
				Passed: true,
			})
		} else {
			results = append(results, domain.VerifyResult{
				Check:   fmt.Sprintf("agent-%s-current", name),
				Passed:  false,
				Path:    domain.ProjectPath(projectDir, targetPath),
				Message: fmt.Sprintf("agent %s content does not match expected", name),
			})
		}
	}

	return results, nil
}

// verifyTeamAgents checks that team-related files are in the expected state.
func (i *Installer) verifyTeamAgents(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	methodology := string(i.config.Methodology)
	data := buildTemplateData(adapter, i.config, homeDir, projectDir)

	var results []domain.VerifyResult

	switch adapter.DelegationStrategy() {
	case domain.DelegationNativeAgents:
		agentsDir := adapter.ProjectAgentsDir(projectDir)
		if agentsDir == "" {
			return nil, nil
		}

		// Verify orchestrator.
		orchestratorRendered, err := renderTemplate("orchestrator",
			assets.MustRead("teams/"+methodology+"/orchestrator-native.md"), data)
		if err != nil {
			return nil, fmt.Errorf("render orchestrator for verify: %w", err)
		}
		orchestratorRendered = i.withModel(orchestratorRendered, methodology, "orchestrator", adapter.ID(), i.modelCatalog(homeDir, projectDir))
		orchestratorContent, err := i.maybeTranslateContent(adapter.ID(), "orchestrator", orchestratorRendered)
		if err != nil {
			return nil, fmt.Errorf("translate orchestrator for verify: %w", err)
		}
		results = append(results, verifyFileContent(projectDir,
			filepath.Join(agentsDir, "orchestrator.md"),
			orchestratorContent, "team-orchestrator"))

		// Verify sub-agents.
		for _, roleName := range sortedTeamRoles(i.config.Team) {
			if roleName == "orchestrator" {
				continue
			}
			tmplContent, readErr := assets.Read("teams/" + methodology + "/" + roleName + ".md")
			if readErr != nil {
				continue
			}
			rendered, renderErr := renderTemplate(roleName, tmplContent, data)
			if renderErr != nil {
				return nil, fmt.Errorf("render %s for verify: %w", roleName, renderErr)
			}
			rendered = i.withModel(rendered, methodology, roleName, adapter.ID(), i.modelCatalog(homeDir, projectDir))
			translated, transErr := i.maybeTranslateContent(adapter.ID(), roleName, rendered)
			if transErr != nil {
				return nil, fmt.Errorf("translate %s for verify: %w", roleName, transErr)
			}
			results = append(results, verifyFileContent(projectDir,
				filepath.Join(agentsDir, roleName+".md"),
				translated, "team-"+roleName))
		}

	case domain.DelegationPromptBased, domain.DelegationSoloAgent:
		targetPath := adapter.ProjectRulesFile(projectDir)
		if targetPath == "" {
			return nil, nil
		}
		diskContent, err := fileutil.ReadText(targetPath)
		if err != nil {
			results = append(results, domain.VerifyResult{
				Check:   "team-orchestrator-file-exists",
				Passed:  false,
				Message: fmt.Sprintf("rules file not found: %s", targetPath),
			})
			return results, nil
		}
		if marker.HasSection(string(diskContent), teamSectionID) {
			results = append(results, domain.VerifyResult{
				Check:  "team-orchestrator-marker-present",
				Passed: true,
			})
		} else {
			results = append(results, domain.VerifyResult{
				Check:   "team-orchestrator-marker-present",
				Passed:  false,
				Message: "team marker section not found in rules file",
			})
		}
	}

	return results, nil
}

// verifyFileContent checks that a file exists and matches the expected content.
// Squadai marker sections (e.g. the refinement block added by apply) are stripped
// from the disk content before comparison so that /squadai-init output does not
// cause a spurious "content does not match" failure.
func verifyFileContent(projectDir, path, expected, checkName string) domain.VerifyResult {
	data, err := fileutil.ReadText(path)
	if err != nil {
		return domain.VerifyResult{
			Check:   fmt.Sprintf("%s-exists", checkName),
			Passed:  false,
			Path:    domain.ProjectPath(projectDir, path),
			Message: fmt.Sprintf("file not found: %s", path),
		}
	}
	if isRole(string(data), expected) {
		return domain.VerifyResult{
			Check:  fmt.Sprintf("%s-current", checkName),
			Passed: true,
		}
	}
	return domain.VerifyResult{
		Check:   fmt.Sprintf("%s-current", checkName),
		Passed:  false,
		Path:    domain.ProjectPath(projectDir, path),
		Message: fmt.Sprintf("%s content does not match expected", checkName),
	}
}

// buildTemplateDataFromAction constructs TemplateData using the adapter's path
// methods. The adapter must have been registered via Plan; if not, an error is
// returned so callers can surface the invariant violation rather than silently
// falling back.
func (i *Installer) buildTemplateDataFromAction(cfg *domain.MergedConfig, roleName string, agentID domain.AgentID) (TemplateData, error) {
	adapter, ok := i.adapters[agentID]
	if !ok {
		return TemplateData{}, fmt.Errorf("agents installer: adapter %q not registered (Plan must run before render/apply)", agentID)
	}

	_, hasContext7 := cfg.MCP["context7"]
	return TemplateData{
		Methodology:        string(cfg.Methodology),
		DelegationStrategy: string(adapter.DelegationStrategy()),
		Language:           cfg.Meta.Language,
		Languages:          cfg.Meta.Languages,
		TestCommand:        cfg.Meta.TestCommand,
		BuildCommand:       cfg.Meta.BuildCommand,
		LintCommand:        cfg.Meta.LintCommand,
		SkillsDir:          projectRelative(i.projectDir, adapter.ProjectSkillsDir(i.projectDir)),
		AgentsDir:          projectRelative(i.projectDir, adapter.ProjectAgentsDir(i.projectDir)),
		TeamRoles:          cfg.Team,
		MCPServers:         cfg.MCP,
		HasContext7:        hasContext7,
		Framework:          cfg.Meta.Framework,
		PackageManager:     cfg.Meta.PackageManager,
		ModelTier:          string(cfg.ModelTier),
		ModelHint:          promptHintForTier(string(cfg.ModelTier)),
	}, nil
}

// RenderContent returns the content that Apply would write for the given action,
// without performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) (string, error) {
	switch {
	case strings.HasPrefix(action.Description, "team:native:"):
		return i.renderNativeAgentContent(action)
	case strings.HasPrefix(action.Description, "team:prompt:"):
		return i.renderMarkerInjectionContent(action, "prompt")
	case strings.HasPrefix(action.Description, "team:solo:"):
		return i.renderMarkerInjectionContent(action, "solo")
	case action.Description == startAgentDescription:
		data, _, err := i.startAgentContent(action.ProjectDir, action.TargetPath)
		return string(data), err
	default:
		return i.renderCustomAgentContent(action)
	}
}

// earlierForm is what the roles for OpenCode and Pi had in the front matter once:
// a model up to 0.11.1 and, for OpenCode, tools switched on up to 0.11.0.
type earlierForm struct{ toolsOn bool }

// RenderEarlier renders a role for OpenCode or Pi as versions up to 0.11.1 wrote it.
func (i *Installer) RenderEarlier(action domain.PlannedAction) ([]string, error) {
	var out []string
	for _, form := range []earlierForm{{toolsOn: true}, {}} {
		earlier := *i
		earlier.earlier = &form
		text, err := earlier.RenderContent(action)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	return out, nil
}

// renderNativeAgentContent computes the content for a native agent file.
func (i *Installer) renderNativeAgentContent(action domain.PlannedAction) (string, error) {
	if i.config == nil {
		return "", fmt.Errorf("renderNativeAgentContent: config is nil")
	}
	roleName := strings.TrimSuffix(filepath.Base(action.TargetPath), ".md")
	methodology := string(i.config.Methodology)
	data, err := i.buildTemplateDataFromAction(i.config, roleName, action.Agent)
	if err != nil {
		return "", err
	}

	var templateContent string
	if roleName == "orchestrator" {
		templateContent = assets.MustRead("teams/" + methodology + "/orchestrator-native.md")
	} else {
		templateContent, err = assets.Read("teams/" + methodology + "/" + roleName + ".md")
		if err != nil {
			return "", fmt.Errorf("read team agent template %s: %w", roleName, err)
		}
	}
	rendered, err := renderTemplate(roleName, templateContent, data)
	if err != nil {
		return "", fmt.Errorf("render team agent template %s: %w", roleName, err)
	}
	rendered = i.withModel(rendered, methodology, roleName, action.Agent, i.modelCatalogForApply())
	translated, err := i.maybeTranslateContent(action.Agent, roleName, rendered)
	if err != nil {
		return "", fmt.Errorf("translate frontmatter for %s: %w", roleName, err)
	}
	existing, err := fileutil.ReadFileOrEmpty(action.TargetPath)
	if err != nil {
		return "", fmt.Errorf("read team agent %s: %w", roleName, err)
	}
	return i.injectNativeMemoryProtocol(keepRefinement(translated, string(existing)), action.Agent, roleName), nil
}

// orchestratorDigestTemplate is the compact orchestrator injected into rules
// files when the budget fitter degrades the agents component to summary mode.
// It keeps the coordination contract while dropping the full workflow prose,
// which remains reachable via the methodology skills.
const orchestratorDigestTemplate = `# {{.Methodology}} Orchestrator (compact)

Token budget forced this section into compact mode. You still coordinate the
{{.Methodology}} workflow — decompose, delegate where sub-agents exist,
synthesize; never implement directly when a sub-agent fits the task.

- Follow the {{.Methodology}} phase order; load each phase's skill from
  ` + "`{{.SkillsDir}}`" + ` at phase start and follow it.
- Delegate proactively at 60% context; pass phase summaries, not the full
  output of prior phases.
{{- if .TestCommand }}
- Test command: ` + "`{{.TestCommand}}`" + `.
{{- end }}
- Long-session hygiene and compaction recovery:
  ` + "`{{.SkillsDir}}/context-discipline/SKILL.md`" + `.
`

// OrchestratorDigest renders the compact orchestrator for token counting.
// It uses placeholder-free minimal data; real installs render with the full
// template data, so this is a close approximation for the budget fitter.
func OrchestratorDigest(methodology string) string {
	rendered, err := renderTemplate("orchestrator-digest", orchestratorDigestTemplate,
		TemplateData{Methodology: methodology})
	if err != nil {
		return orchestratorDigestTemplate
	}
	return rendered
}

// renderMarkerInjectionContent computes the content for a prompt/solo marker injection.
func (i *Installer) renderMarkerInjectionContent(action domain.PlannedAction, variant string) (string, error) {
	if i.config == nil {
		return "", fmt.Errorf("renderMarkerInjectionContent: config is nil")
	}
	methodology := string(i.config.Methodology)
	data, err := i.buildTemplateDataFromAction(i.config, "orchestrator", action.Agent)
	if err != nil {
		return "", err
	}
	templateBody := assets.MustRead("teams/" + methodology + "/orchestrator-" + variant + ".md")
	if action.Mode == budgetModeSummary {
		templateBody = orchestratorDigestTemplate
	}
	rendered, err := renderTemplate("orchestrator", templateBody, data)
	if err != nil {
		return "", fmt.Errorf("render %s orchestrator: %w", variant, err)
	}

	existing, readErr := fileutil.ReadFileOrEmpty(action.TargetPath)
	if readErr != nil {
		return "", fmt.Errorf("read rules file: %w", readErr)
	}

	updated := keepRefinement(marker.InjectSection(string(existing), teamSectionID, rendered), string(existing))
	return i.injectRulesMemoryProtocol(updated, action.Agent), nil
}

// renderCustomAgentContent computes the content for a custom agent file.
func (i *Installer) renderCustomAgentContent(action domain.PlannedAction) (string, error) {
	return i.customAgentContent(action.Agent, strings.TrimPrefix(action.ID, string(action.Agent)+"-agent-"))
}

// customAgentNames lists the single-file agents this installer manages for
// agentID, sorted: config-defined agents plus, for Claude Code, SquadAI's own
// manager agent unless config defines an agent of the same name.
func (i *Installer) customAgentNames(agentID domain.AgentID) []string {
	names := sortedKeys(i.agents)
	if _, shadowed := i.agents[managerAgentName]; agentID == domain.AgentClaudeCode && !shadowed {
		names = append(names, managerAgentName)
		sort.Strings(names)
	}
	return names
}

// customAgentContent returns the bytes Apply writes for a name returned by
// customAgentNames.
func (i *Installer) customAgentContent(agentID domain.AgentID, name string) (string, error) {
	if def, ok := i.agents[name]; ok {
		content, err := renderAgentForAdapter(agentID, name, def)
		if err != nil {
			return "", fmt.Errorf("render agent %s: %w", name, err)
		}
		return content, nil
	}
	if agentID == domain.AgentClaudeCode && name == managerAgentName {
		content, err := assets.Read("agents/" + managerAgentName + ".md")
		if err != nil {
			return "", fmt.Errorf("read built-in agent %s: %w", name, err)
		}
		// The trailing newline matches what the removed install-commands
		// command wrote, so existing installs are adopted as up to date.
		return content + "\n", nil
	}
	return "", fmt.Errorf("agent %q not found in config", name)
}

// renderAgent generates the markdown content for an agent definition with YAML frontmatter.
// New Claude-specific fields (Tools, Skills, MaxTurns, Memory, Effort) are rendered here
// in a neutral format; TranslateFrontmatter converts them to Claude-native syntax when
// the agent is destined for .claude/agents/.
func renderAgent(name string, def domain.AgentDef) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString(fmt.Sprintf("description: %s\n", def.Description))
	if def.Mode != "" {
		b.WriteString(fmt.Sprintf("mode: %s\n", def.Mode))
	}
	if def.Model != "" {
		b.WriteString(fmt.Sprintf("model: %s\n", def.Model))
	}
	if len(def.Permission) > 0 {
		b.WriteString("permission:\n")
		permKeys := make([]string, 0, len(def.Permission))
		for k := range def.Permission {
			permKeys = append(permKeys, k)
		}
		sort.Strings(permKeys)
		for _, k := range permKeys {
			b.WriteString(fmt.Sprintf("  %s: %s\n", k, def.Permission[k]))
		}
	}
	// Tools: emit as OpenCode-style bool map; TranslateFrontmatter converts to
	// comma-separated list for Claude Code.
	if len(def.Tools) > 0 {
		toolKeys := make([]string, len(def.Tools))
		copy(toolKeys, def.Tools)
		sort.Strings(toolKeys)
		b.WriteString("tools:\n")
		for _, t := range toolKeys {
			b.WriteString(fmt.Sprintf("  %s: true\n", strings.ToLower(t)))
		}
	}
	// Skills: list of skill file paths (Claude Code only).
	if len(def.Skills) > 0 {
		b.WriteString("skills:\n")
		for _, s := range def.Skills {
			b.WriteString(fmt.Sprintf("  - %s\n", s))
		}
	}
	// MaxTurns: turn budget cap (Claude Code only).
	if def.MaxTurns > 0 {
		b.WriteString(fmt.Sprintf("max_turns: %d\n", def.MaxTurns))
	}
	// Memory: explicit file paths (Claude Code only); overrides scope injection.
	if len(def.Memory) > 0 {
		b.WriteString("memory:\n")
		for _, m := range def.Memory {
			b.WriteString(fmt.Sprintf("  - %s\n", m))
		}
	}
	// Effort: reasoning budget (Claude Code only).
	if def.Effort != "" {
		b.WriteString(fmt.Sprintf("effort: %s\n", def.Effort))
	}
	b.WriteString("---\n")
	if def.Prompt != "" {
		b.WriteString("\n")
		b.WriteString(def.Prompt)
		if !strings.HasSuffix(def.Prompt, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// renderAgentForAdapter renders an agent definition for a specific adapter.
// For Claude Code the content is translated to Claude-native frontmatter.
// For all other adapters, Claude-only fields (skills, max_turns, memory, effort,
// and the tools bool map) are stripped so they don't pollute adapter configs that
// don't understand them.
func renderAgentForAdapter(agentID domain.AgentID, name string, def domain.AgentDef) (string, error) {
	content := renderAgent(name, def)
	if agentID == domain.AgentClaudeCode {
		return claude.TranslateFrontmatter(content, name, "project")
	}
	return stripClaudeOnlyFields(content), nil
}

// stripClaudeOnlyFields removes frontmatter keys that are only meaningful for
// Claude Code agents so they don't appear in Cursor / Windsurf / OpenCode files.
func stripClaudeOnlyFields(content string) string {
	const sep = "---\n"
	// Split on the closing frontmatter delimiter.
	first := strings.Index(content, sep)
	if first < 0 {
		return content
	}
	second := strings.Index(content[first+len(sep):], sep)
	if second < 0 {
		return content
	}
	fmStart := first + len(sep)
	fmEnd := fmStart + second

	frontmatter := content[fmStart:fmEnd]
	body := content[fmEnd+len(sep):]

	// Strip known Claude-only keys and their multi-line values.
	claudeOnlyKeys := []string{"skills", "max_turns", "memory", "effort", "tools"}
	var kept []string
	lines := strings.Split(frontmatter, "\n")
	skip := false
	for _, line := range lines {
		// Detect a new top-level key (no leading space).
		if len(line) > 0 && line[0] != ' ' && strings.Contains(line, ":") {
			key := strings.SplitN(line, ":", 2)[0]
			skip = containsStr(claudeOnlyKeys, strings.TrimSpace(key))
		}
		if !skip {
			kept = append(kept, line)
		}
	}

	rebuilt := sep + strings.Join(kept, "\n") + sep + body
	return rebuilt
}

// memoryProtocolAsset returns the path of the per-adapter memory-protocol asset
// embedded in internal/assets/projectmemory/. Returns an empty string for adapters
// that have no dedicated protocol file (e.g. Cursor falls back to opencode).
func memoryProtocolAsset(agentID domain.AgentID) string {
	switch agentID {
	case domain.AgentClaudeCode:
		return "projectmemory/protocol-claude.md"
	case domain.AgentOpenCode, domain.AgentCursor:
		return "projectmemory/protocol-opencode.md"
	case domain.AgentVSCodeCopilot:
		return "projectmemory/protocol-vscode.md"
	case domain.AgentWindsurf:
		return "projectmemory/protocol-windsurf.md"
	default:
		return ""
	}
}

// injectMemoryProtocol injects the memory-protocol block into content using the
// marker package. If no asset exists for the given adapter the content is
// returned unchanged. Injection is idempotent — InjectSection handles that.
func injectMemoryProtocol(content string, agentID domain.AgentID) string {
	assetPath := memoryProtocolAsset(agentID)
	if assetPath == "" {
		return content
	}
	proto, err := assets.Read(assetPath)
	if err != nil {
		// Asset missing at runtime — skip silently so a missing file doesn't
		// break apply for unrelated adapters.
		return content
	}
	return marker.InjectSection(content, memorySectionID, proto)
}

// profileMemoryScope returns the active context profile's memory scope, or ""
// when no profile is active.
func (i *Installer) profileMemoryScope() string {
	if i.config == nil || i.config.ActiveContextProfile == nil {
		return ""
	}
	return i.config.ActiveContextProfile.MemoryScope
}

// memoryComponentEnabled reports whether the merged config enables the memory
// component.
func (i *Installer) memoryComponentEnabled() bool {
	if i.config == nil {
		return false
	}
	c, ok := i.config.Components[string(domain.ComponentMemory)]
	return ok && c.Enabled
}

// injectRulesMemoryProtocol computes the memory-protocol section for a rules
// file (prompt/solo delegation). When the memory component is enabled it owns
// the rules-file protocol, so the legacy duplicate section is cleared here —
// team-mode users must end up with exactly one memory protocol per rules file.
// A profile memory scope of "none" clears it too. Full injection is kept only
// when the memory component is disabled.
func (i *Installer) injectRulesMemoryProtocol(content string, agentID domain.AgentID) string {
	if i.profileMemoryScope() == "none" || i.memoryComponentEnabled() {
		return marker.InjectSection(content, memorySectionID, "")
	}
	return injectMemoryProtocol(content, agentID)
}

// desiredNativeMemoryContent returns the memory-protocol block a native agent
// file should carry: full protocol for the orchestrator, the short stub for
// sub-agents, and profile-scope overrides (summary → stub everywhere, none →
// no block at all). Empty string means the section should be absent.
func (i *Installer) desiredNativeMemoryContent(agentID domain.AgentID, roleName string) string {
	assetPath := memoryProtocolAsset(agentID)
	if assetPath == "" {
		return ""
	}
	switch i.profileMemoryScope() {
	case "none":
		return ""
	case "summary":
		return memoryProtocolSubagentStub
	}
	if roleName == "orchestrator" {
		proto, err := assets.Read(assetPath)
		if err != nil {
			return ""
		}
		return proto
	}
	return memoryProtocolSubagentStub
}

// injectNativeMemoryProtocol injects (or clears) the memory-protocol block in
// a native agent file according to desiredNativeMemoryContent.
func (i *Installer) injectNativeMemoryProtocol(content string, agentID domain.AgentID, roleName string) string {
	return marker.InjectSection(content, memorySectionID,
		i.desiredNativeMemoryContent(agentID, roleName))
}

func sortedKeys(m map[string]domain.AgentDef) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedTeamRoles(m map[string]domain.TeamRole) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// maybeTranslateContent translates the rendered agent content to the adapter-native
// frontmatter format. For Claude Code, this converts OpenCode-style YAML frontmatter
// to Claude's native format (name, color, model, memory fields; stripped mode field).
func (i *Installer) maybeTranslateContent(agentID domain.AgentID, roleName, content string) (string, error) {
	switch {
	case agentID == domain.AgentClaudeCode:
		return claude.TranslateFrontmatter(content, roleName, "project")
	case agentID == domain.AgentOpenCode && (i.earlier == nil || !i.earlier.toolsOn):
		return withoutToolsOn(content), nil
	}
	return content, nil
}

var (
	toolOn  = regexp.MustCompile(`(?m)^  \w+: true\n`)
	noTools = regexp.MustCompile(`(?m)^tools:\n([^ ])`)
)

// withoutToolsOn returns a role of SquadAI's without the tools that its front matter
// switches on. OpenCode has them on anyway, and would put this over a deny of the user.
func withoutToolsOn(role string) string {
	front := frontMatter(role)
	return noTools.ReplaceAllString(toolOn.ReplaceAllString(front, ""), "$1") + role[len(front):]
}

func containsStr(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
