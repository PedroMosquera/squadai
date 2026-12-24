package session

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func responseLine(id, model string, in, out, cacheRead, cacheWrite, cacheWrite1h int, at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_1h_input_tokens":%d}}}}`,
		at.UTC().Format(time.RFC3339Nano), id, model, in, out, cacheRead, cacheWrite, cacheWrite1h)
}

func mustAggregate(t *testing.T, home string, opts AggregateOptions) *Aggregation {
	t.Helper()
	agg, err := Aggregate(home, opts)
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	return agg
}

func TestAggregate_ClaudeResponseCountsOnce_C_3(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	one := responseLine("msg_1", "claude-opus-5-6", 100, 50, 1000, 0, 0, now)
	two := responseLine("msg_2", "claude-opus-5-6", 10, 5, 0, 0, 0, now)
	path := writeClaudeTranscript(t, home, "-p", "s1.jsonl", strings.Join([]string{one, one, one, two}, "\n"))
	writeClaudeTranscript(t, home, "-p", "s2.jsonl", one) // a resumed session repeats earlier responses

	u := mustAggregate(t, home, AggregateOptions{}).ByModel["claude-opus-5-6"]
	if u.InputTokens != 110 || u.OutputTokens != 55 || u.CacheReadTokens != 1000 {
		t.Errorf("in=%d out=%d read=%d, want 110 55 1000", u.InputTokens, u.OutputTokens, u.CacheReadTokens)
	}
	if got := ClaudeTranscriptTokens(path); got != 165 {
		t.Errorf("ClaudeTranscriptTokens = %d, want 165", got)
	}
}

func TestAggregate_ClaudeResumedSessionKeepsItsSize_C_3(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	copied := responseLine("m1", "claude-opus-5-6", 1000, 500, 0, 0, 0, now)
	writeClaudeTranscript(t, home, "-p", "a.jsonl", copied)
	resumed := writeClaudeTranscript(t, home, "-p", "b.jsonl", copied+"\n"+responseLine("m2", "claude-opus-5-6", 10, 5, 0, 0, 0, now))
	agg := mustAggregate(t, home, AggregateOptions{})
	if hook := ClaudeTranscriptTokens(resumed); agg.MaxSessionTokens != 1515 || hook != 1515 {
		t.Errorf("largest session: report %d, hook %d, want 1515 in both", agg.MaxSessionTokens, hook)
	}
	if agg.Total.TotalTokens != 1515 || agg.Total.SessionCount != 2 {
		t.Errorf("total = %d in %d sessions, want 1515 in 2", agg.Total.TotalTokens, agg.Total.SessionCount)
	}
}

func TestAggregate_ClaudePartialCountIsReplaced_C_3(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	path := writeClaudeTranscript(t, home, "-p", "s1.jsonl", strings.Join([]string{
		responseLine("m1", "claude-opus-5-6", 10, 3, 0, 0, 0, now),
		responseLine("m1", "claude-opus-5-6", 10, 500, 0, 0, 0, now),
		responseLine("m1", "claude-opus-5-6", 10, 40, 0, 0, 0, now),
	}, "\n"))
	u := mustAggregate(t, home, AggregateOptions{}).ByModel["claude-opus-5-6"]
	if want := (10*4 + 500*20) / 1e6; u.InputTokens != 10 || u.OutputTokens != 500 || math.Abs(u.EstimatedCost-want) > 1e-9 {
		t.Errorf("in=%d out=%d cost=%v, want 10 500 %v: the largest count is the final one", u.InputTokens, u.OutputTokens, u.EstimatedCost, want)
	}
	if got := ClaudeTranscriptTokens(path); got != 510 {
		t.Errorf("ClaudeTranscriptTokens = %d, want 510", got)
	}
}

func TestAggregate_ClaudeSubagentsCount_C_4(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	path := writeClaudeTranscript(t, home, "-p", "s1.jsonl", responseLine("m1", "claude-opus-5-6", 100, 50, 0, 0, 0, now))
	writeClaudeTranscript(t, home, "-p/s1/subagents", "agent-a.jsonl", responseLine("m2", "claude-opus-5-6", 10, 5, 0, 0, 0, now))
	writeClaudeTranscript(t, home, "-p/s1/subagents/workflows/w1", "agent-b.jsonl", responseLine("m3", "claude-sonnet-5-6", 7, 3, 0, 0, 0, now))

	agg := mustAggregate(t, home, AggregateOptions{})
	if u := agg.ByModel["claude-opus-5-6"]; u.InputTokens != 110 || u.OutputTokens != 55 || u.SessionCount != 1 {
		t.Errorf("opus = %+v, want in=110 out=55 sessions=1", u)
	}
	if u := agg.ByModel["claude-sonnet-5-6"]; u.TotalTokens != 10 || u.SessionCount != 1 {
		t.Errorf("sonnet = %+v, want 10 tokens in 1 session", u)
	}
	if agg.Total.SessionCount != 1 {
		t.Errorf("total sessions = %d, want 1: a sub-agent on another model is not a session", agg.Total.SessionCount)
	}
	if agg.MaxSessionTokens != 175 {
		t.Errorf("MaxSessionTokens = %d, want 175 (session plus its sub-agents)", agg.MaxSessionTokens)
	}
	if got := ClaudeTranscriptTokens(path); got != 175 {
		t.Errorf("ClaudeTranscriptTokens = %d, want 175", got)
	}
}

