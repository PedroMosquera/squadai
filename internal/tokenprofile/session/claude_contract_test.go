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
