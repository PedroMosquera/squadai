package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/tokenprofile/pricing"
	"github.com/PedroMosquera/squadai/internal/tokenprofile/session"
)

func RunTokenUsage(args []string, stdout io.Writer) error {
	jsonOut := false
	againstBudget := false
	watch := false
	sinceStr := "7d"
	intervalStr := "5s"

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOut = true
		case arg == "--against-budget":
			againstBudget = true
		case arg == "--watch":
			watch = true
		case arg == "--interval":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fmt.Errorf("--interval requires a value (e.g. --interval 30s)")
			}
			i++
			intervalStr = args[i]
		case strings.HasPrefix(arg, "--interval="):
			intervalStr = arg[len("--interval="):]
		case arg == "--since":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fmt.Errorf("--since requires a value (e.g. --since 7d)")
			}
			i++
			sinceStr = args[i]
		case arg == "-h", arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai token-usage [--since <dur>] [--json] [--against-budget] [--watch [--interval <dur>]]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Aggregate real token usage from agent session transcripts.")
			fmt.Fprintln(stdout, "Reads Claude Code and Pi transcripts, sub-agents included, and asks")
			fmt.Fprintln(stdout, "OpenCode 2 for its statistics. Budgets do not count OpenCode.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --since <dur>   Time window: 7d, 30d, or all (default: 7d)")
			fmt.Fprintln(stdout, "  --json          Output as JSON")
			fmt.Fprintln(stdout, "  --against-budget")
			fmt.Fprintln(stdout, "                  Enforce configured token budgets on the last 24h:")
			fmt.Fprintln(stdout, "                  warn/ask print to stderr, block exits with code 9")
			fmt.Fprintln(stdout, "  --watch         Re-aggregate every interval and print changes until Ctrl+C")
			fmt.Fprintln(stdout, "                  (cannot be combined with --json or --against-budget)")
			fmt.Fprintln(stdout, "  --interval <dur>")
			fmt.Fprintln(stdout, "                  Poll interval for --watch (default: 5s)")
			return nil
		case strings.HasPrefix(arg, "--since="):
			sinceStr = arg[len("--since="):]
		}
	}

	var interval time.Duration
	if watch {
		if jsonOut {
			return exitcode.ErrFlagConflict("--watch, --json")
		}
		if againstBudget {
			return exitcode.ErrFlagConflict("--watch, --against-budget")
		}
		d, err := time.ParseDuration(intervalStr)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid --interval %q: want a positive duration such as 5s", intervalStr)
		}
		interval = d
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	var since time.Duration
	switch sinceStr {
	case "all":
		since = 0
	case "30d":
		since = 30 * 24 * time.Hour
	default:
		since = 7 * 24 * time.Hour
	}

	projectDir, _ := os.Getwd()

	if msg, ok := pricing.StaleWarning(time.Now()); ok {
		fmt.Fprintf(os.Stderr, "warning: %s\n", msg)
	}

	if watch {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		stats := reuseFor(openCodeWatchInterval, openCodeStats(projectDir))
		aggregate := func() (*session.Aggregation, error) {
			a, err := session.Aggregate(homeDir, session.AggregateOptions{Since: since, ProjectDir: projectDir, OpenCodeStats: stats})
			if err != nil {
				return nil, err
			}
			a.Period = sinceStr
			return a, nil
		}
		return runTokenUsageWatch(ctx, stdout, aggregate, interval, writerIsTTY(stdout))
	}

	agg, err := session.Aggregate(homeDir, session.AggregateOptions{
		Since:         since,
		ProjectDir:    projectDir,
		WholeSessions: true,
		OpenCodeStats: openCodeStats(projectDir),
	})
	if err != nil {
		return fmt.Errorf("aggregate token usage: %w", err)
	}

	agg.Period = sinceStr

	// One last-24h aggregate feeds both the human footer and --against-budget.
	// Config or aggregation failures suppress budgets rather than failing the
	// usage report itself.
	var usage domain.UsageConfig
	var daily *session.Aggregation
	if merged, err := loadAndMerge(homeDir, projectDir); err == nil {
		usage = merged.Usage
		if usage.DailyTokenBudget > 0 || usage.SessionTokenBudget > 0 {
			daily, _ = session.Aggregate(homeDir, session.AggregateOptions{
				Since:         24 * time.Hour,
				ProjectDir:    projectDir,
				WholeSessions: usage.SessionTokenBudget > 0,
			})
		}
	}
	budget := evaluateBudgets(usage, daily)

	if jsonOut {
		data, err := json.MarshalIndent(tokenUsageJSON{Aggregation: agg, Budget: budget}, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal token usage: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
	} else {
		printTokenUsageHuman(stdout, agg)
		printBudgetFooter(stdout, usage, daily)
	}

	if againstBudget {
		return applyBudgetEnforcement(os.Stderr, budget)
	}
	return nil
}

