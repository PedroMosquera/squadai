package mcp

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// SquadAI owns individual servers under the adapter's root key, never the key
// as a whole: users add their own servers to the same file (.mcp.json is
// shared with every other tool that reads it). Ownership is recorded per
// server name in the managed sidecar.

// serverKey names one server in conflicts and review-screen overrides, so
// consent to overwrite one server never covers another. A bare root-key
// override (OverwriteAll) covers every server SquadAI configures.
func serverKey(rootKey, name string) string { return rootKey + "." + name }

// serverMerge is the outcome of a merge. A conflict is a server of which the
// user's part stays although SquadAI would write another; the review can still
// replace it.
type serverMerge struct {
	before, doc map[string]any
	conflicts   []fileutil.MergeConflict
	kept        []keptServer
	dropped     []keptServer // the user's fields that do not go to another command
	owned       map[string]managed.EntryFields
	unwritable  error // why doc must not be written, see managed.Unwritable
}

// keptServer is a server that will not be what the setup asks for.
type keptServer struct {
	name   string
	fields []string // where it differs, nil when it is not there
	whole  bool     // all of it is the user's
	left   bool     // the setup dropped it, and SquadAI cannot take it out
	gone   bool     // the setup dropped it, and SquadAI takes it out
	stays  bool     // the setup dropped it, and nothing proves that it is SquadAI's
	// replaced says that it started something else, and no record tells who changed it.
	replaced bool
}

func (m serverMerge) changed() bool { return !reflect.DeepEqual(m.before, m.doc) }

func (m serverMerge) unmet() []string {
	var out []string
	for _, k := range m.kept {
		s := k.name + " server"
		if k.fields != nil {
			s += " (" + strings.Join(k.fields, ", ") + ")"
		}
		if k.left {
			s += managed.NoLongerSetUp
		}
		out = append(out, domain.OneLine(s))
	}
	return out
}

// says names what stays as the user has it, "" for nothing.
func (m serverMerge) says() string {
	var own []string
	var out string
	for _, k := range m.kept {
		if k.whole {
			own = append(own, k.name)
		} else {
			out += domain.OneLine(fmt.Sprintf(", keeping your %s in %s", strings.Join(k.fields, " and "), k.name))
		}
	}
	return withoutServers(own, "you have your own") + out
}

func withoutServers(names []string, why string) string {
	if len(names) == 0 {
		return ""
	}
	return domain.OneLine(", without " + strings.Join(names, " and ") + " (" + why + ")")
}

