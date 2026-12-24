package windsurf

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/PedroMosquera/squadai/internal/adapters/paths"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// Adapter implements domain.Adapter for the Windsurf agent.
// Windsurf is a personal-lane, solo-delegation agent — the only adapter that supports workflows.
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
	return domain.AgentWindsurf
}

// Lane returns the adapter lane. Windsurf is personal-optional.
func (a *Adapter) Lane() domain.AdapterLane {
	return domain.LanePersonal
}

// Binaries are the commands that mark the agent as installed.
var Binaries = []string{"windsurf", "devin-desktop", "devin"}

// Detect checks whether a Devin Desktop or Devin CLI binary is on PATH and
// whether either config directory exists.
func (a *Adapter) Detect(_ context.Context, homeDir string) (installed bool, configFound bool, err error) {
	for _, bin := range Binaries {
		if _, lookErr := a.lookPath(bin); lookErr == nil {
			installed = true
			break
		}
	}

	codeium, codeiumErr := a.dirExists(ConfigDir(homeDir))
	devin, devinErr := a.dirExists(devinConfigDir(homeDir, runtime.GOOS))
	configFound = codeium || devin

	// The Devin directory is the secondary signal: failing to stat it must not
	// discard a binary found on PATH.
	statErr := codeiumErr
	if statErr == nil && !installed {
		statErr = devinErr
	}
	if statErr != nil && !configFound {
		return false, false, statErr
	}
	return installed, configFound, nil
}

func (a *Adapter) dirExists(path string) (bool, error) {
	info, err := a.statPath(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

// GlobalConfigDir returns ~/.codeium/windsurf.
func (a *Adapter) GlobalConfigDir(homeDir string) string {
	return ConfigDir(homeDir)
}

// SystemPromptFile returns ~/.codeium/windsurf/global_rules.md.
//
// This is Windsurf's user-scoped "always-on" rules file (6,000 character
// cap). As of 2026 it lives directly under the Windsurf config dir; the
// sibling memories/ directory is reserved for Cascade-generated context
// and must not be written to by external tooling. Verified against
// docs.windsurf.com/windsurf/cascade/memories.
func (a *Adapter) SystemPromptFile(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "global_rules.md")
}

// SkillsDir returns ~/.codeium/windsurf/skills.
func (a *Adapter) SkillsDir(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "skills")
}

// SettingsPath returns ~/.codeium/windsurf/mcp_config.json.
func (a *Adapter) SettingsPath(homeDir string) string {
	return filepath.Join(ConfigDir(homeDir), "mcp_config.json")
}

// SupportsComponent reports whether Windsurf supports a given component.
func (a *Adapter) SupportsComponent(c domain.ComponentID) bool {
	switch c {
	case domain.ComponentMemory, domain.ComponentRules, domain.ComponentSettings,
		domain.ComponentMCP, domain.ComponentSkills, domain.ComponentPlugins,
		domain.ComponentWorkflows, domain.ComponentBrand, domain.ComponentEfficiency:
		return true
	default:
		return false
	}
}

// ProjectConfigFile returns <projectDir>/.windsurf/mcp_config.json.
func (a *Adapter) ProjectConfigFile(projectDir string) string {
	return filepath.Join(projectDir, ".windsurf", "mcp_config.json")
}

// ProjectRulesFile returns the shared <projectDir>/AGENTS.md, which Windsurf
// treats as an always-on rule (https://docs.devin.ai/desktop/cascade/agents-md).
func (a *Adapter) ProjectRulesFile(projectDir string) string {
	return domain.SharedInstructionsFile(projectDir)
}

// LegacyInstructionsFiles returns the structured rule file squadai wrote
// before AGENTS.md became canonical.
func (a *Adapter) LegacyInstructionsFiles(_, projectDir string) []string {
	return []string{filepath.Join(projectDir, ".windsurf", "rules", "squadai.md")}
}

// LegacyRulesFrontmatter is the frontmatter squadai's rules installer put at
// the top of the legacy rule file, so the migration can recognize it.
func (a *Adapter) LegacyRulesFrontmatter() string {
	return "---\ntrigger: always_on\n---\n\n"
}

