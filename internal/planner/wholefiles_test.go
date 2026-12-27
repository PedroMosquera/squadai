package planner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestKeepUserFiles_RefusesAWholeFileOutsideTheKnownFolders(t *testing.T) {
	project := t.TempDir()
	w := &wholeFiles{cfg: &domain.MergedConfig{}, projectDir: project}
	outside := filepath.Join(filepath.Dir(project), "victim.md")
	for _, overwrite := range []bool{false, true} {
		for _, path := range []string{outside, filepath.Join(project, "README.md")} {
			for _, a := range []domain.PlannedAction{
				{Component: domain.ComponentSkills}, {Component: domain.ComponentCommands}, {Component: domain.ComponentWorkflows},
				{Component: domain.ComponentAgents, Description: "create agent x"}, {Component: domain.ComponentAgents, Description: "team:native:x"},
				{Component: domain.ComponentPlugins, Description: "plugin:skill:x"},
			} {
				a.Action, a.TargetPath = domain.ActionUpdate, path
				if _, err := w.keepUserFiles([]domain.PlannedAction{a}, overwrite); err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("%s %q to %s: err = %v, want one that names the file", a.Component, a.Description, path, err)
				}
			}
		}
	}
	shared := domain.PlannedAction{Component: domain.ComponentAgents, Action: domain.ActionUpdate, Description: "team:solo:orchestrator", TargetPath: filepath.Join(project, "AGENTS.md")}
	if out, err := w.keepUserFiles([]domain.PlannedAction{shared}, false); err != nil || len(out) != 1 || out[0].Action != domain.ActionUpdate {
		t.Errorf("a section in AGENTS.md: %+v, %v", out, err)
	}
}

func TestAgreement_OneRoleOrADifferenceChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		roles [][]string
		want  string
	}{
		"no role":              {nil, "now"},
		"one role":             {[][]string{{"other"}}, "now"},
		"all agree":            {[][]string{{"other"}, {"other"}, {"other"}}, "other"},
		"one differs":          {[][]string{{"other"}, {"other"}, {"other"}, {"now"}}, "now"},
		"one shows no value":   {[][]string{{"other"}, {"other"}, nil}, "now"},
		"some fit two values":  {[][]string{{"a", "b"}, {"b"}, {"a", "b"}}, "b"},
		"all fit two values":   {[][]string{{"a", "b"}, {"a", "b"}}, "now"},
		"every role is empty":  {[][]string{{""}, {""}}, ""},
		"the last one differs": {[][]string{{"a", "b"}, {"b"}, {"a"}}, "now"},
	} {
		var a agreement
		for _, fits := range tc.roles {
			a.add(fits...)
		}
		if got := a.value("now"); got != tc.want {
			t.Errorf("%s: value %q, want %q", name, got, tc.want)
		}
	}
}
