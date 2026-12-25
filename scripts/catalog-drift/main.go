// Command catalog-drift compares the embedded model catalog with a models.dev
// api.json file and prints an issue body listing the differences, or nothing
// when there are none.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

const catalogPath = "internal/assets/models/models.json"

// newSince is the release date from which a model the catalog lacks is reported.
const newSince = "2026-12-10"

// leftOut lists newer models the catalog lacks on purpose, as path.Match
// patterns: variants of a listed model that coding agents do not default to.
var leftOut = []string{
	"DeepSeek-Flash",
	"MiniMax-M4-Highspeed",
	"deepseek-v4-flash",
	"deepseek-v4-flash-vision-exp",
	"deepseek-v4.1-flash-1214",
	"gpt-*-healthcare",
	"mistral-5-nano",
}

func isLeftOut(id string) bool {
	return slices.ContainsFunc(leftOut, func(pattern string) bool {
		ok, _ := path.Match(pattern, id)
		return ok
	})
}

// printableID keeps text from models.dev from breaking out of a code span.
var printableID = regexp.MustCompile(`^[\w.:@/-]+$`)

type rate struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

type sourceModel struct {
	ToolCall    bool   `json:"tool_call"`
	ReleaseDate string `json:"release_date"`
	Status      string `json:"status"`
	Limit       struct {
		Context float64 `json:"context"`
	} `json:"limit"`
	Cost struct {
		rate
		CacheRead float64 `json:"cache_read"`
		Tiers     []struct {
			rate
			Tier struct {
				Type string  `json:"type"`
				Size float64 `json:"size"`
			} `json:"tier"`
		} `json:"tiers"`
	} `json:"cost"`
}

func (m sourceModel) longRate() (r *rate, over float64) {
	for _, t := range m.Cost.Tiers {
		if t.Tier.Type == "context" {
			return &t.rate, t.Tier.Size
		}
	}
	return nil, 0
}

func (r *rate) String() string {
	if r == nil {
		return "none"
	}
	return fmt.Sprintf("%g/%g", r.Input, r.Output)
}

// within allows 10%, because some providers bill in another currency and
// models.dev converts it.
func within(x, y float64) bool { return math.Abs(x-y) <= 0.1*math.Max(x, y) }

func near(a, b *rate) bool {
	if a == nil || b == nil {
		return a == b
	}
	return within(a.Input, b.Input) && within(a.Output, b.Output)
}

func drift(f *modelcatalog.File, source []byte) ([]string, error) {
	var providers map[string]struct {
		Models map[string]sourceModel `json:"models"`
	}
	if err := json.Unmarshal(source, &providers); err != nil {
		return nil, fmt.Errorf("parse models.dev data: %w", err)
	}
	known := modelcatalog.FromFile(f, modelcatalog.SourceEmbedded)
	var out []string
	// compare skips a value models.dev does not give.
	compare := func(id, what string, catalog, source float64) {
		if source != 0 && !within(catalog, source) {
			out = append(out, fmt.Sprintf("`%s`: %s: catalog %.10g, models.dev %.10g", id, what, catalog, source))
		}
	}
	tracked := map[string]bool{}
	for id, m := range f.Models {
		if len(providers[m.Provider].Models) == 0 {
			return nil, fmt.Errorf("models.dev lists no models for provider %q", m.Provider)
		}
		tracked[m.Provider] = true
		src, ok := providers[m.Provider].Models[id]
		if !ok {
			if m.Retires == "" {
				out = append(out, fmt.Sprintf("`%s`: not listed on models.dev", id))
			}
			continue
		}
		if src.Status == "deprecated" && m.Retires == "" {
			out = append(out, fmt.Sprintf("`%s`: deprecated on models.dev, no retirement date in the catalog", id))
		}
		if base := (&rate{m.InputPerMTok, m.OutputPerMTok}); !near(base, &src.Cost.rate) {
			out = append(out, fmt.Sprintf("`%s`: catalog %s, models.dev %s", id, base, &src.Cost.rate))
		}
		price, _ := known.Pricing(id)
		compare(id, "cache read rate", price.InputPerMTok*price.CacheReadMultiplier, src.Cost.CacheRead)
		compare(id, "context window", float64(m.ContextWindow), src.Limit.Context)

		var long *rate
		srcLong, srcOver := src.longRate()
		if m.LongContext != nil {
			long = &rate{m.LongContext.InputPerMTok, m.LongContext.OutputPerMTok}
			compare(id, "long-prompt threshold", float64(m.LongContext.OverTokens), srcOver)
		}
		if !near(long, srcLong) {
			out = append(out, fmt.Sprintf("`%s`: long-prompt rate: catalog %s, models.dev %s", id, long, srcLong))
		}
	}

	for provider := range tracked {
		for id, m := range providers[provider].Models {
			_, err := time.Parse("2006-01-02", m.ReleaseDate)
			if err != nil || m.ReleaseDate < newSince || !m.ToolCall || known.Known(id) || isLeftOut(id) || !printableID.MatchString(id) {
				continue
			}
			out = append(out, fmt.Sprintf("`%s` (%s, %s): %s", id, provider, m.ReleaseDate, &m.Cost.rate))
		}
	}
	slices.Sort(out)
	return out, nil
}

func run(sourcePath string) error {
	data, err := os.ReadFile(catalogPath)
	if err != nil {
		return err
	}
	f, err := modelcatalog.Parse(data)
	if err != nil {
		return err
	}
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	lines, err := drift(f, source)
	if err != nil || len(lines) == 0 {
		return err
	}
	fmt.Printf("`%s` (updated %s) differs from [models.dev](https://models.dev). Prices are USD per million tokens, input/output. Lines with a provider and a date are models the catalog does not have.\n\n", catalogPath, f.Updated)
	fmt.Printf("- [ ] %s\n", strings.Join(lines, "\n- [ ] "))
	fmt.Print("\nCheck each line against the provider's own page before changing the catalog: models.dev is community-maintained. List a model the catalog should not carry in `leftOut` in `scripts/catalog-drift/main.go`.\n")
	return nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: catalog-drift <models.dev api.json>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "catalog-drift:", err)
		os.Exit(1)
	}
}
