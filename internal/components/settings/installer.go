package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// Installer implements domain.ComponentInstaller for the settings component.
// It writes adapter-specific JSON settings files (opencode.json, .claude/settings.json)
// with managed key tracking to preserve user-authored keys.
type Installer struct {
	// adapterSettings maps adapter ID → settings key/value pairs to write.
	adapterSettings map[string]map[string]interface{}

	// projectDir is captured during Plan so Apply can write to the sidecar.
	projectDir string

	// policy carries user decisions from the review screen. Zero value = no
	// overrides, which is the legacy behavior.
	policy domain.ApplyPolicy
}

// SetApplyPolicy implements domain.PolicyAware.
func (i *Installer) SetApplyPolicy(p domain.ApplyPolicy) {
	i.policy = p
}

// New returns a settings installer configured from the merged adapter configs.
// Only adapters with non-empty Settings maps produce output.
func New(adapters map[string]domain.AdapterConfig) *Installer {
	settings := make(map[string]map[string]interface{})
	for id, cfg := range adapters {
		if len(cfg.Settings) > 0 {
			settings[id] = cfg.Settings
		}
	}
	return &Installer{adapterSettings: settings}
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentSettings
}

// SettingsForAdapter returns the settings map for a given adapter ID.
// Empty map means no settings configured.
func (i *Installer) SettingsForAdapter(adapterID string) map[string]interface{} {
	return i.adapterSettings[adapterID]
}

// Plan determines what settings actions are needed for the given adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if !adapter.SupportsComponent(domain.ComponentSettings) {
		return nil, nil
	}

	// Capture project dir so Apply can write to the centralized sidecar.
	i.projectDir = projectDir

	targetPath := adapter.ProjectConfigFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}
	m, err := i.merge(adapter.ID(), projectDir, targetPath, domain.ApplyPolicy{})
	if err != nil && !managed.Unwritable(err) {
		return nil, err
	}
	if m.nothingToSay() {
		return nil, nil
	}

	action := domain.PlannedAction{
		ID:          fmt.Sprintf("%s-settings", adapter.ID()),
		Agent:       adapter.ID(),
		Component:   domain.ComponentSettings,
		Action:      domain.ActionUpdate,
		TargetPath:  targetPath,
		Description: "update managed settings keys",
	}
	switch {
	case m.current():
		action.Action, action.Description = domain.ActionSkip, "settings file already up to date"
	case m.existing == nil:
		action.Action, action.Description = domain.ActionCreate, "create settings file with managed keys"
	}
	if err != nil {
		for _, key := range slices.Sorted(maps.Keys(m.parts.Values)) {
			switch {
			case m.doc[key] == nil && m.existing[key] != nil:
				action.Unmet = append(action.Unmet, key+managed.NoLongerSetUp)
			case m.parts.Conflicts[key] != nil || !managedKeysMatch(m.existing, map[string]any{key: m.doc[key]}):
				action.Unmet = append(action.Unmet, key)
			}
		}
	}
	actions := []domain.PlannedAction{managed.LeaveAsIs(action, err)}
	for id, note := range map[string]string{"kept": m.keptNote(targetPath), "unsure": m.unsureNote(targetPath)} {
		if note != "" {
			action.ID, action.Action, action.Mode, action.Description = fmt.Sprintf("%s-settings-%s", adapter.ID(), id), domain.ActionSkip, domain.ModeLeftAsIs, note
			actions = append(actions, action)
		}
	}
	slices.SortFunc(actions, func(a, b domain.PlannedAction) int { return strings.Compare(a.ID, b.ID) })
	return actions, nil
}

