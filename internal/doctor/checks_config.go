package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

const catConfig = "Project Configuration"

// runProjectConfig checks all configuration files.
func (d *Doctor) runProjectConfig(ctx context.Context) []CheckResult {
	return []CheckResult{
		d.checkProjectConfig(),
		d.checkPolicyConfig(),
		d.checkUserConfig(),
		d.checkStandards(),
		d.checkSquadRefined(ctx),
		d.checkModelsCatalogFreshness(),
		d.checkModelsKnown(),
		d.checkTokenBudgetUsage(),
	}
}

// retiresSoon is how far ahead of a retirement date doctor starts to warn.
// Anthropic gives at least 60 days' notice.
const retiresSoon = 60 * 24 * time.Hour

// checkModelsCatalogFreshness warns when the effective model catalog data is
// older than modelcatalog.StaleAfter. It never mutates anything — the fix is always an
// explicit, user-confirmed 'squadai models update'.
func (d *Doctor) checkModelsCatalogFreshness() CheckResult {
	cat, err := modelcatalog.Load(d.homeDir, d.projectDir)
	if err != nil {
		return warn(catConfig, "models-catalog-freshness",
			fmt.Sprintf("model catalog override could not be loaded: %v", err),
			"",
			"Fix or delete the invalid models.json override")
	}
	updated := cat.Updated()
	if updated.IsZero() {
		return warn(catConfig, "models-catalog-freshness",
			"model catalog has no updated date",
			"",
			"Run 'squadai models update' to refresh the catalog")
	}
	age := d.now().Sub(updated)
	if age > modelcatalog.StaleAfter {
		return warn(catConfig, "models-catalog-freshness",
			fmt.Sprintf("model catalog data is %d days old (updated %s)",
				int(age.Hours()/24), cat.UpdatedString()),
			"stale pricing and tier defaults may misprice sessions",
			"squadai models update")
	}
	return pass(catConfig, "models-catalog-freshness",
		fmt.Sprintf("model catalog data is current (updated %s)", cat.UpdatedString()),
		cat.UpdatedString())
}

// claudeModelAlias matches the names Claude Code resolves to a model itself:
// https://code.claude.com/docs/en/model-config
var claudeModelAlias = regexp.MustCompile(`^(?:best|default|fable|haiku|inherit|opus|opusplan|sonnet)(?:\[1m\])?$`)

// checkModelsKnown warns when the project config references concrete models
// that are retired or about to be, or that the catalog does not know: those
// have no price and tokenize with the chars/4 fallback.
func (d *Doctor) checkModelsKnown() CheckResult {
	proj, err := config.LoadProject(d.projectDir)
	if err != nil {
		return skip(catConfig, "models-known", "no project config — nothing to check")
	}
	cat, err := modelcatalog.Load(d.homeDir, d.projectDir)
	if err != nil {
		return skip(catConfig, "models-known", "model catalog unavailable — see models-catalog-freshness")
	}

	var configured []string
	for _, profile := range proj.Models.Profiles {
		for _, concreteModel := range profile.Adapters {
			configured = append(configured, concreteModel)
		}
	}
	var pinned []string
	for _, agent := range proj.Agents {
		pinned = append(pinned, agent.Model)
	}
	for _, command := range proj.Commands {
		pinned = append(pinned, command.Model)
	}
	configured = append(configured, slices.DeleteFunc(pinned, claudeModelAlias.MatchString)...)
	configured = slices.DeleteFunc(configured, func(id string) bool { return id == "" })
	if len(configured) == 0 {
		return pass(catConfig, "models-known", "no concrete model overrides configured", "")
	}
	sort.Strings(configured)
	configured = slices.Compact(configured)

	var unknown, retiring []string
	for _, id := range configured {
		_, m, ok := cat.Resolve(id)
		if !ok {
			unknown = append(unknown, id)
			continue
		}
		if at, err := time.Parse("2006-01-02", m.Retires); err == nil && at.Sub(d.now()) < retiresSoon {
			retiring = append(retiring, fmt.Sprintf("%s (%s)", id, m.Retires))
		}
	}
	if len(retiring) > 0 {
		message := "configured model(s) retired or retiring within 60 days: " + strings.Join(retiring, ", ")
		if len(unknown) > 0 {
			message += "; unknown to the catalog: " + strings.Join(unknown, ", ")
		}
		return warn(catConfig, "models-known", message,
			"the provider rejects requests to a retired model",
			"Pick a current model with 'squadai models list' and update project.json")
	}
	if len(unknown) > 0 {
		return warn(catConfig, "models-known",
			fmt.Sprintf("%d configured model(s) unknown to the catalog: %s",
				len(unknown), strings.Join(unknown, ", ")),
			"unknown models have no price and tokenize with the chars/4 fallback",
			"Run 'squadai models update' or fix the model IDs in project.json")
	}
	return pass(catConfig, "models-known",
		fmt.Sprintf("all %d configured model(s) known to the catalog", len(configured)),
		strings.Join(configured, ", "))
}