var openCodeStatsTimeout = 10 * time.Second

// openCodeWatchInterval spaces out OpenCode's statistics command under --watch,
// because one run takes seconds.
const openCodeWatchInterval = time.Minute

// reuseFor returns stats with its last answer, errors included, reused until
// every has passed. It assumes the same argument on every call.
func reuseFor(every time.Duration, stats func(days int) ([]byte, error)) func(days int) ([]byte, error) {
	var out []byte
	var err error
	var next time.Time
	return func(days int) ([]byte, error) {
		if now := time.Now(); !now.Before(next) {
			out, err = stats(days)
			next = now.Add(every)
		}
		return out, err
	}
}

// openCodeStats runs OpenCode's own statistics command for projectDir. Without
// --standalone it would leave a background server running. Budgets leave
// OpenCode out: it counts whole calendar days, not the last 24 hours.
func openCodeStats(projectDir string) func(days int) ([]byte, error) {
	return func(days int) ([]byte, error) {
		args := []string{"stats", "--standalone", "--json", "--models", "--project", "."}
		if days > 0 {
			args = append(args, "--days", strconv.Itoa(days))
		} else {
			args = append(args, "--all")
		}
		ctx, cancel := context.WithTimeout(context.Background(), openCodeStatsTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "opencode", args...)
		cmd.Dir = projectDir
		// Killing a launcher script leaves its child holding stdout.
		cmd.WaitDelay = 500 * time.Millisecond
		out, err := cmd.Output()
		if errors.Is(err, exec.ErrWaitDelay) {
			// The command itself succeeded, only its child kept stdout open.
			err = nil
		}
		return out, err
	}
}

// tokenUsageJSON keeps the Aggregation fields at the top level so the budget
// field is purely additive for existing --json consumers.
type tokenUsageJSON struct {
	*session.Aggregation
	Budget *budgetReport `json:"budget,omitempty"`
}

