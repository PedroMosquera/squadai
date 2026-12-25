package modelcatalog

import (
	"encoding/json"
	"os"
	"testing"
)

func embeddedCatalog(t *testing.T) *Catalog {
	t.Helper()
	return FromFile(loadEmbedded(), SourceEmbedded)
}

func TestResolve_UnreleasedModelIsUnknown_C_1(t *testing.T) {
	cat := embeddedCatalog(t)
	for _, id := range []string{
		"claude-opus-5-99", "claude-sonnet-5-55", "claude-fable-5-9", "claude-opus-4-99",
		"gpt-6-sol-mini", "gpt-5.2-codex", "gemini-3.8-flash-lite", "anthropic/claude-opus-5-99",
	} {
		if row, _, ok := cat.Resolve(id); ok {
			t.Errorf("Resolve(%q) = %q, want unknown", id, row)
		}
		if p, ok := cat.Pricing(id); ok {
			t.Errorf("Pricing(%q) = %+v, want none", id, p)
		}
	}
}

func TestResolve_SnapshotSuffixes_C_1(t *testing.T) {
	cat := embeddedCatalog(t)
	cases := map[string]string{
		"claude-opus-5-5-20260922":         "claude-opus-5-5",
		"claude-opus-5-5@20260922":         "claude-opus-5-5",
		"claude-opus-5-5[1m]":              "claude-opus-5-5",
		"anthropic/claude-opus-5-5[1m]":    "claude-opus-5-5",
		"claude-opus-5-5-latest":           "claude-opus-5-5",
		"gpt-5.2-2025-12-11":               "gpt-5.2",
		"gemini-3.8-flash-preview":         "gemini-3.8-flash",
		"gemini-3.8-flash-preview-09-2026": "gemini-3.8-flash",
		"claude-haiku-4-5-20251001":        "claude-haiku-4-5",
		"openrouter/openai/gpt-6-luna":     "gpt-6-luna",
	}
	for id, want := range cases {
		if got, _, ok := cat.Resolve(id); !ok || got != want {
			t.Errorf("Resolve(%q) = %q ok=%v, want %q", id, got, ok, want)
		}
	}
}

