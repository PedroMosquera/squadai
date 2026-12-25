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
	startAgentKey         = "agent"
	orchestratorAgent     = "orchestrator"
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
	doc, err := fileutil.ReadJSONFile(path)
	if err != nil {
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
	current, set := doc[startAgentKey]
	switch {
	case *want && doc == nil:
		action.Action = domain.ActionCreate
	case *want && !set, !*want && current == orchestratorAgent:
		action.Action = domain.ActionUpdate
	}
	return []domain.PlannedAction{action}, nil
}

// startAgentContent returns the settings file with the wanted start agent.
func (i *Installer) startAgentContent(path string) (data []byte, on bool, err error) {
	doc, err := fileutil.ReadJSONFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("read claude settings: %w", err)
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	want := i.startWithOrchestrator()
	on = want != nil && *want
	if on {
		doc[startAgentKey] = orchestratorAgent
	} else {
		delete(doc, startAgentKey)
	}
	data, err = fileutil.MarshalForFile(path, doc)
	return data, on, err
}

func (i *Installer) applyStartAgent(action domain.PlannedAction) error {
	data, on, err := i.startAgentContent(action.TargetPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0o755); err != nil {
		return fmt.Errorf("create .claude dir: %w", err)
	}
	if _, err := fileutil.WriteAtomic(action.TargetPath, data, 0o644); err != nil {
		return fmt.Errorf("write claude settings: %w", err)
	}

	rel, err := filepath.Rel(i.projectDir, action.TargetPath)
	if err != nil {
		return fmt.Errorf("locate claude settings: %w", err)
	}
	if on {
		if err := managed.WriteManagedEntries(i.projectDir, rel, startAgentKey, []string{orchestratorAgent}); err != nil {
			return fmt.Errorf("write managed keys sidecar: %w", err)
		}
		return nil
	}
	keys, err := managed.ReadManagedKeys(i.projectDir, rel)
	if err != nil {
		return fmt.Errorf("read managed keys sidecar: %w", err)
	}
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == startAgentKey })
	if err := managed.WriteManagedKeys(i.projectDir, rel, keys); err != nil {
		return fmt.Errorf("write managed keys sidecar: %w", err)
	}
	return nil
}
