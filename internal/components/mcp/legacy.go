package mcp

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

const legacyPrefix = "mcp:legacy:"

// Ownership in a legacy file follows ownedServers. Where the record names only
// the root key, a server dropped from the squadai config before the migration
// stays behind.

// legacyRelPath returns the legacy path relative to the project, which is how
// the managed sidecar keys it.
func (i *Installer) legacyRelPath(agent domain.AgentID) string {
	cfg := i.agentConfigs[agent]
	return relToProject(cfg.projectDir, cfg.legacyPath)
}

func relToProject(projectDir, path string) string {
	if rel, err := filepath.Rel(projectDir, path); err == nil {
		return rel
	}
	return path
}

// legacyPending reports whether squadai still owns the root key in the
// adapter's legacy MCP location.
func (i *Installer) legacyPending(agent domain.AgentID) (bool, error) {
	cfg := i.agentConfigs[agent]
	if cfg.legacyPath == "" || cfg.projectDir == "" {
		return false, nil
	}
	keys, err := managed.ReadManagedKeys(cfg.projectDir, i.legacyRelPath(agent))
	if err != nil {
		return false, fmt.Errorf("read managed keys for %s: %w", cfg.legacyPath, err)
	}
	for _, k := range keys {
		if k == cfg.legacyRootKey {
			return true, nil
		}
	}
	return false, nil
}

func (i *Installer) planLegacyMigration(agent domain.AgentID) ([]domain.PlannedAction, error) {
	cfg := i.agentConfigs[agent]
	delete(i.leftOut, cfg.legacyPath)
	pending, err := i.legacyPending(agent)
	if err != nil || !pending {
		return nil, err
	}
	if blocked, err := i.newFileBlocked(agent); err != nil || blocked {
		return nil, err
	}
	action := domain.PlannedAction{
		ID:          fmt.Sprintf("%s-mcp-legacy", agent),
		Agent:       agent,
		Component:   domain.ComponentMCP,
		Action:      domain.ActionUpdate,
		TargetPath:  cfg.legacyPath,
		Description: legacyPrefix + "move squadai MCP servers to " + relToProject(cfg.projectDir, cfg.configPath),
	}
	doc, err := fileutil.ReadJSONTarget(cfg.projectDir, cfg.legacyPath)
	if managed.Unwritable(err) {
		action.Action = domain.ActionSkip // nothing is missing from the old file
	} else if err := i.noteWhatDoesNotMove(agent, doc); err != nil {
		return nil, err
	}
	return []domain.PlannedAction{managed.LeaveAsIs(action, err)}, nil
}

// newFileBlocked reports whether a link keeps the servers out of the new file, so
// the old one has to keep them.
func (i *Installer) newFileBlocked(agent domain.AgentID) (bool, error) {
	cfg := i.agentConfigs[agent]
	link, _ := fileutil.LinkProblem(cfg.projectDir, cfg.configPath)
	if link == "" {
		link, _ = fileutil.ReadOnlyLink(cfg.configPath)
	}
	if link == "" || len(i.servers) == 0 {
		return false, nil
	}
	current, err := i.serversCurrent(agent, cfg.configPath, cfg.projectDir)
	return !current, err
}

// noteWhatDoesNotMove names what the servers of SquadAI in the legacy document
// have and the setup does not.
func (i *Installer) noteWhatDoesNotMove(agent domain.AgentID, doc map[string]any) error {
	cfg := i.agentConfigs[agent]
	desired, err := i.desiredServers(agent)
	if err != nil {
		return err
	}
	servers, _ := doc[cfg.legacyRootKey].(map[string]any)
	goes, unproven, err := i.leavesLegacy(agent, servers, desired)
	if err != nil {
		return err
	}
	for _, name := range unproven {
		i.leave(cfg.legacyPath, fmt.Sprintf("The %s server stays in %s: an older version did not record what it wrote there, so the server may be yours. SquadAI uses %s now. Take the server out yourself if it is not yours.",
			name, cfg.legacyPath, cfg.configPath))
	}
	now, _ := fileutil.ReadJSONTarget(cfg.projectDir, cfg.configPath) // nothing moves when it cannot be read
	there, _ := now[i.rootKeyForAgent(agent)].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		have, _ := servers[name].(map[string]any)
		want, _ := desired[name].(map[string]any)
		inNew, _ := there[name].(map[string]any)
		stay := cfg.added(have, managed.EntryFields{}.With(want, cfg.fields(want)).With(inNew, cfg.fields(inNew)))
		switch {
		case !goes[name] || len(stay) == 0:
		case want == nil:
			i.leave(cfg.legacyPath, wentNote(name, cfg.legacyPath, stay))
		default:
			i.leave(cfg.legacyPath, fmt.Sprintf("The %s server goes from %s, because %s is used now, without: %s. Add them there if it needs them. The backup that apply makes has them.",
				name, cfg.legacyPath, cfg.configPath, strings.Join(stay, ", ")))
		}
	}
	return nil
}

// leavesLegacy tells which servers of the legacy file go. unproven names those that
// are on record without what they started, and that may be the user's.
func (i *Installer) leavesLegacy(agent domain.AgentID, servers, desired map[string]any) (goes map[string]bool, unproven []string, err error) {
	cfg := i.agentConfigs[agent]
	owned, _, err := ownedServers(cfg.projectDir, cfg.legacyPath, cfg.legacyRootKey, desired)
	if err != nil {
		return nil, nil, err
	}
	fields, err := managed.ReadEntryFields(cfg.projectDir, i.legacyRelPath(agent), cfg.legacyRootKey)
	if err != nil {
		return nil, nil, fmt.Errorf("read managed servers sidecar: %w", err)
	}
	goes = make(map[string]bool)
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if !owned[name] {
			continue
		}
		have, _ := servers[name].(map[string]any)
		want, _ := desired[name].(map[string]any)
		record, known := fields[name]
		switch {
		case known:
			goes[name] = record.Started(have)
		case want != nil && (sameStart(have, want) || codexconfig.SameServer(name, have, want, i.offers(name, want))), managed.StartsAsSetUp(cfg.projectDir, name, have):
			goes[name] = true
		default:
			unproven = append(unproven, name)
		}
	}
	return goes, unproven, nil
}