// Apply executes a single planned action. It merges the adapter's managed
// settings into the target file part by part: see managed.MergeSettings. A
// value of the user's that would have to give way is a conflict, unless the
// active ApplyPolicy grants overwrite consent for its top-level key.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	m, err := i.merge(action.Agent, i.projectDir, action.TargetPath, i.policy)
	if err != nil {
		return err
	}
	if len(m.conflicts) > 0 && !i.policy.KeepUserValues {
		return &domain.ConflictError{
			TargetPath: action.TargetPath,
			Conflicts:  conflictsToDomain(m.conflicts),
		}
	}

	data, err := m.render(action.Agent, action.ProjectDir, action.TargetPath, m.doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0755); err != nil {
		return fmt.Errorf("create settings dir: %w", err)
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, data, 0644); err != nil {
		return fmt.Errorf("write settings: %w", err)
	}
	if i.projectDir == "" {
		return nil
	}
	return i.recordParts(action.TargetPath, m)
}

// RecordSkipped implements domain.SkipRecorder. The file can be right while the
// record, made by an older version, says less than this one needs.
func (i *Installer) RecordSkipped(action domain.PlannedAction) error {
	if action.Mode != "" || i.projectDir == "" {
		return nil
	}
	m, err := i.merge(action.Agent, i.projectDir, action.TargetPath, domain.ApplyPolicy{})
	if err != nil {
		return err
	}
	m.parts.Gone = nil // nothing left the file
	return i.recordParts(action.TargetPath, m)
}

// SettleRecord puts on record, part by part, what a version up to 0.11.0 claimed
// as whole keys of the file of tool, so that a removal leaves what the user added.
func SettleRecord(adapters map[string]domain.AdapterConfig, tool domain.Adapter, projectDir string) error {
	path := tool.ProjectConfigFile(projectDir)
	if path == "" || !tool.SupportsComponent(domain.ComponentSettings) {
		return nil
	}
	if older, err := managed.WithoutSettingsRecord(projectDir, path); err != nil || !older {
		return err
	}
	i := New(adapters)
	i.projectDir = projectDir
	err := i.RecordSkipped(domain.PlannedAction{Agent: tool.ID(), TargetPath: path})
	if managed.Unwritable(err) {
		return nil
	}
	return err
}

func (i *Installer) recordParts(path string, m merge) error {
	if err := managed.RecordSettings(i.projectDir, path, m.parts); err != nil {
		return fmt.Errorf("record settings: %w", err)
	}
	return nil
}

const keptSuffix = "-settings-kept"

// WithConsent returns actions for a user who agreed to have every value of
// theirs replaced that stands where the setup wants another.
func WithConsent(actions []domain.PlannedAction) []domain.PlannedAction {
	out := make([]domain.PlannedAction, 0, len(actions))
	for _, a := range actions {
		if a.Component != domain.ComponentSettings || !strings.HasSuffix(a.ID, keptSuffix) {
			out = append(out, a)
			continue
		}
		main := slices.IndexFunc(out, func(b domain.PlannedAction) bool { return b.ID+"-kept" == a.ID })
		if main >= 0 && out[main].Action == domain.ActionSkip && !out[main].NeedsYes() {
			out[main].Action, out[main].Description = domain.ActionUpdate, "update managed settings keys"
		}
	}
	return out
}

// yieldingKeys are the keys in which a value of the user stands also against
// the setup.
func yieldingKeys(agent domain.AgentID) []string {
	if agent != domain.AgentClaudeCode {
		return nil
	}
	return []string{"env", "hooks", "permissions"}
}

type merge struct {
	existing, doc map[string]any
	declared      bool
	conflicts     []fileutil.MergeConflict
	parts         managed.SettingsMerge
	// want are the settings that the setup declares.
	want map[string]any
	// rules is the new order of OpenCode's permission, nil when it does not change.
	rules *fileutil.KeyOrder
	// moves says that rules in the file get another place.
	moves bool
}

func (m merge) nothingToSay() bool { return !m.declared && len(m.parts.Values) == 0 }

// current reports whether the file holds what the setup asks for. A conflict is
// a value that is not what the setup asks for.
func (m merge) current() bool {
	return m.rules == nil && !m.moves && len(m.conflicts) == 0 && len(m.existing) == len(m.doc) && managedKeysMatch(m.existing, m.doc)
}

func (m merge) keptNote(path string) string {
	if len(m.parts.Kept) == 0 {
		return ""
	}
	return fmt.Sprintf("%s keeps your own %s, so SquadAI left its own out", path, domain.OneLine(listed(m.parts.Kept)))
}