// ProjectAgentsDir returns empty string — Windsurf is a solo agent with no sub-agents.
func (a *Adapter) ProjectAgentsDir(_ string) string {
	return ""
}

// ProjectSkillsDir returns <projectDir>/.agents/skills, the Agent Skills
// standard location, which this harness reads natively:
// https://docs.devin.ai/desktop/cascade/skills
func (a *Adapter) ProjectSkillsDir(projectDir string) string {
	return filepath.Join(projectDir, ".agents", "skills")
}

// ProjectCommandsDir returns empty string — Windsurf does not support commands.
func (a *Adapter) ProjectCommandsDir(_ string) string {
	return ""
}

// DelegationStrategy returns DelegationSoloAgent — Windsurf runs all phases inline.
func (a *Adapter) DelegationStrategy() domain.DelegationStrategy {
	return domain.DelegationSoloAgent
}

// SupportsSubAgents returns false — Windsurf is a solo agent.
func (a *Adapter) SupportsSubAgents() bool {
	return false
}

// SubAgentsDir returns empty string — Windsurf does not support sub-agents.
func (a *Adapter) SubAgentsDir(_ string) string {
	return ""
}

// SupportsWorkflows returns true — Windsurf is the only adapter that supports workflow files.
func (a *Adapter) SupportsWorkflows() bool {
	return true
}

// WorkflowsDir returns <projectDir>/.windsurf/workflows.
func (a *Adapter) WorkflowsDir(projectDir string) string {
	return filepath.Join(projectDir, ".windsurf", "workflows")
}

// MCPRootKey returns "mcpServers" — Windsurf uses the standard mcpServers key.
func (a *Adapter) MCPRootKey() string { return "mcpServers" }

// MCPURLKey returns "url", the key of the project file. The user-level file
// under ~/.codeium takes "serverUrl" instead.
func (a *Adapter) MCPURLKey() string { return "url" }

// MCPConfigPath returns <projectDir>/.devin/mcp_config.json
// (https://docs.devin.ai/cli/extensibility/mcp/configuration).
func (a *Adapter) MCPConfigPath(projectDir string) string {
	return filepath.Join(projectDir, ".devin", "mcp_config.json")
}

// LegacyMCPConfig returns where squadai wrote project servers before .devin/.
func (a *Adapter) LegacyMCPConfig(projectDir string) (path, rootKey string) {
	return filepath.Join(projectDir, ".windsurf", "mcp_config.json"), "mcpServers"
}

// MCPCommandStyle returns "split" — Windsurf uses command + args.
func (a *Adapter) MCPCommandStyle() string { return "split" }

// MCPEnvKey returns "env" — Windsurf uses the standard env key.
func (a *Adapter) MCPEnvKey() string { return "env" }

// MCPTypeField always returns empty string — Windsurf infers stdio vs remote from URL presence.
func (a *Adapter) MCPTypeField(_ domain.MCPServerDef) string { return "" }

// RulesFrontmatter returns "": team standards are a marker block in AGENTS.md.
func (a *Adapter) RulesFrontmatter() string { return "" }

// RulesFileSizeCap returns 6000 — Windsurf's global_rules.md has a hard 6,000-character cap.
func (a *Adapter) RulesFileSizeCap() int { return 6000 }

// ConfigDir returns the root config directory for Windsurf.
// On Windows it is the shared editor user config dir (see paths.UserConfigDir).
// On all other platforms it is ~/.codeium/windsurf — Windsurf keeps its global
// config in a dot-directory rather than the Electron user-data dir.
func ConfigDir(homeDir string) string {
	return configDir(homeDir, runtime.GOOS)
}

// configDir is ConfigDir with GOOS injected for cross-platform testing.
func configDir(homeDir, goos string) string {
	if goos == "windows" {
		return paths.UserConfigDir(homeDir, goos, "Windsurf")
	}
	return filepath.Join(homeDir, ".codeium", "windsurf")
}

func devinConfigDir(homeDir, goos string) string {
	if goos != "windows" {
		return filepath.Join(homeDir, ".config", "devin")
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		return filepath.Join(appData, "devin")
	}
	return filepath.Join(homeDir, "AppData", "Roaming", "devin")
}
