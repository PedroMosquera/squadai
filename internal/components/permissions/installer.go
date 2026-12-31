package permissions

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// metaKey is injected as a sibling key to mark that SquadAI manages this
// permissions block. It is used for drift detection and clean removal.
const metaKey = "_squadai_permissions"

// metaValue is the value written to the meta key — acts as a version marker.
const metaValue = "managed"

func init() {
	managed.RegisterOwnEntries("files.readonlyInclude", func(_ managed.ProjectSetup, path []string, value any) bool {
		return len(path) == 1 && value == true && slices.Contains(denyPaths, path[0])
	})
	openCode := openCodeRules()
	managed.RegisterOwnEntries("permission", func(_ managed.ProjectSetup, path []string, effect any) bool {
		section := path[0]
		if section == "shell" {
			section = "bash" // the overlay goes under both names
		}
		return len(path) == 2 && effect != nil && valueIn(openCode, []string{section, path[1]}) == effect
	})
	claude := addedPaths(nil, overlayForAgent(domain.AgentClaudeCode)["permissions"])
	managed.RegisterOwnEntries("permissions", func(_ managed.ProjectSetup, path []string, _ any) bool {
		return len(path) == 2 && isAmong(claude, path[0], path[1])
	})
}

// denyPaths lists file patterns that should be denied for reading, as Claude Code and VS Code
// read them.
var denyPaths = []string{
	"./.env*",
	"**/secrets/**",
	"**/.aws/credentials",
	"**/.ssh/id_*",
}

// retired are the rules for OpenCode that only earlier versions wrote.
var retired = [][]string{{"read", "./.env*"}}

// openCodeRules returns the rules that some version of SquadAI writes for OpenCode.
func openCodeRules() map[string]any {
	rules, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	for _, path := range retired {
		setRule(rules, path, "deny")
	}
	return rules
}

// firstOpenCodeRules returns those of the versions that recorded no single rule. Any
// other rule in their files is the user's.
func firstOpenCodeRules() map[string]any {
	rules, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	delete(rules, "read")
	for _, glob := range denyPaths {
		setRule(rules, []string{"read", glob}, "deny")
	}
	return rules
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

// A record can name these keys whole: that of a plain value, and any made before
// per-path records. Removal then strips only what still has the overlay value.
func init() {
	for _, agent := range []domain.AgentID{domain.AgentClaudeCode, domain.AgentOpenCode, domain.AgentVSCodeCopilot} {
		for key, overlay := range overlayForAgent(agent) {
			if agent == domain.AgentOpenCode {
				overlay = firstOpenCodeRules()
			}
			managed.RegisterLegacyOwnership(key, metaKey, func(current any) [][]string {
				if _, isMap := overlay.(map[string]any); !isMap && reflect.DeepEqual(overlay, current) {
					return [][]string{{}}
				}
				return overlayPathsIn(overlay, current)
			})
		}
	}
}

// Installer implements domain.ComponentInstaller for the permissions component.
// It merges a security overlay into each supported adapter's project settings
// file (deep-merge, preserving user keys).
type Installer struct {
	homeDir    string
	projectDir string
	declared   map[string]domain.AdapterConfig
}

// New returns a new permissions Installer.
func New() *Installer {
	return &Installer{}
}

// Declared tells i which settings the setup asks for. A rule among them stays, also when it is
// one of the overlay that would go.
func (i *Installer) Declared(adapters map[string]domain.AdapterConfig) {
	i.declared = adapters
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentPermissions
}

// Plan computes what actions are needed for the permissions component on the
// given adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	i.homeDir, i.projectDir = homeDir, projectDir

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

	existing, err := readSettings(projectDir, targetPath, adapter.ID())
	if err != nil && !managed.Unwritable(err) {
		return nil, fmt.Errorf("permissions plan read %s: %w", targetPath, err)
	}
	missing, against, orderErr := i.missingRules(projectDir, existing, targetPath, adapter.ID())
	if orderErr != nil {
		return nil, orderErr
	}

	action := domain.PlannedAction{
		ID:          actionID,
		Agent:       adapter.ID(),
		Component:   domain.ComponentPermissions,
		Action:      domain.ActionUpdate,
		TargetPath:  targetPath,
		Description: planDescription(adapter.ID(), existing, orderOf(projectDir, targetPath)),
	}
	switch {
	case err != nil:
		action.Unmet = missing
	case existing == nil:
		action.Action = domain.ActionCreate
	case hasPermissionsMarker(existing) && len(missing)+len(against) == 0:
		action.Action, action.Description = domain.ActionSkip, "permissions overlay already present"+keptNotes(adapter.ID(), existing, orderOf(projectDir, targetPath))
	}
	if err != nil {
		return []domain.PlannedAction{managed.LeaveAsIs(action, err)}, nil
	}
	if action, err = i.withhold(action, existing, orderOf(projectDir, targetPath)); err != nil {
		return nil, err
	}
	return []domain.PlannedAction{action}, nil
}

// readSettings is fileutil.ReadJSONFile, with a *fileutil.JSONProblem also for
// a file whose permissions have a shape that no rule can be added to.
func readSettings(projectDir, path string, agent domain.AgentID) (map[string]any, error) {
	doc, err := fileutil.ReadJSONTarget(projectDir, path)
	if err != nil {
		return doc, err
	}
	if why := noRoom(doc, agent); why != "" {
		return doc, &fileutil.JSONProblem{Reason: why}
	}
	return doc, nil
}

// After returns action, one of Plan, for a file that gets content first. The settings can
// drop a rule and leave room for one of the overlay, or add one that it has to respect.
func (i *Installer) After(action domain.PlannedAction, content []byte) (domain.PlannedAction, error) {
	if action.NeedsYes() {
		action = action.AfterYes()
	}
	doc, err := fileutil.DecodeJSONObject(content)
	if action.Stays() || err != nil {
		return action, nil // Apply says what is wrong with the file
	}
	order := fileutil.ReadKeyOrder(content)
	missing, against, err := i.missingFrom(i.projectDir, doc, order, action.TargetPath, action.Agent)
	if err != nil {
		return action, err
	}
	if len(missing)+len(against) > 0 {
		if action.Action == domain.ActionSkip {
			action.Action = domain.ActionUpdate
		}
		action.Description = planDescription(action.Agent, doc, order)
	}
	if action, err = i.withhold(action, doc, order); err != nil {
		return action, err
	}
	return i.uncovers(action, doc, order)
}