func (m merge) unsureNote(path string) string {
	if len(m.parts.Unsure) == 0 {
		return ""
	}
	return fmt.Sprintf("%s keeps %s: the setup does not ask for it, but SquadAI cannot tell whether it is yours", path, domain.OneLine(listed(m.parts.Unsure)))
}

func listed(names []string) string {
	const most = 5
	if more := len(names) - most; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), more)
	}
	if last := len(names) - 1; last > 0 {
		return strings.Join(names[:last], ", ") + " and " + names[last]
	}
	return names[0]
}

// merge reads the file at path and works out what the settings for agent make
// of it, also with an error for which managed.Unwritable is true.
func (i *Installer) merge(agent domain.AgentID, projectDir, path string, policy domain.ApplyPolicy) (merge, error) {
	existing, problem := fileutil.ReadJSONTarget(projectDir, path)
	if problem != nil && !managed.Unwritable(problem) {
		return merge{}, fmt.Errorf("read settings file: %w", problem)
	}
	want := maps.Clone(i.adapterSettings[string(agent)])
	if agent == domain.AgentOpenCode && len(want) > 0 {
		want["$schema"] = "https://opencode.ai/config.json"
	}
	parts, err := managed.MergeSettings(projectDir, path, yieldingKeys(agent), want, existing, managed.SettingsOptions{
		Overwrite: policy.EffectiveOverrides(path, slices.Concat(slices.Collect(maps.Keys(want)), yieldingKeys(agent))),
		Elsewhere: func(text string) bool { return text == claude.AgentTeamsEnvVar || hooks.MentionsOwned([]byte(text)) },
	})
	if err != nil {
		return merge{}, fmt.Errorf("read what the settings set: %w", err)
	}

	m := merge{existing: existing, doc: make(map[string]any), declared: len(want) > 0, parts: parts, want: want}
	maps.Copy(m.doc, existing)
	for key, value := range parts.Values {
		if m.doc[key] = value; value == nil {
			delete(m.doc, key)
		}
	}
	if problem == nil && agent == domain.AgentOpenCode && m.doc["permission"] != nil {
		order, err := m.order(agent, projectDir, path, m.doc)
		if err != nil {
			return merge{}, err
		}
		rules, next, gone, err := permissions.GiveWay(m.doc["permission"], want["permission"], order.Child("permission"), parts.Others["permission"])
		if err != nil {
			return merge{}, err
		}
		m.doc["permission"], m.rules, m.parts.Gone = rules, next, map[string][][]string{"permission": gone}
	}
	if problem == nil && agent == domain.AgentOpenCode {
		if err := m.keepWhatWouldLose(agent, projectDir, path, policy); err != nil {
			return merge{}, err
		}
		if m.moves, err = m.movesRules(agent, projectDir, path); err != nil {
			return merge{}, err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(parts.Conflicts)) {
		m.conflicts = append(m.conflicts, fileutil.MergeConflict{Key: key, UserValue: existing[key], IncomingValue: parts.Conflicts[key]})
	}
	return m, problem
}

// keepWhatWouldLose makes it a conflict when a rule that only the user has would lose
// to a weaker one in another section or in a role, which no place in the file can prevent.
func (m *merge) keepWhatWouldLose(agent domain.AgentID, projectDir, path string, policy domain.ApplyPolicy) error {
	was, err := fileutil.ReadFileKeyOrder(projectDir, path)
	if err != nil {
		return err
	}
	order, err := m.order(agent, projectDir, path, m.doc)
	if err != nil {
		return err
	}
	overlay, err := managed.OwnPaths(projectDir, path, "permission", m.existing["permission"])
	if err != nil {
		return err
	}
	for _, set := range managed.RuleSets(m.doc) {
		key := set[0]
		if m.parts.Conflicts[key] != nil || policy.AllowOverride(path, key) {
			continue
		}
		if permissions.Lifts(m.read(m.existing, was, set, overlay), m.read(m.doc, order, set, overlay)) {
			m.parts.Refuse(key, m.doc[key])
			if m.doc[key] = m.existing[key]; m.existing[key] == nil {
				delete(m.doc, key)
			}
			if key == "permission" {
				m.rules = nil
			}
			if order, err = m.order(agent, projectDir, path, m.doc); err != nil {
				return err
			}
		}
	}
	return nil
}

// read returns the rules of doc that count where those at path set do: for a role the ones
// for all roles come first. overlay are those that another component wrote for all.
func (m merge) read(doc map[string]any, order *fileutil.KeyOrder, set []string, overlay [][]string) (sets []permissions.RuleSet) {
	places := [][]string{nil}
	if role := set[:len(set)-1]; len(role) > 0 {
		places = append(places, role)
	}
	for _, place := range places {
		at := order
		for _, name := range place {
			at = at.Child(name)
		}
		tools, rules := append(slices.Clone(place), "tools"), append(slices.Clone(place), "permission")
		sets = append(sets, permissions.RuleSet{
			Tools: valueAt(doc, tools), Rules: valueAt(doc, rules), Order: at,
			OwnTools: m.onRecord(tools), OwnRules: m.onRecord(rules),
		})
	}
	sets[0].OwnRules = append(sets[0].OwnRules, treeOf(overlay))
	return sets
}

// onRecord returns what the record says about the rule set at path set: what the
// settings wrote, what they found there and what other components wrote.
func (m merge) onRecord(set []string) []any {
	var out []any
	for _, rules := range []any{m.parts.Wrote(set[0]), m.parts.Shared(set[0]), treeOf(m.parts.Others[set[0]])} {
		out = append(out, valueAt(map[string]any{set[0]: rules}, set))
	}
	return out
}

// render returns doc, one of m, as the content of the file at path.
func (m merge) render(agent domain.AgentID, projectDir, path string, doc map[string]any) ([]byte, error) {
	order, err := m.order(agent, projectDir, path, doc)
	if err != nil {
		return nil, err
	}
	return order.Marshal(doc)
}

// order returns the order of the file at path, with a place for what doc adds.
func (m merge) order(agent domain.AgentID, projectDir, path string, doc map[string]any) (*fileutil.KeyOrder, error) {
	order, err := fileutil.ReadFileKeyOrder(projectDir, path)
	if err != nil {
		return nil, err
	}
	if m.rules != nil {
		*order.Child("permission") = *m.rules
	}
	if agent == domain.AgentOpenCode {
		for _, set := range managed.RuleSets(doc) {
			at := order
			for _, name := range set {
				at = at.Child(name)
			}
			rules, record := valueAt(doc, set), m.onRecord(set)
			own, shared, overlay := record[0], withSame(record[1], valueAt(m.want, set), valueAt(doc, set)), record[2]
			stays := at.Clone()
			placeRules(stays, rules, own, shared, overlay)
			for _, path := range withoutEffect(at, rules, own, shared) {
				moved := at.Clone()
				from := moved
				for _, name := range path[:len(path)-1] {
					from = from.Child(name)
				}
				from.Remove(path[len(path)-1])
				placed := moved.Clone()
				placeRules(placed, rules, own, shared, overlay)
				if !permissions.Lifts(oneSet(rules, stays, record), oneSet(rules, placed, record)) {
					*at = *moved
				}
			}
			placeRules(at, rules, own, shared, overlay)
		}
	}
	return order, nil
}

func oneSet(rules any, order *fileutil.KeyOrder, own []any) []permissions.RuleSet {
	in := &fileutil.KeyOrder{}
	*in.Child("permission") = *order
	return []permissions.RuleSet{{Rules: rules, Order: in, OwnRules: own}}
}

// movesRules reports whether a rule that the file at path has gets another place.
func (m merge) movesRules(agent domain.AgentID, projectDir, path string) (bool, error) {
	was, err := fileutil.ReadFileKeyOrder(projectDir, path)
	if err != nil {
		return false, err
	}
	is, err := m.order(agent, projectDir, path, m.doc)
	if err != nil {
		return false, err
	}
	for _, set := range managed.RuleSets(m.existing) {
		rules, _ := valueAt(m.existing, set).(map[string]any)
		before, after := was, is
		for _, name := range set {
			before, after = before.Child(name), after.Child(name)
		}
		old, err := before.Marshal(rules)
		if err != nil {
			return false, err
		}
		if placed, err := after.Marshal(rules); err != nil || !bytes.Equal(old, placed) {
			return true, err
		}
	}
	return false, nil
}

// withoutEffect returns the paths of the setup's rules behind which a weaker one
// matches all that they match, as in a file that an older version sorted.
func withoutEffect(order *fileutil.KeyOrder, rules, own, shared any) [][]string {
	all, _ := rules.(map[string]any)
	mine, _ := own.(map[string]any)
	both, _ := shared.(map[string]any)
	var out [][]string
	keys := order.Keys()
	for i, name := range keys {
		asked := max(managed.RuleStrength(mine[name]), managed.RuleStrength(both[name]))
		if slices.ContainsFunc(keys[i+1:], func(later string) bool {
			return all[later] != nil && permissions.Covers(later, name) && managed.RuleStrength(all[later]) < asked
		}) {
			out = append(out, []string{name})
		}
		for _, path := range withoutEffect(order.Child(name), all[name], mine[name], both[name]) {
			out = append(out, append([]string{name}, path...))
		}
	}
	return out
}

// placeRules gives the rules that order lacks a place. OpenCode applies the last
// one that matches: a rule of the setup goes after those it asks for that sort
// before it, the general ones, and after each that it restricts, but ahead of a
// deny that is not its own and that it is weaker than, of a stricter rule that
// only the user has, and of each stricter one of the setup that sorts after it or
// that it would cover.
func placeRules(order *fileutil.KeyOrder, rules, own, shared, overlay any) {
	all, _ := rules.(map[string]any)
	mine, _ := own.(map[string]any)
	both, _ := shared.(map[string]any)
	asks, _ := overlay.(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(all)) {
		if keys := order.Keys(); !slices.Contains(keys, name) {
			at, strength := 0, managed.RuleStrength(all[name])
			for i, key := range keys {
				general := mine[name] != nil && key < name && (mine[key] != nil || both[key] != nil || asks[key] != nil && permissions.SameTool(key, name))
				restricts := permissions.Covers(key, name) || all[name] == "deny" && mine[key] == nil && asks[key] == nil && permissions.Overlap(key, name) && !permissions.Covers(name, key)
				if general || restricts && managed.RuleStrength(all[key]) < strength {
					at = i + 1
				}
			}
			stricter := slices.IndexFunc(keys, func(key string) bool {
				return (mine[key] != nil || both[key] != nil) && managed.RuleStrength(all[key]) > strength && (key > name && permissions.Overlap(key, name) || permissions.Covers(name, key))
			})
			if stricter >= 0 {
				at = min(at, stricter)
			}
			_, isRule := all[name].(string)
			theirs := slices.IndexFunc(keys, func(key string) bool {
				usersOnly := mine[key] == nil && both[key] == nil && asks[key] == nil
				return mine[key] == nil && all[key] == "deny" && permissions.Overlap(key, name) || permissions.Weakens(name, all[name], key, all[key], mine[key]) ||
					isRule && usersOnly && managed.RuleStrength(all[key]) > strength && permissions.Overlap(key, name)
			})
			if theirs >= 0 && all[name] != "deny" {
				at = min(at, theirs)
			}
			order.Insert(at, name)
		}
		placeRules(order.Child(name), all[name], mine[name], both[name], asks[name])
	}
}

// withSame returns shared together with the rules of declared that rules have too:
// SquadAI's own overlay can have written one before the setup declared it.
func withSame(shared, declared, rules any) any {
	out := map[string]any{}
	if both, _ := shared.(map[string]any); both != nil {
		maps.Copy(out, both)
	}
	asked, _ := declared.(map[string]any)
	all, _ := rules.(map[string]any)
	for name, value := range asked {
		if _, isMap := value.(map[string]any); isMap {
			out[name] = withSame(out[name], value, all[name])
		} else if value == all[name] {
			out[name] = value
		}
	}
	return out
}

// treeOf returns nested objects in which each of paths leads to a value.
func treeOf(paths [][]string) map[string]any {
	root := make(map[string]any)
	for _, path := range paths {
		at := root
		for _, name := range path {
			next, isMap := at[name].(map[string]any)
			if !isMap {
				next = make(map[string]any)
				at[name] = next
			}
			at = next
		}
	}
	return root
}

func valueAt(doc map[string]any, path []string) any {
	var value any = doc
	for _, name := range path {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	return value
}

// conflictsToDomain adapts fileutil merge conflicts into domain.Conflict.
func conflictsToDomain(in []fileutil.MergeConflict) []domain.Conflict {
	out := make([]domain.Conflict, 0, len(in))
	for _, c := range in {
		out = append(out, domain.Conflict{
			Key:           c.Key,
			UserValue:     stringifyValue(c.UserValue),
			IncomingValue: stringifyValue(c.IncomingValue),
		})
	}
	return out
}

// stringifyValue renders an arbitrary JSON value for TUI-safe display.
func stringifyValue(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	const maxLen = 80
	s := string(data)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

// Verify checks post-apply state for the settings component.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if !adapter.SupportsComponent(domain.ComponentSettings) {
		return nil, nil
	}

	if len(i.adapterSettings[string(adapter.ID())]) == 0 {
		return nil, nil
	}

	targetPath := adapter.ProjectConfigFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	m, err := i.merge(adapter.ID(), projectDir, targetPath, domain.ApplyPolicy{})
	if managed.Unwritable(err) {
		return nil, nil
	}
	if err != nil || m.existing == nil {
		return []domain.VerifyResult{{
			Check:   "settings-file-exists",
			Passed:  false,
			Message: fmt.Sprintf("settings file not found: %s", targetPath),
		}}, nil
	}
	results := []domain.VerifyResult{{Check: "settings-file-exists", Passed: true}}
	if m.current() {
		results = append(results, domain.VerifyResult{
			Check:  "settings-keys-current",
			Passed: true,
		})
	} else {
		results = append(results, domain.VerifyResult{
			Check:   "settings-keys-current",
			Passed:  false,
			Message: "managed settings keys do not match expected values",
		})
	}
	if note := m.keptNote(targetPath); note != "" {
		results = append(results, domain.VerifyResult{
			Check:     "settings-keys-kept",
			Passed:    true,
			Severity:  domain.SeverityWarning,
			Component: string(domain.ComponentSettings),
			Message:   note,
		})
	}
	return results, nil
}

// RenderWithConsent returns the content that Apply writes for action under policy.
func (i *Installer) RenderWithConsent(action domain.PlannedAction, policy domain.ApplyPolicy) ([]byte, error) {
	m, err := i.merge(action.Agent, i.projectDir, action.TargetPath, policy)
	if err != nil {
		return nil, err
	}
	return m.render(action.Agent, action.ProjectDir, action.TargetPath, m.doc)
}

// RenderContent returns the content that Apply would write for the given action,
// without performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	m, err := i.merge(action.Agent, i.projectDir, action.TargetPath, domain.ApplyPolicy{})
	if err != nil || !m.declared && m.current() {
		return nil, err
	}
	doc := maps.Clone(m.doc)
	for _, c := range m.conflicts {
		doc[c.Key] = c.IncomingValue
	}
	return m.render(action.Agent, action.ProjectDir, action.TargetPath, doc)
}

// managedKeysMatch checks whether all managed settings keys in the document
// match the expected values.
func managedKeysMatch(doc map[string]interface{}, expected map[string]interface{}) bool {
	for key, expectedVal := range expected {
		actualVal, exists := doc[key]
		if !exists {
			return false
		}
		// Compare via JSON serialization for deep equality.
		expectedJSON, _ := json.Marshal(expectedVal)
		actualJSON, _ := json.Marshal(actualVal)
		if string(expectedJSON) != string(actualJSON) {
			return false
		}
	}
	return true
}
