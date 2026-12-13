package cli

import "github.com/PedroMosquera/squadai/internal/domain"

// Test-only placeholder for the selection seam so the red tests compile.
// The implementer deletes this file and adds the real type and function
// to production code with the same names and fields.

type AdapterSelection struct {
	Agent        string `json:"agent"`
	Requested    bool   `json:"requested"`
	Detected     bool   `json:"detected"`
	Enabled      bool   `json:"enabled"`
	AutoIncluded bool   `json:"auto_included"`
	Unavailable  bool   `json:"unavailable"`
	Reason       string `json:"reason"`
}

func ComputeSelection(homeDir string, merged *domain.MergedConfig, requested []string) []AdapterSelection {
	return nil
}
