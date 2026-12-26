package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	claudeadapter "github.com/PedroMosquera/squadai/internal/adapters/claude"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

const codexBudgetActionID = "codex-budget-hooks"

// CodexHooksPath is the project hooks file Codex loads once the project is
// trusted. It takes the Claude Code hooks schema (codex-rs/config/src/hook_config.rs
// in github.com/openai/codex), so the Claude reconcile helpers apply as is.
func CodexHooksPath(projectDir string) string {
	return filepath.Join(projectDir, ".codex", "hooks.json")
}

// CodexBudgetHooks returns the Codex entries enforcing usage, or nil under the
// same rule as BudgetHooks. Codex rejects permissionDecision "ask", so ask
// installs the warn set. Codex before 0.173.0 ignores onFailure and allows.
func CodexBudgetHooks(usage domain.UsageConfig) domain.HooksConfig {
	claude := BudgetHooks(usage)
	if len(claude) == 0 {
		return nil
	}
	out := domain.HooksConfig{}
	for ev := range claude {
		if ev == "PreToolUse" && usage.Enforcement != "block" {
			continue
		}
		e := domain.HookEntry{Type: "command", Command: budgetHookPrefix + "--harness codex --event " + ev, Timeout: budgetHookTimeout,
			OnFailure: claude[ev][0].Hooks[0].OnFailure}
		out[ev] = []domain.HookMatcher{{Hooks: []domain.HookEntry{e}}}
	}
	return out
}

// codexDesired is every entry SquadAI owns in .codex/hooks.json.
func (i *Installer) codexDesired() domain.HooksConfig {
	out := CodexBudgetHooks(i.usage)
	for ev, ms := range CodexMemoryHooks(i.captureOnStop) {
		if out == nil {
			out = domain.HooksConfig{}
		}
		out[ev] = append(out[ev], ms...)
	}
	return out
}

// renderCodexHooks returns hooks.json with the owned entries reconciled. A nil
// result with changed set means that SquadAI created the file and nothing is
// left in it, so it should go.
func (i *Installer) renderCodexHooks(path string) (out []byte, changed bool, err error) {
	projectDir := filepath.Dir(filepath.Dir(path))
	out, changed, err = claudeadapter.RenderHooks(projectDir, path, i.codexDesired(), ownedCommand)
	if err != nil || !changed || strings.TrimSpace(string(out)) != "{}" {
		return out, changed, err
	}
	created, err := managed.ListCreatedFiles(projectDir)
	if err != nil {
		return nil, false, fmt.Errorf("read created files: %w", err)
	}
	if slices.Contains(created, filepath.Join(".codex", "hooks.json")) {
		return nil, true, nil
	}
	return out, true, nil
}

func (i *Installer) planCodexBudget(projectDir string) ([]domain.PlannedAction, error) {
	path := CodexHooksPath(projectDir)
	desired := i.codexDesired()
	out, changed, err := i.renderCodexHooks(path)
	if managed.Unwritable(err) {
		if len(desired) == 0 && !MentionsOwned(out) {
			return nil, nil
		}
		return []domain.PlannedAction{leaveAsIs(domain.PlannedAction{ID: codexBudgetActionID, Agent: domain.AgentCodex, TargetPath: path}, err, changed, len(desired) > 0)}, nil
	}
	if err != nil {
		return nil, err
	}
	if !changed && len(desired) == 0 {
		return nil, nil
	}
	action := domain.PlannedAction{ID: codexBudgetActionID, Agent: domain.AgentCodex, Component: domain.ComponentHooks, TargetPath: path}
	_, statErr := os.Stat(path)
	switch {
	case !changed:
		action.Action = domain.ActionSkip
		action.Description = "codex hooks already installed"
	case out == nil:
		action.Action = domain.ActionDelete
		action.Description = "remove SquadAI hooks and the now empty .codex/hooks.json"
	case len(desired) == 0:
		action.Action = domain.ActionUpdate
		action.Description = "remove SquadAI hooks from .codex/hooks.json"
	case os.IsNotExist(statErr):
		action.Action = domain.ActionCreate
		action.Description = fmt.Sprintf("merge %d hook event(s) into .codex/hooks.json", len(desired))
	default:
		action.Action = domain.ActionUpdate
		action.Description = fmt.Sprintf("merge %d hook event(s) into .codex/hooks.json", len(desired))
	}
	return []domain.PlannedAction{action}, nil
}

func (i *Installer) applyCodexBudget(action domain.PlannedAction) error {
	out, changed, err := i.renderCodexHooks(action.TargetPath)
	if err != nil || !changed {
		return err
	}
	if out == nil {
		if err := fileutil.Remove(action.ProjectDir, action.TargetPath); err != nil {
			return fmt.Errorf("remove codex hooks: %w", err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0o755); err != nil {
		return fmt.Errorf("create .codex dir: %w", err)
	}
	if _, err := fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, out, 0o644); err != nil {
		return fmt.Errorf("write codex hooks: %w", err)
	}
	return nil
}

func (i *Installer) verifyCodexBudget(projectDir string) []domain.VerifyResult {
	if len(i.codexDesired()) == 0 {
		return nil
	}
	r := domain.VerifyResult{Check: "codex-budget-hooks", Passed: true, Severity: domain.SeverityInfo, Component: string(domain.ComponentHooks)}
	path := CodexHooksPath(projectDir)
	_, changed, err := i.renderCodexHooks(path)
	if managed.Unwritable(err) {
		r.Severity, r.Message = domain.SeverityWarning, leaveAsIs(domain.PlannedAction{TargetPath: path}, err, changed, true).Description
	} else if err != nil || changed {
		r.Passed, r.Severity = false, domain.SeverityError
		r.Message = "SquadAI hooks in .codex/hooks.json are missing or out of date"
	}
	return []domain.VerifyResult{r}
}
