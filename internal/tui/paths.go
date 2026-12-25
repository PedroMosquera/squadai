package tui

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// pathOwners names the tool that reads each location SquadAI writes to, under a
// project or the home folder. The first match counts. Locations several tools
// read are left out.
var pathOwners = []struct {
	prefix string
	owner  domain.AgentID
}{
	{".claude/", domain.AgentClaudeCode},
	{"CLAUDE.md", domain.AgentClaudeCode},
	{".mcp.json", domain.AgentClaudeCode},
	{".opencode/", domain.AgentOpenCode},
	{".config/opencode/", domain.AgentOpenCode},
	{"opencode.json", domain.AgentOpenCode},
	{".codex/", domain.AgentCodex},
	{".cursor/", domain.AgentCursor},
	{".windsurf/", domain.AgentWindsurf},
	{".vscode/", domain.AgentVSCodeCopilot},
	{".github/copilot-instructions.md", ""}, // written for every setup
	{".github/", domain.AgentVSCodeCopilot},
	{".pi/", domain.AgentPi},
}

// ownerOf returns the tool that reads a displayed path, or "" when several do.
func ownerOf(shown string) domain.AgentID {
	shown = strings.TrimPrefix(shown, "~/")
	for _, o := range pathOwners {
		if shown == o.prefix || strings.HasSuffix(o.prefix, "/") && strings.HasPrefix(shown, o.prefix) {
			return o.owner
		}
	}
	return ""
}

func ownerName(id domain.AgentID) string {
	if id == "" {
		return "Shared files"
	}
	return agentDisplayName(id)
}

// showPath shortens a path to be relative to the project, or to ~.
func showPath(path, projectDir, homeDir string) string {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(path)
	}
	if rel, ok := within(path, projectDir); ok {
		return rel
	}
	if rel, ok := within(path, homeDir); ok {
		return "~/" + rel
	}
	return path
}

func within(path, dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// workingDir is the project the program runs in, or "" when it is unknown.
func workingDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

func projectName() string {
	dir := workingDir()
	if dir == "" {
		return ""
	}
	return visible(filepath.Base(dir))
}
