package session

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/tokenprofile/pricing"
)

// Usage holds aggregated token usage and cost for a single model or
// for the grand total across all models.
type Usage struct {
	Model               string  `json:"model"`
	InputTokens         int     `json:"input_tokens"`
	OutputTokens        int     `json:"output_tokens"`
	CacheReadTokens     int     `json:"cache_read_tokens"`
	CacheCreationTokens int     `json:"cache_creation_tokens"`
	TotalTokens         int     `json:"total_tokens"`
	EstimatedCost       float64 `json:"estimated_cost_usd"`
	// CostKnown is false when no pricing data exists for the model;
	// EstimatedCost is then 0 and must be rendered as "unknown", never
	// as $0.00. For the grand total it is false when any model's cost
	// is unknown (EstimatedCost then only sums the known models).
	CostKnown bool `json:"cost_known"`
	// CostAtLeast marks a cost worked out from totals that may include
	// requests over a long-context threshold, which cost more.
	CostAtLeast  bool `json:"cost_at_least,omitempty"`
	SessionCount int  `json:"session_count"`
}

// Aggregation is the result of Aggregate, broken down per model plus a
// grand total. MaxSessionTokens is the size (input+output) of the largest
// session active in the window, used for session-budget checks.
type Aggregation struct {
	ByModel          map[string]Usage `json:"by_model"`
	Total            Usage            `json:"total"`
	MaxSessionTokens int              `json:"max_session_tokens,omitempty"`
	Period           string           `json:"period"`
	// Warnings names usage that exists on this machine but is missing here.
	Warnings []string `json:"warnings,omitempty"`

	sessions int
}

// AggregateOptions controls filtering of session files.
type AggregateOptions struct {
	Since      time.Duration
	ProjectDir string
	// WholeSessions sizes MaxSessionTokens from the start of each session active
	// within Since, which also reads its files that Since alone would skip.
	WholeSessions bool
	// OpenCodeStats returns the output of `opencode stats --json --models` for
	// the last days calendar days, or for all time when days is 0. nil leaves
	// OpenCode's database out.
	OpenCodeStats func(days int) ([]byte, error)
}

// sessionDirs are the locations scanned for session files, relative to
// the user's home directory.
var sessionDirs = []string{
	".local/share/opencode/sessions",
	".config/opencode/sessions",
}

// Aggregate scans known session directories under homeDir, parses each
// session file defensively, and aggregates token usage and cost per
// model. Missing directories and unparseable files are skipped
// gracefully. It only errors when homeDir cannot be resolved.
func Aggregate(homeDir string, opts AggregateOptions) (*Aggregation, error) {
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}

	agg := &Aggregation{ByModel: map[string]Usage{}}
	if opts.Since > 0 {
		agg.Period = opts.Since.String()
	} else {
		agg.Period = "all"
	}

	var cutoff time.Time
	if opts.Since > 0 {
		cutoff = time.Now().Add(-opts.Since)
	}

	for _, rel := range sessionDirs {
		walkSessions(filepath.Join(homeDir, rel), cutoff, agg)
	}
	scanPiSessions(homeDir, cutoff, opts.ProjectDir, agg)
	scanClaudeSessions(homeDir, cutoff, opts.ProjectDir, opts.WholeSessions, agg)
	if opts.OpenCodeStats != nil {
		addOpenCodeStats(homeDir, opts, agg)
	}
	finishTotals(agg)
	return agg, nil
}

// addRequest records one API request.
func (a *Aggregation) addRequest(model string, r pricing.Request) {
	cost, known := pricing.RequestCost(model, r)
	a.add(model, r, cost, known, false)
}

// addTotals records usage that a harness reports summed over many requests.
func (a *Aggregation) addTotals(model string, r pricing.Request) {
	cost, known := pricing.TotalsCost(model, r)
	// A sum that costs the same as one single request is under the long-context
	// threshold, so no request in it can be over.
	asOne, _ := pricing.RequestCost(model, r)
	a.add(model, r, cost, known, asOne != cost)
}

func (a *Aggregation) add(model string, r pricing.Request, cost float64, known, atLeast bool) {
	model = modelOrUnknown(model)
	u := a.ByModel[model]
	u.Model = model
	u.InputTokens += r.Input
	u.OutputTokens += r.Output
	u.CacheReadTokens += r.CacheRead
	u.CacheCreationTokens += r.CacheWrite
	u.EstimatedCost += cost
	u.CostKnown = known
	u.CostAtLeast = u.CostAtLeast || atLeast
	a.ByModel[model] = u
}

