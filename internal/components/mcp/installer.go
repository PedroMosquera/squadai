package mcp

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// agentMCPConfig caches adapter-declared MCP schema for use during Apply,
// Verify, and Preview — all of which receive only an AgentID, not the live
// Adapter. The cache is populated during Plan.
type agentMCPConfig struct {
	rootKey      string
	urlKey       string
	envKey       string
	commandStyle string
	typeFieldFn  func(domain.MCPServerDef) string
	isConfigFile bool
	// tomlPath is the marker-managed TOML config target for adapters whose
	// MCP config is TOML (Codex's ~/.codex/config.toml). Empty for JSON
	// adapters. When set it takes precedence over the JSON strategies.
	tomlPath string
	// configPath is the dedicated MCP file (MCPConfigFile strategy). The
	// legacy migration reads it to confirm servers landed before removing
	// them from the old location.
	configPath string
	projectDir string
	// legacyPath / legacyRootKey name where this adapter's servers used to
	// be written. Empty when the adapter never moved.
	legacyPath    string
	legacyRootKey string
}

// legacyMCPConfigurer is the optional adapter capability for adapters whose
// MCP target moved (VS Code: .vscode/mcp.json, Pi: pi.json, Windsurf:
// .windsurf/mcp_config.json). The installer
// moves squadai-owned servers out of the old location; servers the user added
// there stay put.
type legacyMCPConfigurer interface {
	LegacyMCPConfig(projectDir string) (path, rootKey string)
}

// tomlMCPConfigurer is the optional adapter capability for TOML-based MCP
// configs. Adapters that implement it (Codex) get their MCP servers rendered
// as [<rootKey>.<name>] TOML tables inside a hash-marker managed block,
// preserving any user content outside the markers.
type tomlMCPConfigurer interface {
	MCPTOMLConfigPath(homeDir string) string
}

// rootKeyForAgent returns the cached MCP root key for the given agent.
// Returns empty string if Plan / ensureAgentConfig was not called first.
func (i *Installer) rootKeyForAgent(agent domain.AgentID) string {
	return i.agentConfigs[agent].rootKey
}

// ensureAgentConfig populates the schema cache for the adapter on first use.
// Plan, Verify, and Preview all call this so the cache is independent of the
// callsite ordering.
func (i *Installer) ensureAgentConfig(adapter domain.Adapter, homeDir, projectDir string) {
	if _, ok := i.agentConfigs[adapter.ID()]; ok {
		return
	}
	mcpPath := adapter.MCPConfigPath(projectDir)
	var legacyPath, legacyRootKey string
	if lc, ok := adapter.(legacyMCPConfigurer); ok && mcpPath != "" {
		legacyPath, legacyRootKey = lc.LegacyMCPConfig(projectDir)
		if legacyPath == mcpPath {
			legacyPath, legacyRootKey = "", ""
		}
	}
	i.agentConfigs[adapter.ID()] = agentMCPConfig{
		rootKey:       adapter.MCPRootKey(),
		urlKey:        adapter.MCPURLKey(),
		envKey:        adapter.MCPEnvKey(),
		commandStyle:  adapter.MCPCommandStyle(),
		typeFieldFn:   adapter.MCPTypeField,
		isConfigFile:  mcpPath != "",
		tomlPath:      UserConfigPath(adapter, homeDir),
		configPath:    mcpPath,
		projectDir:    projectDir,
		legacyPath:    legacyPath,
		legacyRootKey: legacyRootKey,
	}
}

// Installer implements domain.ComponentInstaller for MCP server configuration.
// It supports three strategies:
//   - MergeIntoSettings: merges all servers into a single config file's "mcp" key
//     (used by OpenCode — adapter.MCPConfigPath returns "").
//   - MCPConfigFile: writes all servers into a dedicated MCP config file
//     (used by adapters where MCPConfigPath returns a non-empty path).
//   - TOMLConfigFile: renders servers as TOML tables inside a hash-marker
//     managed block (used by Codex — adapter implements MCPTOMLConfigPath).
type Installer struct {
	// servers is the desired MCP server configuration.
	servers map[string]domain.MCPServerDef

	// projectDir is captured during Plan so Apply can write to the centralized sidecar.
	projectDir string

	// agentConfigs caches adapter-declared MCP keys per agent, populated during Plan.
	agentConfigs map[domain.AgentID]agentMCPConfig

	// policy carries user decisions from the review screen (per-key overwrite
	// consent, OverwriteAll). Zero value = no overrides, match legacy behavior.
	policy domain.ApplyPolicy

	// opts carries construction-time options (e.g. profile-driven pruning).
	opts Options

	// notes are what the user should know after an apply.
	notes []string
	// leftOut has the notes about settings of the user, by file.
	leftOut map[string][]string
	// blocked is the file that cannot be changed because it cannot be read.
	blocked []string
}

