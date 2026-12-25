package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
)

func TestApply_AnswersOfTheReviewAreFollowed(t *testing.T) {
	type object = map[string]any
	type list = []any
	claudePlugins := declaredMarketplacePlugin()
	claudePlugins["second"] = domain.PluginDef{Enabled: true, SupportedAgents: []string{"claude-code"}, InstallMethod: "claude_plugin", PluginID: "second@official"}
	packages := packagePlugins("npm:@example-org/pi-tools@1.2.3")
	packages["other"] = domain.PluginDef{Enabled: true, SupportedAgents: []string{"opencode"}, InstallMethod: "package", Package: "npm:other@1.0.0"}

	for name, tc := range map[string]struct {
		plugins   map[string]domain.PluginDef
		adapter   domain.Adapter
		file, key string
		mine      any
		conflict  string
		kept      any
		keptOwned []string
		over      any
		overOwned []string
	}{
		"a claude plugin that is off": {
			plugins: claudePlugins, adapter: claude.New(), file: ".claude/settings.json", key: "enabledPlugins",
			mine: object{"formatter@team-tools": false}, conflict: "enabledPlugins.formatter@team-tools",
			kept: object{"formatter@team-tools": false, "second@official": true}, keptOwned: []string{"second@official"},
			over: object{"formatter@team-tools": true, "second@official": true}, overOwned: []string{"formatter@team-tools", "second@official"},
		},
		"claude plugins in another form": {
			plugins: claudePlugins, adapter: claude.New(), file: ".claude/settings.json", key: "enabledPlugins",
			mine: "none", conflict: "enabledPlugins",
			kept: "none",
			over: object{"formatter@team-tools": true, "second@official": true}, overOwned: []string{"formatter@team-tools", "second@official"},
		},
		"a package at another version": {
			plugins: packages, adapter: opencode.New(), file: "opencode.json", key: "plugin",
			mine: list{"@example-org/pi-tools@0.9.0"}, conflict: "plugin.npm:@example-org/pi-tools",
			kept: list{"@example-org/pi-tools@0.9.0", "other@1.0.0"}, keptOwned: []string{"other@1.0.0"},
			over: list{"@example-org/pi-tools@1.2.3", "other@1.0.0"}, overOwned: []string{"@example-org/pi-tools@1.2.3", "other@1.0.0"},
		},
		"packages in another form": {
			plugins: packages, adapter: opencode.New(), file: "opencode.json", key: "plugin",
			mine: "none", conflict: "plugin",
			kept: "none",
			over: list{"other@1.0.0", "@example-org/pi-tools@1.2.3"}, overOwned: []string{"@example-org/pi-tools@1.2.3", "other@1.0.0"},
		},
	} {
		for answer, policy := range map[string]func(path string) domain.ApplyPolicy{
			"no answer": func(string) domain.ApplyPolicy { return domain.ApplyPolicy{} },
			"keep":      func(string) domain.ApplyPolicy { return domain.ApplyPolicy{KeepUserValues: true} },
			"overwrite": func(path string) domain.ApplyPolicy {
				return domain.ApplyPolicy{KeepUserValues: true, Overrides: map[string]map[string]bool{path: {tc.conflict: true}}}
			},
			"overwrite all": func(string) domain.ApplyPolicy { return domain.ApplyPolicy{OverwriteAll: true} },
		} {
			t.Run(name+"/"+answer, func(t *testing.T) {
				home, project := t.TempDir(), t.TempDir()
				path := filepath.Join(project, tc.file)
				writeTestJSON(t, path, object{"mine": "stays", tc.key: tc.mine})
				inst := New(tc.plugins, &domain.MergedConfig{})
				entries, err := inst.Preview(tc.adapter, home, project)
				if err != nil || len(entries) != 1 || len(entries[0].Conflicts) != 1 || entries[0].Conflicts[0].Key != tc.conflict {
					t.Fatalf("want one conflict on %s, got %+v, %v", tc.conflict, entries, err)
				}
				inst.SetApplyPolicy(policy(path))
				actions, err := inst.Plan(tc.adapter, home, project)
				if err != nil || len(actions) != 1 {
					t.Fatalf("plan: %v %+v", err, actions)
				}
				err = inst.Apply(actions[0])

				want, wantOwned := tc.mine, []string(nil)
				switch answer {
				case "keep":
					want, wantOwned = tc.kept, tc.keptOwned
				case "overwrite", "overwrite all":
					want, wantOwned = tc.over, tc.overOwned
				}
				var conflict *domain.ConflictError
				if answer == "no answer" && !errors.As(err, &conflict) || answer != "no answer" && err != nil {
					t.Fatalf("apply: %v", err)
				}
				doc := readTestJSONHelper(t, path)
				if !reflect.DeepEqual(doc[tc.key], want) || doc["mine"] != "stays" {
					t.Errorf("file = %v, want %s: %v", doc, tc.key, want)
				}
				owned, _, err := managed.ReadManagedEntries(project, tc.file, tc.key)
				if err != nil {
					t.Fatal(err)
				}
				if len(owned)+len(wantOwned) > 0 && !reflect.DeepEqual(owned, wantOwned) {
					t.Errorf("SquadAI records %v as its own, want %v", owned, wantOwned)
				}

				if answer != "keep" {
					return
				}
				if actions, err = inst.Plan(tc.adapter, home, project); err != nil || len(actions) != 1 {
					t.Fatalf("second plan: %v %+v", err, actions)
				}
				if only, err := inst.OnlyUserValuesDiffer(actions[0], project); err != nil || !only {
					t.Errorf("after keeping it, only the user's value differs: %v, %v", only, err)
				}
			})
		}
	}
}

func TestOnlyUserValuesDiffer_NotWhileSomethingIsMissing(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	plugins := declaredMarketplacePlugin()
	plugins["second"] = domain.PluginDef{Enabled: true, SupportedAgents: []string{"claude-code"}, InstallMethod: "claude_plugin", PluginID: "second@official"}
	for name, settings := range map[string]map[string]any{
		"another plugin is missing": {"enabledPlugins": map[string]any{"formatter@team-tools": false}},
		"nothing of the user's":     {"model": "x"},
	} {
		writeTestJSON(t, filepath.Join(project, ".claude", "settings.json"), settings)
		inst := New(plugins, &domain.MergedConfig{})
		actions, err := inst.Plan(claude.New(), home, project)
		if err != nil || len(actions) != 1 {
			t.Fatalf("plan: %v %+v", err, actions)
		}
		if only, err := inst.OnlyUserValuesDiffer(actions[0], project); err != nil || only {
			t.Errorf("%s: got %v, %v", name, only, err)
		}
	}
}

func TestOnlyUserValuesDiffer_NotForAChangedSkillFile(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	inst := New(map[string]domain.PluginDef{
		"superpowers": {Enabled: true, SupportedAgents: []string{"opencode"}, InstallMethod: "skill_files"},
	}, &domain.MergedConfig{})
	path := planAndApply(t, inst, opencode.New(), home, project)[0].TargetPath
	if err := os.WriteFile(path, []byte("an older text"), 0o644); err != nil {
		t.Fatal(err)
	}
	actions, err := inst.Plan(opencode.New(), home, project)
	if err != nil || len(actions) != 1 || actions[0].Action != domain.ActionUpdate {
		t.Fatalf("plan: %v %+v", err, actions)
	}
	if only, err := inst.OnlyUserValuesDiffer(actions[0], project); err != nil || only {
		t.Errorf("apply would replace the file: %v, %v", only, err)
	}
}
