package permissions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// metaKey is injected as a sibling key to mark that SquadAI manages this
// permissions block. It is used for drift detection and clean removal.
const metaKey = "_squadai_permissions"

// metaValue is the value written to the meta key — acts as a version marker.
const metaValue = "managed"

// denyPaths lists file patterns that should be denied for reading.
var denyPaths = []string{
	"./.env*",
	"**/secrets/**",
	"**/.aws/credentials",
	"**/.ssh/id_*",
}

// confirmCommands lists Bash patterns that require user confirmation before
// execution.
var confirmCommands = []string{
	"git push --force*",
	"git push -f*",
	"git rebase*",
	"rm -rf /*",
	"rm -rf ~*",
	"sudo rm*",
	"dd if=*",
}

// Installs made before per-path records name these keys whole; removal then
// strips only the overlay entries the file still holds with the overlay value.
func init() {
	for _, agent := range []domain.AgentID{domain.AgentClaudeCode, domain.AgentOpenCode, domain.AgentVSCodeCopilot} {
		for key, overlay := range overlayForAgent(agent) {
			if _, isMap := overlay.(map[string]any); isMap {
				managed.RegisterLegacyOwnership(key, metaKey, func(current any) [][]string {
					return overlayPathsIn(overlay, current)
				})
			}
		}
	}
}

// Installer implements domain.ComponentInstaller for the permissions component.
// It merges a security overlay into each supported adapter's project settings
// file (deep-merge, preserving user keys).
type Installer struct {
	projectDir string
}

// New returns a new permissions Installer.
func New() *Installer {
	return &Installer{}
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentPermissions
}

// Plan computes what actions are needed for the permissions component on the
// given adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	i.projectDir = projectDir

	if !adapter.SupportsComponent(domain.ComponentPermissions) {
		return nil, nil
	}
	if overlayForAgent(adapter.ID()) == nil {
		return nil, nil
	}

	targetPath := settingsPath(adapter, projectDir)
	if targetPath == "" {
		return nil, nil
	}

	agentID := string(adapter.ID())
	actionID := agentID + "-permissions"

	existing, err := fileutil.ReadJSONFile(targetPath)
	if err != nil {
		return nil, fmt.Errorf("permissions plan read %s: %w", targetPath, err)
	}

	if existing != nil && hasPermissionsMarker(existing) {
		return []domain.PlannedAction{
			{
				ID:          actionID,
				Agent:       adapter.ID(),
				Component:   domain.ComponentPermissions,
				Action:      domain.ActionSkip,
				TargetPath:  targetPath,
				Description: "permissions overlay already present",
			},
		}, nil
	}

	action := domain.ActionUpdate
	if existing == nil {
		action = domain.ActionCreate
	}

	return []domain.PlannedAction{
		{
			ID:          actionID,
			Agent:       adapter.ID(),
			Component:   domain.ComponentPermissions,
			Action:      action,
			TargetPath:  targetPath,
			Description: planDescription(adapter.ID(), existing),
		},
	}, nil
}