// Notes returns what the user should know about servers that the plan leaves as
// they are or takes from another project.
func (i *Installer) Notes() []string {
	notes := slices.Clone(i.notes)
	for _, path := range slices.Sorted(maps.Keys(i.leftOut)) {
		notes = append(notes, i.leftOut[path]...)
	}
	for n, note := range notes {
		notes[n] = domain.OneLine(note)
	}
	return notes
}

func (i *Installer) leave(path, note string) {
	if i.leftOut == nil {
		i.leftOut = map[string][]string{}
	}
	i.leftOut[path] = append(i.leftOut[path], note)
}

func wentNote(name, path string, settings []string) string {
	return fmt.Sprintf("The setup does not use the %s server now, so it goes from %s, together with: %s. The backup that is made first has them.", name, path, strings.Join(settings, ", "))
}

func staysNote(name, path string, _ []string) string {
	return fmt.Sprintf("The setup does not use the %s server now, but it stays in %s: an older version did not record what it wrote there, so the server may be yours. Take it out yourself if it is not.", name, path)
}

func replacedNote(name, path string, settings []string) string {
	return fmt.Sprintf("The %s server in %s started something else than the setup says, and an older version did not record what it wrote there. SquadAI replaced it, so these are as the setup says or gone: %s. If one was yours, the backup that apply makes has it.", name, path, strings.Join(settings, ", "))
}

func leftOutNote(name, path string, settings []string) string {
	return fmt.Sprintf("The %s server runs something else now, so your settings for the earlier one were left out of %s: %s. Add them again if the new one needs them.", name, path, strings.Join(settings, ", "))
}

// Blocked returns the files that the last plan could not change.
func (i *Installer) Blocked() []string { return i.blocked }

// Options controls optional MCP installer behavior.
type Options struct {
	// PruneWhenEmpty plans and applies actions even when the desired server
	// set is empty, so previously managed servers are removed from adapter
	// configs. Set when an active context profile declares an MCP filter —
	// without it an empty desired set is treated as "MCP not configured" and
	// stale managed servers would survive a profile switch.
	PruneWhenEmpty bool
}

// SetApplyPolicy implements domain.PolicyAware. The pipeline executor calls
// this before Apply so the installer can honor per-key overwrite decisions
// when merging into existing JSON files.
func (i *Installer) SetApplyPolicy(p domain.ApplyPolicy) {
	i.policy = p
}

// New returns an MCP installer configured from the merged MCP config.
// Only enabled servers are included.
func New(mcpConfig map[string]domain.MCPServerDef, opts ...Options) *Installer {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	servers := make(map[string]domain.MCPServerDef)
	for name, def := range mcpConfig {
		if def.Enabled {
			servers[name] = def
		}
	}
	return &Installer{servers: servers, agentConfigs: make(map[domain.AgentID]agentMCPConfig), opts: o}
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentMCP
}

// Servers returns the configured MCP servers.
func (i *Installer) Servers() map[string]domain.MCPServerDef {
	return i.servers
}

// Plan determines what MCP actions are needed for the given adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if !adapter.SupportsComponent(domain.ComponentMCP) {
		return nil, nil
	}

	if len(i.servers) == 0 && !i.opts.PruneWhenEmpty {
		return nil, nil
	}

	// Capture project dir so Apply can write to the centralized sidecar.
	i.projectDir = projectDir

	// Populate adapter-declared MCP schema cache so Apply / Verify / Preview
	// (which only receive an AgentID) can resolve schema without the live adapter.
	i.ensureAgentConfig(adapter, homeDir, projectDir)

	if cfg := i.agentConfigs[adapter.ID()]; cfg.tomlPath != "" {
		return i.planTOMLConfigFile(adapter, cfg.tomlPath)
	}

	// Strategy 1: MCPConfigFile — adapter declares a separate MCP config path.
	if i.agentConfigs[adapter.ID()].isConfigFile {
		actions, err := i.planServers(adapter, adapter.MCPConfigPath(projectDir), projectDir, "mcp:configfile:", "create MCP config with mcpServers")
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(actions, func(a domain.PlannedAction) bool { return a.Mode == domain.ModeLeftAsIs }) {
			return actions, nil // the servers have no other place to move to
		}
		// Order matters: the legacy action runs after the new file is written
		// and refuses to run if it is not.
		legacy, err := i.planLegacyMigration(adapter.ID())
		if err != nil {
			return nil, err
		}
		return append(actions, legacy...), nil
	}

	// Strategy 2: MergeIntoSettings — adapter merges into its project config file.
	return i.planServers(adapter, adapter.ProjectConfigFile(projectDir), projectDir, "", "create config file with MCP servers")
}

