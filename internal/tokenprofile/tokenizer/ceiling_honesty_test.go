package tokenizer

import (
	"errors"
	"strings"
	"testing"
)

type failingLoader struct{}

func (failingLoader) LoadTiktokenBpe(string) (map[string]int, error) {
	return nil, errors.New("offline: no tokenizer data")
}

// byteLoader serves a byte-level vocabulary so real tiktoken counting works
// without network or cache.
type byteLoader struct{}

func (byteLoader) LoadTiktokenBpe(string) (map[string]int, error) {
	m := make(map[string]int, 256)
	for b := 0; b < 256; b++ {
		m[string([]byte{byte(b)})] = b
	}
	return m, nil
}

var sampleText = strings.Repeat("a persona sentence with several words. ", 20)

func TestCeilingCheck_DataUnavailable_NeverPasses_C_1(t *testing.T) {
	enc := NewEncodings(failingLoader{})
	const generous = 1 << 30 // any heuristic count would pass this
	for _, model := range []string{"claude-sonnet-4-6", "gpt-4o"} {
		res, err := enc.CheckCeiling(model, sampleText, generous)
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("CheckCeiling(%s) with no tokenizer data: err = %v (result %+v), want ErrUnavailable", model, err, res)
		}
	}
}

func TestMeasure_FallbackIsLabelledHeuristic_AC_6(t *testing.T) {
	res := NewEncodings(failingLoader{}).Measure("claude-sonnet-4-6", sampleText)
	if res.Kind != KindHeuristic {
		t.Errorf("Measure on fallback data: Kind = %q, want %q", res.Kind, KindHeuristic)
	}
	if res.Tokens <= 0 {
		t.Errorf("Measure on fallback data: Tokens = %d, want a positive estimate", res.Tokens)
	}
}

func TestMeasure_ProxyEncodingIsLabelledProxy_AC_6(t *testing.T) {
	enc := NewEncodings(byteLoader{})
	res := enc.Measure("claude-sonnet-4-6", sampleText)
	if res.Kind != KindProxy {
		t.Errorf("claude counted through o200k_base: Kind = %q, want %q", res.Kind, KindProxy)
	}
	exact := enc.Measure("gpt-4o", sampleText)
	if exact.Kind != KindExact {
		t.Errorf("gpt-4o native encoding: Kind = %q, want %q", exact.Kind, KindExact)
	}
	unknown := enc.Measure("some-unknown-model-xyz", sampleText)
	if unknown.Kind != KindHeuristic {
		t.Errorf("model with no encoding: Kind = %q, want %q", unknown.Kind, KindHeuristic)
	}
}

func TestCeilingCheck_ProxyDataStillEnforcesCeiling_C_1(t *testing.T) {
	enc := NewEncodings(byteLoader{})
	res, err := enc.CheckCeiling("claude-sonnet-4-6", sampleText, 1<<30)
	if err != nil {
		t.Fatalf("available proxy data under a generous ceiling: err = %v", err)
	}
	if res.Kind != KindProxy {
		t.Errorf("Kind = %q, want %q", res.Kind, KindProxy)
	}
	_, err = enc.CheckCeiling("claude-sonnet-4-6", sampleText, 1)
	if !errors.Is(err, ErrOverCeiling) {
		t.Errorf("over-ceiling text: err = %v, want ErrOverCeiling", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Error("over-ceiling must not be reported as unavailable")
	}
}

// Preservation control: ordinary counting keeps degrading gracefully.
func TestCounter_FallsBackGracefullyWithoutData_Preservation(t *testing.T) {
	c := NewEncodings(failingLoader{}).ForModel("claude-sonnet-4-6")
	if got := c.Count(sampleText); got <= 0 {
		t.Errorf("Count without tokenizer data = %d, want a positive heuristic estimate", got)
	}
	if !c.Approximate() {
		t.Error("Approximate() = false on fallback data, want true")
	}
}

func TestCeilingCheck_UnavailableAfterAnotherSourceLoaded_C_1(t *testing.T) {
	const generous = 1 << 30
	if _, err := NewEncodings(byteLoader{}).CheckCeiling("claude-sonnet-4-6", sampleText, generous); err != nil {
		t.Fatalf("source with data: err = %v, want nil", err)
	}
	res, err := NewEncodings(failingLoader{}).CheckCeiling("claude-sonnet-4-6", sampleText, generous)
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("source with no data after another source loaded o200k_base: err = %v (result %+v), want ErrUnavailable", err, res)
	}
}
