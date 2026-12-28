package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

// says returns what each event of one harness answers, in order.
func says(t *testing.T, harness, payload string, events ...string) []string {
	t.Helper()
	var out []string
	for _, ev := range events {
		stdout, code, err := runHarnessHook(t, harness, ev, payload)
		if code != exitcode.OK {
			t.Fatalf("%s: code %d (%v), want 0", ev, code, err)
		}
		if stdout != "" {
			stdout = systemMessage(t, stdout)
		}
		out = append(out, stdout)
	}
	return out
}

func with(t *testing.T, payload, key string, value any) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		t.Fatal(err)
	}
	doc[key] = value
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestBudgetHook_AC_5_WarnsOncePerSession(t *testing.T) {
	payload := seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "warn"}, 1500)
	got := says(t, "claude", payload, "PreToolUse", "UserPromptSubmit", "Stop", "UserPromptSubmit", "Stop")
	if !strings.Contains(got[1], "daily token budget exceeded") || strings.Join(got, "") != got[1] {
		t.Errorf("answers = %q, want one warning, on the first prompt", got)
	}
	if got := says(t, "claude", with(t, payload, "session_id", "another"), "Stop"); got[0] == "" {
		t.Error("another session does not hear of it")
	}
}

func TestBudgetHook_AC_5_ASessionOpenForDaysHearsOfTheDailyBudgetEachDay(t *testing.T) {
	seedHookProject(t, map[string]any{"daily_token_budget": 1000}, 0)
	today := time.Date(2026, 12, 28, 9, 0, 0, 0, time.Local)
	for kind, again := range map[string]bool{"daily": true, "session": false} {
		var got []bool
		for _, now := range []time.Time{today, today.Add(8 * time.Hour), today.AddDate(0, 0, 1), today.AddDate(0, 0, 1)} {
			got = append(got, firstWarning("claude", budgetHookInput{SessionID: "s1"}, budgetFinding{Kind: kind, Limit: 1000}, now))
		}
		if want := []bool{true, false, again, false}; !slices.Equal(got, want) {
			t.Errorf("%s budget: warned %v on one day and the next, want %v", kind, got, want)
		}
	}
}

func TestBudgetHook_AC_5_EachBudgetHasItsOwnWarning(t *testing.T) {
	usage := map[string]any{"session_token_budget": 1000, "daily_token_budget": 2000, "enforcement": "warn"}
	payload := seedHookProject(t, usage, 1500)
	if got := says(t, "claude", payload, "UserPromptSubmit"); !strings.Contains(got[0], "session token budget") || strings.Contains(got[0], "daily") {
		t.Fatalf("got %q, want the session budget only", got[0])
	}
	var in budgetHookInput
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(in.TranscriptPath, "current", "other", 1)
	data, err := os.ReadFile(in.TranscriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, data, 0o644); err != nil {
		t.Fatal(err)
	}
	got := says(t, "claude", payload, "UserPromptSubmit", "Stop")
	if !strings.Contains(got[0], "daily token budget exceeded: 3000 / 2000") || strings.Contains(got[0], "session token budget") || got[1] != "" {
		t.Errorf("got %q, want the daily budget once and the session budget not again", got)
	}
}

func TestBudgetHook_AC_5_EqualLimitsStillHaveTwoWarnings(t *testing.T) {
	seedHookProject(t, map[string]any{"daily_token_budget": 1000}, 0)
	for _, kind := range []string{"session", "daily"} {
		if !firstWarning("claude", budgetHookInput{SessionID: "s1"}, budgetFinding{Kind: kind, Limit: 1000}, time.Now()) {
			t.Errorf("no warning for the %s budget", kind)
		}
	}
}

func TestBudgetHook_AC_5_ASessionIDCannotLeaveTheFolderOfTheMarkers(t *testing.T) {
	payload := with(t, seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "warn"}, 1500), "session_id", "../../../other")
	if got := says(t, "claude", payload, "Stop", "Stop"); got[0] == "" || got[1] != "" {
		t.Errorf("answers = %q, want one warning", got)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(cache, "squadai")); err != nil || len(entries) != 1 || entries[0].Name() != "budget-hook" {
		t.Errorf("the cache folder has %v (%v), want only budget-hook", entries, err)
	}
}

func TestBudgetHook_AC_5_AHigherLimitHasItsOwnWarning(t *testing.T) {
	payload := seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "warn"}, 1500)
	first := says(t, "claude", payload, "UserPromptSubmit")
	project, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	writeUserFile(t, filepath.Join(project, ".squadai", "project.json"), `{"usage":{"daily_token_budget":1200,"enforcement":"warn"}}`)
	got := says(t, "claude", payload, "UserPromptSubmit", "Stop")
	if first[0] == "" || !strings.Contains(got[0], "1500 / 1200") || got[1] != "" {
		t.Errorf("answers = %q then %q, want one warning for each limit", first, got)
	}
}