// Apply executes a single planned action.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	if len(i.servers) == 0 && !i.opts.PruneWhenEmpty {
		return nil
	}

	if strings.HasPrefix(action.Description, tomlPrefix) {
		return i.applyTOMLConfigFile(action)
	}

	if strings.HasPrefix(action.Description, legacyPrefix) {
		return i.applyLegacyMigration(action)
	}

	return i.applyServers(action)
}

// CheckDiffers is the check for a server that is not as in the setup because
// the user has it another way.
const CheckDiffers = "mcp-server-differs"

// KeepsYours says that the file at path has something of the user's in place of
// what the setup asks for, an entry of PlannedAction.Unmet.
func KeepsYours(path, unmet string) string {
	return fmt.Sprintf("%s keeps yours, so this is not as in the setup: %s", path, unmet)
}

// Differs tells the user about a server in the file at path that is not what the
// setup asks for, which only verify --ci fails on.
func Differs(path, unmet string) domain.VerifyResult {
	return domain.VerifyResult{
		Check: CheckDiffers, Passed: true, Severity: domain.SeverityWarning, Component: "mcp",
		Message: KeepsYours(path, unmet),
	}
}

func differenceResults(path string, m serverMerge) []domain.VerifyResult {
	var out []domain.VerifyResult
	for _, server := range m.unmet() {
		out = append(out, Differs(path, server))
	}
	return out
}

// conflictsToDomain adapts fileutil-level merge conflicts into the
// domain-level Conflict shape the review pipeline expects.
func conflictsToDomain(in []fileutil.MergeConflict) []domain.Conflict {
	out := make([]domain.Conflict, 0, len(in))
	for _, c := range in {
		out = append(out, domain.Conflict{
			Key:           c.Key,
			UserValue:     stringifyForConflict(c.UserValue),
			IncomingValue: stringifyForConflict(c.IncomingValue),
		})
	}
	return out
}

// verifyMCPConfigFile checks the MCPConfigFile strategy result.
func (i *Installer) verifyMCPConfigFile(adapter domain.Adapter, projectDir string) ([]domain.VerifyResult, error) {
	targetPath := adapter.MCPConfigPath(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	var results []domain.VerifyResult

	existing, err := fileutil.ReadJSONTarget(projectDir, targetPath)
	if err == nil {
		err = fileutil.CheckObject(existing, i.rootKeyForAgent(adapter.ID()))
	}
	if managed.Unwritable(err) {
		return nil, nil
	}
	// A pruned-to-empty profile with nothing on disk is a clean state.
	if len(i.servers) == 0 && (err != nil || existing == nil || existing[i.rootKeyForAgent(adapter.ID())] == nil) {
		return nil, nil
	}
	if err != nil || existing == nil {
		message := "MCP config file not found: " + targetPath
		if err != nil {
			message = "MCP config file cannot be read: " + err.Error()
		}
		results = append(results, domain.VerifyResult{
			Check:     "mcp-configfile-exists",
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: "mcp",
			Message:   message,
		})
		return results, nil
	}
	results = append(results, domain.VerifyResult{
		Check:     "mcp-configfile-exists",
		Passed:    true,
		Severity:  domain.SeverityInfo,
		Component: "mcp",
	})

	m, err := i.mergeServers(adapter.ID(), targetPath, projectDir, nil)
	if err != nil {
		return nil, err
	}
	if !m.changed() {
		results = append(results, domain.VerifyResult{
			Check:     "mcp-configfile-servers-current",
			Passed:    true,
			Severity:  domain.SeverityInfo,
			Component: "mcp",
		})
		results = append(results, differenceResults(targetPath, m)...)
	} else {
		results = append(results, domain.VerifyResult{
			Check:     "mcp-configfile-servers-current",
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: "mcp",
			Message:   "MCP server configuration does not match expected state: " + targetPath,
		})
	}

	return results, nil
}

// Verify checks post-apply state for the MCP component. The strategy is
// looked up from the cached schema, populated lazily so Verify works whether
// or not Plan was called first.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if !adapter.SupportsComponent(domain.ComponentMCP) {
		return nil, nil
	}

	if len(i.servers) == 0 && !i.opts.PruneWhenEmpty {
		return nil, nil
	}

	i.ensureAgentConfig(adapter, homeDir, projectDir)

	if cfg := i.agentConfigs[adapter.ID()]; cfg.tomlPath != "" {
		return i.verifyTOMLConfigFile(adapter, cfg.tomlPath)
	}

	if i.agentConfigs[adapter.ID()].isConfigFile {
		results, err := i.verifyMCPConfigFile(adapter, projectDir)
		if err != nil {
			return nil, err
		}
		legacy, err := i.verifyLegacyMigration(adapter.ID())
		if err != nil {
			return nil, err
		}
		return append(results, legacy...), nil
	}

	return i.verifyMergedConfig(adapter, projectDir)
}

