package claude

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// AgentTeamsEnvVar is the environment variable Claude Code reads to opt into
// the experimental Agent Teams runtime. SquadAI writes it under .claude/settings.json's
// "env" map when ProjectConfig.Claude.AgentTeams.Enabled is true.
const AgentTeamsEnvVar = "CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS"

const envKey = "env"

func init() { managed.RegisterEntryText(envKey, AgentTeamsEnvVar, "1") }

// LeftAsIsError says why a file of the user's stays as it is.
type LeftAsIsError struct {
	Path    string
	Problem *fileutil.JSONProblem
}

func (e *LeftAsIsError) Error() string {
	return fmt.Sprintf("left %s as it is: %v", e.Path, e.Problem)
}

func (e *LeftAsIsError) Unwrap() error { return e.Problem }

func noRoom(path, reason string) error {
	return &LeftAsIsError{path, &fileutil.JSONProblem{Reason: reason}}
}

func settingsPath(projectDir string) string {
	return filepath.Join(projectDir, ".claude", "settings.json")
}

// readDocument returns the file at path and what fileutil.DecodeJSONObject says
// of it, with its problem as a LeftAsIsError.
func readDocument(projectDir, path string) (data []byte, doc map[string]any, err error) {
	data, err = fileutil.ReadTarget(projectDir, path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	doc, err = fileutil.DecodeJSONObject(data)
	var problem *fileutil.JSONProblem
	if errors.As(err, &problem) {
		return data, doc, &LeftAsIsError{path, problem}
	}
	return data, doc, err
}

// RenderAgentTeamsEnv returns .claude/settings.json with the Agent Teams env
// var switched on or off, and whether SetAgentTeamsEnv has something to do,
// which can be the record of what SquadAI set alone. A value that is not on
// record as SquadAI's stays, with a LeftAsIsError when it is not the wanted one.
func RenderAgentTeamsEnv(projectDir string, enabled bool) (out []byte, changed bool, err error) {
	path := settingsPath(projectDir)
	names, _, err := managed.ReadManagedEntries(projectDir, path, envKey)
	if err != nil {
		return nil, false, fmt.Errorf("read managed entries: %w", err)
	}
	owned := slices.Contains(names, AgentTeamsEnvVar)
	data, doc, err := readDocument(projectDir, path)
	raw, hasEnv := doc[envKey]
	env, isMap := raw.(map[string]any)
	value, set := env[AgentTeamsEnvVar]
	if err != nil {
		var left *LeftAsIsError
		if errors.As(err, &left) && (!enabled && !owned || enabled && value == "1") {
			return data, false, nil
		}
		return nil, false, err
	}

	rest, err := managed.WithoutSettings(projectDir, path, envKey, env)
	if err != nil {
		return nil, false, fmt.Errorf("read what the settings set: %w", err)
	}
	others, _ := rest.(map[string]any)
	declared := set && others[AgentTeamsEnvVar] == nil
	switch {
	case enabled && value == "1" && declared && !owned:
		return data, true, nil
	case enabled && value == "1", !enabled && !owned && value != "1":
		return data, false, nil
	case enabled && hasEnv && !isMap:
		return nil, false, noRoom(path, `"env" is not an object`)
	case enabled && set:
		return nil, false, noRoom(path, AgentTeamsEnvVar+" has another value there")
	case enabled:
		if env == nil {
			env = make(map[string]any)
		}
		env[AgentTeamsEnvVar] = "1"
		doc[envKey] = env
	case !owned:
		return nil, false, noRoom(path, AgentTeamsEnvVar+" is there, but not on record as set by SquadAI")
	case value != "1", declared:
		return data, true, nil
	default:
		delete(env, AgentTeamsEnvVar)
		if len(env) == 0 {
			delete(doc, envKey)
		}
	}
	out, err = fileutil.MarshalForFile(projectDir, path, doc)
	return out, err == nil, err
}

// SetAgentTeamsEnv writes what RenderAgentTeamsEnv returns and keeps the record
// of who set the env var. It reports whether anything was required.
func SetAgentTeamsEnv(projectDir string, enabled bool) (changed bool, err error) {
	path := settingsPath(projectDir)
	out, changed, err := RenderAgentTeamsEnv(projectDir, enabled)
	if err != nil || !changed {
		return false, err
	}
	if len(out) > 0 {
		if _, err := fileutil.WriteAtomic(projectDir, path, out, 0o644); err != nil {
			return false, fmt.Errorf("write claude settings: %w", err)
		}
	}
	if enabled {
		err = managed.WriteManagedEntries(projectDir, path, envKey, []string{AgentTeamsEnvVar})
	} else {
		err = managed.ForgetKeys(projectDir, path, envKey)
	}
	if err != nil {
		return false, fmt.Errorf("record agent teams env: %w", err)
	}
	return true, nil
}

// AgentTeamsEnabled reports whether Claude Code's settings.json in projectDir
// currently has the Agent Teams env var set. Used by the doctor check.
func AgentTeamsEnabled(projectDir string) (bool, error) {
	_, doc, err := readDocument(projectDir, settingsPath(projectDir))
	if err != nil {
		return false, err
	}
	env, _ := doc[envKey].(map[string]any)
	return env[AgentTeamsEnvVar] == "1", nil
}

// SetHooks adds the hooks in want that are missing from .claude/settings.json.
// It returns true when the file was written.
func SetHooks(projectDir string, want domain.HooksConfig) (bool, error) {
	return SyncHooks(projectDir, want, nil)
}

// SyncHooks writes what RenderHooks returns for .claude/settings.json.
func SyncHooks(projectDir string, want domain.HooksConfig, owned func(command string) bool) (bool, error) {
	path := settingsPath(projectDir)
	out, changed, err := RenderHooks(projectDir, path, want, owned)
	if err != nil || !changed {
		return false, err
	}
	if _, err := fileutil.WriteAtomic(projectDir, path, out, 0o644); err != nil {
		return false, fmt.Errorf("write claude settings: %w", err)
	}
	return true, nil
}

// HooksInstalled returns true when every hook entry in want is present in
// .claude/settings.json. A file that cannot hold them returns false.
func HooksInstalled(projectDir string, want domain.HooksConfig) (bool, error) {
	if len(want) == 0 {
		return true, nil
	}
	_, missing, err := RenderHooks(projectDir, settingsPath(projectDir), want, nil)
	var left *LeftAsIsError
	if errors.As(err, &left) {
		return false, nil
	}
	return err == nil && !missing, err
}

// RenderHooks returns the file at path after ReconcileHooks, and whether that
// changed it. A LeftAsIsError says that the file stays as it is, and changed then
// that it lacks a wanted hook or has an old one.
func RenderHooks(projectDir, path string, want domain.HooksConfig, owned func(command string) bool) (out []byte, changed bool, err error) {
	data, doc, err := readDocument(projectDir, path)
	if err != nil {
		if doc == nil {
			return data, len(want) > 0, err
		}
		changed, noRoom := ReconcileHooks(doc, want, owned)
		return data, changed || noRoom != nil, err
	}
	changed, err = ReconcileHooks(doc, want, owned)
	var left *LeftAsIsError
	if errors.As(err, &left) {
		left.Path = path
		return data, true, err
	}
	if err != nil || !changed {
		return data, false, err
	}
	out, err = fileutil.MarshalForFile(projectDir, path, doc)
	return out, err == nil, err
}

// ReconcileHooks brings doc["hooks"] in line with want and reports whether that
// changed anything. Hooks are told apart by event, matcher and command. The
// ones that satisfy owned are updated, and removed when want does not list
// them; any other value stays exactly as it is, whatever its shape. Without
// room for a wanted hook it returns a LeftAsIsError and doc is unchanged.
func ReconcileHooks(doc map[string]any, want domain.HooksConfig, owned func(command string) bool) (changed bool, err error) {
	raw, present := doc["hooks"]
	events, isMap := raw.(map[string]any)
	if present && !isMap {
		if len(want) == 0 {
			return false, nil
		}
		return false, noRoom("", `"hooks" is not an object`)
	}
	wantedEvents := slices.Sorted(maps.Keys(want))
	for _, event := range wantedEvents {
		if value, present := events[event]; present {
			if _, isList := value.([]any); !isList {
				return false, noRoom("", fmt.Sprintf("%q under \"hooks\" is not a list", event))
			}
		}
	}

	out := make(map[string]any, len(events)+len(want))
	maps.Copy(out, events)
	for _, event := range slices.Concat(slices.Collect(maps.Keys(events)), wantedEvents) {
		groups, _ := out[event].([]any)
		kept, eventChanged, err := reconcileEvent(groups, want[event], func(command string) bool { return owned != nil && owned(command) })
		if err != nil {
			return false, fmt.Errorf("hooks for %s: %w", event, err)
		}
		if !eventChanged {
			continue
		}
		changed = true
		if len(kept) == 0 {
			delete(out, event)
		} else {
			out[event] = kept
		}
	}
	if !changed {
		return false, nil
	}
	if len(out) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = out
	}
	return true, nil
}

