package claude

import (
	"strings"
	"testing"
)

func TestTranslateFrontmatter_EffortLevels_AC_2(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"low", "low"},
		{"medium", "medium"},
		{"high", "high"},
		{"xhigh", "xhigh"},
		{"max", "max"},
		{"normal", "medium"},
	} {
		t.Run(tc.in, func(t *testing.T) {
			out, err := TranslateFrontmatter("---\ndescription: d\neffort: "+tc.in+"\n---\n", "tester", "project")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "\neffort: "+tc.want+"\n") {
				t.Errorf("effort %q rendered as:\n%s\nwant effort: %s", tc.in, out, tc.want)
			}
		})
	}
}
