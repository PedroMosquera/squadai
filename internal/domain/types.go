package domain

// AgentID identifies a supported AI agent/tool.
type AgentID string

const (
	AgentOpenCode      AgentID = "opencode"
	AgentClaudeCode    AgentID = "claude-code"
	AgentVSCodeCopilot AgentID = "vscode-copilot"
	AgentCursor        AgentID = "cursor"
	AgentWindsurf      AgentID = "windsurf"
	AgentPi            AgentID = "pi"
	AgentCodex         AgentID = "codex"
)

// Methodology identifies a development methodology preset.
type Methodology string

const (
	MethodologyTDD          Methodology = "tdd"
	MethodologySDD          Methodology = "sdd"
	MethodologyConventional Methodology = "conventional"
)

// SetupPreset identifies a named setup configuration shortcut.
type SetupPreset string

const (
	PresetSoloMinimal    SetupPreset = "solo-minimal"
	PresetSoloPower      SetupPreset = "solo-power"
	PresetTeamStandard   SetupPreset = "team-standard"
	PresetEnterpriseLock SetupPreset = "enterprise-locked"
	PresetFullSquad      SetupPreset = "full-squad"
	PresetLean           SetupPreset = "lean"
	PresetCustom         SetupPreset = "custom"
)

// Defaults returns the way of working and the model tier that the preset stands
// for. ok is false for custom and unknown presets.
func (p SetupPreset) Defaults() (methodology Methodology, tier ModelTier, ok bool) {
	switch p {
	case PresetSoloMinimal, PresetLean:
		return MethodologyConventional, ModelTierStarter, true
	case PresetSoloPower, PresetTeamStandard:
		return MethodologyTDD, ModelTierBalanced, true
	case PresetFullSquad:
		return MethodologySDD, ModelTierBalanced, true
	case PresetEnterpriseLock:
		return MethodologySDD, ModelTierPerformance, true
	}
	return "", "", false
}

// ModelTier identifies the AI model cost/quality preset for agent configuration.
type ModelTier string

const (
	ModelTierBalanced    ModelTier = "balanced"
	ModelTierPerformance ModelTier = "performance"
	ModelTierStarter     ModelTier = "starter"
	ModelTierManual      ModelTier = "manual"
)

// DelegationStrategy describes how an agent handles sub-agent delegation.
type DelegationStrategy string

const (
	DelegationNativeAgents DelegationStrategy = "native" // OpenCode, Cursor
	DelegationPromptBased  DelegationStrategy = "prompt" // Claude Code
	DelegationSoloAgent    DelegationStrategy = "solo"   // VS Code, Windsurf, Codex
)

// AdapterLane classifies whether an adapter is team-required or personal-optional.
type AdapterLane string

const (
	LaneTeam     AdapterLane = "team"
	LanePersonal AdapterLane = "personal"
)

// ComponentID identifies an installable component.
type ComponentID string

const (
	ComponentMemory      ComponentID = "memory"
	ComponentRules       ComponentID = "rules"
	ComponentSettings    ComponentID = "settings"
	ComponentMCP         ComponentID = "mcp"
	ComponentAgents      ComponentID = "agents"
	ComponentSkills      ComponentID = "skills"
	ComponentCommands    ComponentID = "commands"
	ComponentPlugins     ComponentID = "plugins"
	ComponentWorkflows   ComponentID = "workflows"
	ComponentPermissions ComponentID = "permissions"
	// ComponentHooks manages the Claude Code hooks config in .claude/settings.json.
	// Active only when ProjectConfig.Hooks is non-empty.
	ComponentHooks ComponentID = "hooks"
	// ComponentAgentTeams installs Claude Code's experimental Agent Teams
	// runtime opt-in (env var injection in .claude/settings.json). Active
	// only when ProjectConfig.Claude.AgentTeams.Enabled is true.
	ComponentAgentTeams ComponentID = "agent_teams"
	// ComponentCleanup is used for stale-file deletion actions that are not
	// associated with a specific installable component.
	ComponentCleanup ComponentID = "cleanup"
	// ComponentInstructions is housekeeping for the shared AGENTS.md: the
	// CLAUDE.md import block, and moving squadai blocks out of the instruction
	// files each harness used to get its own copy in. Not configurable.
	ComponentInstructions ComponentID = "instructions"
	// ComponentBrand installs ASCII-art banner blocks into agent files so
	// developers see a visual indicator that SquadAI is active at session start.
	// Toggled via ProjectConfig.Brand.Enabled (default: true).
	ComponentBrand ComponentID = "brand"
	// ComponentEfficiency injects a short session-efficiency protocol
	// (search-before-read, output summarization, context checkpointing) into
	// each adapter's rules file. Always on by default; disable via
	// components.efficiency.enabled = false.
	ComponentEfficiency ComponentID = "efficiency"
)

// OperationalMode determines config precedence behavior.
type OperationalMode string

const (
	ModeTeam     OperationalMode = "team"
	ModePersonal OperationalMode = "personal"
)