type hookKey struct{ matcher, command string }

func reconcileEvent(groups []any, want []domain.HookMatcher, owned func(command string) bool) (out []any, changed bool, err error) {
	wanted := make(map[hookKey]map[string]any)
	for _, m := range want {
		for _, h := range m.Hooks {
			if wanted[hookKey{m.Matcher, h.Command}], err = rawHook(h); err != nil {
				return nil, false, err
			}
		}
	}

	found := make(map[hookKey]bool)
	for _, value := range groups {
		group, _ := value.(map[string]any)
		entries, _ := group["hooks"].([]any)
		matcher, hasMatcher := matcherOf(group)
		kept, groupChanged := make([]any, 0, len(entries)), false
		for _, entry := range entries {
			key := hookKey{matcher, commandOf(entry)}
			current, isWanted := wanted[key]
			isWanted = isWanted && hasMatcher
			if owned(key.command) {
				if !isWanted || found[key] {
					groupChanged = true
					continue
				}
				if !sameHook(entry, current) {
					entry, groupChanged = current, true
				}
			}
			found[key] = found[key] || isWanted
			kept = append(kept, entry)
		}
		if !groupChanged {
			out = append(out, value)
			continue
		}
		changed = true
		if len(kept) == 0 && plainGroup(group) {
			continue
		}
		group = maps.Clone(group)
		group["hooks"] = kept
		out = append(out, group)
	}

	for _, m := range want {
		var missing []any
		onlyOwned := true
		for _, h := range m.Hooks {
			if found[hookKey{m.Matcher, h.Command}] {
				continue
			}
			hook, err := rawHook(h)
			if err != nil {
				return nil, false, err
			}
			missing = append(missing, hook)
			onlyOwned = onlyOwned && owned(h.Command)
		}
		if len(missing) == 0 {
			continue
		}
		for _, h := range m.Hooks {
			found[hookKey{m.Matcher, h.Command}] = true
		}
		changed = true
		if i := ownGroup(out, m.Matcher, owned); onlyOwned && i >= 0 {
			group := maps.Clone(out[i].(map[string]any))
			group["hooks"] = slices.Concat(group["hooks"].([]any), missing)
			out[i] = group
			continue
		}
		group := map[string]any{"hooks": missing}
		if m.Matcher != "" {
			group["matcher"] = m.Matcher
		}
		out = append(out, group)
	}
	return out, changed, nil
}

