package pricing

import (
	"math"
	"testing"
)

func TestRequestCost_LongContextRate_C_2(t *testing.T) {
	cases := []struct {
		name  string
		model string
		req   Request
		want  float64
	}{
		{"at the threshold", "claude-haiku-5-5", Request{Input: 100000, Output: 1000}, 0.0105},
		{"over it, whole request", "claude-haiku-5-5", Request{Input: 100001, Output: 1000}, (100001*0.50 + 1000*2.50) / 1e6},
		{"cache reads count toward the prompt", "claude-haiku-5-5", Request{Input: 1000, CacheRead: 100000}, (1000*0.50 + 100000*0.05) / 1e6},
		{"cache writes count toward the prompt", "claude-haiku-5-5", Request{Input: 1000, CacheWrite: 100000}, (1000*0.50 + 100000*0.625) / 1e6},
		{"output does not", "claude-haiku-5-5", Request{Input: 1000, Output: 200000}, (1000*0.10 + 200000*0.50) / 1e6},
		{"gpt-4o cached input is half price", "gpt-4o", Request{CacheRead: 1000000}, 1.25},
		{"gpt-4.1 cached input is a quarter", "gpt-4.1", Request{CacheRead: 1000000}, 0.50},
		{"gpt-4.1-mini cached input is a quarter", "gpt-4.1-mini", Request{CacheRead: 1000000}, 0.10},
		{"qwen4-max cached input", "qwen4-max", Request{CacheRead: 1000000}, 0.075},
		{"openai threshold", "gpt-6.3-astra", Request{Input: 72000, CacheRead: 200001, Output: 1000}, (72000*16 + 200001*0.80 + 1000*60) / 1e6},
		{"no long rate", "claude-opus-5-6", Request{Input: 900000}, 3.6},
	}
	for _, tc := range cases {
		got, ok := RequestCost(tc.model, tc.req)
		if !ok || math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: RequestCost = %v ok=%v, want %v", tc.name, got, ok, tc.want)
		}
	}
	if _, ok := RequestCost("claude-opus-5-99", Request{Input: 1}); ok {
		t.Error("RequestCost priced an unknown model")
	}
}

func TestRequestCost_HourCacheWrites_C_5(t *testing.T) {
	got, _ := RequestCost("claude-opus-5-6", Request{CacheWrite: 1000000, CacheWrite1h: 400000})
	if want := 0.6*4*1.25 + 0.4*4*2; math.Abs(got-want) > 1e-9 {
		t.Errorf("cost = %v, want %v (600K five-minute writes, 400K one-hour writes)", got, want)
	}
}
