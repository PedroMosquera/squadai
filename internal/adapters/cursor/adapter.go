package cursor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/PedroMosquera/squadai/internal/adapters/paths"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// Adapter implements domain.Adapter for the Cursor agent.
// Cursor is a personal-lane editor with native sub-agent delegation.
type Adapter struct {
	// lookPath resolves a binary name to an absolute path.
	// Defaults to exec.LookPath. Injected for testing.
	lookPath func(name string) (string, error)

	// statPath checks whether a filesystem path exists.
	// Defaults to os.Stat. Injected for testing.
	statPath func(name string) (os.FileInfo, error)
}

// New returns an Adapter with production filesystem dependencies.
func New() *Adapter {
	return &Adapter{
		lookPath: exec.LookPath,
		statPath: os.Stat,
	}
}

// NewWithDeps returns an Adapter with injected dependencies (for testing).
func NewWithDeps(lookPath func(string) (string, error), statPath func(string) (os.FileInfo, error)) *Adapter {
	return &Adapter{
		lookPath: lookPath,
		statPath: statPath,
	}
}

// ID returns the agent identifier.
func (a *Adapter) ID() domain.AgentID {
	return domain.AgentCursor
}

// Lane returns the adapter lane. Cursor is personal-optional.
func (a *Adapter) Lane() domain.AdapterLane {
	return domain.LanePersonal
}

// Binaries are the commands that mark the agent as installed.
var Binaries = []string{"cursor", "cursor-agent"}

// Detect checks whether the cursor or cursor-agent binary is on PATH and
// whether the config directory (~/.cursor) exists. The grok binary is left
// out: that terminal UI does not use .cursor/agents.
func (a *Adapter) Detect(_ context.Context, homeDir string) (installed bool, configFound bool, err error) {
	for _, bin := range Binaries {
		if _, lookErr := a.lookPath(bin); lookErr == nil {
			installed = true
			break
		}
	}

	configDir := ConfigDir(homeDir)
	info, statErr := a.statPath(configDir)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return installed, false, nil
		}
		return false, false, statErr
	}
	configFound = info.IsDir()

	return installed, configFound, nil
}

// GlobalConfigDir returns ~/.cursor.
func (a *Adapter) GlobalConfigDir(homeDir string) string {
	return ConfigDir(homeDir)
}

// SystemPromptFile returns ~/.cursor/.cursorrules.
func (a *Adapter) SystemPromptFile(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), ".cursorrules")
}

// SkillsDir returns ~/.cursor/skills.
func (a *Adapter) SkillsDir(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "skills")
}

// SettingsPath returns ~/.cursor/mcp.json.
func (a *Adapter) SettingsPath(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "mcp.json")
}

// SupportsComponent reports whether Cursor supports a given component.
func (a *Adapter) SupportsComponent(c domain.ComponentID) bool {
	switch c {
	case domain.ComponentMemory, domain.ComponentRules, domain.ComponentSettings,
		domain.ComponentMCP, domain.ComponentAgents, domain.ComponentSkills,
		domain.ComponentPlugins, domain.ComponentBrand, domain.ComponentEfficiency:
		return true
	default:
		return false
	}
}

// ProjectConfigFile returns <projectDir>/.cursor/mcp.json.
func (a *Adapter) ProjectConfigFile(projectDir string) string {
	return filepath.Join(projectDir, ".cursor", "mcp.json")
}

// ProjectRulesFile returns the shared <projectDir>/AGENTS.md
// (https://cursor.com/docs/context/rules).
func (a *Adapter) ProjectRulesFile(projectDir string) string {
	return domain.SharedInstructionsFile(projectDir)
}

// LegacyInstructionsFiles returns the structured rule file squadai wrote
// before AGENTS.md became canonical.
func (a *Adapter) LegacyInstructionsFiles(_, projectDir string) []string {
	return []string{filepath.Join(projectDir, ".cursor", "rules", "squadai.mdc")}
}

// LegacyRulesFrontmatter is the frontmatter squadai's rules installer put at
// the top of the legacy rule file, so the migration can recognize it.
func (a *Adapter) LegacyRulesFrontmatter() string {
	return "---\ndescription: Project coding standards and architecture\nalwaysApply: true\n---\n\n"
}

// ProjectAgentsDir returns <projectDir>/.cursor/agents.
func (a *Adapter) ProjectAgentsDir(projectDir string) string {
	return filepath.Join(projectDir, ".cursor", "agents")
}

// ProjectSkillsDir returns <projectDir>/.agents/skills, the Agent Skills
// standard location, which this harness reads natively:
// https://cursor.com/docs/context/skills
func (a *Adapter) ProjectSkillsDir(projectDir string) string {
	return filepath.Join(projectDir, ".agents", "skills")
}

// ProjectCommandsDir returns empty string — Cursor does not support project commands.
func (a *Adapter) ProjectCommandsDir(_ string) string {
	return ""
}

// DelegationStrategy returns DelegationNativeAgents — Cursor supports native sub-agents.
func (a *Adapter) DelegationStrategy() domain.DelegationStrategy {
	return domain.DelegationNativeAgents
}

// SupportsSubAgents returns true — Cursor supports named sub-agents.
func (a *Adapter) SupportsSubAgents() bool {
	return true
}

// SubAgentsDir returns ~/.cursor/agents.
func (a *Adapter) SubAgentsDir(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "agents")
}

// SupportsWorkflows returns false — Cursor does not support workflow files.
func (a *Adapter) SupportsWorkflows() bool {
	return false
}

// WorkflowsDir returns empty string — Cursor does not support workflows.
func (a *Adapter) WorkflowsDir(_ string) string {
	return ""
}

// MCPRootKey returns "mcpServers" — Cursor uses the standard mcpServers key.
func (a *Adapter) MCPRootKey() string { return "mcpServers" }

// MCPURLKey returns "url" — Cursor uses the standard URL key.
func (a *Adapter) MCPURLKey() string { return "url" }

// MCPConfigPath returns <projectDir>/.cursor/mcp.json.
func (a *Adapter) MCPConfigPath(projectDir string) string {
	return filepath.Join(projectDir, ".cursor", "mcp.json")
}

// MCPCommandStyle returns "split" — Cursor uses command + args.
func (a *Adapter) MCPCommandStyle() string { return "split" }

// MCPEnvKey returns "env" — Cursor uses the standard env key.
func (a *Adapter) MCPEnvKey() string { return "env" }

// MCPTypeField always returns empty string — Cursor infers stdio vs remote from URL presence.
func (a *Adapter) MCPTypeField(_ domain.MCPServerDef) string { return "" }

// RulesFrontmatter returns "": team standards are a marker block in AGENTS.md.
func (a *Adapter) RulesFrontmatter() string { return "" }

// RulesFileSizeCap returns 0 — Cursor has no known rules file size limit.
func (a *Adapter) RulesFileSizeCap() int { return 0 }

// ConfigDir returns the root config directory for Cursor.
// On Windows it is the shared editor user config dir (see paths.UserConfigDir).
// On all other platforms it is ~/.cursor — Cursor keeps its global config in
// a dot-directory rather than the Electron user-data dir.
func ConfigDir(homeDir string) string {
	return configDir(homeDir, runtime.GOOS)
}

// configDir is ConfigDir with GOOS injected for cross-platform testing.
func configDir(homeDir, goos string) string {
	if goos == "windows" {
		return paths.UserConfigDir(homeDir, goos, "Cursor")
	}
	return filepath.Join(homeDir, ".cursor")
}