func TestAggregate_ClaudePricesEachRequest_C_2_C_5(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	writeClaudeTranscript(t, home, "-p", "s1.jsonl", strings.Join([]string{
		responseLine("m1", "claude-haiku-5-5", 60000, 0, 0, 0, 0, now),
		responseLine("m2", "claude-haiku-5-5", 60000, 0, 0, 0, 0, now),
		responseLine("m3", "claude-haiku-5-5", 1000, 0, 200000, 0, 0, now),
		responseLine("m4", "claude-opus-5-6", 0, 0, 0, 1000000, 1000000, now),
	}, "\n"))
	agg := mustAggregate(t, home, AggregateOptions{})
	if got, want := agg.ByModel["claude-haiku-5-5"].EstimatedCost, (120000*0.10+1000*0.50+200000*0.05)/1e6; math.Abs(got-want) > 1e-9 {
		t.Errorf("haiku cost = %v, want %v: two short requests must not add up to a long one", got, want)
	}
	if got := agg.ByModel["claude-opus-5-6"].EstimatedCost; math.Abs(got-8) > 1e-9 {
		t.Errorf("one-hour cache write cost = %v, want 8", got)
	}
}

func TestAggregate_ClaudeHourWritesStayWithinTotal_C_5(t *testing.T) {
	home := t.TempDir()
	writeClaudeTranscript(t, home, "-p", "s1.jsonl", responseLine("m1", "claude-opus-5-6", 1000000, 0, 0, 0, 500000, time.Now()))
	if got := mustAggregate(t, home, AggregateOptions{}).Total.EstimatedCost; math.Abs(got-4) > 1e-9 {
		t.Errorf("cost = %v, want 4: Claude Code can log one-hour writes next to a cache write total of zero", got)
	}
}

func TestAggregate_ClaudeWindowUsesEventTime_AC_8(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	writeClaudeTranscript(t, home, "-p", "s1.jsonl", strings.Join([]string{
		responseLine("old", "claude-opus-5-6", 900, 0, 0, 0, 0, now.Add(-72*time.Hour)),
		responseLine("new", "claude-opus-5-6", 100, 0, 0, 0, 0, now.Add(-time.Hour)),
	}, "\n"))
	if u := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour}).ByModel["claude-opus-5-6"]; u.InputTokens != 100 {
		t.Errorf("input = %d, want 100: a long session's older turns are outside the window", u.InputTokens)
	}
}

func TestAggregate_PiSessions_AC_9(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", "")
	home, project := t.TempDir(), "/Users/x/proj"
	dir := PiSessionDir(home, project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"message","message":{"model":"claude-sonnet-5-6","usage":{"input":100,"output":50,"cacheRead":1000,"cacheWrite":200}}}`
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	u := mustAggregate(t, home, AggregateOptions{ProjectDir: project}).ByModel["claude-sonnet-5-6"]
	want := (100*2 + 50*10 + 1000*0.10 + 200*2.5) / 1e6
	if u.InputTokens != 100 || u.OutputTokens != 50 || math.Abs(u.EstimatedCost-want) > 1e-9 {
		t.Errorf("pi usage = %+v, want in=100 out=50 cost=%v", u, want)
	}
	if other := mustAggregate(t, home, AggregateOptions{ProjectDir: "/Users/x/other"}); other.Total.TotalTokens != 0 {
		t.Errorf("another project reports %d tokens, want 0", other.Total.TotalTokens)
	}
}

func writePiSession(t *testing.T, home, project, name string, lines ...string) string {
	t.Helper()
	t.Setenv("PI_CODING_AGENT_DIR", "")
	path := filepath.Join(PiSessionDir(home, project), name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func piLine(id string, input int, at time.Time) string {
	return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":%q,"message":{"model":"claude-sonnet-5-6","usage":{"input":%d,"output":0}}}`,
		id, at.UTC().Format(time.RFC3339Nano), input)
}

func TestAggregate_PiWindowUsesEntryTime_AC_8(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	path := writePiSession(t, home, "/p", "s.jsonl", piLine("a", 900, now.Add(-72*time.Hour)), piLine("b", 100, now.Add(-time.Hour)))
	if got := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour}).Total.InputTokens; got != 100 {
		t.Errorf("Aggregate input = %d, want 100", got)
	}
	if got := PiUsage(filepath.Dir(path), 24*time.Hour).Total.InputTokens; got != 100 {
		t.Errorf("PiUsage input = %d, want 100", got)
	}
	if got := PiSessionTokens(path); got != 1000 {
		t.Errorf("PiSessionTokens = %d, want 1000: the session budget has no window", got)
	}
}

