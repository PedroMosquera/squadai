package agents

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

const (
	startAgentDescription = "claude default agent settings"
	// StartAgentKey is the setting of Claude Code that names its start role.
	StartAgentKey = "agent"
	// OrchestratorAgent is the only start role that SquadAI sets.
	OrchestratorAgent = "orchestrator"
)

// startWithOrchestrator is the wanted start agent of Claude Code, or nil when
// the setup does not say.
func (i *Installer) startWithOrchestrator() *bool {
	if i.opts.SetClaudeDefaultAgent {
		on := true
		return &on
	}
	return i.config.Claude.StartWithOrchestrator
}

// planStartAgent plans the "agent" key of .claude/settings.json.
func (i *Installer) planStartAgent(projectDir string) ([]domain.PlannedAction, error) {
	want := i.startWithOrchestrator()
	if want == nil {
		return nil, nil
	}
	path := filepath.Join(projectDir, ".claude", "settings.json")
	doc, err := fileutil.ReadJSONTarget(projectDir, path)
	if err != nil && !managed.Unwritable(err) {
		return nil, fmt.Errorf("read claude settings: %w", err)
	}
	action := domain.PlannedAction{
		ID:          string(domain.AgentClaudeCode) + "-default-agent-settings",
		Agent:       domain.AgentClaudeCode,
		Component:   domain.ComponentAgents,
		Action:      domain.ActionSkip,
		TargetPath:  path,
		Description: startAgentDescription,
	}
	current, set := doc[StartAgentKey]
	switch {
	case *want && doc == nil:
		action.Action = domain.ActionCreate
	case *want && !set, !*want && current == OrchestratorAgent:
		action.Action = domain.ActionUpdate
	}
	if err != nil && *want && !set {
		action.Unmet = []string{StartAgentKey + ": " + OrchestratorAgent}
	}
	return []domain.PlannedAction{managed.LeaveAsIs(action, err)}, nil
}

// startAgentContent returns the settings file with the wanted start agent.
func (i *Installer) startAgentContent(projectDir, path string) (data []byte, on bool, err error) {
	doc, err := fileutil.ReadJSONTarget(projectDir, path)
	if err != nil {
		return nil, false, fmt.Errorf("read claude settings: %w", err)
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	want := i.startWithOrchestrator()
	on = want != nil && *want
	if on {
		doc[StartAgentKey] = OrchestratorAgent
	} else {
		delete(doc, StartAgentKey)
	}
	data, err = fileutil.MarshalForFile(projectDir, path, doc)
	return data, on, err
}

func (i *Installer) applyStartAgent(action domain.PlannedAction) error {
	data, on, err := i.startAgentContent(action.ProjectDir, action.TargetPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0o755); err != nil {
		return fmt.Errorf("create .claude dir: %w", err)
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, data, 0o644); err != nil {
		return fmt.Errorf("write claude settings: %w", err)
	}

	rel, err := filepath.Rel(i.projectDir, action.TargetPath)
	if err != nil {
		return fmt.Errorf("locate claude settings: %w", err)
	}
	if on {
		if err := managed.WriteManagedEntries(i.projectDir, rel, StartAgentKey, []string{OrchestratorAgent}); err != nil {
			return fmt.Errorf("write managed keys sidecar: %w", err)
		}
		return nil
	}
	keys, err := managed.ReadManagedKeys(i.projectDir, rel)
	if err != nil {
		return fmt.Errorf("read managed keys sidecar: %w", err)
	}
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == StartAgentKey })
	if err := managed.WriteManagedKeys(i.projectDir, rel, keys); err != nil {
		return fmt.Errorf("write managed keys sidecar: %w", err)
	}
	return nil
}