func (d *Doctor) checkProjectConfig() CheckResult {
	proj, err := config.LoadProject(d.projectDir)
	if err != nil {
		if errors.Is(err, domain.ErrConfigNotFound) {
			return fail(catConfig, "project.json",
				".squadai/project.json missing",
				"",
				"Run 'squadai init' to create it")
		}
		return fail(catConfig, "project.json",
			fmt.Sprintf(".squadai/project.json parse error: %v", err),
			"",
			"Fix the JSON syntax in .squadai/project.json")
	}
	mode := "team"
	if proj.Methodology != "" {
		mode = string(proj.Methodology) + " methodology"
	}
	detail := fmt.Sprintf("v%d, %s", proj.Version, mode)
	return pass(catConfig, "project.json",
		fmt.Sprintf(".squadai/project.json valid (%s)", detail),
		detail)
}

func (d *Doctor) checkPolicyConfig() CheckResult {
	pol, err := config.LoadPolicy(d.projectDir)
	if err != nil {
		if errors.Is(err, domain.ErrConfigNotFound) {
			return skip(catConfig, "policy.json", ".squadai/policy.json missing (optional for team mode)")
		}
		return fail(catConfig, "policy.json",
			fmt.Sprintf(".squadai/policy.json parse error: %v", err),
			"",
			"Fix the JSON syntax in .squadai/policy.json")
	}
	detail := fmt.Sprintf("%d locked field(s)", len(pol.Locked))
	return pass(catConfig, "policy.json",
		fmt.Sprintf(".squadai/policy.json valid (%s)", detail),
		detail)
}

func (d *Doctor) checkUserConfig() CheckResult {
	_, err := config.LoadUser(d.homeDir)
	if err != nil {
		if errors.Is(err, domain.ErrConfigNotFound) {
			return CheckResult{
				Category:    catConfig,
				Name:        "config.json",
				Status:      CheckFail,
				Message:     "~/.squadai/config.json missing",
				FixHint:     "Create with default config (personal mode)",
				AutoFixable: true,
			}
		}
		return fail(catConfig, "config.json",
			fmt.Sprintf("~/.squadai/config.json parse error: %v", err),
			"",
			"Fix the JSON syntax in ~/.squadai/config.json")
	}
	path := config.UserConfigPath(d.homeDir)
	return pass(catConfig, "config.json",
		fmt.Sprintf("~/.squadai/config.json present at %s", path),
		path)
}

func (d *Doctor) checkStandards() CheckResult {
	path := filepath.Join(d.projectDir, config.ProjectConfigDir, "templates", "team-standards.md")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return warn(catConfig, "team-standards.md",
				".squadai/templates/team-standards.md missing",
				"",
				"Run 'squadai init' to create it")
		}
		return warn(catConfig, "team-standards.md",
			fmt.Sprintf(".squadai/templates/team-standards.md error: %v", err),
			"", "")
	}
	if info.Size() == 0 {
		return warn(catConfig, "team-standards.md",
			".squadai/templates/team-standards.md is empty",
			"",
			"Add your team standards content")
	}
	return pass(catConfig, "team-standards.md",
		".squadai/templates/team-standards.md present",
		fmt.Sprintf("%d bytes", info.Size()))
}
