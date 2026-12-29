package doctor

import (
	"fmt"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// checkCodexConfig reports whether Codex can start with its own config file, or
// nothing for a tool that has none.
func (d *Doctor) checkCodexConfig(adapter domain.Adapter) []CheckResult {
	path := mcp.UserConfigPath(adapter, d.homeDir)
	if path == "" {
		return nil
	}
	found, err := codexconfig.Check(path, d.projectDir)
	switch {
	case !found:
		return nil
	case err != nil:
		return []CheckResult{fail(catAgents, "codex-config", fmt.Sprintf("Codex does not start with %s: %v", path, err), "",
			"Run 'squadai apply', which repairs what SquadAI wrote. If this stays, change the file yourself")}
	}
	return []CheckResult{pass(catAgents, "codex-config", "no problem found in "+path, "")}
}
