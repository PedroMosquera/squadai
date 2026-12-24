package agents

import (
	"regexp"
	"testing"
)

func TestPromptHint_NamesNoModelVersion_AC_4(t *testing.T) {
	version := regexp.MustCompile(`(?i)(claude|gpt|gemini|sonnet|opus|haiku|fable)`)
	for _, tier := range []string{"performance", "balanced", "starter"} {
		hint := promptHintForTier(tier)
		if hint == "" {
			t.Errorf("%s: empty hint", tier)
		}
		if m := version.FindString(hint); m != "" {
			t.Errorf("%s: hint names %q, which goes stale in committed files: %s", tier, m, hint)
		}
	}
}
