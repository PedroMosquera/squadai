package modelcatalog

import (
	"regexp"
	"strings"
)

// Default prompt-cache pricing multipliers, expressed as fractions of the
// input rate. Providers commonly charge ~10% of the input rate for cache
// reads and ~125% for cache writes; catalog rows can override per model.
const (
	DefaultCacheReadMultiplier  = 0.1
	DefaultCacheWriteMultiplier = 1.25
)

// Price holds per-model USD pricing per million tokens. The cache
// multipliers are always populated (catalog value or defaults).
type Price struct {
	InputPerMTok         float64
	OutputPerMTok        float64
	CacheReadMultiplier  float64
	CacheWriteMultiplier float64
}

// Normalize strips a provider prefix from a model reference so that
// provider-qualified names (anthropic/claude-sonnet-4-6, openai/gpt-5-mini)
// resolve against bare catalog IDs.
func Normalize(model string) string {
	if i := strings.LastIndex(model, "/"); i >= 0 {
		return model[i+1:]
	}
	return model
}

// snapshotSuffix is what a provider or harness appends to an ID without
// changing which model it names: a release date, a channel, or Claude Code's
// [1m] context marker.
var snapshotSuffix = regexp.MustCompile(`^(?:[-@]\d{8}|-\d{4}-\d{2}-\d{2}|-latest|-preview(?:-\d{2}-\d{2,4})?)?(?:\[1m\])?$`)

// Resolve finds the catalog row for model: an exact ID or alias, else the row
// with the longest ID or alias that a snapshot suffix completes. Any other name is
// unknown, because a newer model is rarely priced like the one it extends.
func (c *Catalog) Resolve(model string) (id string, m Model, ok bool) {
	name := Normalize(model)
	if m, ok := c.models[name]; ok {
		return name, m, true
	}
	if canonical, ok := c.aliases[name]; ok {
		return canonical, c.models[canonical], true
	}
	longest := ""
	consider := func(known, canonical string) {
		if rest, ok := strings.CutPrefix(name, known); ok && len(known) > len(longest) && snapshotSuffix.MatchString(rest) {
			longest, id = known, canonical
		}
	}
	for known := range c.models {
		consider(known, known)
	}
	for alias, canonical := range c.aliases {
		consider(alias, canonical)
	}
	return id, c.models[id], id != ""
}

// Known reports whether model resolves to a catalog row.
func (c *Catalog) Known(model string) bool {
	_, _, ok := c.Resolve(model)
	return ok
}

// Pricing returns the pricing for model. Unknown models return ok=false.
// Cache multipliers absent from the catalog row fall back to the defaults.
func (c *Catalog) Pricing(model string) (Price, bool) {
	_, m, ok := c.Resolve(model)
	if !ok {
		return Price{}, false
	}
	p := Price{
		InputPerMTok:         m.InputPerMTok,
		OutputPerMTok:        m.OutputPerMTok,
		CacheReadMultiplier:  m.CacheReadMultiplier,
		CacheWriteMultiplier: m.CacheWriteMultiplier,
	}
	if p.CacheReadMultiplier == 0 {
		p.CacheReadMultiplier = DefaultCacheReadMultiplier
	}
	if p.CacheWriteMultiplier == 0 {
		p.CacheWriteMultiplier = DefaultCacheWriteMultiplier
	}
	return p, true
}

// RequestPrice is Pricing for a single request with the given prompt size,
// which decides whether the model's long-context rate applies.
func (c *Catalog) RequestPrice(model string, promptTokens int) (Price, bool) {
	p, ok := c.Pricing(model)
	if !ok {
		return Price{}, false
	}
	if _, m, _ := c.Resolve(model); m.LongContext != nil && promptTokens > m.LongContext.OverTokens {
		p.InputPerMTok, p.OutputPerMTok = m.LongContext.InputPerMTok, m.LongContext.OutputPerMTok
	}
	return p, true
}

// ContextWindow returns the context window size for model (0 when unknown).
func (c *Catalog) ContextWindow(model string) int {
	_, m, ok := c.Resolve(model)
	if !ok {
		return 0
	}
	return m.ContextWindow
}

// Encoding returns the tokenizer encoding name for model. It first resolves
// the model to a catalog row, then falls back to the longest matching
// encoding prefix. Returns "" when no encoding is known.
func (c *Catalog) Encoding(model string) string {
	name, _ := c.EncodingApprox(model)
	return name
}

// EncodingApprox returns the tokenizer encoding name for model plus whether
// that encoding is a proxy rather than the model's real tokenizer. All known
// encodings are OpenAI BPE tables, so a catalog row from another provider is
// approximate by construction; prefix entries carry an explicit approx flag.
// Counts made with an approximate encoding must be presented as estimates.
func (c *Catalog) EncodingApprox(model string) (string, bool) {
	if _, m, ok := c.Resolve(model); ok && m.Encoding != "" {
		return m.Encoding, !strings.EqualFold(m.Provider, "openai")
	}
	name := Normalize(model)
	best := ""
	bestEnc := ""
	bestApprox := false
	for _, ep := range c.encodingPrefixes {
		if strings.HasPrefix(name, ep.Prefix) && len(ep.Prefix) > len(best) {
			best, bestEnc, bestApprox = ep.Prefix, ep.Encoding, ep.Approx
		}
	}
	return bestEnc, bestApprox
}

// fallbackAdapter is used for adapter names without a catalog entry,
// mirroring the historical behavior of falling back to the OpenCode resolver.
const fallbackAdapter = "opencode"

// TierModel returns the concrete model ID for an adapter and tier
// (premium, standard, cheap). Unknown adapters fall back to the opencode
// entry; unknown tiers fall back to the adapter's standard tier.
func (c *Catalog) TierModel(adapterID, tier string) string {
	entry, ok := c.adapters[adapterID]
	if !ok {
		entry, ok = c.adapters[fallbackAdapter]
		if !ok {
			return ""
		}
	}
	if m, ok := entry.Tiers[tier]; ok && m != "" {
		return m
	}
	return entry.Tiers["standard"]
}

// Hint returns the prompt-hint string for an adapter and tier. Unknown
// adapters or tiers return "".
func (c *Catalog) Hint(adapterID, tier string) string {
	entry, ok := c.adapters[adapterID]
	if !ok {
		return ""
	}
	return entry.Hints[tier]
}