// orderOf returns the order of the file at path, or an empty one when it cannot be read.
func orderOf(projectDir, path string) *fileutil.KeyOrder {
	if order, _ := fileutil.ReadFileKeyOrder(projectDir, path); order != nil {
		return order
	}
	return &fileutil.KeyOrder{}
}

// missingRules names what the overlay would add to doc, read from path, and the
// rules of an earlier apply that would go. The user can already have decided a rule
// in another way, which counts as there.
func (i *Installer) missingRules(projectDir string, doc map[string]any, path string, agent domain.AgentID) (missing, against []string, err error) {
	order, err := fileutil.ReadFileKeyOrder(projectDir, path)
	if err != nil && !managed.Unwritable(err) {
		return nil, nil, err
	}
	return i.missingFrom(projectDir, doc, order, path, agent)
}

func (i *Installer) missingFrom(projectDir string, doc map[string]any, order *fileutil.KeyOrder, path string, agent domain.AgentID) (missing, against []string, err error) {
	before, merged, gone, err := i.withOverlay(projectDir, path, doc, order.Clone(), agent)
	if err != nil {
		return nil, nil, err
	}
	for _, rule := range gone {
		against = append(against, strings.Join(append([]string{"permission"}, rule...), " "))
	}
	for _, key := range slices.Sorted(maps.Keys(overlayForAgent(agent))) {
		if merged[key] == nil {
			continue // what the user has leaves no place for any of it
		}
		if _, isMap := merged[key].(map[string]any); !isMap {
			if _, set := doc[key]; !set {
				missing = append(missing, fmt.Sprintf("%s: %v", key, merged[key]))
			}
			continue
		}
		for _, path := range addedPaths(before[key], merged[key]) {
			missing = append(missing, strings.Join(append([]string{key}, path...), " "))
		}
	}
	return missing, against, nil
}

