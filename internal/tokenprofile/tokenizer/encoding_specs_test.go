package tokenizer

import (
	"slices"
	"testing"

	"github.com/pkoukk/tiktoken-go"

	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

func TestEncodingSpecs_CoverEveryResolvableEncoding(t *testing.T) {
	names := map[string]string{}
	for model, name := range tiktoken.MODEL_TO_ENCODING {
		names[name] = "tiktoken model " + model
	}
	for prefix, name := range tiktoken.MODEL_PREFIX_TO_ENCODING {
		names[name] = "tiktoken prefix " + prefix
	}
	cat := modelcatalog.Default()
	for _, id := range cat.ModelIDs() {
		if name := cat.Encoding(id); name != "" {
			names[name] = "catalog model " + id
		}
	}
	// tiktoken-go maps model gpt2 to encoding gpt2 but has no constructor for it.
	delete(names, "gpt2")
	for name, from := range names {
		if _, ok := encodingSpecs[name]; !ok {
			t.Errorf("encoding %q (named by %s) has no spec, so it can never load", name, from)
		}
	}
}

// Golden ids come from tiktoken-go v0.1.8's own GetEncoding over the pinned
// file, run in a separate process: they pin the copied pattern to upstream.
func TestEncodings_O200kMatchesTiktokenGo(t *testing.T) {
	enc, err := NewEncodings(PinnedLoader("testdata")).encoder(tiktoken.MODEL_O200K_BASE)
	if err != nil {
		t.Fatalf("pinned o200k_base: %v", err)
	}
	golden := []struct {
		text string
		ids  []int
	}{
		{"hello world", []int{24912, 2375}},
		{"You're the VERIFIER; don't edit files.\n\n  func main() { x := map[string]int{\"a\": 1} }\r\n",
			[]int{63842, 290, 43924, 56338, 26, 4128, 9204, 6291, 364, 220, 4660, 2758, 416, 354, 1215, 3405, 4014, 29228, 153273, 10848, 64, 1243, 220, 16, 92, 3014}},
		{"Prices: 12345.67 USD, 3 items // path/to/file.go\t\tdone",
			[]int{54509, 25, 220, 7633, 2548, 13, 5462, 20475, 11, 220, 18, 4732, 602, 3104, 72231, 51766, 32812, 197, 97230}},
		{"日本語のテキスト and émigré naïve café",
			[]int{9048, 40909, 3385, 16056, 18368, 38236, 326, 128223, 5213, 377, 153475, 737, 30469}},
	}
	for _, g := range golden {
		if got := enc.EncodeOrdinary(g.text); !slices.Equal(got, g.ids) {
			t.Errorf("EncodeOrdinary(%q) = %v, want %v", g.text, got, g.ids)
		}
	}
}
