package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/tokenprofile/session"
)

func fakeOpenCode(t *testing.T, script string) (argsFile string) {
	t.Helper()
	home, bin, project := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(project)
	db := filepath.Join(home, "data", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	argsFile = filepath.Join(home, "args")
	body := "#!/bin/sh\necho \"$@\" > '" + argsFile + "'\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return argsFile
}

func TestRunTokenUsage_IncludesOpenCode_AC_5(t *testing.T) {
	argsFile := fakeOpenCode(t, `echo '{"sessions":2,"models":[{"model":{"id":"gpt-6.2-sol"},"tokens":{"input":1000,"output":100}}]}'`)
	var out bytes.Buffer
	if err := RunTokenUsage([]string{"--since=30d"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gpt-6.2-sol") {
		t.Errorf("report has no OpenCode row:\n%s", out.String())
	}
	args, _ := os.ReadFile(argsFile)
	if got, want := strings.TrimSpace(string(args)), "stats --standalone --json --models --project . --days 30"; got != want {
		t.Errorf("opencode args = %q, want %q", got, want)
	}
}

func TestRunTokenUsage_MarksLowerBound_AC_5(t *testing.T) {
	fakeOpenCode(t, `echo '{"sessions":1,"models":[{"model":{"id":"gpt-6.2-sol"},"tokens":{"input":1000000}}]}'`)
	var out bytes.Buffer
	if err := RunTokenUsage(nil, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "≥$"); got != 2 {
		t.Errorf("report has %d lower-bound costs, want 2 (row and total):\n%s", got, out.String())
	}
}

func TestTokenUsageWatch_PipedOutputWarnsOnce_AC_5(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := 0
	var out bytes.Buffer
	err := runTokenUsageWatch(ctx, &out, func() (*session.Aggregation, error) {
		if ticks++; ticks == 3 {
			cancel()
		}
		return &session.Aggregation{Total: session.Usage{TotalTokens: ticks}, Warnings: []string{"OpenCode usage is not included"}}, nil
	}, time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), "OpenCode usage is not included"); got != 1 {
		t.Errorf("warning printed %d times, want once:\n%s", got, out.String())
	}
}

func TestTokenUsageWatch_PipedOutputWarnsWhenOpenCodeFailsLater_AC_5(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := 0
	var out bytes.Buffer
	err := runTokenUsageWatch(ctx, &out, func() (*session.Aggregation, error) {
		agg := &session.Aggregation{Total: session.Usage{TotalTokens: 1100}}
		if ticks++; ticks > 1 {
			agg = &session.Aggregation{Warnings: []string{"OpenCode usage is not included"}}
		}
		if ticks == 3 {
			cancel()
		}
		return agg, nil
	}, time.Millisecond, false)
	if err != nil {
		t.Fatal(err)
	}
	warned, dropped := strings.Index(out.String(), "OpenCode usage is not included"), strings.Index(out.String(), "delta=-1100")
	if warned < 0 || dropped < warned {
		t.Errorf("want the warning before the drop it explains:\n%s", out.String())
	}
}

func TestRunTokenUsage_AllTimeOpenCode_AC_5(t *testing.T) {
	argsFile := fakeOpenCode(t, `echo '{"sessions":0,"models":[]}'`)
	if err := RunTokenUsage([]string{"--since=all"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(argsFile); !strings.Contains(string(args), "--all") {
		t.Errorf("opencode args = %q, want --all", args)
	}
}

func TestRunTokenUsage_WarnsWhenOpenCodeUnreadable_AC_5(t *testing.T) {
	fakeOpenCode(t, "exit 1")
	var out bytes.Buffer
	if err := RunTokenUsage(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "OpenCode usage is not included") {
		t.Errorf("report hides the missing OpenCode usage:\n%s", out.String())
	}
}

func TestOpenCodeStats_ChildHoldingStdoutDoesNotOutliveTimeout_AC_5(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	fakeOpenCode(t, "/bin/sleep 8 &\necho > '"+started+"'\nwait")
	timeout := openCodeStatsTimeout
	openCodeStatsTimeout = 2 * time.Second
	t.Cleanup(func() { openCodeStatsTimeout = timeout })
	start := time.Now()
	if _, err := openCodeStats(".")(7); err == nil {
		t.Error("want an error from a command that never answered")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v with a %v timeout", elapsed, openCodeStatsTimeout)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatalf("the command was killed before its child started, so this proves nothing: %v", err)
	}
}

func TestOpenCodeStats_KeepsAnAnswerWhoseChildHoldsStdout_AC_5(t *testing.T) {
	fakeOpenCode(t, "/bin/sleep 8 &\necho '{\"sessions\":1}'")
	start := time.Now()
	out, err := openCodeStats(".")(7)
	if err != nil || strings.TrimSpace(string(out)) != `{"sessions":1}` {
		t.Errorf("got %q (%v), want the complete answer", out, err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("waited %v for the child", elapsed)
	}
}

func TestReuseFor_AC_5(t *testing.T) {
	for _, tt := range []struct {
		every time.Duration
		want  int
	}{{time.Hour, 1}, {0, 3}} {
		calls := 0
		stats := reuseFor(tt.every, func(int) ([]byte, error) { calls++; return []byte{byte(calls)}, nil })
		for range 3 {
			if out, err := stats(7); err != nil || len(out) != 1 {
				t.Fatalf("got %v (%v)", out, err)
			}
		}
		if calls != tt.want {
			t.Errorf("reuseFor(%v) ran the command %d times in 3 reads, want %d", tt.every, calls, tt.want)
		}
	}
}