func TestEmbedded_CurrentModels_AC_1(t *testing.T) {
	cat := embeddedCatalog(t)
	cases := []struct {
		id                 string
		in, out, cacheRead float64
		context            int
		longOver           int
		longIn, longOut    float64
	}{
		{"claude-fable-5-2", 8, 40, 0.20, 1000000, 0, 0, 0},
		{"claude-opus-5-6", 4, 20, 0.20, 1000000, 0, 0, 0},
		{"claude-sonnet-5-6", 2, 10, 0.10, 1000000, 0, 0, 0},
		{"claude-haiku-5-5", 0.10, 0.50, 0.01, 1000000, 100000, 0.50, 2.50},
		{"gpt-6.3-astra", 8, 40, 0.40, 1050000, 272000, 16, 60},
		{"gpt-6.2-astra", 8, 40, 0.40, 1050000, 272000, 16, 60},
		{"gpt-6.2-sol", 2, 10, 0.10, 1050000, 272000, 4, 15},
		{"gpt-6.1-terra", 1, 5, 0.05, 1050000, 272000, 2, 7.50},
		{"gpt-6.1-sol", 2, 10, 0.10, 1050000, 272000, 4, 15},
		{"gpt-6-sol", 2, 10, 0.20, 1050000, 272000, 4, 15},
		{"gpt-6-luna", 0.10, 0.50, 0.01, 1050000, 272000, 0.20, 0.75},
		{"gpt-6-astra", 10, 50, 1, 1050000, 272000, 20, 75},
		{"gemini-4-carbon", 4, 20, 0.20, 1048576, 0, 0, 0},
		{"gemini-4-neon", 3, 15, 0.15, 1048576, 0, 0, 0},
		{"gemini-4-hydrogen", 1.50, 7.50, 0.075, 1048576, 0, 0, 0},
		{"gemini-helium", 1.50, 7.50, 0.075, 1048576, 0, 0, 0},
		{"gemini-3.8-flash", 1.50, 7.50, 0.15, 1048576, 0, 0, 0},
		{"gemini-3.1-pro-preview", 2, 12, 0.20, 1048576, 200000, 4, 18},
		{"grok-4.7", 2, 6, 0.50, 500000, 199999, 4, 12},
		{"kimi-k3.1-pro", 2, 10, 0.20, 1048576, 0, 0, 0},
		{"glm-5.4", 1.40, 4.40, 0.26, 1000000, 0, 0, 0},
		{"deepseek-v4-pro", 0.66, 1.98, 0.022, 1048576, 0, 0, 0},
		{"deepseek-flash", 0.15, 0.60, 0.003, 1048576, 0, 0, 0},
		{"mistral-large-4", 0.70, 2.10, 0.07, 1048576, 0, 0, 0},
		{"mistral-5-flash", 0.21, 0.60, 0.025, 1048576, 0, 0, 0},
		{"MiniMax-M4", 0.80, 3.10, 0.05, 1000000, 0, 0, 0},
	}
	for _, tc := range cases {
		m, ok := cat.Model(tc.id)
		if !ok {
			t.Errorf("%s: no catalog row", tc.id)
			continue
		}
		p, _ := cat.Pricing(tc.id)
		read := p.InputPerMTok * p.CacheReadMultiplier
		if p.InputPerMTok != tc.in || p.OutputPerMTok != tc.out || !near(read, tc.cacheRead) || m.ContextWindow != tc.context {
			t.Errorf("%s: in=%v out=%v read=%v context=%d, want %v %v %v %d", tc.id,
				p.InputPerMTok, p.OutputPerMTok, read, m.ContextWindow, tc.in, tc.out, tc.cacheRead, tc.context)
		}
		var long LongContext
		if m.LongContext != nil {
			long = *m.LongContext
		}
		if long != (LongContext{OverTokens: tc.longOver, InputPerMTok: tc.longIn, OutputPerMTok: tc.longOut}) {
			t.Errorf("%s: long context %+v, want over %d at %v/%v", tc.id, long, tc.longOver, tc.longIn, tc.longOut)
		}
	}
	if p, _ := cat.Pricing("qwen4-max"); !near(p.InputPerMTok, 1.5) || !near(p.OutputPerMTok, 4.5) {
		t.Errorf("qwen4-max = %v/%v, want 1.5/4.5", p.InputPerMTok, p.OutputPerMTok)
	}
}

func near(a, b float64) bool { d := a - b; return d < 1e-4 && d > -1e-4 }

func TestEmbedded_TiersAreCurrent_AC_2(t *testing.T) {
	cat := embeddedCatalog(t)
	want := map[string][3]string{
		"claude-code":    {"claude-fable-5-2", "claude-sonnet-5-6", "claude-haiku-5-5"},
		"opencode":       {"anthropic/claude-fable-5-2", "anthropic/claude-sonnet-5-6", "anthropic/claude-haiku-5-5"},
		"pi":             {"anthropic/claude-fable-5-2", "anthropic/claude-sonnet-5-6", "anthropic/claude-haiku-5-5"},
		"cursor":         {"claude-fable-5-2", "claude-sonnet-5-6", "claude-haiku-5-5"},
		"windsurf":       {"claude-fable-5-2", "claude-sonnet-5-5", "claude-haiku-5-5"},
		"codex":          {"gpt-6.3-astra", "gpt-6.2-sol", "gpt-6-luna"},
		"vscode-copilot": {"gpt-6.3-astra", "claude-sonnet-5-6", "gpt-6-luna"},
	}
	for adapter, tiers := range want {
		for i, tier := range []string{"premium", "standard", "cheap"} {
			if got := cat.TierModel(adapter, tier); got != tiers[i] {
				t.Errorf("%s %s = %q, want %q", adapter, tier, got, tiers[i])
			}
		}
	}
	for _, adapter := range cat.AdapterIDs() {
		for _, tier := range []string{"premium", "standard", "cheap"} {
			m, ok := cat.Model(Normalize(cat.TierModel(adapter, tier)))
			if !ok || m.Retires != "" || m.Legacy {
				t.Errorf("%s %s points at a missing, retiring or legacy model: %+v", adapter, tier, m)
			}
		}
	}
}

