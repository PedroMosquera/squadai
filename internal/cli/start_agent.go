package cli

import (
	"path/filepath"

	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// ClaudeStartAgent returns the role that Claude Code starts with in projectDir,
// or "" when its settings name none or cannot be read.
func ClaudeStartAgent(projectDir string) string {
	doc, err := fileutil.ReadJSONTarget(projectDir, filepath.Join(projectDir, ".claude", "settings.json"))
	if err != nil && !managed.Unwritable(err) {
		return ""
	}
	name, _ := doc["agent"].(string)
	return name
}
