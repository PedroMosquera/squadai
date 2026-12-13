package tokenizer

import "errors"

// TEMPORARY stub of the honest-count seam so the tests in
// ceiling_honesty_test.go compile and fail on their assertions. It mirrors
// today's behavior (heuristic data is counted and passed). The implementer
// deletes this file and adds the real symbols to tokenizer.go.

type Kind string

const (
	KindExact     Kind = "exact"
	KindProxy     Kind = "proxy"
	KindHeuristic Kind = "heuristic"
)

type Result struct {
	Tokens int
	Kind   Kind
}

var (
	ErrUnavailable = errors.New("tokenizer data unavailable")
	ErrOverCeiling = errors.New("over ceiling")
)

func Measure(model, text string) Result {
	c := ForModel(model)
	k := KindExact
	if c.Approximate() {
		k = KindProxy
	}
	return Result{Tokens: c.Count(text), Kind: k}
}

func CheckCeiling(model, text string, max int) (Result, error) {
	r := Measure(model, text)
	if r.Tokens > max {
		return r, ErrOverCeiling
	}
	return r, nil
}
