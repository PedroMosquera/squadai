package model

import (
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

// Resolver maps a Tier to a concrete model name for a specific adapter.
// Each adapter implementation has different model IDs (namespacing, versions, etc.)
type Resolver interface {
	Resolve(tier Tier) string
}

// catalogResolver resolves tiers through the unified model catalog.
type catalogResolver struct {
	adapterID domain.AgentID
	cat       *modelcatalog.Catalog
}

// Resolve returns the concrete model name for the given tier.
// Falls back to the standard tier model if the tier is not found.
func (r catalogResolver) Resolve(tier Tier) string {
	return r.cat.TierModel(string(r.adapterID), string(tier))
}

// NewClaudeResolver returns a Resolver for Claude Code (claude-code adapter).
// Uses direct model names without provider prefix.
func NewClaudeResolver() Resolver { return ForAgent(domain.AgentClaudeCode) }

// NewOpenCodeResolver returns a Resolver for OpenCode.
// Uses provider-qualified names (anthropic/..., openai/...).
func NewOpenCodeResolver() Resolver { return ForAgent(domain.AgentOpenCode) }

// NewCursorResolver returns a Resolver for Cursor.
func NewCursorResolver() Resolver { return ForAgent(domain.AgentCursor) }

// NewWindsurfResolver returns a Resolver for Windsurf.
func NewWindsurfResolver() Resolver { return ForAgent(domain.AgentWindsurf) }

// NewVSCodeResolver returns a Resolver for VS Code Copilot.
func NewVSCodeResolver() Resolver { return ForAgent(domain.AgentVSCodeCopilot) }

// NewPiResolver returns a Resolver for Pi Agent.
// Uses provider-qualified names like OpenCode (anthropic/...).
func NewPiResolver() Resolver { return ForAgent(domain.AgentPi) }

// NewCodexResolver returns a Resolver for the OpenAI Codex CLI.
// Uses bare OpenAI model names (gpt-6.2-sol, gpt-6-luna).
func NewCodexResolver() Resolver { return ForAgent(domain.AgentCodex) }

// ForAgent returns the Resolver appropriate for the given adapter ID, backed
// by the process-default model catalog. Unknown agent IDs fall back to the
// OpenCode tier mapping inside the catalog.
func ForAgent(id domain.AgentID) Resolver {
	return ForAgentWithCatalog(id, modelcatalog.Default())
}

// ForAgentWithCatalog returns a Resolver for the given adapter backed by an
// explicit catalog (e.g. one loaded with explicit homeDir/projectDir).
func ForAgentWithCatalog(id domain.AgentID, cat *modelcatalog.Catalog) Resolver {
	return catalogResolver{adapterID: id, cat: cat}
}

// ResolveRoleModel resolves the concrete model name for a role given its tier string
// (from domain.TeamRole.Model) and an adapter ID.
// An empty tier string falls back to DefaultTier().
// An unrecognised tier string also falls back to DefaultTier() (parse errors are
// surfaced at validation time, not here).
func ResolveRoleModel(roleModelField string, agentID domain.AgentID) string {
	return resolveRoleTier(roleModelField, agentID, modelcatalog.Default())
}

// resolveRoleTier resolves a role tier string against an explicit catalog.
func resolveRoleTier(roleModelField string, agentID domain.AgentID, cat *modelcatalog.Catalog) string {
	tier := DefaultTier()
	if roleModelField != "" {
		if parsed, err := ParseTier(roleModelField); err == nil {
			tier = parsed
		}
	}
	return ForAgentWithCatalog(agentID, cat).Resolve(tier)
}

// ResolveRoleModelFor resolves the concrete model for a team role with full
// config awareness. Precedence, highest first:
//
//  1. ModelProfile.Adapters[agentID] — a concrete per-adapter model override
//     on the profile selected by cfg.Models.Overrides["<methodology>.<role>"].
//  2. The selected profile's Tier (cheap/balanced/premium).
//  3. The role's own tier string (premium/standard/cheap).
//  4. The catalog default (standard tier) for the adapter.
//
// OpenCode and Pi work with any provider, and a model of the catalog would need an
// account that the user may not have. There only 1 counts, 3 for a role without a
// profile, and a tier for which models.json names another provider. Otherwise the
// result is "", which leaves the role on the model of the session.
//
// A nil cat falls back to the process-default catalog; a nil cfg degrades to
// ResolveRoleModel semantics.
func ResolveRoleModelFor(cfg *domain.MergedConfig, methodology, roleName, roleTier string, agentID domain.AgentID, cat *modelcatalog.Catalog) string {
	if agentID != domain.AgentOpenCode && agentID != domain.AgentPi {
		return CatalogRoleModel(cfg, methodology, roleName, roleTier, agentID, cat)
	}
	profile := roleProfile(cfg, methodology, roleName)
	if concrete := profile.Adapters[string(agentID)]; concrete != "" {
		return concrete
	}
	model := CatalogRoleModel(cfg, methodology, roleName, roleTier, agentID, cat)
	named := roleTier != "" && profile.Tier == ""
	if !named && strings.HasPrefix(model, catalogProvider) {
		return ""
	}
	return model
}

// catalogProvider starts every model of the embedded catalog for OpenCode and Pi.
// `squadai models update` writes newer ones into models.json, so a model from there
// is a choice of the user only when it starts with something else.
const catalogProvider = "anthropic/"

// CatalogRoleModel is ResolveRoleModelFor with all four steps for every adapter,
// which is what versions up to 0.11.1 wrote.
func CatalogRoleModel(cfg *domain.MergedConfig, methodology, roleName, roleTier string, agentID domain.AgentID, cat *modelcatalog.Catalog) string {
	if cat == nil {
		cat = modelcatalog.Default()
	}
	profile := roleProfile(cfg, methodology, roleName)
	if concrete := profile.Adapters[string(agentID)]; concrete != "" {
		return concrete
	}
	if profile.Tier != "" {
		return ForAgentWithCatalog(agentID, cat).Resolve(TierFromProfile(profile.Tier))
	}
	return resolveRoleTier(roleTier, agentID, cat)
}

func roleProfile(cfg *domain.MergedConfig, methodology, roleName string) domain.ModelProfile {
	if cfg == nil {
		return domain.ModelProfile{}
	}
	return cfg.Models.Profiles[cfg.Models.Overrides[methodology+"."+roleName]]
}