// Apply executes a single planned action for the permissions component.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	before, merged, err := i.merge(action)
	if err != nil {
		return err
	}
	if merged == nil {
		return nil
	}
	content, err := marshalSettings(merged)
	if err != nil {
		return err
	}

	dir := filepath.Dir(action.TargetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create permissions dir: %w", err)
	}

	if _, err := fileutil.WriteAtomic(action.TargetPath, content, 0644); err != nil {
		return fmt.Errorf("write permissions: %w", err)
	}

	// Track managed keys in the centralized sidecar for clean removal.
	if i.projectDir != "" {
		relPath, err := filepath.Rel(i.projectDir, action.TargetPath)
		if err != nil {
			relPath = action.TargetPath
		}
		// The file is shared with other components (MCP, plugins, hooks), so
		// keep the keys they recorded; replacing the list drops their ownership.
		existing, err := managed.ReadManagedKeys(i.projectDir, relPath)
		if err != nil {
			return fmt.Errorf("read permissions managed keys sidecar: %w", err)
		}
		managedKeys := existing
		for _, k := range managedKeyNames(action.Agent) {
			if !slices.Contains(managedKeys, k) {
				managedKeys = append(managedKeys, k)
			}
		}
		if err := managed.WriteManagedKeys(i.projectDir, relPath, managedKeys); err != nil {
			return fmt.Errorf("write permissions managed keys sidecar: %w", err)
		}
		// The user may own these keys too, so record only what this merge added,
		// or record their previous value when a non-map key was already set.
		for k := range overlayForAgent(action.Agent) {
			if _, isMap := merged[k].(map[string]any); isMap {
				if err := managed.AddManagedPaths(i.projectDir, relPath, k, addedPaths(before[k], merged[k])); err != nil {
					return fmt.Errorf("write permissions managed paths sidecar: %w", err)
				}
				continue
			}
			if prev, existed := before[k]; existed {
				if err := managed.RecordRestoreValue(i.projectDir, relPath, k, prev); err != nil {
					return fmt.Errorf("write permissions restore value sidecar: %w", err)
				}
			}
		}
	}

	return nil
}

// Verify checks that the permissions overlay is present in the settings file.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if !adapter.SupportsComponent(domain.ComponentPermissions) {
		return nil, nil
	}
	if overlayForAgent(adapter.ID()) == nil {
		return nil, nil
	}

	targetPath := settingsPath(adapter, projectDir)
	if targetPath == "" {
		return nil, nil
	}

	existing, err := fileutil.ReadJSONFile(targetPath)
	if err != nil || existing == nil {
		return []domain.VerifyResult{
			{
				Check:     "permissions-overlay-present",
				Passed:    false,
				Severity:  domain.SeverityWarning,
				Component: string(domain.ComponentPermissions),
				Message:   fmt.Sprintf("permissions settings file not found: %s", targetPath),
			},
		}, nil
	}

	if !hasPermissionsMarker(existing) {
		return []domain.VerifyResult{
			{
				Check:     "permissions-overlay-present",
				Passed:    false,
				Severity:  domain.SeverityWarning,
				Component: string(domain.ComponentPermissions),
				Message:   fmt.Sprintf("security permissions overlay missing from %s", targetPath),
			},
		}, nil
	}

	return []domain.VerifyResult{
		{
			Check:    "permissions-overlay-present",
			Passed:   true,
			Severity: domain.SeverityInfo,
		},
	}, nil
}

// Strip removes the permissions overlay keys from the settings file at path.
// It is idempotent — if the overlay is not present, it returns nil.
func Strip(settingsFilePath string, agentID domain.AgentID) error {
	existing, err := fileutil.ReadJSONFile(settingsFilePath)
	if err != nil || existing == nil {
		return nil
	}

	switch agentID {
	case domain.AgentClaudeCode:
		delete(existing, "permissions")
	case domain.AgentOpenCode:
		delete(existing, "permission")
	case domain.AgentVSCodeCopilot:
		delete(existing, "chat.tools.autoApprove")
		delete(existing, "files.readonlyInclude")
	default:
		return nil
	}

	delete(existing, metaKey)

	if len(existing) == 0 {
		// Nothing left — remove the file entirely to avoid empty JSON cruft.
		if err := os.Remove(settingsFilePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove empty permissions file: %w", err)
		}
		return nil
	}

	data, err := json.MarshalIndent(existing, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal stripped permissions: %w", err)
	}
	data = append(data, '\n')

	if _, err := fileutil.WriteAtomic(settingsFilePath, data, 0644); err != nil {
		return fmt.Errorf("write stripped permissions: %w", err)
	}

	return nil
}

// RenderContent returns the JSON content the installer would write without
// performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	return i.buildContent(action)
}

