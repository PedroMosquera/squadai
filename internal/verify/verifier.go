package verify

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/PedroMosquera/squadai/internal/adapters/codex"
	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/bundle"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/modelcatalog"
	"github.com/PedroMosquera/squadai/internal/planner"
)

// Verifier runs post-apply compliance checks across all components and adapters.
// Construction is intentionally empty: component installers are built via the
// shared bundle on each Verify call (or supplied by the caller via VerifyWithSet)
// so the planner and verifier cannot drift in how they instantiate components.
type Verifier struct{}

// New returns a Verifier.
func New() *Verifier {
	return &Verifier{}
}

// Verify runs all checks and produces a report. Installers are built via the
// shared bundle package — the same construction path the planner uses.
func (v *Verifier) Verify(cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) (*domain.VerifyReport, error) {
	set, err := bundle.Build(cfg, projectDir, bundle.Options{})
	if err != nil {
		return nil, err
	}
	return v.VerifyWithSet(set, cfg, adapters, homeDir, projectDir)
}

// VerifyWithSet runs verification against a caller-supplied installer Set.
// Use this when you already have a Set built for another purpose (e.g., the
// planner's) and want to guarantee the verifier sees the exact same installer
// instances — including any state attached after construction.
func (v *Verifier) VerifyWithSet(set *bundle.Set, cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) (*domain.VerifyReport, error) {
	report := &domain.VerifyReport{
		AllPass: true,
	}

	// Verify components for each enabled adapter.
	for _, adapter := range adapters {
		adapterCfg, ok := cfg.Adapters[string(adapter.ID())]
		if !ok || !adapterCfg.Enabled {
			continue
		}

		// Memory component.
		if memCfg, ok := cfg.Components[string(domain.ComponentMemory)]; ok && memCfg.Enabled && set.Memory != nil {
			results, err := set.Memory.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "memory")
			collectResults(report, results)
		}

		// Rules component.
		if set.Rules != nil {
			results, err := set.Rules.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "rules")
			collectResults(report, results)
		}

		// Settings component.
		if set.Settings != nil {
			results, err := set.Settings.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "settings")
			collectResults(report, results)
		}

		// MCP component.
		if set.MCP != nil {
			results, err := set.MCP.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "mcp")
			collectResults(report, results)
		}

		// Agents component.
		if set.Agents != nil {
			results, err := set.Agents.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "agents")
			collectResults(report, results)
		}

		// Skills component.
		if set.Skills != nil {
			results, err := set.Skills.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "skills")
			collectResults(report, results)
		}

		// Commands component.
		if set.Commands != nil {
			results, err := set.Commands.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "commands")
			collectResults(report, results)
		}

		// Plugins component.
		if set.Plugins != nil {
			results, err := set.Plugins.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "plugins")
			collectResults(report, results)
		}

		// Workflows component.
		if set.Workflows != nil {
			results, err := set.Workflows.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "workflows")
			collectResults(report, results)
		}

		// Efficiency component (default ON when the config key is absent).
		if set.Efficiency != nil && bundle.EfficiencyEnabled(cfg) {
			results, err := set.Efficiency.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "efficiency")
			collectResults(report, results)
		}

		if set.LegacyInstructions != nil {
			results, err := set.LegacyInstructions.Verify(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "cleanup")
			collectResults(report, results)
		}

		if set.Permissions != nil {
			check := set.Permissions.Verify
			if !cfg.Components[string(domain.ComponentPermissions)].Enabled {
				check = set.Permissions.VerifyLeft
			}
			results, err := check(adapter, homeDir, projectDir)
			if err != nil {
				return nil, err
			}
			tagResults(results, "permissions")
			collectResults(report, results)
		}

		if adapter.ID() == domain.AgentCodex {
			collectResults(report, checkCodexProjectDocSize(adapter, homeDir, projectDir))
		}
	}

	actions, err := planner.New().Plan(cfg, adapters, homeDir, projectDir)
	if err != nil {
		collectResults(report, []domain.VerifyResult{{
			Check: "plan", Severity: domain.SeverityError, Component: "files",
			Message: fmt.Sprintf("'squadai apply' cannot run here: %v", err),
		}})
	}
	passUserFiles(report, projectDir, actions)
	collectResults(report, managed.LeftAsIsResults(projectDir, actions, false))
	collectResults(report, LinkResults(actions))

	// Verify copilot instructions.
	if cfg.Copilot.InstructionsTemplate != "" && set.Copilot != nil {
		results := set.Copilot.Verify(projectDir, cfg.Copilot)
		tagResults(results, "copilot")
		collectResults(report, results)
	}

	// Agent health checks — report configured vs. detected adapter status.
	healthResults := v.checkAgentHealth(cfg, adapters, homeDir)
	collectResults(report, healthResults)

	report.Results = append(report.Results, PolicyResults(cfg)...)
	collectResults(report, LeftOutResults(cfg))
	cat, _ := modelcatalog.Load(homeDir, projectDir)
	collectResults(report, AllowListResults(cfg, adapters, cat))

	return report, nil
}

