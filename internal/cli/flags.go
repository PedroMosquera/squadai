package cli

import (
	"slices"
	"strings"
)

// joinFlagValues returns args with a value that follows one of flags after a
// space joined to it, as in --agent=codex. It drops empty arguments, which an
// unset variable leaves in a script.
func joinFlagValues(args []string, flags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if slices.Contains(flags, arg) && i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
			i++
			arg += "=" + args[i]
		}
		if arg != "" {
			out = append(out, arg)
		}
	}
	return out
}
