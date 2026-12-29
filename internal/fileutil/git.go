package fileutil

import (
	"os"
	"os/exec"
	"slices"
	"strings"
)

// GitOutput returns what git prints for the repository that holds dir, also when a hook of
// another repository started SquadAI.
func GitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "GIT_DIR" || name == "GIT_WORK_TREE" || name == "GIT_COMMON_DIR"
	})
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}
