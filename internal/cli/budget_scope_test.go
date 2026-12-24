package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/tokenprofile/session"
)

func seedClaudeResponses(t *testing.T, home, project string, tokensAt map[time.Duration]int) (payload string) {
	t.Helper()
	var lines []string
	for age, tokens := range tokensAt {
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":"m%d","model":"claude-opus-5-6","usage":{"input_tokens":%d}}}`,
			time.Now().Add(-age).UTC().Format(time.RFC3339), age, tokens))
	}
	file := filepath.Join(home, ".claude", "projects", session.ClaudeProjectSlug(project), "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"cwd": project, "transcript_path": file})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func seedOldSubAgent(t *testing.T, home, project string, age time.Duration, tokens int) {
	t.Helper()
	file := filepath.Join(home, ".claude", "projects", session.ClaudeProjectSlug(project), "s", "subagents", "agent-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	line := fmt.Sprintf(`{"type":"assistant","message":{"id":"sub","model":"claude-opus-5-6","usage":{"input_tokens":%d}}}`, tokens)
	if err := os.WriteFile(file, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
}

func TestBudgets_HookAndReportAgreeOnALongSession_AC_4(t *testing.T) {
	home, project := seedUsageProject(t, map[string]any{"session_token_budget": 1000, "enforcement": "block"})
	payload := seedClaudeResponses(t, home, project, map[time.Duration]int{72 * time.Hour: 300, time.Hour: 100})
	seedOldSubAgent(t, home, project, 48*time.Hour, 700)
	if _, code, err := runHarnessHook(t, "claude", "PreToolUse", payload); code != exitcode.HookBlock {
		t.Errorf("hook: code %d (%v), want a block", code, err)
	}
	var out bytes.Buffer
	var ae *exitcode.AppError
	if err := RunTokenUsage([]string{"--against-budget"}, &out); !errors.As(err, &ae) || ae.Code != exitcode.Budget {
		t.Errorf("token-usage --against-budget passed the session the hook blocks:\n%s", out.String())
	}
}

func TestBudgetHook_WithoutTranscriptPathUsesTheLargestSession_AC_4(t *testing.T) {
	home, project := seedUsageProject(t, map[string]any{"session_token_budget": 1000, "enforcement": "block"})
	seedClaudeResponses(t, home, project, map[time.Duration]int{time.Hour: 1500})
	payload, err := json.Marshal(map[string]any{"cwd": project})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, err := runHarnessHook(t, "claude", "PreToolUse", string(payload)); code != exitcode.HookBlock {
		t.Errorf("code %d (%v), want a block", code, err)
	}
}

func TestRunTokenUsage_SizesSessionsFromTheirStart_AC_4(t *testing.T) {
	home, project := seedUsageProject(t, nil)
	seedClaudeResponses(t, home, project, map[time.Duration]int{240 * time.Hour: 300, time.Hour: 100})
	seedOldSubAgent(t, home, project, 240*time.Hour, 700)
	var out bytes.Buffer
	if err := RunTokenUsage([]string{"--json", "--since=7d"}, &out); err != nil {
		t.Fatal(err)
	}
	var got session.Aggregation
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.MaxSessionTokens != 1100 || got.Total.TotalTokens != 100 {
		t.Errorf("largest session %d, total %d, want 1100 and 100", got.MaxSessionTokens, got.Total.TotalTokens)
	}
}

func TestBudgetHook_ClaudeIgnoresPiUsage_AC_4(t *testing.T) {
	home, project := seedUsageProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
	payload := seedClaudeResponses(t, home, project, map[time.Duration]int{time.Hour: 600})
	seedPiSession(t, home, project, 700)
	if _, code, err := runHarnessHook(t, "claude", "PreToolUse", payload); code != exitcode.OK {
		t.Errorf("code %d (%v): Pi usage counted against the Claude Code budget", code, err)
	}
}

func TestHarnessUsage_ReadsOnlyWhatABudgetNeeds_AC_4(t *testing.T) {
	home, project := seedUsageProject(t, nil)
	in := budgetHookInput{Cwd: project}
	if err := json.Unmarshal([]byte(seedClaudeResponses(t, home, project, map[time.Duration]int{time.Hour: 600, 72 * time.Hour: 50})), &in); err != nil {
		t.Fatal(err)
	}
	if got := harnessUsage("claude", home, project, domain.UsageConfig{SessionTokenBudget: 1}, in); got.MaxSessionTokens != 650 || got.Total.TotalTokens != 0 {
		t.Errorf("session budget only: %+v, want session 650 and no daily scan", got)
	}
	in.TranscriptPath = filepath.Join(project, "elsewhere.jsonl")
	if err := os.WriteFile(in.TranscriptPath, []byte(`{"type":"assistant","message":{"model":"claude-opus-5-6","usage":{"input_tokens":9000}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := harnessUsage("claude", home, project, domain.UsageConfig{DailyTokenBudget: 1}, in); got.MaxSessionTokens == 9000 || got.Total.TotalTokens != 600 {
		t.Errorf("daily budget only: %+v, want 600 for the day and the session left unread", got)
	}
}

func TestBudgets_LeaveOpenCodeOut_AC_5(t *testing.T) {
	argsFile := fakeOpenCode(t, `echo '{"sessions":1,"models":[{"model":{"id":"gpt-6.2-sol"},"tokens":{"input":5000}}]}'`)
	home := os.Getenv("HOME")
	project, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	if agg := harnessUsage("claude", home, project, domain.UsageConfig{DailyTokenBudget: 1000}, budgetHookInput{Cwd: project}); agg.Total.TotalTokens != 0 {
		t.Errorf("usage = %+v, want none", agg)
	}
	if args, err := os.ReadFile(argsFile); err == nil {
		t.Errorf("the hook ran opencode %s", args)
	}

	if err := os.MkdirAll(".squadai", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".squadai", "project.json"), []byte(`{"version":1,"usage":{"daily_token_budget":1000,"enforcement":"block"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunTokenUsage([]string{"--against-budget"}, &out); err != nil || !strings.Contains(out.String(), "gpt-6.2-sol") {
		t.Errorf("--against-budget: %v, want the OpenCode row reported and the budget met:\n%s", err, out.String())
	}
}
