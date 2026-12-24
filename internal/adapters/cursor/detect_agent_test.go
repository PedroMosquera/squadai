package cursor

import (
	"context"
	"fmt"
	"os"
	"testing"
)

func TestDetect_CursorBinaries_AC_4(t *testing.T) {
	for _, tc := range []struct {
		bin  string
		want bool
	}{
		{"cursor", true},
		{"cursor-agent", true},
		// The grok terminal UI keeps its own subagents under .grok/, so it
		// alone must not select an adapter that writes .cursor/agents.
		{"grok", false},
	} {
		t.Run(tc.bin, func(t *testing.T) {
			look := func(name string) (string, error) {
				if name == tc.bin {
					return "/usr/local/bin/" + name, nil
				}
				return "", fmt.Errorf("not found")
			}
			installed, _, err := NewWithDeps(look, os.Stat).Detect(context.Background(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if installed != tc.want {
				t.Errorf("installed = %v with %s on PATH, want %v", installed, tc.bin, tc.want)
			}
		})
	}
}