// verifyMergedConfig checks the MergeIntoSettings strategy result.
func (i *Installer) verifyMergedConfig(adapter domain.Adapter, projectDir string) ([]domain.VerifyResult, error) {
	targetPath := adapter.ProjectConfigFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	var results []domain.VerifyResult

	existing, err := fileutil.ReadJSONTarget(projectDir, targetPath)
	if err == nil {
		err = fileutil.CheckObject(existing, i.rootKeyForAgent(adapter.ID()))
	}
	if managed.Unwritable(err) {
		return nil, nil
	}
	// A pruned-to-empty profile with nothing on disk is a clean state.
	if len(i.servers) == 0 && (err != nil || existing == nil || existing[i.rootKeyForAgent(adapter.ID())] == nil) {
		return nil, nil
	}
	if err != nil || existing == nil {
		message := "config file not found: " + targetPath
		if err != nil {
			message = "config file cannot be read: " + err.Error()
		}
		results = append(results, domain.VerifyResult{
			Check:   "mcp-file-exists",
			Passed:  false,
			Message: message,
		})
		return results, nil
	}
	results = append(results, domain.VerifyResult{
		Check:  "mcp-file-exists",
		Passed: true,
	})

	m, err := i.mergeServers(adapter.ID(), targetPath, projectDir, nil)
	if err != nil {
		return nil, err
	}
	if !m.changed() {
		results = append(results, domain.VerifyResult{
			Check:  "mcp-servers-current",
			Passed: true,
		})
		results = append(results, differenceResults(targetPath, m)...)
	} else {
		results = append(results, domain.VerifyResult{
			Check:   "mcp-servers-current",
			Passed:  false,
			Message: "MCP server configuration does not match expected state: " + targetPath,
		})
	}

	return results, nil
}

// RenderContent returns the content that Apply would write for the given action,
// without performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	if strings.HasPrefix(action.Description, tomlPrefix) {
		p, _, err := i.tomlPlan(action.Agent, action.TargetPath)
		return []byte(p.Next), err
	}
	if strings.HasPrefix(action.Description, legacyPrefix) {
		doc, err := i.legacyRemainder(action.Agent)
		if err != nil || doc == nil {
			return nil, err
		}
		remove, err := i.removesLegacyFile(action.Agent, doc)
		if err != nil || remove {
			return nil, err
		}
		return fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, doc)
	}
	return i.renderServersContent(action)
}

// serverToMap converts an MCPServerDef to a generic map for JSON output,
// using the cached adapter schema for the given agent. Plan / Verify must
// have populated the cache via ensureAgentConfig before this is called.
//
// Per-agent schema variations encoded via the cached fields:
//
//	OpenCode:    command=array, env="environment", type=def.Type (always)
//	Claude:      command=split, env="env",         type="http" iff URL set
//	VS Code:     command=split, env="env",         type="http" iff URL set (must match Claude: shared .mcp.json)
//	Pi:          command=split, env="env",         type="http" iff URL set
//	Cursor:      command=split, env="env",         type omitted
//	Windsurf:    command=split, env="env",         type omitted
func (i *Installer) serverToMap(def domain.MCPServerDef, agent domain.AgentID) map[string]interface{} {
	cfg := i.agentConfigs[agent]
	m := make(map[string]interface{})

	// "type" field — adapter-specific logic encapsulated in MCPTypeField.
	if cfg.typeFieldFn != nil {
		if t := cfg.typeFieldFn(def); t != "" {
			m["type"] = t
		}
	}

	// Command encoding — single array vs split command/args.
	if len(def.Command) > 0 {
		if cfg.commandStyle == "array" {
			m["command"] = def.Command
		} else {
			m["command"] = def.Command[0]
			if len(def.Command) > 1 {
				m["args"] = def.Command[1:]
			}
		}
	}

	if def.URL != "" && cfg.urlKey != "" {
		m[cfg.urlKey] = def.URL
	}
	if len(def.Environment) > 0 && cfg.envKey != "" {
		m[cfg.envKey] = def.Environment
	}
	if len(def.Headers) > 0 {
		m["headers"] = def.Headers
	}
	return m
}
