package tokenizer

import (
	"strings"

	"github.com/pkoukk/tiktoken-go"
)

// Copied from tiktoken-go v0.1.8 encoding.go, whose constructors are unexported
// and read its process-wide loader. Re-copy when that dependency is bumped.
type encodingSpec struct {
	source string
	enc    tiktoken.Encoding // MergeableRanks is filled from source at load time
}

const encodingsURL = "https://openaipublic.blob.core.windows.net/encodings/"

const p50kPattern = `'s|'t|'re|'ve|'m|'ll|'d| ?\p{L}+| ?\p{N}+| ?[^\s\p{L}\p{N}]+|\s+(?!\S)|\s+`

var encodingSpecs = map[string]encodingSpec{
	tiktoken.MODEL_O200K_BASE: {
		source: encodingsURL + "o200k_base.tiktoken",
		enc: tiktoken.Encoding{
			Name: tiktoken.MODEL_O200K_BASE,
			PatStr: strings.Join([]string{
				`[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]*[\p{Ll}\p{Lm}\p{Lo}\p{M}]+(?i:'s|'t|'re|'ve|'m|'ll|'d)?`,
				`[^\r\n\p{L}\p{N}]?[\p{Lu}\p{Lt}\p{Lm}\p{Lo}\p{M}]+[\p{Ll}\p{Lm}\p{Lo}\p{M}]*(?i:'s|'t|'re|'ve|'m|'ll|'d)?`,
				`\p{N}{1,3}`,
				` ?[^\s\p{L}\p{N}]+[\r\n/]*`,
				`\s*[\r\n]+`,
				`\s+(?!\S)`,
				`\s+`,
			}, "|"),
			SpecialTokens: map[string]int{tiktoken.ENDOFTEXT: 199999, tiktoken.ENDOFPROMPT: 200018},
		},
	},
	tiktoken.MODEL_CL100K_BASE: {
		source: encodingsURL + "cl100k_base.tiktoken",
		enc: tiktoken.Encoding{
			Name:   tiktoken.MODEL_CL100K_BASE,
			PatStr: `(?i:'s|'t|'re|'ve|'m|'ll|'d)|[^\r\n\p{L}\p{N}]?\p{L}+|\p{N}{1,3}| ?[^\s\p{L}\p{N}]+[\r\n]*|\s*[\r\n]+|\s+(?!\S)|\s+`,
			SpecialTokens: map[string]int{
				tiktoken.ENDOFTEXT:   100257,
				tiktoken.FIM_PREFIX:  100258,
				tiktoken.FIM_MIDDLE:  100259,
				tiktoken.FIM_SUFFIX:  100260,
				tiktoken.ENDOFPROMPT: 100276,
			},
		},
	},
	tiktoken.MODEL_P50K_EDIT: {
		source: encodingsURL + "p50k_base.tiktoken",
		enc: tiktoken.Encoding{
			Name:   tiktoken.MODEL_P50K_EDIT,
			PatStr: p50kPattern,
			SpecialTokens: map[string]int{
				tiktoken.ENDOFTEXT:  50256,
				tiktoken.FIM_PREFIX: 50281,
				tiktoken.FIM_MIDDLE: 50282,
				tiktoken.FIM_SUFFIX: 50283,
			},
		},
	},
	tiktoken.MODEL_P50K_BASE: {
		source: encodingsURL + "p50k_base.tiktoken",
		enc: tiktoken.Encoding{
			Name:           tiktoken.MODEL_P50K_BASE,
			PatStr:         p50kPattern,
			SpecialTokens:  map[string]int{tiktoken.ENDOFTEXT: 50256},
			ExplicitNVocab: 50281,
		},
	},
	tiktoken.MODEL_R50K_BASE: {
		source: encodingsURL + "r50k_base.tiktoken",
		enc: tiktoken.Encoding{
			Name:           tiktoken.MODEL_R50K_BASE,
			PatStr:         p50kPattern,
			SpecialTokens:  map[string]int{tiktoken.ENDOFTEXT: 50256},
			ExplicitNVocab: 50257,
		},
	},
}
