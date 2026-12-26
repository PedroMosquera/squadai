// Package agent_teams installs the Claude Code Agent Teams runtime opt-in.
//
// When MergedConfig.Claude.AgentTeams.Enabled is true, the installer ensures
// .claude/settings.json contains env.CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1.
// When the flag is false, the installer removes that env var if it is on record
// as set by SquadAI. A value of the user's stays.
//
// The installer only emits actions for the Claude Code adapter. Other adapters
// are silently skipped — Agent Teams is a Claude Code feature.
package agent_teams

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/domain"
)

// Installer implements domain.ComponentInstaller for the Agent Teams opt-in.
type Installer struct {
	desired bool
}

// New returns an Installer driven by the merged Claude.AgentTeams.Enabled flag.
func New(enabled bool) *Installer {
	return &Installer{desired: enabled}
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentAgentTeams
}

// Plan computes whether the env var needs to be added, removed, or left alone.
// Always returns at most one action and only for the Claude Code adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if adapter.ID() != domain.AgentClaudeCode {
		return nil, nil
	}

	settingsPath := filepath.Join(projectDir, ".claude", "settings.json")
	_, changed, err := claude.RenderAgentTeamsEnv(projectDir, i.desired)

	actionID := "claude-agent-teams"
	if left := i.leftAsIs(err); left != "" {
		return []domain.PlannedAction{{
			ID:          actionID,
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgentTeams,
			Action:      domain.ActionSkip,
			Mode:        domain.ModeKeptForUser,
			TargetPath:  settingsPath,
			Description: left,
		}}, nil
	}
	if err != nil {
		return nil, err
	}
	if !changed {
		return []domain.PlannedAction{{
			ID:          actionID,
			Agent:       adapter.ID(),
			Component:   domain.ComponentAgentTeams,
			Action:      domain.ActionSkip,
			TargetPath:  settingsPath,
			Description: agentTeamsDescription(i.desired, true),
		}}, nil
	}

	actionType := domain.ActionUpdate
	// File does not exist yet → we'll create it (only meaningful when enabling).
	if _, statErr := os.Stat(settingsPath); os.IsNotExist(statErr) && i.desired {
		actionType = domain.ActionCreate
	}

	return []domain.PlannedAction{{
		ID:          actionID,
		Agent:       adapter.ID(),
		Component:   domain.ComponentAgentTeams,
		Action:      actionType,
		TargetPath:  settingsPath,
		Description: agentTeamsDescription(i.desired, false),
	}}, nil
}

// leftAsIs returns the line that tells the user why the env var is not as the
// setup wants it, or "" when err does not say that.
func (i *Installer) leftAsIs(err error) string {
	var left *claude.LeftAsIsError
	switch {
	case !errors.As(err, &left):
		return ""
	case i.desired:
		return left.Error() + ", so SquadAI did not switch on Agent Teams"
	default:
		return left.Error() + ", so Agent Teams stays on until you delete it"
	}
}

// Apply toggles the env var to match the desired state. Idempotent.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}
	projectDir := filepath.Dir(filepath.Dir(action.TargetPath)) // strip /.claude/settings.json
	if _, err := claude.SetAgentTeamsEnv(projectDir, i.desired); err != nil {
		return fmt.Errorf("set agent teams env: %w", err)
	}
	return nil
}

// Verify reports whether the env var matches the desired state.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if adapter.ID() != domain.AgentClaudeCode {
		return nil, nil
	}

	_, _, err := claude.RenderAgentTeamsEnv(projectDir, i.desired)
	if left := i.leftAsIs(err); left != "" {
		severity := domain.SeverityInfo
		if i.desired {
			severity = domain.SeverityWarning
		}
		return []domain.VerifyResult{{
			Check:     "agent-teams-state",
			Passed:    true,
			Severity:  severity,
			Component: string(domain.ComponentAgentTeams),
			Message:   left,
		}}, nil
	}

	got, err := claude.AgentTeamsEnabled(projectDir)
	if err != nil {
		return []domain.VerifyResult{{
			Check:     "agent-teams-state",
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: string(domain.ComponentAgentTeams),
			Message:   fmt.Sprintf("read claude settings: %v", err),
		}}, nil
	}

	if got != i.desired {
		return []domain.VerifyResult{{
			Check:     "agent-teams-state",
			Passed:    false,
			Severity:  domain.SeverityError,
			Component: string(domain.ComponentAgentTeams),
			Message:   fmt.Sprintf("agent teams env var mismatch: want %v, got %v", i.desired, got),
		}}, nil
	}

	return []domain.VerifyResult{{
		Check:     "agent-teams-state",
		Passed:    true,
		Severity:  domain.SeverityInfo,
		Component: string(domain.ComponentAgentTeams),
	}}, nil
}

// RenderContent returns the bytes Apply would write, computed from the current
// on-disk file. Used by the diff renderer.
func (i *Installer) RenderContent(action domain.PlannedAction) ([]byte, error) {
	out, _, err := claude.RenderAgentTeamsEnv(filepath.Dir(filepath.Dir(action.TargetPath)), i.desired)
	return out, err
}

// agentTeamsDescription returns the Description string used in PlannedActions.
// settled indicates ActionSkip — the desired state already matches disk.
func agentTeamsDescription(desired, settled bool) string {
	switch {
	case settled && desired:
		return "Agent Teams already enabled"
	case settled && !desired:
		return "Agent Teams already disabled"
	case desired:
		return "enable Claude Code Agent Teams (set " + claude.AgentTeamsEnvVar + "=1)"
	default:
		return "disable Claude Code Agent Teams (remove " + claude.AgentTeamsEnvVar + ")"
	}
}