// StepStatus is the outcome of a single pipeline step.
type StepStatus string

const (
	StepPending    StepStatus = "pending"
	StepRunning    StepStatus = "running"
	StepSuccess    StepStatus = "success"
	StepFailed     StepStatus = "failed"
	StepRolledBack StepStatus = "rolled_back"
)

// ActionType describes what a planned step intends to do.
type ActionType string

const (
	ActionCreate ActionType = "create"
	ActionUpdate ActionType = "update"
	ActionDelete ActionType = "delete"
	ActionSkip   ActionType = "skip"
)

// PlannedAction is a single step the planner produces before execution.
type PlannedAction struct {
	ID          string      `json:"id"`
	Agent       AgentID     `json:"agent"`
	Component   ComponentID `json:"component"`
	Action      ActionType  `json:"action"`
	TargetPath  string      `json:"target_path"`
	Description string      `json:"description"`
	// Mode selects the render mode for the action's content. Empty means the
	// full content; "summary" means the condensed variant chosen by the budget
	// fitter. Installers that support summaries (memory, rules) honor it. On a
	// skipped action it can be ModeKeptForUser, ModeLeftAsIs or ModeLeftAlone.
	Mode string `json:"mode,omitempty"`
	// Parts limits a cleanup to these marker sections or top-level JSON keys.
	Parts []string `json:"parts,omitempty"`
	// Unmet is what the setup asks for and the file will not have, because of
	// something of the user's in it.
	Unmet []string `json:"-"`
	// Replaces says why the file that the action writes over counts as the user's.
	Replaces string `json:"replaces,omitempty"`
	// Digest limits the deletion of a file whose content is not on record to
	// the content that the plan saw.
	Digest string `json:"-"`
	// ProjectDir is the project whose files the action may change.
	ProjectDir string `json:"-"`
	// Waits is set on a skipped action that has another one waiting for a yes of the user.
	Waits *Waiting `json:"-"`
}

// Waiting is an action that needs a yes to Question in the review. No flag stands for it.
type Waiting struct {
	Action    PlannedAction
	Question  Conflict
	Instead   string // the ways to answer or to go without the question
	WholeFile bool   // the settings for the same file wait for the same yes
}

// WaitWith returns other, an action for the same file, waiting for the yes that a waits for.
func (a PlannedAction) WaitWith(other PlannedAction) PlannedAction {
	waits := *a.Waits
	waits.Action = other
	other.Waits, other.Action, other.Mode = &waits, ActionSkip, a.Mode
	other.Description, other.Unmet = a.Description, a.Unmet
	return other
}

// NeedsYes reports whether an action waits for a yes in place of a.
func (a PlannedAction) NeedsYes() bool { return a.Waits != nil && a.Mode == ModeLeftAsIs }

// AfterYes returns the action that waits in place of a.
func (a PlannedAction) AfterYes() PlannedAction {
	next := a.Waits.Action
	next.ProjectDir = a.ProjectDir
	return next
}

// ModeKeptForUser marks a skipped action on a file that holds something of the
// user's, so it stays as it is. On a cleanup, the setup no longer uses the file.
const ModeKeptForUser = "kept-for-user"

// ModeLeftAsIs marks a skipped action on a shared file that SquadAI cannot change
// without damage to what the user has there or in another file. Description says why.
const ModeLeftAsIs = "left-as-is"

// ModeLeftAlone marks a skipped action: a symbolic link on the way to its target
// forbids to change it. The description names the link and says why.
const ModeLeftAlone = "left-alone"

// Stays reports whether a skips a file because of the user, not because the
// file is right already.
func (a PlannedAction) Stays() bool {
	return a.Mode == ModeKeptForUser || a.Mode == ModeLeftAsIs || a.Mode == ModeLeftAlone
}

// StepResult records what happened when a PlannedAction was executed.
type StepResult struct {
	Action PlannedAction `json:"action"`
	Status StepStatus    `json:"status"`
	Error  string        `json:"error,omitempty"`
}

// ApplyReport is the full result of a plan execution.
type ApplyReport struct {
	Steps    []StepResult `json:"steps"`
	BackupID string       `json:"backup_id,omitempty"`
	Success  bool         `json:"success"`
}

// Severity levels for verification results.
const (
	SeverityError   = "error"   // check failed — needs action
	SeverityWarning = "warning" // informational — policy override, detected but not configured
	SeverityInfo    = "info"    // check passed
)

// VerifyResult is a single check from the verifier.
type VerifyResult struct {
	Check     string `json:"check"`
	Passed    bool   `json:"passed"`
	Severity  string `json:"severity"`            // "error", "warning", "info"
	Component string `json:"component,omitempty"` // which component or subsystem produced this
	Message   string `json:"message,omitempty"`
	Path      string `json:"path,omitempty"` // project-relative file the result is about, when there is one
}

// VerifyReport is the full verification output.
type VerifyReport struct {
	Results []VerifyResult `json:"results"`
	AllPass bool           `json:"all_pass"`
}
