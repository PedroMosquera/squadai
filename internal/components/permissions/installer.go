package permissions

import (
	"encoding/json"
	"fmt"
	"maps"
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
			} else {
				managed.RegisterRestorable(key)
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

	before, merged, content, err := i.merge(action)
	if err != nil {
		return err
	}
	if merged == nil {
		return nil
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
		for k, v := range overlayForAgent(action.Agent) {
			if _, isMap := v.(map[string]any); isMap {
				if err := managed.AddManagedPaths(i.projectDir, relPath, k, addedPaths(before[k], merged[k])); err != nil {
					return fmt.Errorf("write permissions managed paths sidecar: %w", err)
				}
				continue
			}
			if slices.Contains(existing, k) {
				// A previous apply owns this key, so its current value is SquadAI's
				// own. Recording it would restore SquadAI's value as the user's.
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

	data, err := fileutil.MarshalForFile(settingsFilePath, existing)
	if err != nil {
		return fmt.Errorf("marshal stripped permissions: %w", err)
	}

	if _, err := fileutil.WriteAtomic(settingsFilePath, data, 0644); err != nil {
		return fmt.Errorf("write stripped permissions: %w", err)
	}

	return nil
}

// RenderContent returns the JSON content the installer would write without
// performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	_, _, content, err := i.merge(action)
	return content, err
}

// merge returns the settings file as read (before), with the overlay merged in, and that result
// rendered. before spells out OpenCode's single-word permissions; merged is nil without an overlay.
func (i *Installer) merge(action domain.PlannedAction) (before, merged map[string]any, content []byte, err error) {
	before, err = fileutil.ReadJSONFile(action.TargetPath)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read %s: %w", action.TargetPath, err)
	}
	order, err := fileutil.ReadFileKeyOrder(action.TargetPath)
	if err != nil {
		return nil, nil, nil, err
	}

	overlay := overlayForAgent(action.Agent)
	if overlay == nil {
		return before, nil, nil, nil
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
			user, merged := mergeOpenCodePermission(existing[k], v, order.Child(k))
			if _, present := before[k]; present {
				before[k] = user
			}
			existing[k] = merged
		case "files.readonlyInclude":
			existing[k] = mergeMissing(existing[k], v)
		default:
			existing[k] = v
		}
	}

	existing[metaKey] = metaValue
	content, err = order.Marshal(existing)
	if err != nil {
		return nil, nil, nil, err
	}
	return before, existing, content, nil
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
// that Apply keeps and any scalar values that Apply overwrites.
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
				// OpenCode reads a single word as the rule for "*".
				notes = append(notes, fmt.Sprintf("permission=%s kept (single word = rule for \"*\")", jsonNote(cur)))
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
					notes = append(notes, fmt.Sprintf("permission.%s=%s kept (single word = rule for \"*\")", sec, jsonNote(secVal)))
				}
			}
		default:
			if _, isMap := overlayVal.(map[string]interface{}); isMap {
				continue
			}
			if !reflect.DeepEqual(cur, overlayVal) {
				notes = append(notes, fmt.Sprintf("%s: %s -> %s", k, jsonNote(cur), jsonNote(overlayVal)))
			}
		}
	}
	if len(notes) == 0 {
		return base
	}
	return fmt.Sprintf("%s (%s)", base, strings.Join(notes, ", "))
}