// desiredServers returns the configured servers in the adapter's schema,
// normalized to the generic JSON types a parsed file holds so values compare
// with reflect.DeepEqual.
func (i *Installer) desiredServers(agent domain.AgentID) (map[string]any, error) {
	out := make(map[string]any, len(i.servers))
	for name, def := range i.servers {
		v, err := normalizeJSON(i.serverToMap(def, agent))
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

// ownedServers returns the server names SquadAI owns in the file, and the names
// it owned but no longer configures (to be removed). A sidecar written before per-server tracking records only the
// root key; then every server SquadAI configures counts as owned and nothing
// is removed, so the migration never deletes a name SquadAI does not
// configure.
func ownedServers(projectDir, path, rootKey string, desired map[string]any) (owned map[string]bool, prunable []string, err error) {
	owned = make(map[string]bool)
	if projectDir == "" {
		return owned, nil, nil
	}
	rel := relToProject(projectDir, path)
	keys, err := managed.ReadManagedKeys(projectDir, rel)
	if err != nil {
		return nil, nil, fmt.Errorf("read managed keys sidecar: %w", err)
	}
	names, tracked, err := managed.ReadManagedEntries(projectDir, rel, rootKey)
	if err != nil {
		return nil, nil, fmt.Errorf("read managed servers sidecar: %w", err)
	}
	switch {
	case tracked:
		for _, n := range names {
			owned[n] = true
			if _, ok := desired[n]; !ok {
				prunable = append(prunable, n)
			}
		}
	case slices.Contains(keys, rootKey):
		for n := range desired {
			owned[n] = true
		}
	}
	return owned, prunable, nil
}

// mergeServers computes the document Apply would write: SquadAI's servers
// written or updated, servers it owned but no longer configures removed, and
// every other server and top-level key left as found. A server that is not on
// record as SquadAI's, or that the user made start something else, is theirs and
// stays, unless overrides grant consent. It reads but never writes.
func (i *Installer) mergeServers(agent domain.AgentID, path, projectDir string, overrides []string) (serverMerge, error) {
	desired, err := i.desiredServers(agent)
	if err != nil {
		return serverMerge{}, err
	}
	rootKey := i.rootKeyForAgent(agent)
	existing, unwritable := fileutil.ReadJSONTarget(projectDir, path)
	if unwritable == nil {
		unwritable = fileutil.CheckObject(existing, rootKey)
	}
	if unwritable != nil && !managed.Unwritable(unwritable) {
		return serverMerge{}, fmt.Errorf("read %s: %w", path, unwritable)
	}
	owned, prunable, err := ownedServers(projectDir, path, rootKey, desired)
	if err != nil {
		return serverMerge{}, err
	}
	var fields map[string]managed.EntryFields
	recorded := false
	if projectDir != "" {
		rel := relToProject(projectDir, path)
		if fields, err = managed.ReadEntryFields(projectDir, rel, rootKey); err != nil {
			return serverMerge{}, fmt.Errorf("read managed servers sidecar: %w", err)
		}
		keys, err := managed.ReadManagedKeys(projectDir, rel)
		if err != nil {
			return serverMerge{}, fmt.Errorf("read managed keys sidecar: %w", err)
		}
		recorded = slices.Contains(keys, rootKey)
	}

	cfg := i.agentConfigs[agent]
	current, _ := existing[rootKey].(map[string]any)
	servers := make(map[string]any, len(current)+len(desired))
	maps.Copy(servers, current)
	m := serverMerge{before: existing, unwritable: unwritable, owned: map[string]managed.EntryFields{}}
	for _, name := range slices.Sorted(maps.Keys(desired)) {
		want, _ := desired[name].(map[string]any)
		have, isMap := current[name].(map[string]any)
		record, known := fields[name]
		override := slices.Contains(overrides, rootKey) || slices.Contains(overrides, serverKey(rootKey, name))
		same := isMap && sameStart(have, want)
		claimed := owned[name] && (!known || same || isMap && (record.Started(have) || record.LacksStart(have)))
		lost := !recorded && same && namesVersion(have) && namesVersion(want) && cfg.sameValues(have, want)

		merged := want
		startsNothing := len(codexconfig.StartOf(have)) == 0
		conflict, moved := false, !startsNothing && !codexconfig.SameServer(name, have, want, i.offers(name, want))
		switch {
		case current[name] == nil, isMap && len(have) == 0:
			claimed = true
		case !owned[name] && reflect.DeepEqual(have, want):
			continue
		case isMap && (claimed || lost):
			var dropped []string
			merged, dropped, conflict = cfg.mergeFields(have, want, record, known, override, moved)
			replaced := !known && moved && !same
			if replaced {
				starts := slices.DeleteFunc(cfg.differences(have, want), func(field string) bool { return !slices.Contains(startFields, field) })
				dropped = slices.Sorted(slices.Values(append(starts, dropped...)))
			}
			if len(dropped) > 0 {
				m.dropped = append(m.dropped, keptServer{name: name, fields: dropped, replaced: replaced})
			}
			claimed = claimed || !reflect.DeepEqual(merged, have)
		case claimed || override:
			claimed = true
		default:
			m.conflicts = append(m.conflicts, fileutil.MergeConflict{Key: serverKey(rootKey, name), UserValue: current[name], IncomingValue: want})
			m.kept = append(m.kept, keptServer{name: name, fields: cfg.differences(have, want), whole: true})
			continue
		}
		if conflict {
			incoming, _, _ := cfg.mergeFields(have, want, record, known, true, moved)
			m.conflicts = append(m.conflicts, fileutil.MergeConflict{Key: serverKey(rootKey, name), UserValue: have, IncomingValue: incoming})
		}
		if differs := cfg.differences(merged, want); len(differs) > 0 {
			m.kept = append(m.kept, keptServer{name: name, fields: differs})
		}
		servers[name] = merged
		if claimed {
			values, written := cfg.fields(want), cfg.fields(merged)
			maps.DeleteFunc(values, func(field string, v any) bool { return !reflect.DeepEqual(written[field], v) })
			m.owned[name] = record.With(want, values)
		}
	}
	for _, name := range prunable {
		have, _ := current[name].(map[string]any)
		record, known := fields[name]
		switch {
		case current[name] == nil:
		case known && record.Started(have), !known && managed.StartsAsSetUp(projectDir, name, have):
			delete(servers, name)
			if went := cfg.added(have, record); len(went) > 0 {
				m.dropped = append(m.dropped, keptServer{name: name, fields: went, gone: true})
			}
		case !known:
			m.dropped = append(m.dropped, keptServer{name: name, stays: true})
		}
	}

	if unwritable != nil {
		m.kept, m.dropped = nil, nil
		for _, name := range slices.Sorted(maps.Keys(desired)) {
			if have, isMap := current[name].(map[string]any); !isMap {
				m.kept = append(m.kept, keptServer{name: name})
			} else if differs := cfg.differences(have, desired[name].(map[string]any)); len(differs) > 0 {
				m.kept = append(m.kept, keptServer{name: name, fields: differs})
			}
		}
		for _, name := range slices.Sorted(maps.Keys(current)) {
			if servers[name] == nil {
				m.kept = append(m.kept, keptServer{name: name, left: true})
			}
		}
	}
	m.doc = make(map[string]any, len(existing)+1)
	maps.Copy(m.doc, existing)
	if len(servers) > 0 || existing[rootKey] != nil {
		m.doc[rootKey] = servers
	}
	return m, nil
}

func sameStart(a, b map[string]any) bool {
	return slices.Equal(codexconfig.AnyVersion(codexconfig.StartOf(a)), codexconfig.AnyVersion(codexconfig.StartOf(b)))
}

// namesVersion reports whether server starts a package in a certain version, as
// SquadAI's do and those that people write rarely do.
func namesVersion(server map[string]any) bool {
	start := codexconfig.StartOf(server)
	return !slices.Equal(start, codexconfig.AnyVersion(start))
}

// startFields say what a server is. SquadAI writes them together.
var startFields = []string{"command", "args", "url"}

// fields returns the values of server by name. The entries of its environment
// and headers count one by one.
func (cfg agentMCPConfig) fields(server map[string]any) map[string]any {
	out := map[string]any{}
	for name, value := range server {
		entries, isMap := value.(map[string]any)
		if !isMap || len(entries) == 0 || name != cfg.envKey && name != "headers" {
			out[name] = value
			continue
		}
		for entry, v := range entries {
			out[name+"."+entry] = v
		}
	}
	return out
}

// added names what is in server and not on record as SquadAI's, except for what
// every server has.
func (cfg agentMCPConfig) added(server map[string]any, record managed.EntryFields) []string {
	fields := cfg.fields(server)
	maps.DeleteFunc(fields, func(field string, value any) bool {
		return record.Wrote(field, value) || slices.Contains(startFields, field) || field == "type"
	})
	return slices.Sorted(maps.Keys(fields))
}

// holdsKey reports whether field is an entry of the environment or the headers.
func (cfg agentMCPConfig) holdsKey(field string) bool {
	return strings.HasPrefix(field, cfg.envKey+".") || strings.HasPrefix(field, "headers.")
}

// harmlessFields hold nothing that another command could use.
var harmlessFields = []string{"enabled", "disabled", "disabledTools", "timeout"}

// offers reports whether want is the server name just as SquadAI's catalog has it.
func (i *Installer) offers(name string, want map[string]any) bool {
	return want["url"] == nil && len(i.servers[name].Environment) == 0 && slices.ContainsFunc(domain.DefaultMCPCatalog(), func(s domain.CuratedMCPServer) bool {
		return s.Name == name && slices.Equal(codexconfig.StartOf(want), append([]string{s.Command}, s.Args...))
	})
}

// sameValues reports whether nothing differs but what starts the server.
func (cfg agentMCPConfig) sameValues(have, want map[string]any) bool {
	return !slices.ContainsFunc(cfg.differences(have, want), func(field string) bool { return !slices.Contains(startFields, field) })
}

func (cfg agentMCPConfig) differences(have, want map[string]any) []string {
	a, b := cfg.fields(have), cfg.fields(want)
	all := maps.Clone(b)
	maps.Copy(all, a)
	maps.DeleteFunc(all, func(field string, _ any) bool { return reflect.DeepEqual(a[field], b[field]) })
	return slices.Sorted(maps.Keys(all))
}

// mergeFields returns want with what the user has added or changed in have. A
// value on record is SquadAI's. Without a record, one that want has otherwise is
// too, except for variables and headers, where people fill in their keys.
// conflict reports whether a value of the user's is in the way of one in want. When
// the server moved to another command, dropped names what stays out: the user gave
// keys and approvals to the earlier one.
func (cfg agentMCPConfig) mergeFields(have, want map[string]any, record managed.EntryFields, known, override, moved bool) (merged map[string]any, dropped []string, conflict bool) {
	wanted := cfg.fields(want)
	values := maps.Clone(wanted)
	for field, value := range cfg.fields(have) {
		w, isWanted := wanted[field]
		switch {
		case slices.Contains(startFields, field), known && record.Wrote(field, value), isWanted && (reflect.DeepEqual(w, value) || !known && !cfg.holdsKey(field)):
		case moved && field == "type":
		case moved && !slices.Contains(harmlessFields, field):
			dropped = append(dropped, field)
		case !isWanted:
			values[field] = value
		case !override:
			values[field], conflict = value, true
		}
	}

	merged = map[string]any{}
	for _, field := range slices.Sorted(maps.Keys(values)) { // "env" before "env.X"
		value := values[field]
		name, entry, _ := strings.Cut(field, ".")
		_, wasMap := have[name].(map[string]any)
		_, isMap := want[name].(map[string]any)
		if entry == "" || !wasMap && !isMap {
			merged[field] = value
			continue
		}
		entries := map[string]any{entry: value}
		if others, isMap := merged[name].(map[string]any); isMap {
			maps.Copy(entries, others)
		}
		merged[name] = entries
	}
	slices.Sort(dropped)
	return merged, dropped, conflict
}

// planServers plans the merge into one JSON file. prefix goes before each
// description.
func (i *Installer) planServers(adapter domain.Adapter, targetPath, projectDir, prefix, create string) ([]domain.PlannedAction, error) {
	if targetPath == "" {
		return nil, nil
	}
	agent := adapter.ID()
	m, err := i.mergeServers(agent, targetPath, projectDir, i.overrides(agent, targetPath))
	if err != nil {
		return nil, err
	}
	delete(i.leftOut, targetPath)
	for _, d := range m.dropped {
		note := leftOutNote
		if d.gone {
			note = wentNote
		} else if d.stays {
			note = staysNote
		} else if d.replaced {
			note = replacedNote
		}
		i.leave(targetPath, note(d.name, targetPath, d.fields))
	}
	if len(i.servers) == 0 && m.before[i.rootKeyForAgent(agent)] == nil {
		return nil, nil
	}
	action := domain.PlannedAction{
		ID:         fmt.Sprintf("%s-mcp", agent),
		Agent:      agent,
		Component:  domain.ComponentMCP,
		TargetPath: targetPath,
	}
	if m.before == nil && m.unwritable == nil {
		action.Action, action.Description = domain.ActionCreate, prefix+create
	} else {
		action = m.describe(action, prefix)
	}
	return []domain.PlannedAction{managed.LeaveAsIs(action, m.unwritable)}, nil
}

// describe fills in what the merge makes of a file that is there.
func (m serverMerge) describe(action domain.PlannedAction, prefix string) domain.PlannedAction {
	action.Action, action.Description = domain.ActionSkip, prefix+"MCP server configuration already up to date"+m.says()
	if m.changed() {
		action.Action, action.Description = domain.ActionUpdate, prefix+"update MCP server configuration"+m.says()
	}
	action.Unmet = m.unmet()
	return action
}

func (i *Installer) overrides(agent domain.AgentID, path string) []string {
	return i.policy.EffectiveOverrides(path, []string{i.rootKeyForAgent(agent)})
}

// WithConsent sets the policy and plans again what it can change: the files with
// a server of which the user's part would stay.
func (i *Installer) WithConsent(actions []domain.PlannedAction, policy domain.ApplyPolicy) ([]domain.PlannedAction, error) {
	i.policy = policy
	out := slices.Clone(actions)
	for n, a := range out {
		if a.Component != domain.ComponentMCP || a.Mode != "" || len(a.Unmet) == 0 {
			continue
		}
		m, err := i.mergeServers(a.Agent, a.TargetPath, i.projectDir, i.overrides(a.Agent, a.TargetPath))
		if err != nil {
			return nil, err
		}
		out[n] = m.describe(a, "")
	}
	return out, nil
}

// Remember records what SquadAI has in the files that needed no change, so that
// it can tell later what the user added or changed there.
func (i *Installer) Remember(actions []domain.PlannedAction) error {
	for _, a := range actions {
		if !i.leavesServers(a) || i.projectDir == "" {
			continue
		}
		m, err := i.mergeServers(a.Agent, a.TargetPath, i.projectDir, nil)
		if err != nil {
			return err
		}
		rel, rootKey := relToProject(i.projectDir, a.TargetPath), i.rootKeyForAgent(a.Agent)
		keys, err := managed.ReadManagedKeys(i.projectDir, rel)
		if err != nil {
			return err
		}
		if len(m.owned) == 0 && !slices.Contains(keys, rootKey) {
			continue
		}
		if err := managed.WriteEntryFields(i.projectDir, rel, rootKey, m.owned); err != nil {
			return err
		}
	}
	return nil
}

// leavesServers reports whether a is a skip for a JSON file that SquadAI can
// write, so that only a server of the user's can differ there.
func (i *Installer) leavesServers(a domain.PlannedAction) bool {
	return a.Component == domain.ComponentMCP && a.Action == domain.ActionSkip && a.Mode == "" &&
		!strings.HasPrefix(a.Description, tomlPrefix) && !strings.HasPrefix(a.Description, legacyPrefix)
}

// Unrecorded returns the servers in the project file of action that are as
// configured but not on record as SquadAI's. They can be the user's own.
func (i *Installer) Unrecorded(action domain.PlannedAction, projectDir string) ([]string, error) {
	desired, err := i.desiredServers(action.Agent)
	if err != nil {
		return nil, err
	}
	rootKey := i.rootKeyForAgent(action.Agent)
	existing, err := fileutil.ReadJSONTarget(projectDir, action.TargetPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", action.TargetPath, err)
	}
	owned, _, err := ownedServers(projectDir, action.TargetPath, rootKey, desired)
	if err != nil {
		return nil, err
	}
	current, _ := existing[rootKey].(map[string]any)
	var names []string
	for name, server := range desired {
		if value, there := current[name]; there && !owned[name] && reflect.DeepEqual(value, server) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// serversCurrent reports whether applying would leave the file unchanged. A
// server of the user's never makes this false.
func (i *Installer) serversCurrent(agent domain.AgentID, path, projectDir string) (bool, error) {
	m, err := i.mergeServers(agent, path, projectDir, nil)
	return err == nil && m.unwritable == nil && m.before != nil && !m.changed(), err
}

// applyServers writes SquadAI's servers into the action's target file and
// records which server names it now owns.
func (i *Installer) applyServers(action domain.PlannedAction) error {
	rootKey := i.rootKeyForAgent(action.Agent)
	m, err := i.mergeServers(action.Agent, action.TargetPath, i.projectDir, i.overrides(action.Agent, action.TargetPath))
	if err != nil {
		return err
	}
	if m.unwritable != nil {
		return fmt.Errorf("change %s: %w", action.TargetPath, m.unwritable)
	}

	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, m.doc)
	if err != nil {
		return err
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, data, 0644); err != nil {
		return fmt.Errorf("write %s: %w", action.TargetPath, err)
	}
	if i.projectDir != "" {
		rel := relToProject(i.projectDir, action.TargetPath)
		if err := managed.WriteEntryFields(i.projectDir, rel, rootKey, m.owned); err != nil {
			return fmt.Errorf("write managed servers sidecar: %w", err)
		}
	}
	return nil
}

// OnlyUserValuesDiffer implements domain.UserValueAware.
func (i *Installer) OnlyUserValuesDiffer(action domain.PlannedAction, projectDir string) (bool, error) {
	if !i.leavesServers(action) {
		return false, nil
	}
	m, err := i.mergeServers(action.Agent, action.TargetPath, projectDir, nil)
	return err == nil && len(m.conflicts) > 0, err
}

// renderServersContent computes what applyServers would write, showing
// SquadAI's value for any conflicting server; the conflicts themselves are
// reported separately by Preview.
func (i *Installer) renderServersContent(action domain.PlannedAction) ([]byte, error) {
	m, err := i.mergeServers(action.Agent, action.TargetPath, i.projectDir, []string{i.rootKeyForAgent(action.Agent)})
	if err != nil {
		return nil, err
	}
	return fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, m.doc)
}