func TestEmbedded_RetirementDates_AC_3(t *testing.T) {
	cat := embeddedCatalog(t)
	want := map[string]string{
		"claude-opus-4-5": "2027-01-22", "claude-sonnet-4-5": "2026-11-30", "claude-opus-4": "2026-06-15",
		"claude-sonnet-4": "2026-06-15", "claude-haiku-3-5": "2026-02-19",
		"gpt-5": "2026-12-11", "gpt-5-mini": "2026-12-11", "o4-mini": "2026-10-23", "gpt-4o": "2027-01-14",
		"gpt-4.1": "2027-01-14", "gpt-4.1-mini": "2027-01-14", "gpt-4-turbo": "2026-10-23", "gpt-3.5-turbo": "2026-10-23",
		"gemini-3-pro-preview": "2026-03-09",
	}
	for id, date := range want {
		if m, _ := cat.Model(id); m.Retires != date {
			t.Errorf("%s retires %q, want %q", id, m.Retires, date)
		}
	}
	if _, ok := cat.Model("o4"); ok {
		t.Error("o4 has a row, but OpenAI never released a model with that ID")
	}
}

func TestParse_RejectsBadNewFields_C_6(t *testing.T) {
	if v := loadEmbedded().SchemaVersion; v != 1 {
		t.Errorf("schema_version = %d; released binaries read this file through `models update` and accept only 1", v)
	}
	for name, doc := range map[string]string{
		"bad retires":        `{"schema_version":1,"models":{"m":{"provider":"x","retires":"soon"}}}`,
		"bad long threshold": `{"schema_version":1,"models":{"m":{"provider":"x","long_context":{"over_tokens":0,"input_per_mtok":1,"output_per_mtok":1}}}}`,
		"bad long price":     `{"schema_version":1,"models":{"m":{"provider":"x","long_context":{"over_tokens":9,"input_per_mtok":-1,"output_per_mtok":1}}}}`,
	} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: Parse accepted %s", name, doc)
		}
	}
}

func TestResolve_LongestRowWins_C_1(t *testing.T) {
	cat := embeddedCatalog(t)
	for range 200 {
		if id, _, _ := cat.Resolve("claude-sonnet-4-20250514[1m]"); id != "claude-sonnet-4-20250514" {
			t.Fatalf("Resolve = %q, want the dated row", id)
		}
	}
}

func TestResolve_ProviderAliases_C_1(t *testing.T) {
	cat := embeddedCatalog(t)
	for name, want := range map[string]string{
		"claude-opus-4-0":    "claude-opus-4",
		"claude-sonnet-4-0":  "claude-sonnet-4",
		"gpt-3.5-turbo-0125": "gpt-3.5-turbo",
	} {
		if id, _, _ := cat.Resolve(name); id != want {
			t.Errorf("Resolve(%s) = %q, want %q", name, id, want)
		}
	}
}

// releasedModel is Model as v0.10.0 shipped it. Do not update it: those
// binaries read the published catalog through `squadai models update`.
type releasedModel struct {
	Provider             string   `json:"provider"`
	Display              string   `json:"display,omitempty"`
	InputPerMTok         float64  `json:"input_per_mtok"`
	OutputPerMTok        float64  `json:"output_per_mtok"`
	CacheReadMultiplier  float64  `json:"cache_read_multiplier,omitempty"`
	CacheWriteMultiplier float64  `json:"cache_write_multiplier,omitempty"`
	ContextWindow        int      `json:"context_window,omitempty"`
	MaxOutput            int      `json:"max_output,omitempty"`
	Encoding             string   `json:"encoding,omitempty"`
	Aliases              []string `json:"aliases,omitempty"`
	Legacy               bool     `json:"legacy,omitempty"`
}

func TestEmbedded_ReleasedBinariesCanReadIt_C_6(t *testing.T) {
	data, err := os.ReadFile("../assets/models/models.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		SchemaVersion int                      `json:"schema_version"`
		Models        map[string]releasedModel `json:"models"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("a released binary cannot parse the catalog: %v", err)
	}
	if f.SchemaVersion != 1 {
		t.Errorf("schema_version = %d, want 1", f.SchemaVersion)
	}
	for id, m := range f.Models {
		if m.Provider == "" || m.InputPerMTok <= 0 || m.OutputPerMTok <= 0 {
			t.Errorf("%s: a released binary reads provider %q at %v/%v", id, m.Provider, m.InputPerMTok, m.OutputPerMTok)
		}
	}
}
