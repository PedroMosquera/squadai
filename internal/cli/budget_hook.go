package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
)

// budgetHookMaxInput bounds the stdin read; a hook payload is a few KB.
const budgetHookMaxInput = 1 << 20

// budgetHookInput is the subset of the Claude Code hook payload budget-hook
// reads (common input fields, https://code.claude.com/docs/en/hooks).
type budgetHookInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
}

// RunBudgetHook implements the hidden `squadai budget-hook --event <name>
// [--harness claude|codex|pi]` that the hooks component installs into
// .claude/settings.json, .codex/hooks.json and the Pi extension. It reads the
// hook payload on stdin and answers per the Claude Code hook contract, which
// Codex hooks share and the Pi extension translates:
//
//   - within budget, or enforcement unset or off: exit 0, no output (allow)
//   - over budget under warn: exit 0 with a JSON systemMessage, once per session
//     for each budget, the daily one again each day; PreToolUse stays silent
//   - over budget on Stop under any other enforcement: exit 0 with a systemMessage
//   - over budget under ask, on PreToolUse: exit 0 with permissionDecision "ask"
//   - over budget under block, on PreToolUse or UserPromptSubmit: an
//     exitcode.HookBlock error, which main.go turns into exit 2 with the
//     reason on stderr. A prompt in Claude Code gets the decision as JSON too,
//     because the command that apply writes under warn always ends with exit 0
//
// Every other failure exits 1, which Claude Code treats as non-blocking
// unless the entry sets onFailure "block". Under codex, ask acts as warn, and
// usage comes from ccusage; without it the hook allows and says so, see
// warnNoUsageSource. Otherwise it reads only the project config and local transcripts, as
// far back as the set budgets need; no network.
func RunBudgetHook(args []string, stdin io.Reader, stdout io.Writer) error {
	event, harness := "", "claude"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--event" && i+1 < len(args):
			i++
			event = args[i]
		case strings.HasPrefix(args[i], "--event="):
			event = strings.TrimPrefix(args[i], "--event=")
		case args[i] == "--harness" && i+1 < len(args):
			i++
			harness = args[i]
		case strings.HasPrefix(args[i], "--harness="):
			harness = strings.TrimPrefix(args[i], "--harness=")
		}
	}
	switch event {
	case "PreToolUse", "UserPromptSubmit", "Stop":
	default:
		return fmt.Errorf("budget-hook: unsupported --event %q (want PreToolUse, UserPromptSubmit or Stop)", event)
	}
	switch harness {
	case "claude", "codex", "pi":
	default:
		return fmt.Errorf("budget-hook: unsupported --harness %q (want claude, codex or pi)", harness)
	}

	data, err := io.ReadAll(io.LimitReader(stdin, budgetHookMaxInput))
	if err != nil {
		return fmt.Errorf("budget-hook: read hook input: %w", err)
	}
	var in budgetHookInput
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &in); err != nil {
			return fmt.Errorf("budget-hook: parse hook input: %w", err)
		}
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("budget-hook: resolve home directory: %w", err)
	}
	projectDir := hookProjectDir(in, harness)
	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return fmt.Errorf("budget-hook: %w", err)
	}
	usage := merged.Usage
	// evaluateBudgets reads an unset enforcement as warn; here unset means
	// "not configured", matching the install rule, so stale entries stay inert.
	if usage.Enforcement == "" || usage.Enforcement == "off" {
		return nil
	}
	if usage.DailyTokenBudget <= 0 && usage.SessionTokenBudget <= 0 {
		return nil
	}

	daily := harnessUsage(harness, homeDir, projectDir, usage, in)
	if daily == nil {
		return warnNoUsageSource(stdout, harness, in.SessionID, onlyWarns(usage, harness))
	}

	report := evaluateBudgets(usage, daily)
	if onlyWarns(usage, harness) {
		if event == "PreToolUse" {
			return nil
		}
		report.Findings = slices.DeleteFunc(report.Findings, func(f budgetFinding) bool {
			return f.Over && !firstWarning(harness, in, f, time.Now())
		})
	}
	reason := overBudgetReason(report)
	if reason == "" {
		return nil
	}
	switch {
	case event == "Stop":
		// A Stop "block" keeps Claude working, the opposite of a budget stop.
		return writeHookJSON(stdout, map[string]any{"systemMessage": "squadai: " + reason})
	case usage.Enforcement == "block":
		if harness == "claude" && event == "UserPromptSubmit" {
			if err := writeHookJSON(stdout, map[string]any{"decision": "block", "reason": "squadai: " + reason}); err != nil {
				return err
			}
		}
		return exitcode.ErrBudgetHookBlock(reason)
	case usage.Enforcement == "ask" && event == "PreToolUse":
		return writeHookJSON(stdout, map[string]any{"hookSpecificOutput": map[string]any{
			"hookEventName":            "PreToolUse",
			"permissionDecision":       "ask",
			"permissionDecisionReason": reason,
		}})
	default:
		return writeHookJSON(stdout, map[string]any{"systemMessage": "squadai: " + reason})
	}
}

// onlyWarns reports whether passing a budget has no consequence but a message.
// Codex rejects permissionDecision "ask", so ask acts as warn there.
func onlyWarns(usage domain.UsageConfig, harness string) bool {
	return usage.Enforcement == "warn" || usage.Enforcement == "ask" && harness == "codex"
}

// hookProjectDir prefers CLAUDE_PROJECT_DIR, the project root Claude Code
// exports to hooks, over the payload cwd, which follows cd inside the session.
func hookProjectDir(in budgetHookInput, harness string) string {
	if d := os.Getenv("CLAUDE_PROJECT_DIR"); d != "" && harness == "claude" {
		return d
	}
	if in.Cwd != "" {
		return in.Cwd
	}
	d, _ := os.Getwd()
	return d
}

func overBudgetReason(r *budgetReport) string {
	if r == nil {
		return ""
	}
	var parts []string
	for _, f := range r.Findings {
		if !f.Over {
			continue
		}
		window := "in the last 24h"
		if f.Kind == "session" {
			window = "in this session"
		}
		parts = append(parts, fmt.Sprintf("%s token budget exceeded: %d / %d tokens %s", f.Kind, f.Used, f.Limit, window))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + " (enforcement: " + r.Enforcement + ")"
}

func writeHookJSON(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("budget-hook: marshal response: %w", err)
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}
