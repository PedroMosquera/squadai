package agents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/windsurf"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/marker"
)

func applyTo(t *testing.T, adapter domain.Adapter, cfg *domain.MergedConfig, project string) {
	t.Helper()
	inst := New(nil, cfg, project)
	actions, err := inst.Plan(adapter, t.TempDir(), project)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range actions {
		if err := inst.Apply(a); err != nil {
			t.Fatal(err)
		}
	}
}

// /squadai-init fills the refinement section of these files by hand.
func TestApply_KeepsTheRefinementOfEveryFile(t *testing.T) {
	project := t.TempDir()
	files := map[string]domain.Adapter{
		filepath.Join(project, ".claude", "agents", "orchestrator.md"): claude.New(),
		windsurf.New().ProjectRulesFile(project):                       windsurf.New(),
	}
	for path, adapter := range files {
		cfg := tddTeamConfig()
		applyTo(t, adapter, cfg, project)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !marker.HasSection(string(raw), RefinementSectionID) {
			t.Fatalf("%s has no section for /squadai-init to fill", path)
		}
		refined := marker.InjectSection(string(raw), RefinementSectionID, "notes about this project")
		if err := os.WriteFile(path, []byte(refined), 0o644); err != nil {
			t.Fatal(err)
		}

		cfg.Methodology = domain.MethodologySDD
		applyTo(t, adapter, cfg, project)
		again, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) == refined {
			t.Fatalf("%s did not change, so this proves nothing", path)
		}
		if !strings.Contains(string(again), "notes about this project") {
			t.Errorf("%s lost its notes:\n%s", path, again)
		}
	}
}
