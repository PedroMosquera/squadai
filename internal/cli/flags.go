package cli

import (
	"slices"
	"strings"
)

// withoutEmpty drops the empty arguments that an unset variable leaves in a
// script. A command that deletes must refuse them: the variable may have held
// the flag that limits it.
func withoutEmpty(args []string) []string {
	return slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "" })
}

// joinFlagValues returns args with a value that follows one of flags after a
// space joined to it, as in --agent=codex.
func joinFlagValues(args []string, flags ...string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if slices.Contains(flags, arg) && i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
			i++
			arg += "=" + args[i]
		}
		out = append(out, arg)
	}
	return out
}
