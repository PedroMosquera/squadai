package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/tokenprofile/pricing"
)

// claudeProjectsDir is the Claude Code transcript root, relative to the
// user's home directory. Each subdirectory is a project slug containing
// one .jsonl transcript per session.
const claudeProjectsDir = ".claude/projects"

// claudeScanBufferSize is the maximum accepted transcript line length.
// Claude Code writes one JSON event per line and single events (large tool
// results, pasted files) can run to several megabytes.
const claudeScanBufferSize = 10 * 1024 * 1024

// claudeEvent is the subset of a Claude Code transcript event needed for
// usage aggregation. Assistant events carry the API usage block.
type claudeEvent struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheCreation            struct {
				Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

// ClaudeProjectSlug returns Claude Code's directory name for a project
// path: every character outside [A-Za-z0-9-] (path separators, dots,
// underscores, spaces) is replaced with a dash, so
// /Users/x/web.app becomes -Users-x-web-app. Verified against real
// ~/.claude/projects directories.
func ClaudeProjectSlug(projectDir string) string {
	var b strings.Builder
	b.Grow(len(projectDir))
	for _, r := range projectDir {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// scanClaudeSessions adds every Claude Code session under ~/.claude/projects,
// or only projectDir's when it is set. A missing or unreadable directory
// contributes nothing.
func scanClaudeSessions(homeDir string, cutoff time.Time, projectDir string, agg *Aggregation) {
	root := filepath.Join(homeDir, claudeProjectsDir)
	var projects []string
	if projectDir != "" {
		projects = []string{ClaudeProjectSlug(projectDir)}
	} else {
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		for _, e := range entries {
			projects = append(projects, e.Name())
		}
	}
	seen := map[string]bool{}
	for _, project := range projects {
		entries, err := os.ReadDir(filepath.Join(root, project))
		if err != nil {
			continue
		}
		var ids []string
		for _, e := range entries {
			if id, ok := strings.CutSuffix(e.Name(), ".jsonl"); ok || e.IsDir() {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			scanClaudeSession(filepath.Join(root, project, id), cutoff, seen, agg)
		}
	}
}

// ClaudeTranscriptTokens returns the input plus output tokens of the session
// whose transcript is at path, its sub-agents included: the per-session figure
// MaxSessionTokens tracks. An unreadable file counts as zero.
func ClaudeTranscriptTokens(path string) int {
	agg := &Aggregation{ByModel: map[string]Usage{}}
	scanClaudeSession(strings.TrimSuffix(path, ".jsonl"), time.Time{}, map[string]bool{}, agg)
	return agg.MaxSessionTokens
}

// scanClaudeSession adds the session at <base>.jsonl and the sub-agents it
// started, which Claude Code logs under <base>/subagents.
func scanClaudeSession(base string, cutoff time.Time, seen map[string]bool, agg *Aggregation) {
	files := []string{base + ".jsonl"}
	_ = filepath.WalkDir(filepath.Join(base, "subagents"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			files = append(files, path)
		}
		return nil
	})
	models := map[string]bool{}
	tokens := 0
	for _, f := range files {
		if info, err := os.Stat(f); err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		tokens += scanClaudeTranscript(f, cutoff, seen, models, agg)
	}
	for model := range models {
		agg.countSession(model)
	}
	agg.MaxSessionTokens = max(agg.MaxSessionTokens, tokens)
}

// scanClaudeTranscript adds the responses in one transcript and returns their
// input plus output tokens. Claude Code writes a response's usage on one line
// per content block, and copies earlier responses into resumed sessions, so a
// message ID already in seen is skipped. Malformed lines are skipped too.
func scanClaudeTranscript(path string, cutoff time.Time, seen, models map[string]bool, agg *Aggregation) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), claudeScanBufferSize)

	tokens := 0
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		var ev claudeEvent
		if err := json.Unmarshal(line, &ev); err != nil || ev.Type != "assistant" {
			continue
		}
		u := ev.Message.Usage
		if u.InputTokens == 0 && u.OutputTokens == 0 &&
			u.CacheReadInputTokens == 0 && u.CacheCreationInputTokens == 0 {
			continue
		}
		if at, err := time.Parse(time.RFC3339, ev.Timestamp); err == nil && at.Before(cutoff) {
			continue
		}
		if id := ev.Message.ID; id != "" {
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		agg.addRequest(ev.Message.Model, pricing.Request{
			Input:        u.InputTokens,
			Output:       u.OutputTokens,
			CacheRead:    u.CacheReadInputTokens,
			CacheWrite:   u.CacheCreationInputTokens,
			CacheWrite1h: u.CacheCreation.Ephemeral1hInputTokens,
		})
		models[modelOrUnknown(ev.Message.Model)] = true
		tokens += u.InputTokens + u.OutputTokens
	}
	return tokens
}
