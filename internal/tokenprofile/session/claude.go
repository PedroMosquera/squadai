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
	"sync"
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

// claudeResponses holds the usage of each API response until every transcript
// is read. Claude Code logs a response once per content block, some versions
// with a partial output count first, and copies earlier responses into resumed
// sessions. The largest count is the final one.
type claudeResponses struct {
	list []claudeResponse
	byID map[string]int
}

type claudeResponse struct {
	sessions []string
	model    string
	usage    pricing.Request
	inWindow bool
}

func (rs *claudeResponses) record(id, session, model string, usage pricing.Request, inWindow bool) {
	if i, ok := rs.byID[id]; ok {
		r := &rs.list[i]
		if usage.Output > r.usage.Output {
			r.usage = usage
		}
		r.inWindow = r.inWindow || inWindow
		if !slices.Contains(r.sessions, session) {
			r.sessions = append(r.sessions, session)
		}
		return
	}
	if id != "" {
		rs.byID[id] = len(rs.list)
	}
	rs.list = append(rs.list, claudeResponse{sessions: []string{session}, model: model, usage: usage, inWindow: inWindow})
}

// addTo adds each response in the window once to the usage, and every response
// to the size of each session that holds it.
func (rs *claudeResponses) addTo(agg *Aggregation) {
	sessions := map[string]*sessionTally{}
	for _, r := range rs.list {
		if r.inWindow {
			agg.addRequest(r.model, r.usage)
		}
		for _, id := range r.sessions {
			if sessions[id] == nil {
				sessions[id] = &sessionTally{}
			}
			sessions[id].add(r.model, r.usage, r.inWindow)
		}
	}
	for _, s := range sessions {
		agg.addSession(s)
	}
}

// scanClaudeSessions adds every Claude Code session under ~/.claude/projects,
// or only projectDir's when it is set. A missing or unreadable directory
// contributes nothing.
func scanClaudeSessions(homeDir string, cutoff time.Time, projectDir string, whole bool, agg *Aggregation) {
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
	var files []claudeFile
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
			files = append(files, claudeSessionFiles(filepath.Join(root, project, id), cutoff, whole)...)
		}
	}
	readClaudeFiles(files, cutoff).addTo(agg)
}

// ClaudeUsage aggregates the usage Claude Code logged within since for
// projectDir.
func ClaudeUsage(homeDir, projectDir string, since time.Duration) *Aggregation {
	agg := &Aggregation{ByModel: map[string]Usage{}, Period: since.String()}
	scanClaudeSessions(homeDir, time.Now().Add(-since), projectDir, false, agg)
	finishTotals(agg)
	return agg
}

// ClaudeTranscriptTokens returns the input plus output tokens of the session
// whose transcript is at path, its sub-agents included: the per-session figure
// MaxSessionTokens tracks. An unreadable file counts as zero.
func ClaudeTranscriptTokens(path string) int {
	agg := &Aggregation{ByModel: map[string]Usage{}}
	files := claudeSessionFiles(strings.TrimSuffix(path, ".jsonl"), time.Time{}, true)
	readClaudeFiles(files, time.Time{}).addTo(agg)
	return agg.MaxSessionTokens
}

type claudeFile struct {
	path, session string
	// old means not written since the cutoff, so nothing in it is in the window.
	old bool
}

// claudeSessionFiles returns the transcript at <base>.jsonl and those of the
// sub-agents it started, which Claude Code logs under <base>/subagents. It
// leaves out files not written since cutoff, unless whole is set and another
// file of the session was.
func claudeSessionFiles(base string, cutoff time.Time, whole bool) []claudeFile {
	paths := []string{base + ".jsonl"}
	_ = filepath.WalkDir(filepath.Join(base, "subagents"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			paths = append(paths, path)
		}
		return nil
	})
	var all, recent []claudeFile
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		f := claudeFile{path: p, session: base, old: info.ModTime().Before(cutoff)}
		all = append(all, f)
		if !f.old {
			recent = append(recent, f)
		}
	}
	if whole && len(recent) > 0 {
		return all
	}
	return recent
}

// claudeReaders limits how many transcripts are read at once. The budget hook
// waits for a whole session, which can be gigabytes, on every tool call.
const claudeReaders = 8

func readClaudeFiles(files []claudeFile, cutoff time.Time) *claudeResponses {
	events := make([][]claudeEvent, len(files))
	slots := make(chan struct{}, claudeReaders)
	var wg sync.WaitGroup
	for i, f := range files {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			events[i] = readClaudeTranscript(f.path)
		}()
	}
	wg.Wait()

	responses := &claudeResponses{byID: map[string]int{}}
	for i, f := range files {
		for _, ev := range events[i] {
			u := ev.Message.Usage
			responses.record(ev.Message.ID, f.session, ev.Message.Model, pricing.Request{
				Input:        u.InputTokens,
				Output:       u.OutputTokens,
				CacheRead:    u.CacheReadInputTokens,
				CacheWrite:   u.CacheCreationInputTokens,
				CacheWrite1h: min(u.CacheCreation.Ephemeral1hInputTokens, u.CacheCreationInputTokens),
			}, !f.old && !beforeCutoff(ev.Timestamp, cutoff))
		}
	}
	return responses
}

// readClaudeTranscript returns the events in one transcript that carry usage.
// Malformed lines are skipped.
func readClaudeTranscript(path string) []claudeEvent {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), claudeScanBufferSize)

	var events []claudeEvent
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
		events = append(events, ev)
	}
	return events
}
