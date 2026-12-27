package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/planner"
	"github.com/PedroMosquera/squadai/internal/planner/budget"
)

// comparison is how the files differ from the whole setup.
type comparison struct {
	setupForm
	// followed names, by component, the profile or token cap that gives the
	// files that differ from the whole setup. Their actions count as done.
	followed map[domain.ComponentID]string
	notes    []domain.VerifyResult
	// differ are the files where a server of the setup stays as the user has it,
	// also when the default profile leaves that server out.
	differ []domain.PlannedAction
	// kept are the roles, skills, commands and workflows that apply leaves to the
	// user, and instructed the roles that /squadai-init wrote into. Both have those
	// that the default profile leaves out too. unused are such files that the setup
	// no longer has.
	kept               []domain.PlannedAction
	instructed, unused []string
	// outdated are the ones that only the default profile leaves out, and that are
	// not as the setup without it has them.
	outdated []string
}

// limitedForm is a setupForm that may leave parts out.
type limitedForm struct {
	setupForm
	name  string
	modes map[domain.ComponentID]budget.Mode
}

// compareWithSetup plans the whole setup and settles each file that is exactly
// what the default profile, or the one of the last apply, gives instead.
func compareWithSetup(base *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) (comparison, error) {
	applied, err := managed.ReadApplied(projectDir)
	if err != nil {
		return comparison{}, err
	}
	return compareAfter(base, applied, adapters, homeDir, projectDir)
}

func compareAfter(base *domain.MergedConfig, applied *managed.AppliedSetup, adapters []domain.Adapter, homeDir, projectDir string) (comparison, error) {
	full, err := planForm(base, "", adapters, homeDir, projectDir)
	c := comparison{setupForm: full, followed: make(map[domain.ComponentID]string)}
	if err != nil {
		return c, err
	}
	whole := full
	if base.Context.DefaultProfile != "" || len(adapters) < len(allAdapters()) {
		noProfile := *base
		noProfile.Context.DefaultProfile = ""
		if whole, err = planForm(&noProfile, "", allAdapters(), homeDir, projectDir); err != nil {
			return c, err
		}
	}
	c.differ = slices.DeleteFunc(serversNotAsSetUp(whole.actions), func(a domain.PlannedAction) bool { return !insideDir(projectDir, a.TargetPath) })
	for _, a := range whole.actions {
		if a.Mode == domain.ModeKeptForUser && a.Component != domain.ComponentCleanup {
			c.kept = append(c.kept, a)
		} else if a.Mode == domain.ModeKeptForUser && cleanup.WholeFileComponent(projectDir, a.TargetPath) != "" {
			c.unused = append(c.unused, a.TargetPath)
		} else if a.Action == domain.ActionUpdate && cleanup.WholeFileComponent(projectDir, a.TargetPath) != "" {
			if planned, _ := full.sameTarget(a); len(planned) == 0 {
				c.outdated = append(c.outdated, a.TargetPath)
			}
		}
		if cleanup.WholeFileComponent(projectDir, a.TargetPath) != domain.ComponentAgents || slices.Contains(c.instructed, a.TargetPath) {
			continue
		}
		if data, err := fileutil.ReadText(a.TargetPath); err == nil && cleanup.HasInstructions(string(data)) {
			c.instructed = append(c.instructed, a.TargetPath)
		}
	}
	if applied != nil && applied.Profile != "" {
		if _, known := base.Context.Profiles[applied.Profile]; !known {
			c.notes = append(c.notes, domain.VerifyResult{
				Check: "context-profile", Passed: true, Severity: domain.SeverityWarning, Component: "profile",
				Message: fmt.Sprintf(".squadai/managed.json says that the last apply used the profile %q, which the setup does not have. The files were checked without it", applied.Profile),
			})
			applied = nil
		}
	}
	mayDiffer := func(a domain.PlannedAction) bool {
		return a.Action != domain.ActionSkip && budget.CanDrop(a.Component)
	}
	if !slices.ContainsFunc(full.actions, mayDiffer) {
		return c, nil
	}

	var forms []limitedForm
	if effectiveTokenCap(0, full.merged.ActiveContextProfile) > 0 {
		form, err := limitForm(base, managed.AppliedSetup{}, homeDir, projectDir)
		if err != nil {
			return c, err
		}
		forms = append(forms, form)
	}
	if applied != nil {
		form, err := limitForm(base, *applied, homeDir, projectDir)
		if err != nil {
			return c, err
		}
		forms = append(forms, form)
	}
	if len(forms) == 0 {
		return c, nil
	}
	for i, a := range c.actions {
		if !mayDiffer(a) {
			continue
		}
		for _, form := range forms {
			if form.gives(a, full, whole, homeDir, projectDir) {
				c.actions[i].Action = domain.ActionSkip
				c.followed[a.Component] = form.name
				break
			}
		}
	}
	return c, nil
}