// buildContent computes the merged JSON content for the given action.
func (i *Installer) buildContent(action domain.PlannedAction) ([]byte, error) {
	_, merged, err := i.merge(action)
	if err != nil || merged == nil {
		return nil, err
	}
	return marshalSettings(merged)
}

// merge returns the settings file as read (before) and with the overlay merged
// in, or a nil merged map when the agent has no overlay.
func (i *Installer) merge(action domain.PlannedAction) (before, merged map[string]any, err error) {
	before, err = fileutil.ReadJSONFile(action.TargetPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", action.TargetPath, err)
	}

	overlay := overlayForAgent(action.Agent)
	if overlay == nil {
		return before, nil, nil
	}

	// The merge helpers build new maps, so a shallow copy keeps before intact.
	existing := make(map[string]interface{}, len(before)+len(overlay)+1)
	for k, v := range before {
		existing[k] = v
	}

	// Deep-merge: our keys are set, user keys outside our namespace are preserved.
	for k, v := range overlay {
		switch k {
		case "permissions":
			// Claude: merge deny/ask arrays — append our entries if user already
			// has a permissions block so user customizations are preserved.
			existing[k] = mergeClaudePermissions(existing[k], v)
		case "permission":
			// OpenCode: merge nested bash/read maps.
			existing[k] = mergeOpenCodePermission(existing[k], v)
		case "files.readonlyInclude":
			existing[k] = mergeMissing(existing[k], v)
		default:
			existing[k] = v
		}
	}

	existing[metaKey] = metaValue
	return before, existing, nil
}

func marshalSettings(doc map[string]any) ([]byte, error) {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal permissions: %w", err)
	}
	return append(data, '\n'), nil
}

// addedPaths lists what after holds that before did not, as sidecar paths:
// object children by key down to the leaves, and string array elements by
// value. A user entry equal to an overlay entry is therefore never claimed.
func addedPaths(before, after any) [][]string {
	out := [][]string{}
	var walk func(b, a any, path []string)
	walk = func(b, a any, path []string) {
		switch av := a.(type) {
		case map[string]any:
			bm, wasMap := b.(map[string]any)
			if len(av) == 0 && !wasMap && len(path) > 0 {
				out = append(out, path)
			}
			for k, v := range av {
				walk(bm[k], v, append(slices.Clone(path), k))
			}
		case []any:
			bs, wasSlice := b.([]any)
			if len(av) == 0 && !wasSlice && len(path) > 0 {
				out = append(out, path)
			}
			for _, e := range av {
				if s, ok := e.(string); ok && !slices.Contains(bs, any(s)) {
					out = append(out, append(slices.Clone(path), s))
				}
			}
		default:
			if !reflect.DeepEqual(b, a) && len(path) > 0 {
				out = append(out, path)
			}
		}
	}
	walk(before, after, nil)
	slices.SortFunc(out, func(x, y []string) int { return slices.Compare(x, y) })
	return out
}

// overlayPathsIn lists, as sidecar paths, the overlay entries current holds
// with the overlay's own value: string array elements by value, other leaves
// by deep equality.
func overlayPathsIn(overlay, current any) [][]string {
	out := [][]string{}
	var walk func(o, c any, path []string)
	walk = func(o, c any, path []string) {
		switch ov := o.(type) {
		case map[string]any:
			cm, _ := c.(map[string]any)
			for k, v := range ov {
				if cv, ok := cm[k]; ok {
					walk(v, cv, append(slices.Clone(path), k))
				}
			}
		case []any:
			cs, _ := c.([]any)
			for _, e := range ov {
				if s, ok := e.(string); ok && slices.Contains(cs, any(s)) {
					out = append(out, append(slices.Clone(path), s))
				}
			}
		default:
			if len(path) > 0 && reflect.DeepEqual(o, c) {
				out = append(out, path)
			}
		}
	}
	walk(overlay, current, nil)
	slices.SortFunc(out, func(x, y []string) int { return slices.Compare(x, y) })
	return out
}

