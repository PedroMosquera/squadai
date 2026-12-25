package main

import (
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

func catalog(t *testing.T) *modelcatalog.File {
	t.Helper()
	f, err := modelcatalog.Parse([]byte(`{"schema_version":1,"updated":"2026-12-24","models":{
		"m-1":{"provider":"openai","input_per_mtok":2,"output_per_mtok":10,"cache_read_multiplier":0.05,"context_window":1000000,"long_context":{"over_tokens":272000,"input_per_mtok":4,"output_per_mtok":15}},
		"m-2":{"provider":"openai","input_per_mtok":1,"output_per_mtok":5},
		"m-old":{"provider":"openai","input_per_mtok":9,"output_per_mtok":9,"retires":"2026-01-01"},
		"m-legacy":{"provider":"openai","input_per_mtok":2,"output_per_mtok":8,"retires":"2027-01-14"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

const m1 = `"m-1":{"tool_call":true,"limit":{"context":1000000},"cost":{"input":2,"output":10,"cache_read":0.1,"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":272000}}]}}`
const m2 = `"m-2":{"tool_call":true,"cost":{"input":1,"output":5}}`

func TestDrift_AC_6(t *testing.T) {
	cases := []struct{ name, models, want string }{
		{"in step", m1 + "," + m2, ""},
		{"rounding is not drift", m1 + `,"m-2":{"cost":{"input":1.05,"output":5}}`, ""},
		{"price", m1 + `,"m-2":{"cost":{"input":0.5,"output":5}}`, "`m-2`: catalog 1/5, models.dev 0.5/5"},
		{"long rate changed", `"m-1":{"cost":{"input":2,"output":10,"tiers":[{"input":6,"output":15,"tier":{"type":"context","size":272000}}]}},` + m2, "`m-1`: long-prompt rate: catalog 4/15, models.dev 6/15"},
		{"long rate gone", `"m-1":{"cost":{"input":2,"output":10}},` + m2, "`m-1`: long-prompt rate: catalog 4/15, models.dev none"},
		{"long rate added", m1 + `,"m-2":{"cost":{"input":1,"output":5,"tiers":[{"input":2,"output":8,"tier":{"type":"context","size":200000}}]}}`, "`m-2`: long-prompt rate: catalog none, models.dev 2/8"},
		{"cache rate", `"m-1":{"cost":{"input":2,"output":10,"cache_read":0.2,"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":272000}}]}},` + m2, "`m-1`: cache read rate: catalog 0.1, models.dev 0.2"},
		{"default cache rate", m1 + `,"m-2":{"cost":{"input":1,"output":5,"cache_read":0.05}}`, "`m-2`: cache read rate: catalog 0.1, models.dev 0.05"},
		{"threshold", `"m-1":{"cost":{"input":2,"output":10,"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":128000}}]}},` + m2, "`m-1`: long-prompt threshold: catalog 272000, models.dev 128000"},
		{"context window", `"m-1":{"limit":{"context":2000000},"cost":{"input":2,"output":10,"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":272000}}]}},` + m2, "`m-1`: context window: catalog 1000000, models.dev 2000000"},
		{"deprecated", m1 + `,"m-2":{"status":"deprecated","cost":{"input":1,"output":5}}`, "`m-2`: deprecated on models.dev, no retirement date in the catalog"},
		{"gone", m1, "`m-2`: not listed on models.dev"},
		{"new", m1 + "," + m2 + `,"m-3":{"tool_call":true,"release_date":"2026-12-28","cost":{"input":3,"output":15}}`, "`m-3` (openai, 2026-12-28): 3/15"},
		{"released just before the last refresh", m1 + "," + m2 + `,"m-3":{"tool_call":true,"release_date":"2026-12-11","cost":{"input":3,"output":15}}`, "`m-3` (openai, 2026-12-11): 3/15"},
		{"reviewed in an earlier refresh", m1 + "," + m2 + `,"m-3":{"tool_call":true,"release_date":"2026-12-01","cost":{"input":3,"output":15}}`, ""},
		{"left out on purpose", m1 + "," + m2 + `,"gpt-9-healthcare":{"tool_call":true,"release_date":"2026-12-28"}`, ""},
		{"text that is not a model ID", m1 + "," + m2 + ",\"m-3` @all\":{\"tool_call\":true,\"release_date\":\"2026-12-28\"}", ""},
		{"retiring model still has a price", m1 + "," + m2 + `,"m-legacy":{"status":"deprecated","cost":{"input":2,"output":8,"cache_read":0.5}}`, "`m-legacy`: cache read rate: catalog 0.2, models.dev 0.5"},
		{"no tool calls, so no use to a coding agent", m1 + "," + m2 + `,"m-3":{"release_date":"2026-12-28"}`, ""},
		{"snapshot of a known model", m1 + "," + m2 + `,"m-2-20261228":{"tool_call":true,"release_date":"2026-12-28"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := drift(catalog(t), []byte(`{"openai":{"models":{`+tc.models+`}},"other":{"models":{"x":{"tool_call":true,"release_date":"2026-12-28"}}}}`))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, "\n") != tc.want {
				t.Errorf("drift = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDrift_RejectsUnusableSource_AC_6(t *testing.T) {
	for _, body := range []string{`<html>`, `{}`, `{"openai":{"models":{}}}`} {
		if got, err := drift(catalog(t), []byte(body)); err == nil {
			t.Errorf("drift(%s) = %v, want an error: an empty source must not read as every model gone", body, got)
		}
	}
}