// outdatedParts returns the actions of f that fit leaves out although the file
// has the part, and verify would not take it as it is: an older version wrote it.
func (f setupForm) outdatedParts(fit *budget.FitResult, base *domain.MergedConfig, applied *managed.AppliedSetup, adapters []domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	leftOut := make(map[domain.ComponentID]bool)
	for _, d := range fit.Decisions {
		leftOut[d.Component] = d.Mode == budget.ModeOmit
	}
	var parts []domain.PlannedAction
	for _, a := range f.actions {
		if leftOut[a.Component] && a.Action != domain.ActionSkip && !a.Stays() && planner.MayHold(projectDir, a) {
			parts = append(parts, a)
		}
	}
	if len(parts) == 0 {
		return nil, nil
	}
	c, err := compareAfter(base, applied, adapters, homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	parts = slices.DeleteFunc(parts, func(a domain.PlannedAction) bool {
		return !c.pending(func(b domain.PlannedAction) bool { return b.Component == a.Component && b.TargetPath == a.TargetPath })
	})
	return slices.DeleteFunc(slices.Clone(f.actions), func(a domain.PlannedAction) bool {
		return a.Action == domain.ActionSkip || !slices.ContainsFunc(parts, func(b domain.PlannedAction) bool {
			// Servers move from one file of a tool to the other.
			return a.Component == b.Component && (a.TargetPath == b.TargetPath || a.Component == domain.ComponentMCP && a.Agent == b.Agent)
		})
	}), nil
}

// limitForm plans for every tool of the setup: the more tools, the more a
// token cap leaves out, so this covers an apply that ran for some of them.
func limitForm(base *domain.MergedConfig, limits managed.AppliedSetup, homeDir, projectDir string) (limitedForm, error) {
	form, err := planForm(base, limits.Profile, allAdapters(), homeDir, projectDir)
	f := limitedForm{setupForm: form, modes: make(map[domain.ComponentID]budget.Mode)}
	if err != nil {
		return f, err
	}
	f.name = describeLimits(form.merged.ActiveProfileName, limits.MaxTokens)
	tokenCap := effectiveTokenCap(limits.MaxTokens, form.merged.ActiveContextProfile)
	if tokenCap <= 0 {
		return f, nil
	}
	fit, err := fitActions(form.planner, form.merged, slices.Clone(form.actions), tokenCap, "", homeDir, projectDir)
	if err != nil {
		return f, err
	}
	for _, d := range fit.Decisions {
		f.modes[d.Component] = d.Mode
	}
	return f, nil
}

func describeLimits(profile string, maxTokens int) string {
	var parts []string
	if profile != "" {
		parts = append(parts, fmt.Sprintf("the profile %q", profile))
	}
	if maxTokens > 0 {
		parts = append(parts, fmt.Sprintf("a cap of %d tokens", maxTokens))
	}
	return strings.Join(parts, " and ")
}

func (f setupForm) sameTarget(a domain.PlannedAction) (actions []domain.PlannedAction, settled bool) {
	for _, b := range f.actions {
		if b.Component == a.Component && b.TargetPath == a.TargetPath {
			actions = append(actions, b)
		}
	}
	return actions, len(actions) > 0 && !slices.ContainsFunc(actions, func(b domain.PlannedAction) bool { return b.Action != domain.ActionSkip })
}

// gives reports whether the target of a, an action of plain, holds exactly
// what f writes there. Where f leaves the component out, that is nothing or
// what the setup without a profile wrote before.
func (f limitedForm) gives(a domain.PlannedAction, plain, noProfile setupForm, homeDir, projectDir string) bool {
	mine, settled := f.sameTarget(a)
	mode := f.modes[a.Component]
	isJSON := strings.EqualFold(filepath.Ext(a.TargetPath), ".json")
	if settled && !isJSON {
		return true
	}
	if !isJSON && (mode == budget.ModeSummary || mode == budget.ModeOmit) {
		for _, b := range mine {
			b.Action, b.Mode = domain.ActionUpdate, string(budget.ModeSummary)
			if old, short, err := f.planner.RenderAction(b, homeDir, projectDir); err == nil && len(old) > 0 && string(old) == string(short) {
				return true
			}
		}
	}
	reference := plain
	if mode == budget.ModeOmit {
		if before, done := noProfile.sameTarget(a); len(before) > 0 {
			if done && !isJSON {
				return true
			}
			a, reference, settled = before[0], noProfile, false
		}
	} else if !settled && len(mine) > 0 {
		return false
	}
	if a.Action == domain.ActionDelete {
		return false
	}
	if _, err := os.Stat(a.TargetPath); errors.Is(err, os.ErrNotExist) {
		return true
	}
	old, full, err := reference.planner.RenderAction(a, homeDir, projectDir)
	if err != nil {
		return false
	}
	if isJSON {
		// A file can look right in f only because the record, which comes with
		// the repository, calls an entry the user's.
		return lacksOnlyEntries(old, full, settled)
	}
	return lacksOnlySections(string(old), string(full))
}

// lacksOnlySections reports whether the only difference between old and full
// is that sections of SquadAI are not there at all.
func lacksOnlySections(old, full string) bool {
	rest, _ := marker.StripAllExcept(full, marker.SectionIDs(old)...)
	return strings.TrimRight(rest, "\n") == strings.TrimRight(old, "\n")
}

// lacksOnlyEntries is lacksOnlySections for the keys of a JSON file and the
// entries right below them. extras allows entries that full does not have.
func lacksOnlyEntries(old, full []byte, extras bool) bool {
	var have, want map[string]any
	if json.Unmarshal(old, &have) != nil || json.Unmarshal(full, &want) != nil {
		return false
	}
	return lacksOnly(have, want, extras, 1)
}

func lacksOnly(have, want map[string]any, extras bool, below int) bool {
	for key, value := range have {
		wanted, ok := want[key]
		if !ok {
			if !extras {
				return false
			}
			continue
		}
		if reflect.DeepEqual(value, wanted) {
			continue
		}
		haveMap, isMap := value.(map[string]any)
		wantMap, wantsMap := wanted.(map[string]any)
		haveList, isList := value.([]any)
		wantList, wantsList := wanted.([]any)
		switch {
		case below > 0 && isMap && wantsMap && lacksOnly(haveMap, wantMap, extras, below-1):
		case below > 0 && isList && wantsList && lacksOnlyElements(haveList, wantList, extras):
		default:
			return false
		}
	}
	return true
}

func lacksOnlyElements(have, want []any, extras bool) bool {
	return extras || !slices.ContainsFunc(have, func(v any) bool {
		return !slices.ContainsFunc(want, func(w any) bool { return reflect.DeepEqual(v, w) })
	})
}

// requiredComponents returns the components of which the team policy requires
// something. No profile or token cap shortens them or leaves them out.
func requiredComponents(merged *domain.MergedConfig) map[domain.ComponentID]bool {
	required := map[domain.ComponentID]bool{
		domain.ComponentMCP:     len(merged.Required.MCP) > 0,
		domain.ComponentPlugins: len(merged.Required.Plugins) > 0,
		domain.ComponentAgents:  len(merged.Required.Agents) > 0,
		domain.ComponentRules:   !reflect.DeepEqual(merged.Required.Rules, domain.RulesConfig{}),
	}
	for id, component := range merged.Required.Components {
		if component.Enabled {
			required[domain.ComponentID(id)] = true
		}
	}
	for _, adapter := range merged.Required.Adapters {
		if len(adapter.Settings) > 0 {
			required[domain.ComponentSettings] = true
		}
	}
	return required
}

// results says which profile the files follow, and what else is worth knowing.
func (c comparison) results() []domain.VerifyResult {
	byName := make(map[string][]string)
	for component, name := range c.followed {
		byName[name] = append(byName[name], string(component))
	}
	out := slices.Clone(c.notes)
	for name, components := range byName {
		slices.Sort(components)
		out = append(out, domain.VerifyResult{
			Check: "context-profile", Passed: true, Severity: domain.SeverityInfo, Component: "profile",
			Message: fmt.Sprintf("the files follow %s (shorter or not there: %s)", name, strings.Join(components, ", ")),
		})
	}
	slices.SortFunc(out, func(a, b domain.VerifyResult) int { return strings.Compare(a.Message, b.Message) })
	return out
}

// follows reports whether every difference of component comes from a profile.
func (c comparison) follows(component domain.ComponentID) bool {
	return c.followed[component] != "" && !c.pending(func(a domain.PlannedAction) bool { return a.Component == component })
}
