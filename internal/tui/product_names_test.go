package tui

import (
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestAgentDisplayName_ProductNames_AC_4(t *testing.T) {
	for id, want := range map[domain.AgentID]string{
		domain.AgentCursor:   "Grok Build (Cursor)",
		domain.AgentWindsurf: "Devin Desktop (Windsurf)",
	} {
		if got := agentDisplayName(id); got != want {
			t.Errorf("agentDisplayName(%s) = %q, want %q", id, got, want)
		}
	}
}
