package planner

import (
	"testing"

	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/brand"
	"github.com/PedroMosquera/squadai/internal/components/copilot"
	"github.com/PedroMosquera/squadai/internal/components/efficiency"
	"github.com/PedroMosquera/squadai/internal/components/legacyinstructions"
	"github.com/PedroMosquera/squadai/internal/components/memory"
	"github.com/PedroMosquera/squadai/internal/components/rules"
	"github.com/PedroMosquera/squadai/internal/marker"
)

func TestSections_MarkerKnowsEveryIDThatIsWritten(t *testing.T) {
	for _, id := range []string{
		agents.RefinementSectionID, agents.TeamSectionID, agents.MemorySectionID, brand.SectionID, copilot.SectionID,
		efficiency.SectionID, legacyinstructions.ImportSectionID, memory.SectionID, rules.SectionID,
		brand.SectionIDForAgentID("codex"), memory.SectionIDForAgentID("codex"), efficiency.SectionIDForAgentID("codex"),
	} {
		if !marker.Known(id) {
			t.Errorf("remove would leave sections %q behind", id)
		}
	}
	if marker.Known("mine") {
		t.Error("an ID that SquadAI never writes is the user's")
	}
}
