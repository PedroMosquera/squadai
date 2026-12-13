package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// AdapterSelection is how one agent fares in the effective selection for an
// apply. Unavailable means the agent was asked for (by --agent or by being
// enabled in config) but is not on this machine, so apply will not touch it.
// Reason explains the outcome in words without path separators.
type AdapterSelection struct {
	Agent        string `json:"agent"`
	Requested    bool   `json:"requested"`
	Detected     bool   `json:"detected"`
	Enabled      bool   `json:"enabled"`
	AutoIncluded bool   `json:"auto_included"`
	Unavailable  bool   `json:"unavailable"`
	Reason       string `json:"reason"`
}

// ComputeSelection lists every known agent, then any requested ID that is not
// a known agent, with the same detection DetectAdapters uses. requested is the
// --agent list; when it is non-empty only requested agents are applied, which
// excludes OpenCode unless it is named.
func ComputeSelection(homeDir string, merged *domain.MergedConfig, requested []string) []AdapterSelection {
	want := make(map[string]bool, len(requested))
	for _, r := range requested {
		if r = strings.TrimSpace(r); r != "" {
			want[r] = true
		}
	}
	filtered := len(want) > 0

	ctx := context.Background()
	var out []AdapterSelection
	known := make(map[string]bool)
	for _, a := range allAdapters() {
		id := string(a.ID())
		known[id] = true
		s := AdapterSelection{Agent: id, Requested: want[id]}
		if merged != nil {
			s.Enabled = merged.Adapters[id].Enabled
		}
		if installed, configFound, err := a.Detect(ctx, homeDir); err == nil {
			s.Detected = installed || configFound
		}
		alwaysIncluded := a.ID() == domain.AgentOpenCode
		s.AutoIncluded = alwaysIncluded && !filtered
		available := s.Detected || alwaysIncluded

		switch {
		case !available && (s.Requested || s.Enabled):
			s.Unavailable = true
			s.Reason = "not detected on this machine"
		case filtered && !s.Requested:
			s.Reason = "not in the --agent list"
		case !s.Enabled:
			if available {
				s.Reason = "disabled in config"
			} else {
				s.Reason = "not detected"
			}
		case s.AutoIncluded:
			s.Reason = "always included"
		default:
			s.Reason = "will be applied"
		}
		out = append(out, s)
	}
	for _, r := range requested {
		r = strings.TrimSpace(r)
		if r == "" || known[r] {
			continue
		}
		known[r] = true
		out = append(out, AdapterSelection{Agent: r, Requested: true, Unavailable: true, Reason: "unknown agent"})
	}
	return out
}

// SelectionLabel renders the flags of one selection entry for people, for
// example "requested, disabled, unavailable (not detected on this machine)".
func SelectionLabel(s AdapterSelection) string {
	var tags []string
	if s.Requested {
		tags = append(tags, "requested")
	}
	if s.AutoIncluded {
		tags = append(tags, "auto-included")
	}
	if s.Detected {
		tags = append(tags, "detected")
	}
	if s.Enabled {
		tags = append(tags, "enabled")
	} else {
		tags = append(tags, "disabled")
	}
	if s.Unavailable {
		tags = append(tags, "unavailable")
	}
	label := strings.Join(tags, ", ")
	if s.Reason != "" {
		label += " (" + s.Reason + ")"
	}
	return label
}

func writeSelection(w io.Writer, sel []AdapterSelection) {
	fmt.Fprintln(w, "Agent selection:")
	for _, s := range sel {
		fmt.Fprintf(w, "  %-15s %s\n", s.Agent, SelectionLabel(s))
	}
	fmt.Fprintln(w)
}
