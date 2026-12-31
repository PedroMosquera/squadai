package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/tokenprofile"
)

// Entries arrive in an order that is neither ascending nor descending by
// tokens, so only a real sort by tokens can list them largest first.
func TestPrintTokenBudgetHuman_RanksFilesByTokensNotScanOrder(t *testing.T) {
	r := &tokenprofile.Report{ByCategory: map[string]tokenprofile.CategorySummary{}}
	r.Entries = []tokenprofile.Entry{
		{Path: "a/small.md", Category: "rules", Bytes: 60, Tokens: 15},
		{Path: "a/large.md", Category: "rules", Bytes: 240, Tokens: 60},
		{Path: "a/medium.md", Category: "rules", Bytes: 120, Tokens: 30},
	}
	r.ByCategory["rules"] = tokenprofile.CategorySummary{Files: 3, Bytes: 420, Tokens: 105}
	r.TotalBytes, r.TotalTokens = 420, 105

	var buf bytes.Buffer
	printTokenBudgetHuman(&buf, r)
	out := buf.String()
	i := strings.Index(out, "Top files by tokens")
	if i < 0 {
		t.Fatalf("no per-file section:\n%s", out)
	}
	section := out[i:]
	l, m, s := strings.Index(section, "large.md"), strings.Index(section, "medium.md"), strings.Index(section, "small.md")
	if l < 0 || m < 0 || s < 0 || !(l < m && m < s) {
		t.Errorf("want large, medium, small order, got offsets %d %d %d:\n%s", l, m, s, section)
	}
}
