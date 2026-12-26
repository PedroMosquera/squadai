package cli

import (
	"bytes"
	"fmt"

	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/planner"
	"github.com/PedroMosquera/squadai/internal/planner/budget"
)

// applyOptions holds the flags of apply that change what it plans.
type applyOptions struct {
	agents             []string // only these tools, whatever was installed before
	models             []string // "role=tier" pairs
	profile            string
	fitModel           string
	maxTokens          int
	allDetected        bool
	noBrand            bool
	claudeStartAgent   bool
	overwriteUserFiles bool
}

type applyPlan struct {
	merged    *domain.MergedConfig
	adapters  []domain.Adapter
	selection []AdapterSelection
	planner   *planner.Planner
	actions   []domain.PlannedAction
	tokenCap  int
	fit       *budget.FitResult // nil without a token cap
}

// PendingFiles returns the files that a plain `squadai apply` would write or
// delete here now. kept holds the files that differ from the setup only in what
// the user wrote, which apply leaves alone. It writes nothing.
func PendingFiles(homeDir, projectDir string) (pending, kept []string, err error) {
	plan, err := planApply(homeDir, projectDir, applyOptions{})
	if err != nil {
		return nil, nil, err
	}
	installers := plan.planner.ComponentInstallers()
	for _, a := range plan.actions {
		if a.Mode == domain.ModeKeptForUser && a.Component != domain.ComponentCleanup {
			kept = append(kept, a.TargetPath)
		}
		if a.Action == domain.ActionSkip && (a.Component != domain.ComponentMCP || a.Mode != "") {
			continue
		}
		if installer, ok := installers[a.Component].(domain.UserValueAware); ok && a.Action != domain.ActionCreate && a.Action != domain.ActionDelete {
			only, err := installer.OnlyUserValuesDiffer(a, projectDir)
			if err != nil {
				return nil, nil, fmt.Errorf("compare %s: %w", a.TargetPath, err)
			}
			if only {
				kept = append(kept, a.TargetPath)
				continue
			}
		}
		if a.Action != domain.ActionSkip {
			pending = append(pending, a.TargetPath)
		}
	}
	return pending, kept, nil
}

// withConsent returns the actions of plan for what the user agreed to replace.
func (plan applyPlan) withConsent(policy domain.ApplyPolicy) ([]domain.PlannedAction, error) {
	servers, ok := plan.planner.ComponentInstallers()[domain.ComponentMCP].(*mcp.Installer)
	if !ok {
		return plan.actions, nil
	}
	return servers.WithConsent(plan.actions, policy)
}

// serversNotAsSetUp returns the actions for files that SquadAI can write, but
// where a server stays as the user has it.
func serversNotAsSetUp(actions []domain.PlannedAction) []domain.PlannedAction {
	var out []domain.PlannedAction
	for _, a := range actions {
		if a.Component == domain.ComponentMCP && a.Mode == "" && len(a.Unmet) > 0 {
			out = append(out, a)
		}
	}
	return out
}

func planApply(homeDir, projectDir string, opts applyOptions) (applyPlan, error) {
	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return applyPlan{}, err
	}
	if opts.noBrand {
		if merged.Components == nil {
			merged.Components = make(map[string]domain.ComponentConfig)
		}
		merged.Components[string(domain.ComponentBrand)] = domain.ComponentConfig{Enabled: false}
		if merged.PersonalComponents == nil {
			merged.PersonalComponents = make(map[string]bool)
		}
		merged.PersonalComponents[string(domain.ComponentBrand)] = true
	}
	if len(opts.models) > 0 {
		if err := applyModelOverrides(merged, opts.models); err != nil {
			return applyPlan{}, err
		}
	}
	profileName, profile, err := resolveActiveProfile(merged, opts.profile)
	if err != nil {
		return applyPlan{}, err
	}
	applyProfileToConfig(merged, profileName, profile)

	plan := applyPlan{merged: merged, adapters: DetectAdapters(homeDir), selection: ComputeSelection(homeDir, merged, opts.agents)}
	switch {
	case len(opts.agents) > 0:
		plan.adapters = filterAdapters(plan.adapters, opts.agents)
	case !opts.allDetected:
		plan.adapters = applyStateFilter(plan.adapters, merged, homeDir)
	}

	plan.planner = planner.New(planner.Options{SetClaudeDefaultAgent: opts.claudeStartAgent, OnlyAgents: opts.agents, OverwriteUserFiles: opts.overwriteUserFiles})
	if plan.actions, err = plan.planner.Plan(merged, plan.adapters, homeDir, projectDir); err != nil {
		return applyPlan{}, exitcode.ErrPlanFailed(err)
	}

	if plan.tokenCap = effectiveTokenCap(opts.maxTokens, profile); plan.tokenCap <= 0 {
		return plan, nil
	}
	fitModel := resolveFitModel(merged, profileName, opts.fitModel)
	componentTokens, nativeAgentsTokens, err := desiredComponentTokens(plan.planner, plan.actions, homeDir, projectDir, fitModel)
	if err != nil {
		return applyPlan{}, fmt.Errorf("budget token estimate: %w", err)
	}
	fit, err := budget.Fit(plan.actions, budget.Options{
		MaxTokens:       plan.tokenCap,
		Model:           fitModel,
		Profile:         profileName,
		ComponentTokens: componentTokens,
		SummaryTokens:   summaryComponentTokens(plan.actions, fitModel, nativeAgentsTokens),
	})
	if err != nil {
		return applyPlan{}, fmt.Errorf("budget fit: %w", err)
	}
	plan.fit, plan.actions = fit, fit.Actions
	for i, a := range plan.actions {
		if a.Mode != string(budget.ModeSummary) || a.Action != domain.ActionUpdate {
			continue
		}
		// The planner compared the file with the full text, not with the summary.
		if old, proposed, err := plan.planner.RenderAction(a, homeDir, projectDir); err == nil && bytes.Equal(old, proposed) {
			plan.actions[i].Action = domain.ActionSkip
		}
	}
	return plan, nil
}