// overlayForAgent returns the per-agent permissions overlay map, or nil if the
// agent is not supported.
func overlayForAgent(id domain.AgentID) map[string]interface{} {
	switch id {
	case domain.AgentClaudeCode:
		deny := make([]interface{}, len(denyPaths))
		for i, p := range denyPaths {
			deny[i] = "Read(" + p + ")"
		}
		ask := make([]interface{}, len(confirmCommands))
		for i, c := range confirmCommands {
			ask[i] = "Bash(" + c + ")"
		}
		return map[string]interface{}{
			"permissions": map[string]interface{}{
				"deny": deny,
				"ask":  ask,
			},
		}

	case domain.AgentOpenCode:
		bash := make(map[string]interface{}, len(confirmCommands))
		for _, c := range confirmCommands {
			bash[c] = "ask"
		}
		read := make(map[string]interface{}, len(denyPaths))
		for _, p := range denyPaths {
			read[p] = "deny"
		}
		return map[string]interface{}{
			"permission": map[string]interface{}{
				"bash": bash,
				"read": read,
			},
		}

	case domain.AgentVSCodeCopilot:
		readonlyInclude := map[string]interface{}{}
		for _, p := range denyPaths {
			readonlyInclude[p] = true
		}
		return map[string]interface{}{
			"chat.tools.autoApprove": false,
			"files.readonlyInclude":  readonlyInclude,
		}

	default:
		// Cursor and Windsurf: no supported permissions schema in v1.
		return nil
	}
}

// managedKeyNames returns the top-level JSON keys managed by this installer
// for a given agent.
func managedKeyNames(id domain.AgentID) []string {
	switch id {
	case domain.AgentClaudeCode:
		return []string{"permissions", metaKey}
	case domain.AgentOpenCode:
		return []string{"permission", metaKey}
	case domain.AgentVSCodeCopilot:
		return []string{"chat.tools.autoApprove", "files.readonlyInclude", metaKey}
	default:
		return nil
	}
}

// settingsPath returns the project settings file path for a given adapter.
// It re-uses the adapter's ProjectConfigFile path which is already per-agent
// in the adapter layer.
func settingsPath(adapter domain.Adapter, projectDir string) string {
	return adapter.ProjectConfigFile(projectDir)
}

// hasPermissionsMarker returns true if the document contains the squadai meta
// key, indicating our overlay is already present.
func hasPermissionsMarker(doc map[string]interface{}) bool {
	v, ok := doc[metaKey]
	if !ok {
		return false
	}
	s, _ := v.(string)
	return s == metaValue
}

// mergeClaudePermissions merges the existing Claude permissions block with
// our overlay, appending our entries if not already present.
func mergeClaudePermissions(existing interface{}, overlay interface{}) interface{} {
	overlayMap, ok := overlay.(map[string]interface{})
	if !ok {
		return overlay
	}
	existingMap, ok := existing.(map[string]interface{})
	if !ok {
		return overlay
	}

	result := make(map[string]interface{}, len(existingMap))
	for k, v := range existingMap {
		result[k] = v
	}

	for key, overlayVal := range overlayMap {
		overlaySlice, isSlice := toStringSlice(overlayVal)
		if !isSlice {
			result[key] = overlayVal
			continue
		}
		existingSlice, _ := toStringSlice(result[key])
		merged := appendMissing(existingSlice, overlaySlice)
		out := make([]interface{}, len(merged))
		for i, s := range merged {
			out[i] = s
		}
		result[key] = out
	}
	return result
}