// sessionTally is the models one session used in the window and its input plus
// output tokens since it started.
type sessionTally struct {
	models map[string]bool
	tokens int
}

func (s *sessionTally) add(model string, r pricing.Request, inWindow bool) {
	s.tokens += r.Input + r.Output
	if !inWindow {
		return
	}
	if s.models == nil {
		s.models = map[string]bool{}
	}
	s.models[modelOrUnknown(model)] = true
}

// addSession counts s once in the total and once for each model it used. A
// session without usage in the window does not count.
func (a *Aggregation) addSession(s *sessionTally) {
	if len(s.models) == 0 {
		return
	}
	a.sessions++
	for model := range s.models {
		u := a.ByModel[model]
		u.SessionCount++
		a.ByModel[model] = u
	}
	a.MaxSessionTokens = max(a.MaxSessionTokens, s.tokens)
}

// beforeCutoff reports whether an RFC 3339 timestamp is before cutoff. A
// missing or unreadable one is not.
func beforeCutoff(timestamp string, cutoff time.Time) bool {
	at, err := time.Parse(time.RFC3339, timestamp)
	return err == nil && at.Before(cutoff)
}

func modelOrUnknown(model string) string {
	if model == "" {
		return "unknown"
	}
	return model
}

// finishTotals fills each model's TotalTokens and the grand total.
func finishTotals(agg *Aggregation) {
	agg.Total = Usage{Model: "total", CostKnown: true, SessionCount: agg.sessions}
	for model, u := range agg.ByModel {
		u.TotalTokens = u.InputTokens + u.OutputTokens
		agg.ByModel[model] = u
		agg.Total.InputTokens += u.InputTokens
		agg.Total.OutputTokens += u.OutputTokens
		agg.Total.CacheReadTokens += u.CacheReadTokens
		agg.Total.CacheCreationTokens += u.CacheCreationTokens
		agg.Total.TotalTokens += u.TotalTokens
		agg.Total.EstimatedCost += u.EstimatedCost
		agg.Total.CostKnown = agg.Total.CostKnown && u.CostKnown
		agg.Total.CostAtLeast = agg.Total.CostAtLeast || u.CostAtLeast
	}
}

// walkSessions walks dir recursively, accumulating any parseable
// session files into agg. Errors are swallowed so that a missing or
// unreadable directory never aborts aggregation.
func walkSessions(dir string, cutoff time.Time, agg *Aggregation) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".json") {
			return nil
		}
		if !cutoff.IsZero() {
			if info, err := d.Info(); err == nil && info.ModTime().Before(cutoff) {
				return nil
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		model, input, output, ok := parseSession(data)
		if !ok || (input == 0 && output == 0) {
			return nil
		}
		r := pricing.Request{Input: input, Output: output}
		var tally sessionTally
		tally.add(model, r, true)
		agg.addTotals(model, r)
		agg.addSession(&tally)
		return nil
	})
}

// parseSession defensively extracts a model name and token counts from
// a session JSON blob. It tolerates a variety of field names and
// nesting shapes. ok is false when the blob is not valid JSON.
func parseSession(data []byte) (model string, input, output int, ok bool) {
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		return "", 0, 0, false
	}
	if m, ok := top["model"].(string); ok {
		model = m
	}
	input, output = extractTokens(top)
	return model, input, output, true
}

// extractTokens searches a session object (and common nested keys) for
// input/output token counts under a variety of field names.
func extractTokens(m map[string]any) (input, output int) {
	input = toInt(m["input_tokens"])
	output = toInt(m["output_tokens"])
	if input == 0 {
		input = toInt(m["prompt_tokens"])
	}
	if output == 0 {
		output = toInt(m["completion_tokens"])
	}
	for _, key := range []string{"usage", "tokens", "token_usage", "cost"} {
		sub, ok := m[key].(map[string]any)
		if !ok {
			continue
		}
		if input == 0 {
			input = toInt(sub["input_tokens"])
			if input == 0 {
				input = toInt(sub["input"])
			}
			if input == 0 {
				input = toInt(sub["prompt_tokens"])
			}
		}
		if output == 0 {
			output = toInt(sub["output_tokens"])
			if output == 0 {
				output = toInt(sub["output"])
			}
			if output == 0 {
				output = toInt(sub["completion_tokens"])
			}
		}
	}
	return
}

// toInt coerces a JSON-decoded numeric value to an int.
func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}
