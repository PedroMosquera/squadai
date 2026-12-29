package cli

import (
	"bytes"
	"fmt"
	"os"
	"slices"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/components/settings"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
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
	settle             bool // bring the records of tools that are off up to date first
}

type applyPlan struct {
	homeDir    string
	projectDir string
	merged     *domain.MergedConfig
	adapters   []domain.Adapter
	selection  []AdapterSelection
	planner    *planner.Planner
	actions    []domain.PlannedAction
	tokenCap   int
	fit        *budget.FitResult // nil without a token cap
}

// PlannedFiles sorts the files that a plain `squadai apply` looks at here.
type PlannedFiles struct {
	Pending []string // apply would write or delete them now
	Kept    []string // they differ from the setup only in what the user wrote
	Blocked []string // they lack a part of the setup that apply cannot write
}

// PlanFiles reports what a plain `squadai apply` would do now. It writes nothing.
func PlanFiles(homeDir, projectDir string) (PlannedFiles, error) {
	plan, err := planApply(homeDir, projectDir, applyOptions{})
	if err != nil {
		return PlannedFiles{}, err
	}
	actions, kept, err := pendingActions(plan, projectDir)
	if err != nil {
		return PlannedFiles{}, err
	}
	files := PlannedFiles{Kept: kept, Blocked: blockedFiles(plan, projectDir)}
	for _, a := range actions {
		files.Pending = append(files.Pending, a.TargetPath)
	}
	return files, nil
}

func blockedFiles(plan applyPlan, projectDir string) []string {
	var blocked []string
	for _, a := range plan.actions {
		if a.Mode == domain.ModeLeftAlone && a.Component != domain.ComponentCleanup {
			blocked = append(blocked, a.TargetPath)
		}
	}
	for _, r := range managed.LeftAsIsResults(projectDir, plan.actions, true) {
		if !r.Passed {
			blocked = append(blocked, r.Path)
		}
	}
	if servers, ok := plan.planner.ComponentInstallers()[domain.ComponentMCP].(*mcp.Installer); ok {
		blocked = append(blocked, servers.Blocked()...)
	}
	return blocked
}

func pendingActions(plan applyPlan, projectDir string) (pending []domain.PlannedAction, kept []string, err error) {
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
			pending = append(pending, a)
		}
	}
	return pending, kept, nil
}

// recordInTheWay returns why no apply can run when a link keeps SquadAI from
// writing its record.
func recordInTheWay(projectDir string) error {
	link, why := fileutil.LinkProblem(projectDir, managed.SidecarPath(projectDir))
	if link == "" {
		return nil
	}
	return exitcode.ErrPrecondition(
		fmt.Sprintf("SquadAI must leave %s alone: %s", link, why),
		"SquadAI records there what it writes, so that remove can take it out. Put a real file or folder in its place.")
}

// wholeFiles returns the content of each file that holds only text of SquadAI after
// actions, also of those that are right already: cleanup.Record notes them all. A
// missing file has no entry.
func wholeFiles(projectDir string, actions []domain.PlannedAction) map[string]string {
	files := make(map[string]string)
	for _, a := range actions {
		if a.Stays() || cleanup.WholeFileComponent(projectDir, a.TargetPath) == "" {
			continue
		}
		if data, err := os.ReadFile(a.TargetPath); err == nil {
			files[a.TargetPath] = string(data)
		}
	}
	return files
}

