package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/PedroMosquera/squadai/internal/tokenprofile/pricing"
)

const openCodeWarning = "OpenCode usage is not included: `opencode stats --json` did not return statistics (it needs OpenCode 2.0 or later on the PATH)"

// openCodeStats is the subset of `opencode stats --json --models` that usage
// reports need. Output excludes reasoning tokens, which bill at the output rate.
type openCodeStats struct {
	Sessions *int `json:"sessions"`
	Models   []struct {
		Model struct {
			ID string `json:"id"`
		} `json:"model"`
		Tokens struct {
			Input     int `json:"input"`
			Output    int `json:"output"`
			Reasoning int `json:"reasoning"`
			Cache     struct {
				Read  int `json:"read"`
				Write int `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
	} `json:"models"`
}

// addOpenCodeStats adds the usage in OpenCode's database, or a warning when
// the database exists and its statistics cannot be read.
func addOpenCodeStats(homeDir string, opts AggregateOptions, agg *Aggregation) {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(homeDir, ".local", "share")
	}
	if _, err := os.Stat(filepath.Join(data, "opencode", "opencode.db")); err != nil {
		return
	}
	const day = 24 * time.Hour
	var stats openCodeStats
	out, err := opts.OpenCodeStats(int((opts.Since + day - 1) / day))
	if err == nil {
		err = json.Unmarshal(out, &stats)
	}
	if err != nil || stats.Sessions == nil {
		agg.Warnings = append(agg.Warnings, openCodeWarning)
		return
	}
	agg.unattributedSessions += *stats.Sessions
	for _, m := range stats.Models {
		r := pricing.Request{
			Input:      m.Tokens.Input,
			Output:     m.Tokens.Output + m.Tokens.Reasoning,
			CacheRead:  m.Tokens.Cache.Read,
			CacheWrite: m.Tokens.Cache.Write,
		}
		if r != (pricing.Request{}) {
			agg.addTotals(m.Model.ID, r)
		}
	}
}
