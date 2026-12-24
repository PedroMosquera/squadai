package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/mcpserver"
)

func TestHelpText_ProductNames_AC_4(t *testing.T) {
	for name, run := range map[string]func(io.Writer) error{
		"apply": func(w io.Writer) error { return RunApply([]string{"--help"}, w) },
		"init":  func(w io.Writer) error { return RunInit([]string{"--help"}, w) },
		"mcp-server": func(w io.Writer) error {
			return mcpserver.RunMCPServer([]string{"--help"}, w, w, "test", nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run(&out); err != nil {
				t.Fatal(err)
			}
			for _, product := range []string{"Grok Build (Cursor)", "Devin Desktop (Windsurf)"} {
				if !strings.Contains(out.String(), product) {
					t.Errorf("help lacks %q:\n%s", product, out.String())
				}
			}
		})
	}
}
