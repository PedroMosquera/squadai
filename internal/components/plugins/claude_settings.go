package plugins

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// Claude Code reads plugin declarations from the project's .claude/settings.json
// (https://code.claude.com/docs/en/settings-reference). Users enable their own
// plugins and marketplaces in the same maps, so SquadAI owns individual
// entries, recorded per key in the managed sidecar, never the maps as a whole.
// Declaring a plugin does not install it: each user runs `claude plugin install`.
const (
	keyEnabledPlugins = "enabledPlugins"
	keyMarketplaces   = "extraKnownMarketplaces"

	claudeSettingsDescription = "plugin:claude-settings"
)

var claudeOwnedKeys = []string{keyEnabledPlugins, keyMarketplaces}

func init() {
	managed.RegisterOwnEntries(keyEnabledPlugins, func(setup managed.ProjectSetup, path []string, value any) bool {
		return value == true && setup.HasPlugin(func(def domain.PluginDef) bool { return len(path) == 1 && def.PluginID == path[0] })
	})
	managed.RegisterOwnEntries(keyMarketplaces, func(setup managed.ProjectSetup, path []string, value any) bool {
		return setup.HasPlugin(func(def domain.PluginDef) bool {
			entry, err := marketplaceEntry(def)
			return err == nil && entry != nil && len(path) == 1 && strings.HasSuffix(def.PluginID, "@"+path[0]) && reflect.DeepEqual(value, entry)
		})
	})
}

func marketplaceEntry(def domain.PluginDef) (any, error) {
	if def.Marketplace == nil {
		return nil, nil
	}
	src, err := toJSONValue(def.Marketplace)
	return map[string]any{"source": src}, err
}

// AddedClaudePlugins returns the plugins Apply newly enabled in the project's
// Claude settings, sorted.
func (i *Installer) AddedClaudePlugins() []string {
	return i.addedClaudePlugins
}

// ClaudeNote says what Apply takes out of the project's Claude settings, or is "".
func (i *Installer) ClaudeNote() string { return i.claudeNote }

type claudeMerge struct {
	fileMerge
	owned  map[string][]string
	pruned []string
}

// desiredClaude returns, per owned key, the entries the active claude_plugin
// declarations call for. When two declarations name the same marketplace the
// first by plugin name wins; the validator reports the clash.
func (i *Installer) desiredClaude() (_ map[string]map[string]any, err error) {
	plugins := map[string]any{}
	markets := map[string]any{}
	for _, name := range sortedPluginNames(i.plugins) {
		def := i.plugins[name]
		if def.InstallMethod != "claude_plugin" || def.PluginID == "" || !i.active(def, domain.AgentClaudeCode) {
			continue
		}
		if !domain.ValidClaudePluginID(def.PluginID) {
			return nil, fmt.Errorf("plugin %q: plugin_id %q must be <plugin>@<marketplace>, using only letters, digits, '.', '_' and '-'", name, def.PluginID)
		}
		plugins[def.PluginID] = true
		_, market, ok := strings.Cut(def.PluginID, "@")
		if _, dup := markets[market]; !ok || dup || def.Marketplace == nil {
			continue
		}
		if markets[market], err = marketplaceEntry(def); err != nil {
			return nil, fmt.Errorf("plugin %s marketplace: %w", name, err)
		}
	}
	return map[string]map[string]any{keyEnabledPlugins: plugins, keyMarketplaces: markets}, nil
}