func changedFrom(before, now map[string]string) []string {
	var changed []string
	for path := range now {
		if content, was := before[path]; !was || content != now[path] {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	return changed
}

// withConsent returns the actions of plan for what the user agreed to replace.
func (plan applyPlan) withConsent(policy domain.ApplyPolicy) ([]domain.PlannedAction, error) {
	servers, ok := plan.planner.ComponentInstallers()[domain.ComponentMCP].(*mcp.Installer)
	if !ok {
		return slices.Clone(plan.actions), nil
	}
	return servers.WithConsent(plan.actions, policy)
}

// rulesAfterConsent plans the permissions in actions again for each file in which
// the settings replace what the user agreed to: a rule that goes can leave room.
// Then it puts in the rules that the user agreed to, if the question is still the same
// after the other answers.
func (plan applyPlan) rulesAfterConsent(actions []domain.PlannedAction, policy domain.ApplyPolicy) error {
	agreed := make(map[string]domain.Conflict)
	for _, a := range plan.actions {
		if a.NeedsYes() && policy.Overrides[a.TargetPath][a.Waits.Question.Key] {
			agreed[a.TargetPath] = a.Waits.Question
		}
	}
	for i, a := range actions {
		if _, yes := agreed[a.TargetPath]; yes && a.NeedsYes() && a.Component == domain.ComponentSettings {
			actions[i] = a.AfterYes()
		}
	}
	if err := plan.rulesAfterSettings(actions, policy); err != nil {
		return err
	}
	for i, a := range actions {
		question, yes := agreed[a.TargetPath]
		if !yes || !a.NeedsYes() {
			continue
		}
		if a.Waits.Question == question {
			actions[i] = a.AfterYes()
			continue
		}
		waits := *a.Waits
		waits.Instead = "The yes in the review does not count, because values of yours that you kept there change what SquadAI's rules loosen. Overwrite those values too, or decide in another way. " + waits.Instead
		actions[i].Waits = &waits
	}
	return nil
}

func (plan applyPlan) rulesAfterSettings(actions []domain.PlannedAction, policy domain.ApplyPolicy) error {
	installers := plan.planner.ComponentInstallers()
	values, hasValues := installers[domain.ComponentSettings].(*settings.Installer)
	rules, hasRules := installers[domain.ComponentPermissions].(*permissions.Installer)
	if !hasValues || !hasRules {
		return nil
	}
	content := make(map[string][]byte)
	var err error
	for i, a := range actions {
		switch {
		case a.Component == domain.ComponentSettings && a.Action == domain.ActionUpdate && !a.Stays():
			if content[a.TargetPath], err = values.RenderWithConsent(a, policy); err != nil {
				return fmt.Errorf("plan settings for %s: %w", a.Agent, err)
			}
			if slices.ContainsFunc(actions, func(b domain.PlannedAction) bool {
				return b.Component == domain.ComponentPermissions && b.TargetPath == a.TargetPath
			}) {
				continue
			}
			left, err := rules.AfterSettingsOnly(a, plan.homeDir, plan.projectDir, content[a.TargetPath])
			if err != nil {
				return fmt.Errorf("plan settings for %s: %w", a.Agent, err)
			}
			permissions.HoldSettings(actions, left)
		case a.Component == domain.ComponentPermissions && content[a.TargetPath] != nil:
			if actions[i], err = rules.After(a, content[a.TargetPath]); err != nil {
				return fmt.Errorf("plan permissions for %s: %w", a.Agent, err)
			}
			permissions.HoldSettings(actions, actions[i])
		}
	}
	return nil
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
	base := *merged
	applyProfileToConfig(merged, profileName, profile)

	if opts.settle {
		off := slices.DeleteFunc(allAdapters(), func(a domain.Adapter) bool { return merged.Adapters[string(a.ID())].Enabled })
		if err := settleSettings(merged, projectDir, off); err != nil {
			return applyPlan{}, err
		}
	}

	plan := applyPlan{homeDir: homeDir, projectDir: projectDir, merged: merged, adapters: DetectAdapters(homeDir), selection: ComputeSelection(homeDir, merged, opts.agents)}
	switch {
	case len(opts.agents) > 0:
		plan.adapters = filterAdapters(plan.adapters, opts.agents)
	case !opts.allDetected:
		plan.adapters = applyStateFilter(plan.adapters, merged, homeDir)
	}

	options := planner.Options{SetClaudeDefaultAgent: opts.claudeStartAgent, OnlyAgents: opts.agents, OverwriteUserFiles: opts.overwriteUserFiles}
	plan.planner = planner.New(options)
	if plan.actions, err = plan.planner.Plan(merged, plan.adapters, homeDir, projectDir); err != nil {
		return applyPlan{}, exitcode.ErrPlanFailed(err)
	}

	if plan.tokenCap = effectiveTokenCap(opts.maxTokens, profile); plan.tokenCap <= 0 {
		return plan, nil
	}
	form := setupForm{merged: merged, planner: plan.planner, actions: plan.actions}
	if plan.fit, err = form.limit(plan.tokenCap, opts.fitModel, options, &base, departure(plan), plan.adapters, homeDir, projectDir); err != nil {
		return applyPlan{}, err
	}
	plan.planner, plan.actions = form.planner, form.actions
	return plan, nil
}

// fitActions leaves out or shortens the parts of a plan that do not fit in
// tokenCap. merged must have its profile applied.
func fitActions(p *planner.Planner, merged *domain.MergedConfig, actions []domain.PlannedAction, tokenCap int, fitModel, homeDir, projectDir string) (*budget.FitResult, error) {
	fitModel = resolveFitModel(merged, merged.ActiveProfileName, fitModel)
	componentTokens, nativeAgentsTokens, err := desiredComponentTokens(p, actions, homeDir, projectDir, fitModel)
	if err != nil {
		return nil, fmt.Errorf("budget token estimate: %w", err)
	}
	fit, err := budget.Fit(actions, budget.Options{
		Required:        requiredComponents(merged),
		MaxTokens:       tokenCap,
		Model:           fitModel,
		Profile:         merged.ActiveProfileName,
		ComponentTokens: componentTokens,
		SummaryTokens:   summaryComponentTokens(actions, fitModel, nativeAgentsTokens),
	})
	if err != nil {
		return nil, fmt.Errorf("budget fit: %w", err)
	}
	skipCurrentSummaries(p, fit.Actions, homeDir, projectDir)
	return fit, nil
}

func skipCurrentSummaries(p *planner.Planner, actions []domain.PlannedAction, homeDir, projectDir string) {
	for i, a := range actions {
		if a.Mode != string(budget.ModeSummary) || a.Action != domain.ActionUpdate {
			continue
		}
		// The planner compared the file with the full text, not with the summary.
		if old, proposed, err := p.RenderAction(a, homeDir, projectDir); err == nil && bytes.Equal(old, proposed) {
			actions[i].Action = domain.ActionSkip
		}
	}
}