// passUserFiles makes the checks pass on files that apply leaves to the user, and
// drops the failed ones on files behind a link: LinkResults reports the link once.
func passUserFiles(report *domain.VerifyReport, projectDir string, actions []domain.PlannedAction) {
	kept := map[string]domain.PlannedAction{}
	for _, a := range actions {
		if a.Mode == domain.ModeLeftAlone || a.Mode == domain.ModeKeptForUser && a.Component != domain.ComponentCleanup {
			kept[domain.ProjectPath(projectDir, a.TargetPath)] = a
		}
	}
	report.AllPass = true
	report.Results = slices.DeleteFunc(report.Results, func(r domain.VerifyResult) bool {
		return !r.Passed && kept[r.Path].Mode == domain.ModeLeftAlone
	})
	for i, r := range report.Results {
		if r.Passed {
			continue
		}
		if a, ok := kept[r.Path]; ok {
			report.Results[i].Passed, report.Results[i].Severity, report.Results[i].Message = true, domain.SeverityInfo, a.Description
		} else {
			report.AllPass = false
		}
	}
}

// LinkResults reports each symbolic link that keeps apply from writing what the
// setup asks for. Apply cannot fix it, so the message says what the user can do.
func LinkResults(actions []domain.PlannedAction) []domain.VerifyResult {
	var results []domain.VerifyResult
	for _, line := range cleanup.LeftAlone(actions) {
		results = append(results, domain.VerifyResult{
			Check:     "links",
			Severity:  domain.SeverityError,
			Component: "files",
			Message:   "squadai has to " + line + ". Replace the link, or switch off what writes there",
		})
	}
	return results
}

// PolicyResults reports each policy override as a passing warning: the policy
// value already won the merge, so the user is told but nothing fails.
func PolicyResults(cfg *domain.MergedConfig) []domain.VerifyResult {
	var results []domain.VerifyResult
	for _, violation := range cfg.Violations {
		results = append(results, domain.VerifyResult{
			Check:     "policy-override",
			Passed:    true,
			Severity:  domain.SeverityWarning,
			Component: "policy",
			Message:   violation,
		})
	}
	return results
}

// CheckLeftOut is the check for an item that SquadAI cannot use.
const CheckLeftOut = "setup-item-left-out"

// LeftOutResults reports each item of the setup that SquadAI cannot use as it
// is. Applying again does not help, the config itself has to change.
func LeftOutResults(cfg *domain.MergedConfig) []domain.VerifyResult {
	var results []domain.VerifyResult
	for _, item := range cfg.LeftOut {
		results = append(results, domain.VerifyResult{
			Check:     CheckLeftOut,
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: string(item.Component),
			Message:   item.Why,
		})
	}
	return results
}

// AllowListResults reports each declaration outside the policy allow-lists
// as a failing error. Unlike overrides, the merge cannot fix these: the
// project config itself has to change.
func AllowListResults(cfg *domain.MergedConfig, adapters []domain.Adapter, cat *modelcatalog.Catalog) []domain.VerifyResult {
	var results []domain.VerifyResult
	for _, violation := range config.CheckAllowLists(cfg, adapters, cat) {
		results = append(results, domain.VerifyResult{
			Check:     "policy-allow-list",
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: "policy",
			Path:      ".squadai/project.json",
			Message:   violation,
		})
	}
	return results
}

