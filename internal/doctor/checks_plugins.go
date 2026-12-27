package doctor

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// checkClaudePlugins warns about plugins the project enables that this user has
// not installed, which Claude Code does not load. Returns nil when the project
// enables none.
func (d *Doctor) checkClaudePlugins() []CheckResult {
	const name = "claude.plugins"
	enabled := map[string]bool{}
	for _, file := range []string{"settings.json", "settings.local.json"} {
		doc, err := fileutil.ReadJSONTarget(d.projectDir, filepath.Join(d.projectDir, ".claude", file))
		if err != nil && doc == nil {
			return []CheckResult{warn(catAgents, name, fmt.Sprintf("read .claude/%s: %v", file, err), "", "")}
		}
		plugins, _ := doc["enabledPlugins"].(map[string]any)
		for id, on := range plugins {
			enabled[id] = on != false
		}
	}
	maps.DeleteFunc(enabled, func(_ string, on bool) bool { return !on })
	if len(enabled) == 0 {
		return nil
	}

	out, err := d.runner.Output("claude", "plugin", "list", "--json")
	var installed []struct {
		ID string `json:"id"`
	}
	if err == nil {
		err = json.Unmarshal(out, &installed)
	}
	if err != nil {
		return []CheckResult{skip(catAgents, name, "could not list installed Claude Code plugins")}
	}
	for _, p := range installed {
		delete(enabled, p.ID)
		plugin, _, _ := strings.Cut(p.ID, "@")
		delete(enabled, plugin)
	}
	if len(enabled) == 0 {
		return []CheckResult{pass(catAgents, name, "every plugin the project enables is installed", "")}
	}

	var missing, commands []string
	for _, id := range slices.Sorted(maps.Keys(enabled)) {
		missing = append(missing, fmt.Sprintf("%q", id))
		if domain.ValidClaudePluginID(id) {
			commands = append(commands, "claude plugin install "+id+" --scope project")
		}
	}
	return []CheckResult{warn(catAgents, name,
		fmt.Sprintf("%d plugin(s) enabled in .claude are not installed: %s", len(missing), strings.Join(missing, ", ")),
		"", strings.Join(commands, " && "))}
}