// mergeClaude computes the settings document Apply would write: declared
// entries added or updated where SquadAI owns them, entries it owned but no
// longer declares removed, and everything else left as found. It reads but
// never writes.
func (i *Installer) mergeClaude(path, projectDir string, policy domain.ApplyPolicy) (claudeMerge, error) {
	existing, unwritable := fileutil.ReadJSONTarget(projectDir, path)
	if unwritable != nil && !managed.Unwritable(unwritable) {
		return claudeMerge{}, fmt.Errorf("read %s: %w", path, unwritable)
	}
	desired, err := i.desiredClaude()
	if err != nil {
		return claudeMerge{}, err
	}

	m := claudeMerge{fileMerge: fileMerge{existing: existing, unwritable: unwritable, doc: make(map[string]any, len(existing)+2)}, owned: map[string][]string{}}
	for k, v := range existing {
		m.doc[k] = v
	}
	for _, key := range claudeOwnedKeys {
		want := desired[key]
		var names []string
		tracked := false
		if projectDir != "" {
			names, tracked, err = managed.ReadManagedEntries(projectDir, relToProject(projectDir, path), key)
			if err != nil {
				return claudeMerge{}, fmt.Errorf("read managed entries: %w", err)
			}
		}

		current, isMap := m.doc[key].(map[string]any)
		if raw, present := m.doc[key]; present && !isMap && !policy.AllowOverride(path, key) {
			if len(want) > 0 {
				m.conflicts = append(m.conflicts, fileutil.MergeConflict{Key: key, UserValue: raw, IncomingValue: want})
			}
			continue
		}

		var consented []string
		for name := range want {
			if policy.AllowOverride(path, key+"."+name) {
				consented = append(consented, name)
			}
		}
		merged, conflicts, claimed, _ := fileutil.MergeJSON(current, want, names, consented)
		for _, c := range conflicts {
			c.Key = key + "." + c.Key
			m.conflicts = append(m.conflicts, c)
		}
		pruned := false
		for _, n := range names {
			if _, keep := want[n]; !keep {
				// SquadAI only ever switches a plugin on.
				if value, ok := merged[n]; ok && (key != keyEnabledPlugins || value == true) {
					delete(merged, n)
					pruned = true
					if key == keyMarketplaces {
						n = "the " + n + " marketplace"
					}
					m.pruned = append(m.pruned, n)
				}
			}
		}
		switch {
		case len(merged) > 0:
			m.doc[key] = merged
		case pruned:
			delete(m.doc, key)
		}
		if len(claimed) > 0 || tracked {
			m.owned[key] = append([]string{}, claimed...)
		}
	}
	sort.Slice(m.conflicts, func(a, b int) bool { return m.conflicts[a].Key < m.conflicts[b].Key })
	return m, nil
}

// planClaudeSettings plans the single settings write for every declaration.
// It also runs with nothing declared, so entries left by removed
// declarations are pruned.
func (i *Installer) planClaudeSettings(adapter domain.Adapter, projectDir string) ([]domain.PlannedAction, error) {
	path := adapter.ProjectConfigFile(projectDir)
	if path == "" {
		return nil, nil
	}
	m, err := i.mergeClaude(path, projectDir, domain.ApplyPolicy{})
	if err != nil {
		return nil, err
	}
	desired, _ := i.desiredClaude()
	nothingDeclared := len(desired[keyEnabledPlugins]) == 0 && len(desired[keyMarketplaces]) == 0
	unchanged := len(m.conflicts) == 0 && reflect.DeepEqual(m.existing, m.doc)
	if m.existing == nil && nothingDeclared || unchanged && nothingDeclared {
		return nil, nil
	}

	action := domain.PlannedAction{
		ID:          fmt.Sprintf("%s-plugins", adapter.ID()),
		Agent:       adapter.ID(),
		Component:   domain.ComponentPlugins,
		TargetPath:  path,
		Description: claudeSettingsDescription,
	}
	if len(m.pruned) > 0 && m.unwritable == nil {
		i.claudeNote = domain.OneLine(fmt.Sprintf("The setup does not have these plugins, and .squadai/managed.json says that SquadAI added them, so they go from %s: %s. If one was yours, the backup that apply makes has it.",
			path, strings.Join(m.pruned, ", ")))
	}
	switch {
	case unchanged:
		action.Action = domain.ActionSkip
	case m.existing == nil:
		action.Action = domain.ActionCreate
	default:
		action.Action = domain.ActionUpdate
	}
	if m.unwritable != nil {
		for _, key := range claudeOwnedKeys {
			current, _ := m.existing[key].(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(desired[key])) {
				if !reflect.DeepEqual(current[name], desired[key][name]) {
					action.Unmet = append(action.Unmet, key+" "+name)
				}
			}
			after, _ := m.doc[key].(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(current)) {
				if after[name] == nil && current[name] != nil {
					action.Unmet = append(action.Unmet, key+" "+name+managed.NoLongerSetUp)
				}
			}
		}
	}
	return []domain.PlannedAction{managed.LeaveAsIs(action, m.unwritable)}, nil
}

