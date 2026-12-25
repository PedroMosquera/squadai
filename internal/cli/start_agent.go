package cli

import (
	"path/filepath"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// ClaudeStartAgent returns the role that Claude Code starts with in projectDir,
// or "" when its settings name none or cannot be read.
func ClaudeStartAgent(projectDir string) string {
	doc, err := fileutil.ReadJSONFile(filepath.Join(projectDir, ".claude", "settings.json"))
	if err != nil {
		return ""
	}
	name, _ := doc["agent"].(string)
	return name
}