func TestBudgetHook_AC_5_WarnsEveryTimeWhenItCannotRemember(t *testing.T) {
	usage := map[string]any{"daily_token_budget": 1000, "enforcement": "warn"}
	t.Run("no session", func(t *testing.T) {
		payload := with(t, with(t, seedHookProject(t, usage, 1500), "session_id", ""), "transcript_path", "")
		if got := says(t, "claude", payload, "UserPromptSubmit", "Stop"); got[0] == "" || got[1] == "" {
			t.Errorf("answers = %q, want a warning each time", got)
		}
	})
	t.Run("the marker cannot be written", func(t *testing.T) {
		payload := seedHookProject(t, usage, 1500)
		cache, err := os.UserCacheDir()
		if err != nil {
			t.Fatal(err)
		}
		writeUserFile(t, filepath.Join(cache, "squadai"), "a file where the folder should be")
		if got := says(t, "claude", payload, "UserPromptSubmit", "Stop"); got[0] == "" || got[1] == "" {
			t.Errorf("answers = %q, want a warning each time", got)
		}
	})
}

func TestBudgetHook_AC_5_TwoHooksAtTheSameMomentGiveOneWarning(t *testing.T) {
	payload := seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "warn"}, 1500)
	answers := make([]string, 16)
	var wg sync.WaitGroup
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i], _, _ = runHook(t, "Stop", payload)
		}()
	}
	wg.Wait()
	if n := strings.Count(strings.Join(answers, ""), "exceeded"); n != 1 {
		t.Errorf("%d warnings, want 1", n)
	}
}

func TestBudgetHook_AC_5_BlockAndAskAnswerEveryTime(t *testing.T) {
	for enforcement, events := range map[string][]string{
		"block": {"Stop", "Stop"},
		"ask":   {"UserPromptSubmit", "UserPromptSubmit", "Stop", "Stop"},
	} {
		payload := seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": enforcement}, 1500)
		for i, got := range says(t, "claude", payload, events...) {
			if got == "" {
				t.Errorf("%s: %s, answer %d is silent", enforcement, events[i], i+1)
			}
		}
	}
}

func TestBudgetHook_AC_5_AskInCodexIsAWarning(t *testing.T) {
	_, project := seedUsageProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "ask"})
	fakeCcusage(t, 1500)
	if got := says(t, "codex", codexPayload(project), "UserPromptSubmit", "Stop"); got[0] == "" || got[1] != "" {
		t.Errorf("answers = %q, want one warning", got)
	}
}

func TestBudgetHook_AC_5_PiHasNoSessionIDAndWarnsOncePerSessionFile(t *testing.T) {
	home, project := seedUsageProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "warn"})
	payload := with(t, seedPiSession(t, home, project, 1500), "session_id", "")
	if got := says(t, "pi", payload, "UserPromptSubmit", "Stop"); got[0] == "" || got[1] != "" {
		t.Errorf("answers = %q, want one warning", got)
	}
}

func TestBudgetHook_AC_5_CodexWithoutUsageSource(t *testing.T) {
	for enforcement, again := range map[string]bool{"warn": false, "ask": false, "block": true} {
		t.Run(enforcement, func(t *testing.T) {
			_, project := seedUsageProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": enforcement})
			t.Setenv("PATH", t.TempDir())
			payload := codexPayload(project)
			if got := says(t, "codex", payload, "UserPromptSubmit", "Stop"); !strings.Contains(got[0], "not enforced") || got[1] != "" {
				t.Errorf("answers = %q, want the notice once", got)
			}
			if got := says(t, "codex", with(t, payload, "session_id", "another"), "UserPromptSubmit"); (got[0] != "") != again {
				t.Errorf("the next session hears %q, want a notice = %v", got[0], again)
			}
			cache, err := os.UserCacheDir()
			if err != nil {
				t.Fatal(err)
			}
			markers, err := filepath.Glob(filepath.Join(cache, "squadai", "budget-hook", "*"))
			if err != nil || len(markers) == 0 {
				t.Fatalf("precondition: the notice is remembered, got %v (%v)", markers, err)
			}
			for _, marker := range markers {
				if err := os.Chtimes(marker, time.Now(), time.Now().Add(-31*24*time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			if got := says(t, "codex", with(t, payload, "session_id", "a month later"), "UserPromptSubmit", "Stop"); got[0] == "" || got[1] != "" {
				t.Errorf("a month later: %q, want the notice once", got)
			}
		})
	}
}

func TestBudgetHook_C_4_ABlockedPromptStaysBlockedUnderTheCommandForAWarning(t *testing.T) {
	payload := seedHookProject(t, map[string]any{"daily_token_budget": 1000, "enforcement": "block"}, 1500)
	stdout, code, err := runHook(t, "UserPromptSubmit", payload)
	if code != exitcode.HookBlock {
		t.Fatalf("code %d (%v), want 2", code, err)
	}
	var answer struct{ Decision, Reason string }
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil || answer.Decision != "block" || !strings.Contains(answer.Reason, "daily token budget exceeded") {
		t.Errorf("stdout %q (%v): the command for a warning ends with exit 0, so the answer has to block too", stdout, err)
	}
}