func (i *Installer) applyClaudeSettings(action domain.PlannedAction) error {
	m, err := i.mergeClaude(action.TargetPath, i.projectDir, i.policy)
	if err != nil {
		return err
	}
	if len(m.conflicts) > 0 && !i.policy.KeepUserValues {
		return &domain.ConflictError{TargetPath: action.TargetPath, Conflicts: conflictsToDomain(m.conflicts)}
	}
	data, err := fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, m.doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0755); err != nil {
		return fmt.Errorf("create settings dir: %w", err)
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, data, 0644); err != nil {
		return fmt.Errorf("write settings: %w", err)
	}
	before, _ := m.existing[keyEnabledPlugins].(map[string]any)
	after, _ := m.doc[keyEnabledPlugins].(map[string]any)
	for _, id := range slices.Sorted(maps.Keys(after)) {
		if after[id] == true && before[id] != true {
			i.addedClaudePlugins = append(i.addedClaudePlugins, id)
		}
	}
	if i.projectDir == "" {
		return nil
	}
	rel := relToProject(i.projectDir, action.TargetPath)
	for _, key := range claudeOwnedKeys {
		names, ok := m.owned[key]
		if !ok {
			continue
		}
		if err := managed.WriteManagedEntries(i.projectDir, rel, key, names); err != nil {
			return fmt.Errorf("write managed entries: %w", err)
		}
	}
	return nil
}

// verifyClaudeSettings reports one result per active claude_plugin
// declaration: its plugin enabled and, when declared, its marketplace present
// as declared in the project settings.
func (i *Installer) verifyClaudeSettings(adapter domain.Adapter, projectDir string) ([]domain.VerifyResult, error) {
	path := adapter.ProjectConfigFile(projectDir)
	desired, err := i.desiredClaude()
	if err != nil || path == "" {
		return nil, err
	}
	doc, err := fileutil.ReadJSONFile(path)
	if managed.Unwritable(err) {
		return nil, nil
	}
	enabled, _ := doc[keyEnabledPlugins].(map[string]any)
	markets, _ := doc[keyMarketplaces].(map[string]any)

	var results []domain.VerifyResult
	for _, name := range sortedPluginNames(i.plugins) {
		def := i.plugins[name]
		if def.InstallMethod != "claude_plugin" || def.PluginID == "" || !i.active(def, domain.AgentClaudeCode) {
			continue
		}
		r := domain.VerifyResult{Check: fmt.Sprintf("plugin-%s-enabled", name), Component: "plugins", Passed: enabled[def.PluginID] == true, Severity: domain.SeverityInfo}
		if !r.Passed {
			r.Severity = domain.SeverityError
			r.Message = fmt.Sprintf("plugin %s is not enabled in %s", def.PluginID, path)
		}
		results = append(results, r)

		_, market, _ := strings.Cut(def.PluginID, "@")
		want, declared := desired[keyMarketplaces][market]
		if def.Marketplace == nil || !declared {
			continue
		}
		r = domain.VerifyResult{Check: fmt.Sprintf("plugin-%s-marketplace", name), Component: "plugins", Passed: reflect.DeepEqual(markets[market], want), Severity: domain.SeverityInfo}
		if !r.Passed {
			r.Severity = domain.SeverityError
			r.Message = fmt.Sprintf("marketplace %s is not declared as configured in %s", market, path)
		}
		results = append(results, r)
	}
	return results, nil
}

// toJSONValue converts v to the generic types a parsed JSON file holds, so it
// compares with reflect.DeepEqual against what is on disk.
func toJSONValue(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	err = json.Unmarshal(data, &out)
	return out, err
}

func relToProject(projectDir, path string) string {
	if rel, err := filepath.Rel(projectDir, path); err == nil {
		return rel
	}
	return path
}

func conflictsToDomain(in []fileutil.MergeConflict) []domain.Conflict {
	out := make([]domain.Conflict, 0, len(in))
	for _, c := range in {
		user, _ := json.Marshal(c.UserValue)
		incoming, _ := json.Marshal(c.IncomingValue)
		out = append(out, domain.Conflict{Key: c.Key, UserValue: string(user), IncomingValue: string(incoming)})
	}
	return out
}