func (i *Installer) verifyLegacyMigration(agent domain.AgentID) ([]domain.VerifyResult, error) {
	pending, err := i.legacyPending(agent)
	if err != nil || !pending {
		return nil, err
	}
	for _, path := range []string{i.agentConfigs[agent].configPath, i.agentConfigs[agent].legacyPath} {
		if link, _ := fileutil.LinkProblem(i.agentConfigs[agent].projectDir, path); link != "" {
			return nil, nil
		}
		if _, err := fileutil.ReadJSONFile(path); managed.Unwritable(err) {
			return nil, nil
		}
	}
	return []domain.VerifyResult{{
		Check:     "mcp-legacy-migrated",
		Passed:    false,
		Severity:  domain.SeverityError,
		Component: "mcp",
		Message: fmt.Sprintf("squadai still owns MCP servers in %s; run 'squadai apply' to move them to %s",
			i.legacyRelPath(agent), relToProject(i.agentConfigs[agent].projectDir, i.agentConfigs[agent].configPath)),
	}}, nil
}

// legacyRemainder returns the legacy document with squadai's servers removed,
// dropping the root key when nothing is left under it. Returns nil when the
// legacy file does not exist.
func (i *Installer) legacyRemainder(agent domain.AgentID) (map[string]any, error) {
	cfg := i.agentConfigs[agent]
	doc, err := fileutil.ReadJSONTarget(cfg.projectDir, cfg.legacyPath)
	if err != nil {
		return nil, fmt.Errorf("read legacy MCP config: %w", err)
	}
	if doc == nil {
		return nil, nil
	}
	servers, ok := doc[cfg.legacyRootKey].(map[string]any)
	if !ok {
		return doc, nil
	}
	desired, err := i.desiredServers(agent)
	if err != nil {
		return nil, err
	}
	goes, _, err := i.leavesLegacy(agent, servers, desired)
	if err != nil {
		return nil, err
	}
	kept := make(map[string]any, len(servers))
	for name, v := range servers {
		if !goes[name] {
			kept[name] = v
		}
	}
	if len(kept) == 0 {
		delete(doc, cfg.legacyRootKey)
	} else {
		doc[cfg.legacyRootKey] = kept
	}
	return doc, nil
}

// removesLegacyFile reports whether the migration deletes the legacy file: it
// is left empty and squadai created it.
func (i *Installer) removesLegacyFile(agent domain.AgentID, doc map[string]any) (bool, error) {
	if doc == nil || len(doc) > 0 {
		return false, nil
	}
	created, err := managed.ListCreatedFiles(i.agentConfigs[agent].projectDir)
	if err != nil {
		return false, fmt.Errorf("list created files: %w", err)
	}
	return slices.Contains(created, i.legacyRelPath(agent)), nil
}

// applyLegacyMigration removes squadai's servers from the legacy location and
// gives up ownership of its root key. It refuses to run until the new MCP file
// holds the desired servers, so a blocked or failed write never leaves the
// agent with neither copy.
func (i *Installer) applyLegacyMigration(action domain.PlannedAction) error {
	cfg := i.agentConfigs[action.Agent]
	// With no servers configured there is nothing the new file has to hold.
	if len(i.servers) > 0 {
		current, err := i.serversCurrent(action.Agent, cfg.configPath, cfg.projectDir)
		if err != nil {
			return fmt.Errorf("read MCP config: %w", err)
		}
		if !current {
			return fmt.Errorf("%s does not hold the squadai MCP servers yet; left %s unchanged",
				cfg.configPath, action.TargetPath)
		}
	}

	doc, err := i.legacyRemainder(action.Agent)
	if err != nil {
		return err
	}
	rel := i.legacyRelPath(action.Agent)
	remove, err := i.removesLegacyFile(action.Agent, doc)
	if err != nil {
		return err
	}

	if remove {
		if err := fileutil.Remove(action.ProjectDir, action.TargetPath); err != nil {
			return fmt.Errorf("remove legacy MCP config: %w", err)
		}
		if err := managed.UntrackCreatedFile(cfg.projectDir, rel); err != nil {
			return fmt.Errorf("untrack legacy MCP config: %w", err)
		}
		return managed.RemoveManagedFile(cfg.projectDir, rel)
	}
	if doc != nil {
		data, err := fileutil.MarshalForFile(action.ProjectDir, action.TargetPath, doc)
		if err != nil {
			return err
		}
		if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, data, 0644); err != nil {
			return fmt.Errorf("write legacy MCP config: %w", err)
		}
	}

	keys, err := managed.ReadManagedKeys(cfg.projectDir, rel)
	if err != nil {
		return fmt.Errorf("read managed keys: %w", err)
	}
	remaining := keys[:0]
	for _, k := range keys {
		if k != cfg.legacyRootKey {
			remaining = append(remaining, k)
		}
	}
	if len(remaining) == 0 {
		return managed.RemoveManagedFile(cfg.projectDir, rel)
	}
	return managed.WriteManagedKeys(cfg.projectDir, rel, remaining)
}