// jsonNote renders one config value for the plan description: a single line
// with control characters escaped.
func jsonNote(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// openCodeVersion is how one major version of OpenCode reads its permission file: 2 renamed
// bash to shell and treats a backslash as a slash.
type openCodeVersion int

func (v openCodeVersion) section(name string) string {
	if v == 2 && name == "bash" {
		return "shell"
	}
	return name
}

func (v openCodeVersion) glob(pattern string) string {
	if v == 2 {
		return strings.ReplaceAll(pattern, `\`, "/")
	}
	return pattern
}

// mergeOpenCodePermission adds the overlay's rules without weakening a deny: OpenCode applies the
// last match. user is existing with each word it had to extend spelled out as rules.
func mergeOpenCodePermission(existing, overlay any, order *fileutil.KeyOrder) (user, merged any) {
	permission := openCodeSection(existing, order)
	sections := make(map[string]map[string]any, len(permission))
	for name, value := range permission {
		sections[name] = openCodeSection(value, order.Child(name))
	}
	before, after := make(map[string]any), make(map[string]any)
	maps.Copy(before, permission)
	maps.Copy(after, permission)

	changed := false
	overlaySections, _ := overlay.(map[string]any)
	for section, value := range overlaySections {
		overlayRules, _ := value.(map[string]any)
		targets := []string{section}
		if shell := slices.Index(order.Keys(), "shell"); section == "bash" && shell >= 0 {
			targets = append(targets, "shell")
			if !slices.Contains(order.Keys(), section) {
				order.Insert(shell, section) // ahead of shell, so that it cannot override it
			}
		}
		for _, target := range targets {
			extended := make(map[string]any)
			maps.Copy(extended, sections[target])
			places := make(map[int][]string)
			for pattern, effect := range overlayRules {
				if at, ok := placeRule(sections, order, target, pattern, effect); ok {
					extended[pattern] = effect
					places[at] = append(places[at], pattern)
				}
			}
			if len(places) == 0 {
				continue
			}
			for _, at := range slices.Backward(slices.Sorted(maps.Keys(places))) {
				order.Child(target).Insert(at, slices.Sorted(slices.Values(places[at]))...)
			}
			if sections[target] != nil {
				before[target] = sections[target]
			}
			after[target] = extended
			changed = true
		}
	}
	if !changed {
		return existing, existing
	}
	return before, after
}

// openCodeSection returns a permission value as rules by key. A single word means a rule for "*".
func openCodeSection(value any, order *fileutil.KeyOrder) map[string]any {
	if word, ok := value.(string); ok {
		order.Insert(0, "*")
		return map[string]any{"*": word}
	}
	rules, _ := value.(map[string]any)
	return rules
}

// placeRule returns how many of target's rules pattern goes after: up to the last that covers it,
// in the version where that comes first. ok is false when the user already decided pattern, when a
// deny covers it in every version, or when an ask would weaken a deny in one of them.
func placeRule(sections map[string]map[string]any, order *fileutil.KeyOrder, target, pattern string, want any) (at int, ok bool) {
	at = len(sections[target])
	for _, v := range []openCodeVersion{1, 2} {
		place, denied, weakens, reached := 0, false, false, false
		for _, name := range order.Keys() {
			reached = reached || name == target
			if !covers(v.section(name), v.section(target)) {
				continue
			}
			for i, glob := range order.Child(name).Keys() {
				effect, isRule := sections[name][glob].(string)
				switch {
				case !isRule:
				case glob == pattern && (name == target || effect != want):
					return 0, false
				case covers(v.glob(glob), v.glob(pattern)):
					denied = effect == "deny"
					weakens = denied && (!reached || name == target)
					if name == target {
						place = i + 1
					}
				case !reached && effect == "deny" && overlaps(v.glob(glob), v.glob(pattern)):
					weakens = true
				}
			}
		}
		if want == "ask" && weakens {
			return 0, false
		}
		ok = ok || !denied
		at = min(at, place)
	}
	return at, ok
}

// covers reports whether the glob broad matches everything narrow matches. It can miss a pair,
// which makes the overlay rule weaker or leaves it out.
func covers(broad, narrow string) bool { return compareGlobs(broad, narrow, false) }

// overlaps reports whether some string matches both globs. b has no "?".
func overlaps(a, b string) bool { return compareGlobs(a, b, true) }

// compareGlobs matches a against b. A "*" in b stands for any text when expand is set, and
// otherwise for itself, which only a "*" in a matches.
func compareGlobs(a, b string, expand bool) bool {
	next, cur := make([]bool, len(b)+1), make([]bool, len(b)+1) // next[j]: a[i+1:] matches b[j:]
	for i := len(a); i >= 0; i-- {
		for j := len(b); j >= 0; j-- {
			switch {
			case i == len(a) && j == len(b):
				cur[j] = true
			case i < len(a) && a[i] == '*':
				cur[j] = next[j] || j < len(b) && cur[j+1]
			case j < len(b) && b[j] == '*':
				cur[j] = expand && (cur[j+1] || i < len(a) && next[j])
			default:
				cur[j] = i < len(a) && j < len(b) && (a[i] == b[j] || a[i] == '?') && next[j+1]
			}
		}
		next, cur = cur, next
	}
	return next[0]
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