func printTokenUsageHuman(w io.Writer, agg *session.Aggregation) {
	defer func() {
		for _, warning := range agg.Warnings {
			fmt.Fprintf(w, "\nwarning: %s\n", warning)
		}
	}()
	if agg.Total.SessionCount == 0 {
		fmt.Fprintf(w, "No sessions found in the last %s.\n", agg.Period)
		fmt.Fprintln(w, "Make sure Claude Code, OpenCode or Pi sessions exist in their session directories.")
		return
	}

	fmt.Fprintf(w, "Token Usage (last %s)\n", agg.Period)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "%-24s  %8s  %8s  %9s  %9s  %8s  %6s  %10s\n",
		"Model", "Input", "Output", "Cache-Rd", "Cache-Wr", "Total", "Sess.", "Est. Cost")
	fmt.Fprintf(w, "%-24s  %8s  %8s  %9s  %9s  %8s  %6s  %10s\n",
		"────────────────────────", "────────", "────────", "─────────", "─────────", "────────", "──────", "──────────")

	models := make([]string, 0, len(agg.ByModel))
	for m := range agg.ByModel {
		models = append(models, m)
	}
	sortModels(models)

	unknownCosts := 0
	for _, m := range models {
		u := agg.ByModel[m]
		if !u.CostKnown {
			unknownCosts++
		}
		fmt.Fprintf(w, "%-24s  %8d  %8d  %9d  %9d  %8d  %6d  %10s\n",
			m, u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheCreationTokens,
			u.TotalTokens, u.SessionCount, costCell(u))
	}
	fmt.Fprintf(w, "%-24s  %8s  %8s  %9s  %9s  %8s  %6s  %10s\n",
		"────────────────────────", "────────", "────────", "─────────", "─────────", "────────", "──────", "──────────")
	fmt.Fprintf(w, "%-24s  %8d  %8d  %9d  %9d  %8d  %6d  %10s\n",
		"TOTAL", agg.Total.InputTokens, agg.Total.OutputTokens,
		agg.Total.CacheReadTokens, agg.Total.CacheCreationTokens,
		agg.Total.TotalTokens, agg.Total.SessionCount, totalCostCell(agg.Total))

	if agg.Total.CostAtLeast {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "≥ = OpenCode reports totals only, and requests with a long prompt cost more than this")
	}
	if unknownCosts > 0 {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "unknown = no pricing data for this model; the total omits %d model(s) with unknown cost\n", unknownCosts)
	}
}

// costCell renders a per-model estimated cost, or "unknown" when no
// pricing data exists for the model, never a misleading $0.00.
func costCell(u session.Usage) string {
	if !u.CostKnown {
		return "unknown"
	}
	if u.CostAtLeast {
		return fmt.Sprintf("≥$%8.4f", u.EstimatedCost)
	}
	return fmt.Sprintf("$%9.4f", u.EstimatedCost)
}

// totalCostCell renders the grand-total cost. When some models have no
// pricing data or only a lower bound, so is the total; when none are known, it
// is simply unknown.
func totalCostCell(total session.Usage) string {
	switch {
	case total.CostKnown && !total.CostAtLeast:
		return fmt.Sprintf("$%9.4f", total.EstimatedCost)
	case total.EstimatedCost > 0:
		return fmt.Sprintf("≥$%8.4f", total.EstimatedCost)
	default:
		return "unknown"
	}
}

// printBudgetFooter appends a warn-only budget summary comparing the
// last-24h aggregation against the configured budgets. Suppressed when
// enforcement is off or no token budgets are configured.
func printBudgetFooter(w io.Writer, usage domain.UsageConfig, daily *session.Aggregation) {
	if usage.Enforcement == "off" || daily == nil {
		return
	}
	if usage.DailyTokenBudget <= 0 && usage.SessionTokenBudget <= 0 {
		return
	}
	fmt.Fprintln(w)
	if usage.DailyTokenBudget > 0 {
		used := daily.Total.TotalTokens
		pct := used * 100 / usage.DailyTokenBudget
		over := ""
		if used > usage.DailyTokenBudget {
			over = " — over budget"
		}
		fmt.Fprintf(w, "Daily budget:   %s / %s (%d%%)%s\n",
			formatKTokens(used), formatKTokens(usage.DailyTokenBudget), pct, over)
	}
	if usage.SessionTokenBudget > 0 {
		largest := daily.MaxSessionTokens
		pct := largest * 100 / usage.SessionTokenBudget
		over := ""
		if largest > usage.SessionTokenBudget {
			over = " — over budget"
		}
		fmt.Fprintf(w, "Session budget: largest session %s / %s (%d%%)%s\n",
			formatKTokens(largest), formatKTokens(usage.SessionTokenBudget), pct, over)
	}
}

// formatKTokens renders a token count as a compact thousands figure
// (e.g. 143.2k); counts under 1000 print as-is.
func formatKTokens(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%.1fk", float64(n)/1000)
}

func sortModels(models []string) {
	for i := 1; i < len(models); i++ {
		for j := i; j > 0 && models[j-1] > models[j]; j-- {
			models[j-1], models[j] = models[j], models[j-1]
		}
	}
}
