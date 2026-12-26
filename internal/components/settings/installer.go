package settings

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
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
		for _, key := range slices.Sorted(maps.Keys(m.doc)) {
			if !managedKeysMatch(m.existing, map[string]any{key: m.doc[key]}) {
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
// settings into the target file using user-wins semantics — any top-level
// key SquadAI has never claimed is preserved on disk unless the active
// ApplyPolicy grants overwrite consent for that key.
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
	if i.projectDir == "" {
		return nil
	}
	if len(m.claimed) > 0 {
		if err := managed.ClaimKeys(i.projectDir, action.TargetPath, m.claimed); err != nil {
			return fmt.Errorf("write managed keys sidecar: %w", err)
		}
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
	return i.recordParts(action.TargetPath, m)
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
		if main >= 0 && out[main].Action == domain.ActionSkip {
			out[main].Action, out[main].Description = domain.ActionUpdate, "update managed settings keys"
		}
	}
	return out
}

// partKeys are the keys that the settings share with other components and with
// the user, so that they own single parts of them.
func partKeys(agent domain.AgentID) []string {
	if agent != domain.AgentClaudeCode {
		return nil
	}
	return []string{"env", "hooks", "permissions"}
}

type merge struct {
	existing, doc map[string]any
	declared      bool
	conflicts     []fileutil.MergeConflict
	claimed       []string // keys written as a whole
	parts         managed.SettingsMerge
}

func (m merge) nothingToSay() bool { return !m.declared && len(m.parts.Values) == 0 }

// current reports whether the file holds what the setup asks for. A conflict is
// a value that is not what the setup asks for.
func (m merge) current() bool {
	return len(m.conflicts) == 0 && len(m.existing) == len(m.doc) && managedKeysMatch(m.existing, m.doc)
}

func (m merge) keptNote(path string) string {
	if len(m.parts.Kept) == 0 {
		return ""
	}
	return fmt.Sprintf("%s keeps your own %s, so SquadAI left its own out", path, listed(m.parts.Kept))
}

func (m merge) unsureNote(path string) string {
	if len(m.parts.Unsure) == 0 {
		return ""
	}
	return fmt.Sprintf("%s keeps %s: the setup does not ask for it, but SquadAI cannot tell whether it is yours", path, listed(m.parts.Unsure))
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
	whole, owned, err := i.incoming(agent, projectDir, path, existing)
	if err != nil {
		return merge{}, err
	}
	overrides := policy.EffectiveOverrides(path, slices.Concat(slices.Collect(maps.Keys(whole)), partKeys(agent)))
	doc, conflicts, claimed, err := fileutil.MergeJSON(existing, whole, owned, overrides)
	if err != nil {
		return merge{}, err
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	m := merge{existing: existing, doc: doc, declared: len(i.adapterSettings[string(agent)]) > 0, conflicts: conflicts, claimed: claimed}
	m.parts, err = managed.MergeSettings(projectDir, path, partKeys(agent), i.adapterSettings[string(agent)], existing, managed.SettingsOptions{
		Overwrite: overrides,
		Elsewhere: func(text string) bool { return text == claude.AgentTeamsEnvVar || hooks.MentionsOwned([]byte(text)) },
	})
	if err != nil {
		return merge{}, fmt.Errorf("read what the settings set: %w", err)
	}
	for key, value := range m.parts.Values {
		if value == nil {
			delete(m.doc, key)
		} else {
			m.doc[key] = value
		}
	}
	return m, problem
}

// incoming returns the top-level keys to write as a whole for agent, and those
// of them that SquadAI may replace in the file at path.
func (i *Installer) incoming(agent domain.AgentID, projectDir, path string, existing map[string]any) (keys map[string]any, owned []string, err error) {
	keys = maps.Clone(i.adapterSettings[string(agent)])
	maps.DeleteFunc(keys, func(key string, _ any) bool { return slices.Contains(partKeys(agent), key) })
	if agent == domain.AgentOpenCode && len(keys) > 0 {
		keys["$schema"] = "https://opencode.ai/config.json"
	}
	if projectDir == "" {
		return keys, nil, nil
	}
	keys, owned, err = managed.ShareKeys(projectDir, path, keys, existing)
	if err != nil {
		return nil, nil, fmt.Errorf("read managed keys sidecar: %w", err)
	}
	return keys, owned, nil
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

// RenderContent returns the content that Apply would write for the given action,
// without performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	m, err := i.merge(action.Agent, i.projectDir, action.TargetPath, domain.ApplyPolicy{})
	if err != nil || !m.declared && m.current() {
		return nil, err
	}
	for _, c := range m.conflicts {
		m.doc[c.Key] = c.IncomingValue
	}
	return fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, m.doc)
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