// planDescription builds the plan action description, naming any user values
// that Apply will overwrite (old -> new) or keep untouched as scalars.
func planDescription(agent domain.AgentID, existing map[string]interface{}) string {
	const base = "merge security permissions overlay"
	if existing == nil {
		return base
	}
	overlay := overlayForAgent(agent)
	if overlay == nil {
		return base
	}

	keys := make([]string, 0, len(overlay))
	for k := range overlay {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	var notes []string
	for _, k := range keys {
		overlayVal := overlay[k]
		cur, exists := existing[k]
		if !exists {
			continue
		}
		switch k {
		case "permission":
			if cur == nil {
				continue
			}
			curMap, isMap := cur.(map[string]interface{})
			if !isMap {
				notes = append(notes, fmt.Sprintf("permission=%v kept (scalar value)", cur))
				continue
			}
			overlayMap, _ := overlayVal.(map[string]interface{})
			sections := make([]string, 0, len(overlayMap))
			for sec := range overlayMap {
				sections = append(sections, sec)
			}
			slices.Sort(sections)
			for _, sec := range sections {
				secVal, ok := curMap[sec]
				if !ok || secVal == nil {
					continue
				}
				if _, isMap := secVal.(map[string]interface{}); !isMap {
					notes = append(notes, fmt.Sprintf("permission.%s=%v kept (scalar value)", sec, secVal))
				}
			}
		default:
			if _, isMap := overlayVal.(map[string]interface{}); isMap {
				continue
			}
			if !reflect.DeepEqual(cur, overlayVal) {
				notes = append(notes, fmt.Sprintf("%s: %v -> %v", k, cur, overlayVal))
			}
		}
	}
	if len(notes) == 0 {
		return base
	}
	return fmt.Sprintf("%s (%s)", base, strings.Join(notes, ", "))
}

// mergeOpenCodePermission merges the existing OpenCode permission block with
// our overlay, preserving user entries and appending missing ones. Scalar
// values (e.g. "permission": "ask" or "permission": {"bash": "ask"}) are kept
// as-is rather than replaced with a map.
func mergeOpenCodePermission(existing interface{}, overlay interface{}) interface{} {
	overlayMap, ok := overlay.(map[string]interface{})
	if !ok {
		return overlay
	}
	if existing == nil {
		return overlay
	}
	existingMap, ok := existing.(map[string]interface{})
	if !ok {
		return existing
	}

	result := make(map[string]interface{}, len(existingMap))
	for k, v := range existingMap {
		result[k] = v
	}

	for section, overlaySection := range overlayMap {
		overlaySec, ok := overlaySection.(map[string]interface{})
		if !ok {
			result[section] = overlaySection
			continue
		}
		var existingSec map[string]interface{}
		if cur, exists := result[section]; exists && cur != nil {
			var isMap bool
			existingSec, isMap = cur.(map[string]interface{})
			if !isMap {
				continue
			}
		}
		merged := make(map[string]interface{}, len(existingSec)+len(overlaySec))
		for k, v := range existingSec {
			merged[k] = v
		}
		for k, v := range overlaySec {
			if _, exists := merged[k]; !exists {
				merged[k] = v
			}
		}
		result[section] = merged
	}
	return result
}

// mergeMissing adds the overlay's children that existing lacks, keeping every
// child existing already has.
func mergeMissing(existing, overlay interface{}) interface{} {
	overlayMap, ok := overlay.(map[string]interface{})
	if !ok {
		return overlay
	}
	existingMap, ok := existing.(map[string]interface{})
	if !ok {
		return overlay
	}
	result := make(map[string]interface{}, len(existingMap)+len(overlayMap))
	for k, v := range overlayMap {
		result[k] = v
	}
	for k, v := range existingMap {
		result[k] = v
	}
	return result
}

// toStringSlice converts an interface{} to []string, handling []interface{}.
func toStringSlice(v interface{}) ([]string, bool) {
	switch val := v.(type) {
	case []string:
		return val, true
	case []interface{}:
		out := make([]string, 0, len(val))
		for _, item := range val {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// appendMissing appends entries from src to dst that are not already present.
func appendMissing(dst, src []string) []string {
	set := make(map[string]bool, len(dst))
	for _, s := range dst {
		set[s] = true
	}
	result := make([]string, len(dst), len(dst)+len(src))
	copy(result, dst)
	for _, s := range src {
		if !set[s] {
			result = append(result, s)
			set[s] = true
		}
	}
	return result
}