// ownGroup returns the index of the group for matcher that holds SquadAI's
// hooks and nothing else, or -1. A field of the user's on a group would apply
// to a hook added there too.
func ownGroup(groups []any, matcher string, owned func(command string) bool) int {
	return slices.IndexFunc(groups, func(value any) bool {
		group, _ := value.(map[string]any)
		entries, _ := group["hooks"].([]any)
		m, ok := matcherOf(group)
		return ok && m == matcher && plainGroup(group) && len(entries) > 0 &&
			!slices.ContainsFunc(entries, func(entry any) bool { return !owned(commandOf(entry)) })
	})
}

func plainGroup(group map[string]any) bool {
	for k := range group {
		if k != "matcher" && k != "hooks" {
			return false
		}
	}
	return true
}

func matcherOf(group map[string]any) (matcher string, ok bool) {
	value, present := group["matcher"]
	matcher, ok = value.(string)
	return matcher, ok || !present
}

func commandOf(entry any) string {
	hook, _ := entry.(map[string]any)
	command, _ := hook["command"].(string)
	return command
}

func rawHook(h domain.HookEntry) (map[string]any, error) {
	data, err := h.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return fileutil.DecodeJSONObject(data)
}

func sameHook(entry any, want map[string]any) bool {
	hook, _ := entry.(map[string]any)
	for _, k := range []string{"type", "command", "async", "timeout", "onFailure"} {
		if !reflect.DeepEqual(hook[k], want[k]) {
			return false
		}
	}
	return true
}
