// Package pricing maps model names to USD prices and chars-per-token
// fallback divisors. Prices come from the unified model catalog (embedded
// models.json, overridable via `squadai models update`); the fallback
// divisors live in the embedded pricing.json asset. Both assets are
// compiled into the binary, so `squadai update` (internal/update replaces
// the whole binary) refreshes this data alongside the code.
package pricing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

//go:embed pricing.json
var pricingJSON []byte

// ModelPricing holds per-model USD pricing per million tokens. The cache
// multipliers express prompt-cache pricing as a fraction of the input rate;
// zero values fall back to the catalog defaults (0.1 read, 1.25 write).
type ModelPricing struct {
	InputPerMillion      float64 `json:"input_per_million"`
	OutputPerMillion     float64 `json:"output_per_million"`
	CacheReadMultiplier  float64 `json:"cache_read_multiplier,omitempty"`
	CacheWriteMultiplier float64 `json:"cache_write_multiplier,omitempty"`
}

// Divisors holds chars-per-token estimates for the character-based token
// heuristic. Code tokenizes denser than prose, so its divisor is lower.
type Divisors struct {
	Prose float64 `json:"prose_chars_per_token"`
	Code  float64 `json:"code_chars_per_token"`
}

// priceTable mirrors pricing.json. Divisor entries are ordered so that
// more specific prefixes are matched before shorter ones.
type priceTable struct {
	FallbackDivisors []struct {
		Prefix string `json:"prefix"`
		Divisors
	} `json:"fallback_divisors"`
	DefaultDivisor Divisors `json:"default_divisor"`
}

var (
	loadOnce sync.Once
	table    priceTable
)

// load parses the embedded pricing asset once. A parse failure is a build
// defect (the asset ships with the binary), so it panics rather than
// degrading silently; TestEmbeddedTableLoads guards against it.
func load() *priceTable {
	loadOnce.Do(func() {
		if err := json.Unmarshal(pricingJSON, &table); err != nil {
			panic(fmt.Sprintf("pricing: parse embedded pricing.json: %v", err))
		}
	})
	return &table
}

// Lookup returns the pricing for model from the unified model catalog
// (an exact ID or a snapshot of one, provider prefixes normalized).
// ok is false for unknown models, so callers can render "unknown"
// instead of a misleading $0.00.
func Lookup(model string) (ModelPricing, bool) {
	p, ok := modelcatalog.Default().Pricing(model)
	if !ok {
		return ModelPricing{}, false
	}
	return ModelPricing{
		InputPerMillion:      p.InputPerMTok,
		OutputPerMillion:     p.OutputPerMTok,
		CacheReadMultiplier:  p.CacheReadMultiplier,
		CacheWriteMultiplier: p.CacheWriteMultiplier,
	}, true
}

// EstimateCost returns the estimated USD cost for a request against model
// with the given input/output token counts. ok is false when no pricing
// is known for the model, in which case cost is 0.
func EstimateCost(model string, inputTokens, outputTokens int) (cost float64, ok bool) {
	p, ok := Lookup(model)
	if !ok {
		return 0, false
	}
	return float64(inputTokens)*p.InputPerMillion/1e6 + float64(outputTokens)*p.OutputPerMillion/1e6, true
}

// Request is the token usage of one API request. CacheWrite holds every cache
// write; CacheWrite1h is the part of it with a one-hour lifetime.
type Request struct {
	Input        int
	Output       int
	CacheRead    int
	CacheWrite   int
	CacheWrite1h int
}

// hourCacheWriteMultiplier is Anthropic's rate for one-hour cache writes. No
// other provider reports them separately, so it is not a catalog field.
const hourCacheWriteMultiplier = 2.0

func (r Request) cost(p modelcatalog.Price) float64 {
	input := float64(r.Input) +
		float64(r.CacheRead)*p.CacheReadMultiplier +
		float64(r.CacheWrite-r.CacheWrite1h)*p.CacheWriteMultiplier +
		float64(r.CacheWrite1h)*hourCacheWriteMultiplier
	return (input*p.InputPerMTok + float64(r.Output)*p.OutputPerMTok) / 1e6
}

// RequestCost returns the USD cost of one request, at the long-context rate
// when its prompt is over the model's threshold. ok is false when the model
// has no pricing, in which case cost is 0.
func RequestCost(model string, r Request) (cost float64, ok bool) {
	p, ok := modelcatalog.Default().RequestPrice(model, r.Input+r.CacheRead+r.CacheWrite)
	if !ok {
		return 0, false
	}
	return r.cost(p), true
}

// TotalsCost prices usage summed over several requests. It always uses the
// base rate, because the sum says nothing about any one prompt's size, so it
// is a lower bound for models with a long-context rate.
func TotalsCost(model string, r Request) (cost float64, ok bool) {
	p, ok := modelcatalog.Default().Pricing(model)
	if !ok {
		return 0, false
	}
	return r.cost(p), true
}

// FallbackDivisors returns the chars-per-token divisors for a model
// family, falling back to the generic default for unknown families.
func FallbackDivisors(model string) Divisors {
	for _, d := range load().FallbackDivisors {
		if strings.HasPrefix(model, d.Prefix) {
			return d.Divisors
		}
	}
	return load().DefaultDivisor
}

// GeneratedAt returns the date of the effective model catalog price data.
// The zero time is returned if the date is missing or malformed.
func GeneratedAt() time.Time {
	return modelcatalog.Default().Updated()
}

// StaleWarning returns a human-readable warning and true when the catalog
// price data is older than modelcatalog.StaleAfter as of now (or its date is unreadable).
// Callers should surface it whenever they print estimated costs.
func StaleWarning(now time.Time) (string, bool) {
	gen := GeneratedAt()
	if gen.IsZero() {
		return "model catalog has no updated date; estimated costs may be stale", true
	}
	if now.Sub(gen) <= modelcatalog.StaleAfter {
		return "", false
	}
	return fmt.Sprintf("model catalog price data is dated %s (more than %d days ago); run `squadai models update` to refresh it",
		gen.Format("2006-01-02"), int(modelcatalog.StaleAfter.Hours()/24)), true
}