// checkCodexProjectDocSize warns when AGENTS.md is larger than Codex's
// project_doc_max_bytes. Codex truncates silently (log-level warning only), and
// the root file is first in the chain, so its size alone is enough to flag.
// Passed stays true: this is advisory and must not fail verify.
func checkCodexProjectDocSize(adapter domain.Adapter, homeDir, projectDir string) []domain.VerifyResult {
	path := adapter.ProjectRulesFile(projectDir)
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	limit := int64(codex.ProjectDocMaxBytes(adapter.SettingsPath(homeDir), projectDir))
	if info.Size() <= limit {
		return []domain.VerifyResult{{
			Check:     "rules-file-size-cap",
			Passed:    true,
			Severity:  domain.SeverityInfo,
			Component: "rules",
		}}
	}
	return []domain.VerifyResult{{
		Check:     "rules-file-size-cap",
		Passed:    true,
		Severity:  domain.SeverityWarning,
		Component: "rules",
		Message: fmt.Sprintf("%s is %d bytes, over the %d-byte Codex project_doc_max_bytes cap; the last %d bytes are invisible to Codex (raise project_doc_max_bytes in .codex/config.toml or move content into nested AGENTS.md files)",
			filepath.Base(path), info.Size(), limit, info.Size()-limit),
	}}
}

// checkAgentHealth warns about agents that are configured but not detected and
// about agents that are detected but not configured. Neither fails verify.
func (v *Verifier) checkAgentHealth(cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir string) []domain.VerifyResult {
	var results []domain.VerifyResult

	// Build set of detected adapter IDs.
	detected := make(map[string]bool)
	for _, a := range adapters {
		detected[string(a.ID())] = true
	}

	// Check each configured adapter is detected (binary or config present).
	configuredIDs := sortedMapKeys(cfg.Adapters)
	for _, id := range configuredIDs {
		acfg := cfg.Adapters[id]
		if !acfg.Enabled {
			continue
		}

		if detected[id] {
			results = append(results, domain.VerifyResult{
				Check:     fmt.Sprintf("agent-%s-detected", id),
				Passed:    true,
				Severity:  domain.SeverityInfo,
				Component: "health",
				Message:   fmt.Sprintf("agent %s is installed and configured", id),
			})
		} else {
			results = append(results, domain.VerifyResult{
				Check:     fmt.Sprintf("agent-%s-detected", id),
				Passed:    true, // a teammate may use it
				Severity:  domain.SeverityWarning,
				Component: "health",
				Message:   fmt.Sprintf("agent %s is configured but not detected on this system", id),
			})
		}
	}

	// Check for detected-but-unconfigured agents.
	for _, a := range adapters {
		id := string(a.ID())
		acfg, ok := cfg.Adapters[id]
		if !ok || !acfg.Enabled {
			// Detected but not configured — report as warning.
			// Verify detection is genuine (binary or config exists).
			ctx := context.Background()
			installed, configFound, err := a.Detect(ctx, homeDir)
			if err != nil || (!installed && !configFound) {
				continue // detection is uncertain, skip
			}
			results = append(results, domain.VerifyResult{
				Check:     fmt.Sprintf("agent-%s-unconfigured", id),
				Passed:    true, // not a failure — informational
				Severity:  domain.SeverityWarning,
				Component: "health",
				Message:   fmt.Sprintf("agent %s is detected but not configured", id),
			})
		}
	}

	return results
}

// tagResults fills in Severity and Component on results that don't have them set.
// Severity defaults to "error" for failed and "info" for passed.
func tagResults(results []domain.VerifyResult, component string) {
	for i := range results {
		if results[i].Component == "" {
			results[i].Component = component
		}
		if results[i].Severity == "" {
			if results[i].Passed {
				results[i].Severity = domain.SeverityInfo
			} else {
				results[i].Severity = domain.SeverityError
			}
		}
	}
}

// collectResults appends results to the report and updates AllPass.
func collectResults(report *domain.VerifyReport, results []domain.VerifyResult) {
	for _, r := range results {
		report.Results = append(report.Results, r)
		if !r.Passed {
			report.AllPass = false
		}
	}
}

// sortedMapKeys returns the keys of a string-keyed map in sorted order.
func sortedMapKeys(m map[string]domain.AdapterConfig) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