func TestAggregate_PiForkCountsOnce_AC_9(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	shared := piLine("a", 900, now.Add(-time.Hour))
	writePiSession(t, home, "/p", "1.jsonl", shared)
	writePiSession(t, home, "/p", "2.jsonl", shared, piLine("b", 100, now))
	agg := mustAggregate(t, home, AggregateOptions{})
	if agg.Total.InputTokens != 1000 || agg.Total.SessionCount != 2 {
		t.Errorf("input=%d sessions=%d, want 1000 and 2: /fork copies earlier entries", agg.Total.InputTokens, agg.Total.SessionCount)
	}
	if agg.MaxSessionTokens != 1000 {
		t.Errorf("largest session = %d, want the fork with its copied entries, 1000", agg.MaxSessionTokens)
	}
}

func TestAggregate_PiIDsRepeatAcrossFiles_AC_9(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	writePiSession(t, home, "/p", "1.jsonl", piLine("a", 900, now.Add(-time.Hour)))
	writePiSession(t, home, "/p", "2.jsonl", piLine("a", 100, now))
	if got := mustAggregate(t, home, AggregateOptions{}).Total.InputTokens; got != 1000 {
		t.Errorf("input = %d, want 1000: the same short ID at another time is another entry", got)
	}
}

func TestAggregate_SizesActiveSessionsFromTheirStart_C_3(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	old, recent := now.Add(-72*time.Hour), now.Add(-time.Hour)
	line := func(id string, in int, at time.Time) string {
		return responseLine(id, "claude-opus-5-6", in, 0, 0, 0, 0, at)
	}
	path := writeClaudeTranscript(t, home, "-p", "s.jsonl", line("a", 1200, old)+"\n"+line("b", 100, recent))
	sub := writeClaudeTranscript(t, home, "-p/s/subagents", "agent-1.jsonl", line("c", 50, old))
	idle := writeClaudeTranscript(t, home, "-p", "idle.jsonl", line("d", 9000, old))
	for _, f := range []string{sub, idle} {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeClaudeTranscript(t, home, "-p", "reopened.jsonl", line("e", 8000, old))

	agg := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour, WholeSessions: true})
	if hook := ClaudeTranscriptTokens(path); agg.MaxSessionTokens != 1350 || hook != 1350 {
		t.Errorf("largest active session: report %d, hook %d, want 1350 in both", agg.MaxSessionTokens, hook)
	}
	if agg.Total.TotalTokens != 100 || agg.Total.SessionCount != 1 {
		t.Errorf("window = %d tokens in %d sessions, want 100 in 1", agg.Total.TotalTokens, agg.Total.SessionCount)
	}
	if got := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour}).MaxSessionTokens; got != 1300 {
		t.Errorf("without WholeSessions = %d, want 1300: files untouched in the window are not read", got)
	}
}

func TestAggregate_ResponseEndingInTheWindowCounts_C_3(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	line := func(out int, at time.Time) string { return responseLine("a", "claude-opus-5-6", 100, out, 0, 0, 0, at) }
	writeClaudeTranscript(t, home, "-p", "s.jsonl", line(1, now.Add(-25*time.Hour))+"\n"+line(50, now.Add(-23*time.Hour)))
	if got := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour}).Total.TotalTokens; got != 150 {
		t.Errorf("total = %d, want 150", got)
	}
}

func TestAggregate_SizesActivePiSessionsFromTheirStart_AC_8(t *testing.T) {
	home, now := t.TempDir(), time.Now()
	path := writePiSession(t, home, "/p", "s.jsonl", piLine("a", 900, now.Add(-72*time.Hour)), piLine("b", 100, now.Add(-time.Hour)))
	writePiSession(t, home, "/p", "reopened.jsonl", piLine("c", 5000, now.Add(-72*time.Hour)))
	agg := mustAggregate(t, home, AggregateOptions{Since: 24 * time.Hour})
	if hook := PiSessionTokens(path); agg.MaxSessionTokens != 1000 || hook != 1000 {
		t.Errorf("largest active session: report %d, hook %d, want 1000 in both", agg.MaxSessionTokens, hook)
	}
	if agg.Total.TotalTokens != 100 || agg.Total.SessionCount != 1 {
		t.Errorf("window = %d tokens in %d sessions, want 100 in 1", agg.Total.TotalTokens, agg.Total.SessionCount)
	}
}

func TestAggregate_PiOneHourCacheWrites_AC_9(t *testing.T) {
	home := t.TempDir()
	writePiSession(t, home, "/p", "s.jsonl", `{"type":"message","id":"a","message":{"model":"claude-sonnet-5-6","usage":{"input":0,"output":0,"cacheWrite":2000000,"cacheWrite1h":1000000}}}`)
	if got := mustAggregate(t, home, AggregateOptions{}).Total.EstimatedCost; math.Abs(got-6.50) > 1e-9 {
		t.Errorf("cost = %v, want 6.50: 1M at 1.25x and 1M at 2x of $2", got)
	}
}
