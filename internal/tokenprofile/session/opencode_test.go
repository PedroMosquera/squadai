package session

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const openCodeStatsJSON = `{"sessions":3,"models":[
 {"model":{"id":"gpt-6.1-sol","providerID":"openai"},"tokens":{"input":34770,"output":1316,"reasoning":92,"cache":{"read":273024,"write":0}}},
 {"model":{"id":"qwen-experimental","providerID":"opencode-go"},"tokens":{"input":10,"output":5,"reasoning":0,"cache":{"read":0,"write":0}}},
 {"model":{"id":"gpt-5.4-nano","providerID":"opencode"},"tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}]}`

func homeWithOpenCodeDB(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", "")
	home := t.TempDir()
	dir := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestAggregate_OpenCodeStats_AC_5(t *testing.T) {
	var asked int
	agg := mustAggregate(t, homeWithOpenCodeDB(t), AggregateOptions{
		Since:         7 * 24 * time.Hour,
		OpenCodeStats: func(days int) ([]byte, error) { asked = days; return []byte(openCodeStatsJSON), nil },
	})
	if asked != 7 {
		t.Errorf("asked for %d days, want 7", asked)
	}
	sol := agg.ByModel["gpt-6.1-sol"]
	want := (34770*2 + 273024*0.10 + (1316+92)*10) / 1e6
	if sol.InputTokens != 34770 || sol.OutputTokens != 1408 || sol.CacheReadTokens != 273024 || math.Abs(sol.EstimatedCost-want) > 1e-9 {
		t.Errorf("gpt-6.1-sol = %+v, want in=34770 out=1408 (reasoning bills as output) cost=%v", sol, want)
	}
	if agg.ByModel["qwen-experimental"].CostKnown || agg.Total.CostKnown {
		t.Error("a model without pricing must leave the total marked unknown")
	}
	if _, ok := agg.ByModel["gpt-5.4-nano"]; ok {
		t.Error("a model with no tokens should not get a row")
	}
	if agg.Total.SessionCount != 3 || len(agg.Warnings) != 0 {
		t.Errorf("sessions=%d warnings=%v, want 3 and none", agg.Total.SessionCount, agg.Warnings)
	}
}

func TestAggregate_OpenCodeUnreadableIsReported_AC_5(t *testing.T) {
	for name, stats := range map[string]func(int) ([]byte, error){
		"command fails": func(int) ([]byte, error) { return nil, errors.New("unknown flag --json") },
		"not json":      func(int) ([]byte, error) { return []byte("Usage: opencode stats"), nil },
	} {
		agg := mustAggregate(t, homeWithOpenCodeDB(t), AggregateOptions{OpenCodeStats: stats})
		if len(agg.Warnings) != 1 || !strings.Contains(agg.Warnings[0], "OpenCode") {
			t.Errorf("%s: warnings = %v, want one naming OpenCode", name, agg.Warnings)
		}
	}
}

func TestAggregate_OpenCodeNotUsedIsSilent_AC_5(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "")
	agg := mustAggregate(t, t.TempDir(), AggregateOptions{
		OpenCodeStats: func(int) ([]byte, error) { t.Error("ran opencode on a machine without its database"); return nil, nil },
	})
	if len(agg.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", agg.Warnings)
	}
}

func TestAggregate_OpenCodeCostMayBeALowerBound_AC_5(t *testing.T) {
	stats := func(input string) func(int) ([]byte, error) {
		return func(int) ([]byte, error) {
			return []byte(`{"sessions":1,"models":[{"model":{"id":"gpt-6.2-sol"},"tokens":{"input":` + input + `}}]}`), nil
		}
	}
	home := homeWithOpenCodeDB(t)
	over := mustAggregate(t, home, AggregateOptions{OpenCodeStats: stats("300000")})
	if !over.ByModel["gpt-6.2-sol"].CostAtLeast || !over.Total.CostAtLeast {
		t.Error("300K tokens may hold a request over 272K, so the cost is a lower bound")
	}
	under := mustAggregate(t, home, AggregateOptions{OpenCodeStats: stats("200000")})
	if under.ByModel["gpt-6.2-sol"].CostAtLeast || under.Total.CostAtLeast {
		t.Error("200K tokens cannot hold a request over 272K, so the cost is exact")
	}
}