// chosenByUser lists the settings with a single value that the user set to
// another one than SquadAI would.
func chosenByUser(doc map[string]any, agent domain.AgentID) []string {
	var keys []string
	for key, overlay := range overlayForAgent(agent) {
		if _, isMap := overlay.(map[string]any); isMap {
			continue
		}
		if value, set := doc[key]; set && !reflect.DeepEqual(value, overlay) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// weakRule is a rule that lets more through than one of SquadAI's.
type weakRule struct {
	name string
	is   any
	// instead says which rule of SquadAI's it stands for, or how to write an idle one
	// where that is safe to say.
	instead string
	idle    bool // it matches no file
}

// weakRules finds the rules in doc that are weaker than SquadAI's for the very
// same pattern, and those that OpenCode reads after one of SquadAI's and that
// decide in its place. A stricter one is no reason to say anything.
func weakRules(doc map[string]any, order *fileutil.KeyOrder, agent domain.AgentID) []weakRule {
	var found []weakRule
	compare := func(where string, rules, wanted any) {
		has, _ := rules.(map[string]any)
		wants, _ := wanted.(map[string]any)
		for _, pattern := range slices.Sorted(maps.Keys(wants)) {
			is, set := has[pattern]
			if want := wants[pattern]; set && (want == true && is != true || managed.RuleStrength(is) < managed.RuleStrength(want)) {
				found = append(found, weakRule{name: where + " " + jsonNote(pattern), is: is, instead: jsonNote(want)})
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(overlayForAgent(agent))) {
		overlay, _ := overlayForAgent(agent)[key].(map[string]any)
		if agent != domain.AgentOpenCode {
			compare(key, doc[key], overlay)
			continue
		}
		sections, _ := doc[key].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(sections)) {
			for _, tool := range slices.Sorted(maps.Keys(overlay)) {
				if name == tool || SameTool(name, tool) {
					compare(key+"."+name, sections[name], overlay[tool])
				}
			}
		}
		found = append(found, overruling(key, inOrder(doc[key], order.Child(key)), overlay)...)
	}
	return found
}

// overruling finds those of rules that decide about something that an earlier,
// stricter one of overlay is for: all of it, its plainest form or a part of it. It
// also finds the user's rules that match no file.
func overruling(key string, rules []rule, overlay map[string]any) []weakRule {
	wanted := func(r rule) any {
		for tool, patterns := range overlay {
			if want := openCodeSection(patterns, &fileutil.KeyOrder{})[r.glob]; want != nil && (tool == r.section || SameTool(tool, r.section)) {
				return want
			}
		}
		return nil
	}
	var found []weakRule
	for i, later := range rules {
		if wanted(later) != nil {
			continue
		}
		if glob, dotted := strings.CutPrefix(later.glob, "./"); dotted && later.section == "read" {
			if isAmong(retired, later.section, later.glob) && later.effect == "deny" {
				continue
			}
			idle := weakRule{name: key + "." + later.section + " " + jsonNote(later.glob), idle: true}
			if without := (rule{later.section, strings.ToLower(glob), later.effect}); wanted(without) == nil && !opensMore(without, overlay) {
				idle.instead = jsonNote(glob)
			}
			found = append(found, idle)
			continue
		}
		var over []string
		for _, r := range rules[:i] {
			plain := strings.ReplaceAll(r.glob, "*", "")
			if want := wanted(r); want != nil && managed.RuleStrength(r.effect) >= managed.RuleStrength(want) && later.lifts(r) &&
				(Covers(later.glob, plain) || Covers(r.glob, later.glob)) {
				over = append(over, fmt.Sprintf("%s for %s", jsonNote(r.effect), jsonNote(r.glob)))
			}
		}
		if len(over) == 0 {
			continue
		}
		instead := over[0]
		if more := len(over) - 1; more > 0 {
			instead = fmt.Sprintf("%s and %d more", instead, more)
		}
		found = append(found, weakRule{name: key + "." + later.section + " " + jsonNote(later.glob), is: later.effect, instead: instead})
	}
	return found
}

// opensMore reports whether r would lift a rule of overlay for more than an exception
// from it, or matches no file either. OpenCode 2 can ignore letter case, so r is in lower case.
func opensMore(r rule, overlay map[string]any) bool {
	if r.glob == "" || strings.HasPrefix(r.glob, "./") {
		return true
	}
	for glob, effect := range openCodeSection(overlay[r.section], &fileutil.KeyOrder{}) {
		own, _ := effect.(string)
		if r.lifts(rule{r.section, glob, own}) && !Covers(glob, r.glob) {
			return true
		}
	}
	return false
}

func planDescription(agent domain.AgentID, doc map[string]any, order *fileutil.KeyOrder) string {
	return "merge security permissions overlay" + keptNotes(agent, doc, order)
}

// keptNotes names the values of the user's that decide in place of the overlay
// or together with it, or returns "".
func keptNotes(agent domain.AgentID, doc map[string]any, order *fileutil.KeyOrder) string {
	var notes []string
	for _, key := range chosenByUser(doc, agent) {
		notes = append(notes, fmt.Sprintf("%s=%s kept, you set it yourself", key, jsonNote(doc[key])))
	}
	for _, r := range weakRules(doc, order, agent) {
		if r.idle {
			note := r.name + " matches no file"
			if r.instead != "" {
				note += ", write it as " + r.instead
			}
			notes = append(notes, note)
			continue
		}
		notes = append(notes, fmt.Sprintf("%s=%s kept, SquadAI would set %s", r.name, jsonNote(r.is), r.instead))
	}
	if agent == domain.AgentOpenCode {
		for _, tool := range switchedOff(doc, order) {
			notes = append(notes, fmt.Sprintf("tools.%s=false kept, you set it yourself", tool))
		}
		word := func(name string, value any) {
			if _, isWord := value.(string); isWord {
				notes = append(notes, fmt.Sprintf("%s=%s kept as the rule for \"*\"", name, jsonNote(value)))
			}
		}
		word("permission", doc["permission"])
		sections, _ := overlayForAgent(agent)["permission"].(map[string]any)
		current, _ := doc["permission"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(sections)) {
			word("permission."+name, current[name])
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, ", ") + ")"
}

// jsonNote renders a value on one line, with what a terminal acts on escaped.
func jsonNote(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%q", fmt.Sprint(v))
	}
	var b strings.Builder
	for _, r := range string(data) {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// noRoom says why the overlay cannot go into doc without replacing a value of
// the user's, or "" when it can.
func noRoom(doc map[string]any, agent domain.AgentID) string {
	for _, key := range slices.Sorted(maps.Keys(overlayForAgent(agent))) {
		sections, isMap := overlayForAgent(agent)[key].(map[string]any)
		if !isMap || doc[key] == nil {
			continue
		}
		_, isWord := doc[key].(string)
		if isWord && agent == domain.AgentOpenCode {
			continue
		}
		current, isMap := doc[key].(map[string]any)
		if !isMap {
			return fmt.Sprintf("%q is not an object", key)
		}
		for _, name := range slices.Sorted(maps.Keys(sections)) {
			value := current[name]
			_, isList := value.([]any)
			_, isMap := value.(map[string]any)
			_, isWord := value.(string)
			switch sections[name].(type) {
			case []any:
				if value != nil && !isList {
					return fmt.Sprintf("%q under %q is not a list", name, key)
				}
			case map[string]any:
				if value != nil && !isMap && !isWord {
					return fmt.Sprintf("%q under %q is not an object", name, key)
				}
			}
		}
	}
	return ""
}

// Apply executes a single planned action for the permissions component.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	before, merged, gone, content, err := i.merge(action)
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

	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, content, 0644); err != nil {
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
		older := make(map[string][][]string)
		for k := range overlayForAgent(action.Agent) {
			if older[k], err = managed.OlderPaths(i.projectDir, relPath, k, before[k]); err != nil {
				return fmt.Errorf("read what an older version set: %w", err)
			}
		}
		if len(gone) > 0 {
			if err := managed.ForgetPaths(i.projectDir, relPath, "permission", gone); err != nil {
				return fmt.Errorf("forget the rules that left the file: %w", err)
			}
		}
		managedKeys := existing
		for _, k := range managedKeyNames(action.Agent) {
			_, isMap := merged[k].(map[string]any)
			if _, users := before[k]; users && !isMap && k != metaKey {
				continue
			}
			if !slices.Contains(managedKeys, k) {
				managedKeys = append(managedKeys, k)
			}
		}
		if err := managed.WriteManagedKeys(i.projectDir, relPath, managedKeys); err != nil {
			return fmt.Errorf("write permissions managed keys sidecar: %w", err)
		}
		// The user may own these keys too, so record only what this merge added.
		for k, v := range overlayForAgent(action.Agent) {
			if _, isMap := v.(map[string]any); !isMap {
				continue
			}
			if merged[k] == nil {
				if err := managed.ForgetKeys(i.projectDir, relPath, k); err != nil {
					return fmt.Errorf("forget the rules that left the file: %w", err)
				}
				continue
			}
			// A rule that the settings declare too has to outlive their wish for it.
			others, err := managed.WithoutSettings(i.projectDir, relPath, k, before[k])
			if err != nil {
				return fmt.Errorf("read what the settings set: %w", err)
			}
			own := append(addedPaths(before[k], merged[k]), addedPaths(nil, v)...)
			paths := slices.DeleteFunc(addedPaths(others, merged[k]), func(p []string) bool {
				return !slices.ContainsFunc(own, func(q []string) bool { return slices.Equal(p, q) })
			})
			if err := managed.AddManagedPaths(i.projectDir, relPath, k, append(paths, older[k]...)); err != nil {
				return fmt.Errorf("write permissions managed paths sidecar: %w", err)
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

	existing, err := readSettings(projectDir, targetPath, adapter.ID())
	if managed.Unwritable(err) {
		left, err := i.VerifyLeft(adapter, homeDir, projectDir)
		return append(SetByUser(projectDir, targetPath, adapter.ID()), left...), err
	}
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

	missing, against, err := i.missingRules(projectDir, existing, targetPath, adapter.ID())
	if err != nil {
		return nil, err
	}
	present := domain.VerifyResult{Check: "permissions-overlay-present", Passed: true, Severity: domain.SeverityInfo}
	if len(missing) > 0 || !hasPermissionsMarker(existing) {
		present.Passed, present.Severity = false, domain.SeverityWarning
		present.Message = fmt.Sprintf("security permissions overlay missing from %s", targetPath)
		if len(missing) > 0 {
			present.Message += ": " + strings.Join(missing, ", ")
		}
	}
	if len(against) > 0 {
		goes := fmt.Sprintf("%s has rules of SquadAI's that the next apply takes out: %s", targetPath, strings.Join(against, ", "))
		if present.Message != "" {
			goes = present.Message + "; " + goes
		}
		present.Passed, present.Severity, present.Message = false, domain.SeverityWarning, goes
	}
	results := append([]domain.VerifyResult{present}, SetByUser(projectDir, targetPath, adapter.ID())...)
	left, err := i.VerifyLeft(adapter, homeDir, projectDir)
	return append(results, left...), err
}

// VerifyLeft checks the rules that are in the settings file, also when the setup does without the
// permissions, because they stay there.
func (i *Installer) VerifyLeft(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if adapter.ID() != domain.AgentOpenCode {
		return nil, nil
	}
	i.homeDir, i.projectDir = homeDir, projectDir
	path := settingsPath(adapter, projectDir)
	doc, err := readSettings(projectDir, path, adapter.ID())
	if err != nil && !managed.Unwritable(err) || doc == nil {
		return nil, nil // a file that cannot be read has no rules to compare
	}
	return i.weakenedByOurs(path, doc)
}

// SetByUser warns about each setting in the file at path that has one value, and
// there another one of the user's than SquadAI would set, and about each rule that
// is weaker than SquadAI's.
func SetByUser(projectDir, path string, agent domain.AgentID) []domain.VerifyResult {
	doc, err := readSettings(projectDir, path, agent)
	if err != nil && !managed.Unwritable(err) {
		return nil
	}
	var results []domain.VerifyResult
	for _, key := range chosenByUser(doc, agent) {
		value, _ := json.Marshal(doc[key])
		results = append(results, domain.VerifyResult{
			Check:     "permissions-set-by-user",
			Passed:    true,
			Severity:  domain.SeverityWarning,
			Component: string(domain.ComponentPermissions),
			Message:   fmt.Sprintf("%s keeps your own %s: %s (SquadAI would set %v)", path, key, value, overlayForAgent(agent)[key]),
		})
	}
	for _, r := range weakRules(doc, orderOf(projectDir, path), agent) {
		message := fmt.Sprintf("%s has %s: %s, which lets more through than SquadAI's own rule, %s", path, r.name, jsonNote(r.is), r.instead)
		if r.idle {
			message = fmt.Sprintf("%s has %s, which matches no file, because OpenCode compares with the path from the project on", path, r.name)
			if r.instead != "" {
				message += fmt.Sprintf(". Write it as %s below SquadAI's rules", r.instead)
			}
		}
		results = append(results, domain.VerifyResult{
			Check:     "permissions-weaker-rule",
			Passed:    true,
			Severity:  domain.SeverityWarning,
			Component: string(domain.ComponentPermissions),
			Message:   message,
		})
	}
	return results
}

// Strip removes the permissions overlay keys from the settings file at path.
// It is idempotent — if the overlay is not present, it returns nil.
func Strip(projectDir, settingsFilePath string, agentID domain.AgentID) error {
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
		if err := fileutil.Remove(projectDir, settingsFilePath); err != nil {
			return fmt.Errorf("remove empty permissions file: %w", err)
		}
		return nil
	}

	data, err := fileutil.MarshalForFile(projectDir, settingsFilePath, existing)
	if err != nil {
		return fmt.Errorf("marshal stripped permissions: %w", err)
	}

	if _, err := fileutil.WriteAtomic(projectDir, settingsFilePath, data, 0644); err != nil {
		return fmt.Errorf("write stripped permissions: %w", err)
	}

	return nil
}

// RenderContent returns the JSON content the installer would write without
// performing the write. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	_, _, _, content, err := i.merge(action)
	return content, err
}

// merge returns the settings file as read (before), with the overlay merged in, and that result
// rendered. before spells out OpenCode's single-word permissions; merged is nil when there is no
// overlay or no room for it. gone are the rules of an earlier apply that it leaves out.
func (i *Installer) merge(action domain.PlannedAction) (before, merged map[string]any, gone [][]string, content []byte, err error) {
	before, err = readSettings(action.ProjectDir, action.TargetPath, action.Agent)
	if managed.Unwritable(err) {
		return before, nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("read %s: %w", action.TargetPath, err)
	}
	order, err := fileutil.ReadFileKeyOrder(action.ProjectDir, action.TargetPath)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if overlayForAgent(action.Agent) == nil {
		return before, nil, nil, nil, nil
	}
	before, merged, gone, err = i.withOverlay(i.projectDir, action.TargetPath, before, order, action.Agent)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	merged[metaKey] = metaValue
	content, err = order.Marshal(merged)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return before, merged, gone, content, nil
}

// RenderOver is RenderContent for a file that gets content first.
func (i *Installer) RenderOver(action domain.PlannedAction, content []byte) ([]byte, error) {
	doc, err := fileutil.DecodeJSONObject(content)
	if err != nil {
		return nil, err
	}
	order := fileutil.ReadKeyOrder(content)
	_, merged, _, err := i.withOverlay(i.projectDir, action.TargetPath, doc, order, action.Agent)
	if err != nil {
		return nil, err
	}
	merged[metaKey] = metaValue
	return order.Marshal(merged)
}

// withOverlay returns doc, read from path, with the overlay merged in, and order follows. before
// is doc with OpenCode's words spelled out. gone are rules of an earlier apply that go.
func (i *Installer) withOverlay(projectDir, path string, doc map[string]any, order *fileutil.KeyOrder, agent domain.AgentID) (before, merged map[string]any, gone [][]string, err error) {
	overlay := overlayForAgent(agent)
	before = maps.Clone(doc)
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
			tools := toolSwitches{switches(doc["tools"]), order.Child("tools").Keys()}
			asked, _ := i.declared[string(agent)].Settings[k].(map[string]any)
			current, _ := doc[k].(map[string]any)
			own, err := managed.OwnPaths(projectDir, path, k, doc[k])
			if err != nil {
				return nil, nil, nil, fmt.Errorf("read which rules are SquadAI's: %w", err)
			}
			own = slices.DeleteFunc(own, func(path []string) bool {
				return len(path) == 2 && reflect.DeepEqual(valueIn(asked, path), valueIn(current, path))
			})
			gone = slices.DeleteFunc(slices.Clone(own), func(path []string) bool { return !isAmong(retired, path[0], path[1]) })
			if len(gone) > 0 {
				rest, places := withoutRules(current, order.Child(k), gone)
				existing[k], *order.Child(k) = rest, *places
			}
			if len(tools.words) > 0 {
				left, more := tools.without(existing[k], order.Child(k), own)
				if existing[k], gone = left, append(more, gone...); left == nil {
					delete(existing, k)
				}
			}
			user, merged := mergeOpenCodePermission(existing[k], v, order.Child(k), tools)
			if _, present := before[k]; present {
				before[k] = user
			}
			existing[k] = merged
			if len(tools.words) > 0 {
				// The settings have planned already, and would only see with the next apply what goes here.
				own = append(own, addedPaths(user, merged)...)
				moved, next, more, err := GiveWay(merged, asked, order.Child(k), own)
				if err != nil {
					return nil, nil, nil, err
				}
				if next != nil {
					existing[k], *order.Child(k) = moved, *next
					gone = append(gone, slices.DeleteFunc(more, func(path []string) bool { return valueIn(current, path) == nil })...)
				}
			}
			for _, rules := range []map[string]any{before, existing} {
				if rules[k] == nil {
					delete(rules, k)
				}
			}
		case "files.readonlyInclude":
			existing[k] = mergeMissing(existing[k], v)
		default:
			if _, set := existing[k]; !set {
				existing[k] = v
			}
		}
	}

	return before, existing, gone, nil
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
			// OpenCode compares with the path from the project on, and "**/" needs a folder in it.
			name := strings.TrimPrefix(strings.TrimPrefix(p, "./"), "**/")
			read[name], read["**/"+name] = "deny", "deny"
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
		rules, isSlice := overlayVal.([]interface{})
		if !isSlice {
			result[key] = overlayVal
			continue
		}
		existing, _ := result[key].([]interface{})
		merged := slices.Clone(existing)
		for _, rule := range rules {
			if !slices.ContainsFunc(merged, func(e any) bool { return reflect.DeepEqual(e, rule) }) {
				merged = append(merged, rule)
			}
		}
		result[key] = merged
	}
	return result
}

// openCodeVersion is how one major version of OpenCode reads its permission file: 2 has other
// names for some tools.
type openCodeVersion int

// versionsWith returns the versions that have a tool with this name.
func versionsWith(name string) []openCodeVersion {
	if name == "shell" {
		return []openCodeVersion{2}
	}
	return []openCodeVersion{1, 2}
}

func (v openCodeVersion) section(name string) string {
	if v == 2 {
		return managed.ToolOf(name)
	}
	return name
}

// switched returns the section that a switch with this name stands for.
func (v openCodeVersion) switched(name string) string {
	if v == 1 && (name == "write" || name == "patch") {
		return "edit"
	}
	return name
}

// slashes returns pattern as OpenCode compares it.
func slashes(pattern string) string {
	return strings.ReplaceAll(pattern, `\`, "/")
}

// toolSwitches is what "tools" in an OpenCode file switches on and off, as the word of a rule
// for the whole tool. OpenCode reads it ahead of "permission".
type toolSwitches struct {
	words map[string]any
	order []string
}

func switches(tools any) map[string]any {
	named, _ := tools.(map[string]any)
	words := make(map[string]any, len(named))
	for name, on := range named {
		switch on {
		case true:
			words[name] = "allow"
		case false:
			words[name] = "deny"
		}
	}
	return words
}

// switchedOff names the switch for each tool of the overlay that "tools" in doc has off.
func switchedOff(doc map[string]any, order *fileutil.KeyOrder) []string {
	words := switches(doc["tools"])
	sections, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	var names []string
	for _, section := range slices.Sorted(maps.Keys(sections)) {
		last := ""
		for _, name := range order.Child("tools").Keys() {
			if words[name] != nil && coversSection(name, section) {
				last = name
			}
		}
		if words[last] == "deny" && !slices.Contains(names, last) {
			names = append(names, last)
		}
	}
	return names
}

// without takes those of own, rules of the overlay in permission, out of it that cover only
// what the switches then deny in both versions. It returns nil when nothing is left.
func (t toolSwitches) without(permission any, order *fileutil.KeyOrder, own [][]string) (left any, gone [][]string) {
	current, isMap := permission.(map[string]any)
	if !isMap {
		return permission, nil
	}
	gone = slices.DeleteFunc(slices.Clone(own), func(path []string) bool {
		return len(path) != 2 || valueIn(current, path) == nil
	})
	// One that stays can keep a switch from counting, and then others have to stay too.
	for {
		rest, places := withoutRules(current, order, gone)
		stay := func(path []string) bool { return !t.deny(rest, places, path[0], path[1]) }
		if !slices.ContainsFunc(gone, stay) {
			if *order = *places; len(gone) == 0 {
				return permission, nil
			} else if len(rest) == 0 {
				return nil, gone
			}
			return rest, gone
		}
		gone = slices.DeleteFunc(gone, stay)
	}
}

// withoutRules returns permission without the rules at paths and the sections that leaves
// empty, and its order.
func withoutRules(permission map[string]any, order *fileutil.KeyOrder, paths [][]string) (map[string]any, *fileutil.KeyOrder) {
	rest, places := maps.Clone(permission), order.Clone()
	for _, path := range paths {
		section, there := rest[path[0]].(map[string]any)
		if !there {
			continue
		}
		section = maps.Clone(section)
		delete(section, path[1])
		places.Child(path[0]).Remove(path[1])
		if rest[path[0]] = section; len(section) == 0 {
			delete(rest, path[0])
			places.Remove(path[0])
		}
	}
	return rest, places
}

// deny reports whether a switch, or a rule of permission, denies all that pattern covers in the
// section name, in both versions.
func (t toolSwitches) deny(permission map[string]any, order *fileutil.KeyOrder, name, pattern string) bool {
	order = order.Clone()
	sections := make(map[string]map[string]any, len(permission))
	for name, value := range permission {
		sections[name] = openCodeSection(value, order.Child(name))
	}
	return !slices.ContainsFunc(versionsWith(name), func(v openCodeVersion) bool {
		denied := false
		for _, under := range v.read(sections, order, t) {
			if !Covers(v.section(under.name), v.section(name)) {
				continue
			}
			for _, glob := range under.globs {
				effect, isRule := under.rules[glob].(string)
				switch {
				case !isRule:
				case effect == "deny":
					denied = denied || Covers(slashes(glob), slashes(pattern))
				case overlaps(slashes(glob), slashes(pattern)):
					denied = false
				}
			}
		}
		return !denied
	})
}

// overruled reports whether version 1 reads a rule for the whole tool after the switch name, which
// then decides nothing.
func (t toolSwitches) overruled(sections map[string]map[string]any, order *fileutil.KeyOrder, name string) bool {
	behind := false
	for _, under := range openCodeVersion(1).read(sections, order, t) {
		if behind && Covers(under.name, name) && slices.ContainsFunc(under.globs, func(glob string) bool { return Covers(glob, "*") }) {
			return true
		}
		behind = behind || under.name == name
	}
	return false
}

// rulesUnder is what OpenCode reads under one name, in "tools" or in "permission".
type rulesUnder struct {
	name     string
	globs    []string
	rules    map[string]any
	isSwitch bool
}

// read lists the rules as v reads them. Version 1 replaces a switch by the rules for that very name.
func (v openCodeVersion) read(sections map[string]map[string]any, order *fileutil.KeyOrder, tools toolSwitches) []rulesUnder {
	var out []rulesUnder
	replaced := make(map[string]bool)
	under := func(name string) rulesUnder {
		return rulesUnder{name: name, globs: order.Child(name).Keys(), rules: sections[name]}
	}
	for _, name := range tools.order {
		switch {
		case tools.words[name] == nil:
		case v == 1 && sections[name] != nil:
			out, replaced[name] = append(out, under(name)), true
		default:
			out = append(out, rulesUnder{name, []string{"*"}, map[string]any{"*": tools.words[name]}, true})
		}
	}
	for _, name := range order.Keys() {
		if !replaced[name] {
			out = append(out, under(name))
		}
	}
	return out
}

// mergeOpenCodePermission adds the overlay's rules without weakening a deny: OpenCode applies the
// last match. user is existing with each word it had to extend spelled out as rules.
func mergeOpenCodePermission(existing, overlay any, order *fileutil.KeyOrder, tools toolSwitches) (user, merged any) {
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
				if at, ok := placeRule(sections, order, tools, target, pattern, effect); ok {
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

// GiveWay moves the asks of the overlay in recorded to where they do not stand
// against a rule of declared, which can also have the same ask: then it is no rule of
// the overlay. OpenCode applies the last match. It takes out those
// with no such place and returns them as gone. The rules have the order next then,
// which is nil when rules can stay as they are.
func GiveWay(rules, declared any, order *fileutil.KeyOrder, recorded [][]string) (moved any, next *fileutil.KeyOrder, gone [][]string, err error) {
	current, _ := rules.(map[string]any)
	asks := slices.DeleteFunc(slices.Clone(recorded), func(path []string) bool {
		return len(path) != 2 || valueIn(current, path) != "ask" || asksFor(declared, path) || !decides(declared, path[0], path[1])
	})
	if len(asks) == 0 {
		return rules, nil, nil, nil
	}
	if keys := order.Keys(); slices.Index(keys, "shell") < slices.Index(keys, "bash") {
		// Behind shell none of them has a place. Without a rule of the user they all go ahead of it.
		var all [][]string
		bash, _ := current["bash"].(map[string]any)
		for glob, effect := range bash {
			if effect == "ask" && isAmong(recorded, "bash", glob) {
				all = append(all, []string{"bash", glob})
			}
		}
		if slices.Contains(keys, "shell") && len(all) == len(bash) {
			asks = append(slices.DeleteFunc(asks, func(path []string) bool { return path[0] == "bash" }), all...)
		}
	}
	left, own := make(map[string]any), make(map[string]any)
	for name, value := range current {
		section, isMap := value.(map[string]any)
		if isMap {
			section = maps.Clone(section)
			maps.DeleteFunc(section, func(glob string, _ any) bool { return isAmong(asks, name, glob) })
			value = section
		}
		if !isMap || len(section) > 0 {
			left[name] = value
		}
	}
	for _, path := range asks {
		if path[0] == "shell" {
			path = []string{"bash", path[1]} // which goes under both names, as in the overlay
		}
		setRule(own, path, "ask")
	}
	if next, err = reordered(order, left); err != nil {
		return nil, nil, nil, err
	}
	_, merged := mergeOpenCodePermission(left, own, next, toolSwitches{})
	placed, _ := merged.(map[string]any)
	for _, path := range asks {
		if valueIn(placed, path) == "ask" {
			setRule(left, path, "ask")
		} else {
			gone = append(gone, path)
		}
	}
	stays := func(path []string) bool {
		return slices.Equal(rulesBefore(left, next, path, recorded), rulesBefore(rules, order, path, recorded))
	}
	if len(gone) == 0 && !slices.ContainsFunc(asks, func(path []string) bool { return !stays(path) }) {
		return rules, nil, nil, nil
	}
	if next, err = reordered(next, left); err != nil {
		return nil, nil, nil, err
	}
	return left, next, gone, nil
}

// reordered returns the order in which order writes rules.
func reordered(order *fileutil.KeyOrder, rules map[string]any) (*fileutil.KeyOrder, error) {
	text, err := order.Marshal(rules)
	return fileutil.ReadKeyOrder(text), err
}

func setRule(rules map[string]any, path []string, effect string) {
	section, _ := rules[path[0]].(map[string]any)
	if section == nil {
		section = make(map[string]any)
		rules[path[0]] = section
	}
	section[path[1]] = effect
}

func isAmong(paths [][]string, section, pattern string) bool {
	return slices.ContainsFunc(paths, func(path []string) bool { return slices.Equal(path, []string{section, pattern}) })
}

func valueIn(rules map[string]any, path []string) any {
	section, _ := rules[path[0]].(map[string]any)
	return section[path[1]]
}

// rulesBefore lists the rules for a command of path that OpenCode reads ahead of it, but those in skip.
func rulesBefore(rules any, order *fileutil.KeyOrder, path []string, skip [][]string) []string {
	sections, _ := rules.(map[string]any)
	var before []string
	for _, name := range order.Keys() {
		if sections[name] == nil || !coversSection(name, path[0]) {
			continue
		}
		section, isMap := sections[name].(map[string]any)
		if !isMap {
			before = append(before, name)
			continue
		}
		for _, glob := range order.Child(name).Keys() {
			if name == path[0] && glob == path[1] {
				return before
			}
			if section[glob] != nil && !isAmong(skip, name, glob) && Overlap(glob, path[1]) {
				before = append(before, name+" "+glob)
			}
		}
	}
	return before
}

// coversSection reports whether the rules under name are for section, in a version of OpenCode.
func coversSection(name, section string) bool {
	return slices.ContainsFunc([]openCodeVersion{1, 2}, func(v openCodeVersion) bool { return Covers(v.section(name), v.section(section)) })
}

// asksFor reports whether rules have the very ask at path, under either name of its tool.
func asksFor(rules any, path []string) bool {
	sections, _ := rules.(map[string]any)
	for name := range sections {
		if (name == path[0] || SameTool(name, path[0])) && valueIn(sections, []string{name, path[1]}) == "ask" {
			return true
		}
	}
	return false
}

// decides reports whether rules allow or deny something that pattern matches in section.
func decides(rules any, section, pattern string) bool {
	for name, value := range openCodeSection(rules, &fileutil.KeyOrder{}) {
		for glob, effect := range openCodeSection(value, &fileutil.KeyOrder{}) {
			if effect != "ask" && coversSection(name, section) && Overlap(glob, pattern) {
				return true
			}
		}
	}
	return false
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
// deny covers it in every version with the tool, or when an ask would weaken a deny in one of them.
func placeRule(sections map[string]map[string]any, order *fileutil.KeyOrder, tools toolSwitches, target, pattern string, want any) (at int, ok bool) {
	if tools.words[target] == "deny" && len(sections[target]) == 0 && !tools.overruled(sections, order, target) {
		return 0, false // a first rule would replace the switch in version 1
	}
	at = len(sections[target])
	for _, v := range versionsWith(target) {
		place, denied, weakens, reached := 0, false, false, false
		for _, under := range v.read(sections, order, tools) {
			isTarget := under.name == target && !under.isSwitch
			reached = reached || isTarget || v == 1 && under.name == target // whose place the rules take
			if !Covers(v.section(under.name), v.section(target)) {
				continue
			}
			for i, glob := range under.globs {
				effect, isRule := under.rules[glob].(string)
				switch {
				case glob == pattern && isTarget:
					return 0, false
				case !isRule:
				case glob == pattern && effect != want:
					return 0, false
				case Covers(slashes(glob), slashes(pattern)):
					denied = effect == "deny"
					weakens = denied && (!reached || isTarget)
					if isTarget {
						place = i + 1
					}
				case !reached && effect == "deny" && overlaps(slashes(glob), slashes(pattern)):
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

// Covers reports whether the glob broad matches everything narrow matches. It can miss a pair.
func Covers(broad, narrow string) bool {
	return !slices.ContainsFunc(readings(narrow), func(narrow string) bool {
		return !slices.ContainsFunc(readings(broad), func(broad string) bool { return compareGlobs(broad, narrow, false) })
	})
}

// readings returns the globs that pattern stands for: in OpenCode a " *" at its end can match nothing.
func readings(pattern string) []string {
	if start, optional := strings.CutSuffix(pattern, " *"); optional {
		return []string{pattern, start}
	}
	return []string{pattern}
}

// SameTool reports whether two different names of a section are for one tool.
func SameTool(a, b string) bool {
	return a != b && openCodeVersion(2).section(a) == openCodeVersion(2).section(b)
}

// Overlap reports whether some command matches both patterns, in a version of OpenCode.
func Overlap(a, b string) bool {
	return overlaps(a, b) || overlaps(slashes(a), slashes(b))
}

// Weakens reports whether the rules under the name section, read after those
// under other, let something through or ask about it that a deny of other that is
// not in own forbids. It says no when the other way round a rule of rules would
// be the one to lose.
func Weakens(section string, rules any, other string, otherRules, own any) bool {
	if section == other || !coversSection(other, section) {
		return false
	}
	flat := func(rules any) map[string]any { return openCodeSection(rules, &fileutil.KeyOrder{}) }
	loses := func(rules, later, except map[string]any, least int) bool {
		for glob, effect := range rules {
			strength := managed.RuleStrength(effect)
			for pattern, weaker := range later {
				if strength >= least && managed.RuleStrength(weaker) < strength && managed.RuleStrength(except[glob]) < strength && Overlap(glob, pattern) {
					return true
				}
			}
		}
		return false
	}
	return loses(flat(otherRules), flat(rules), flat(own), managed.RuleStrength("deny")) && !loses(flat(rules), flat(otherRules), flat(otherRules), 0)
}

// RuleSet is what one object of an OpenCode file says about tools: the whole file or a role.
type RuleSet struct {
	// Tools and Rules are its "tools" and "permission".
	Tools, Rules any
	// Order is that of the object.
	Order *fileutil.KeyOrder
	// OwnTools and OwnRules hold what of them does not come from the user.
	OwnTools, OwnRules []any
}

type placedRule struct {
	rule
	set      int
	isSwitch bool
}

// Lifts reports whether a rule of the user in before gets a weaker one behind it in
// the last set of after that was not there. OpenCode reads one set after the other and
// applies the last match. Both have the same sets.
func Lifts(before, after []RuleSet) bool {
	was, is := allInOrder(before), allInOrder(after)
	last := len(after) - 1
	for i, r := range is {
		at := slices.Index(was, r)
		if at < 0 || after[r.set].owns(r) {
			continue
		}
		for _, later := range is[i+1:] {
			asWeak := func(q placedRule) bool {
				return q.set == last && q.isSwitch == later.isSwitch && q.section == later.section && q.glob == later.glob &&
					managed.RuleStrength(q.effect) <= managed.RuleStrength(later.effect)
			}
			if later.set == last && later.lifts(r.rule) && !slices.ContainsFunc(was[at+1:], asWeak) {
				return true
			}
		}
	}
	// OpenCode 1 replaces a switch by the first rules for that very name.
	for _, r := range was {
		name := openCodeVersion(1).switched(r.section)
		if r.set == last && r.isSwitch && r.effect == "deny" && !after[last].owns(r) && !before[last].has(name) &&
			after[last].has(name) && !slices.Contains(is, placedRule{rule{name, r.glob, r.effect}, last, false}) {
			return true
		}
	}
	return false
}

func allInOrder(sets []RuleSet) (all []placedRule) {
	for i, set := range sets {
		for _, isSwitch := range []bool{true, false} {
			rules, order := any(switches(set.Tools)), set.Order.Child("tools")
			if !isSwitch {
				rules, order = set.Rules, set.Order.Child("permission")
			}
			for _, r := range inOrder(rules, order) {
				all = append(all, placedRule{r, i, isSwitch})
			}
		}
	}
	return all
}

func (s RuleSet) has(section string) bool {
	return openCodeSection(s.Rules, &fileutil.KeyOrder{})[section] != nil
}

// owns reports whether r, one of s, is in what does not come from the user.
func (s RuleSet) owns(r placedRule) bool {
	own := s.OwnRules
	if r.isSwitch {
		own = s.OwnTools
	}
	return slices.ContainsFunc(own, func(rules any) bool {
		sections, _ := rules.(map[string]any)
		if r.isSwitch {
			return sections[r.section] != nil
		}
		return openCodeSection(sections[r.section], &fileutil.KeyOrder{})[r.glob] != nil
	})
}

type rule struct{ section, glob, effect string }

func (r rule) lifts(other rule) bool {
	return managed.RuleStrength(r.effect) < managed.RuleStrength(other.effect) && Overlap(r.glob, other.glob) &&
		(coversSection(r.section, other.section) || coversSection(other.section, r.section))
}

// inOrder lists the rules of a permission value as OpenCode reads them.
func inOrder(permission any, order *fileutil.KeyOrder) []rule {
	order = order.Clone()
	var rules []rule
	sections := openCodeSection(permission, order)
	for _, name := range asEntries(order) {
		globs := order.Child(name)
		section := openCodeSection(sections[name], globs)
		for _, glob := range asEntries(globs) {
			if effect, isRule := section[glob].(string); isRule {
				rules = append(rules, rule{name, glob, effect})
			}
		}
	}
	return rules
}

// asEntries returns the keys of order as a JavaScript program lists them: whole numbers first and
// by size, and without "__proto__".
func asEntries(order *fileutil.KeyOrder) []string {
	place := func(key string) uint64 {
		if n, err := strconv.ParseUint(key, 10, 32); err == nil && strconv.FormatUint(n, 10) == key {
			return n
		}
		return math.MaxUint32 // the first number that is a name like any other
	}
	keys := slices.DeleteFunc(order.Keys(), func(key string) bool { return key == "__proto__" })
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(place(a), place(b)) })
	return keys
}

// overlaps reports whether some string matches both globs.
func overlaps(a, b string) bool {
	return slices.ContainsFunc(readings(a), func(a string) bool {
		return slices.ContainsFunc(readings(b), func(b string) bool { return compareGlobs(a, b, true) })
	})
}

// compareGlobs matches one glob against another. When expand is set, "*" and "?" in narrow stand
// for any text and any letter. Otherwise they stand for themselves: only "*" matches "*".
func compareGlobs(broad, narrow string, expand bool) bool {
	a, b := utf16.Encode([]rune(broad)), utf16.Encode([]rune(narrow)) // OpenCode's "?" is one unit of it
	next, cur := make([]bool, len(b)+1), make([]bool, len(b)+1)       // next[j]: a[i+1:] matches b[j:]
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
				cur[j] = i < len(a) && j < len(b) && (a[i] == b[j] || a[i] == '?' || expand && b[j] == '?') && next[j+1]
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
