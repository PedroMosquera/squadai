package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/tokenprofile/session"
)

const budgetHookWindow = 24 * time.Hour

// ccusageTimeout stays well under the 10s hook timeout: a slow ccusage must end
// in the fail-open path, because under block a hook timeout refuses the call.
var ccusageTimeout = 5 * time.Second

// harnessUsage returns the harness's own usage that the budgets in usage need:
// its last 24h in this project for the daily one, and MaxSessionTokens set to
// the current session for the session one. Inside a session the session budget
// means this session, not the largest one of the day, which would lock every new
// session after one big one. nil means the harness has no usage source on this
// machine.
func harnessUsage(harness, homeDir, projectDir string, usage domain.UsageConfig, in budgetHookInput) *session.Aggregation {
	var daily func() *session.Aggregation
	var sessionTokens func(path string) int
	switch harness {
	case "codex":
		return codexUsageFromCcusage(in)
	case "pi":
		dir := session.PiSessionDir(homeDir, projectDir)
		if in.TranscriptPath != "" {
			// The session file's own directory also covers --session-dir.
			dir = filepath.Dir(in.TranscriptPath)
		}
		daily = func() *session.Aggregation { return session.PiUsage(dir, budgetHookWindow) }
		sessionTokens = session.PiSessionTokens
	default:
		daily = func() *session.Aggregation { return session.ClaudeUsage(homeDir, projectDir, budgetHookWindow) }
		sessionTokens = session.ClaudeTranscriptTokens
	}
	agg := &session.Aggregation{}
	if usage.DailyTokenBudget > 0 || in.TranscriptPath == "" {
		agg = daily()
	}
	if usage.SessionTokenBudget > 0 && in.TranscriptPath != "" {
		agg.MaxSessionTokens = sessionTokens(in.TranscriptPath)
	}
	return agg
}

// ccusageCodexSessions is the subset of `ccusage codex session --json` that
// budgets need (rust/adapters/codex/src/report.rs in github.com/ccusage/ccusage).
// inputTokens already excludes cached input, matching the Claude figure.
type ccusageCodexSessions struct {
	Sessions []struct {
		SessionFile  string `json:"sessionFile"`
		LastActivity string `json:"lastActivity"`
		InputTokens  int    `json:"inputTokens"`
		OutputTokens int    `json:"outputTokens"`
	} `json:"sessions"`
}

// codexUsageFromCcusage reads Codex usage through ccusage, because the Codex
// rollout format is undocumented. ccusage reports no project directory, so the
// daily figure counts every Codex session active in the last 24h, whole. nil
// when ccusage is missing or fails.
func codexUsageFromCcusage(in budgetHookInput) *session.Aggregation {
	bin, err := exec.LookPath("ccusage")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), ccusageTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "codex", "session", "--json", "--offline")
	// The npm bin is a launcher: killing it leaves the native child holding
	// stdout, and Output would wait for that child to exit.
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var report ccusageCodexSessions
	if err := json.Unmarshal(out, &report); err != nil {
		return nil
	}

	current := strings.TrimSuffix(filepath.Base(in.TranscriptPath), ".jsonl")
	cutoff := time.Now().Add(-budgetHookWindow)
	agg := &session.Aggregation{ByModel: map[string]session.Usage{}, Period: budgetHookWindow.String()}
	for _, s := range report.Sessions {
		tokens := s.InputTokens + s.OutputTokens
		if in.TranscriptPath != "" && s.SessionFile == current {
			agg.MaxSessionTokens = tokens
		}
		// An unparseable timestamp counts, so a format change over-reports
		// rather than silently lifting the budget.
		if t, err := time.Parse(time.RFC3339, s.LastActivity); err == nil && t.Before(cutoff) {
			continue
		}
		agg.Total.InputTokens += s.InputTokens
		agg.Total.OutputTokens += s.OutputTokens
		agg.Total.TotalTokens += tokens
		agg.Total.SessionCount++
	}
	return agg
}

// warnNoUsageSource allows the event and says that the budget is not enforced:
// once per session, or once a month when a budget would only give a warning.
func warnNoUsageSource(stdout io.Writer, harness, sessionID string, onlyWarns bool) error {
	name := harness
	if !onlyWarns {
		name += "-" + markerName(cmp.Or(sessionID, "unknown"))
	}
	if !firstTime(name) {
		return nil
	}
	return writeHookJSON(stdout, map[string]any{
		"systemMessage": "squadai: token budget not enforced in " + harness + ": no usage source found. Install ccusage (https://github.com/ccusage/ccusage) to enable it.",
	})
}

// firstWarning reports whether the session has not heard yet that it passed this
// limit, today for the daily one. Pi sends no session id, only the session's file.
func firstWarning(harness string, in budgetHookInput, f budgetFinding, now time.Time) bool {
	id := in.SessionID
	if id == "" && in.TranscriptPath != "" {
		id = strings.TrimSuffix(filepath.Base(in.TranscriptPath), ".jsonl")
	}
	name := fmt.Sprintf("%s-%s-%s-%d", harness, markerName(id), f.Kind, f.Limit)
	if f.Kind == "daily" {
		name += now.Format("-" + time.DateOnly)
	}
	return id == "" || firstTime(name)
}

func markerName(sessionID string) string {
	return filepath.Base(filepath.Clean("/" + sessionID))
}

// firstTime reports whether this is the first call with name in a month. It is
// also true when that cannot be told: a message too many beats a missing one.
func firstTime(name string) bool {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return true
	}
	first, err := markSessionAsked(filepath.Join(cacheDir, "squadai", "budget-hook"), name)
	return first || err != nil
}
