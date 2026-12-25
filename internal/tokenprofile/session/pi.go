package session

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/PedroMosquera/squadai/internal/tokenprofile/pricing"
)

// piEntry is the subset of a Pi session entry that carries usage, per
// https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/session-format.md:
// message entries hold it on the message (assistant turns, and tool results
// that did nested model work); usage, compaction and branch_summary entries
// hold it at the top level.
type piEntry struct {
	Type      string   `json:"type"`
	ID        string   `json:"id"`
	Timestamp string   `json:"timestamp"`
	Model     string   `json:"model"`
	Usage     *piUsage `json:"usage"`
	Message   struct {
		Model string   `json:"model"`
		Usage *piUsage `json:"usage"`
	} `json:"message"`
}

type piUsage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	// CacheWrite1h is the part of CacheWrite kept for one hour.
	CacheWrite1h int `json:"cacheWrite1h"`
}

// PiSessionDir returns the directory Pi stores a project's sessions in by
// default: <agentDir>/sessions/--<cwd with the leading separator dropped and
// separators and colons replaced by dashes>--. agentDir is
// PI_CODING_AGENT_DIR when set, else ~/.pi/agent. A session dir chosen with
// --session-dir or the sessionDir setting is not discoverable from here.
func PiSessionDir(homeDir, projectDir string) string {
	agentDir := os.Getenv("PI_CODING_AGENT_DIR")
	if agentDir == "" {
		agentDir = filepath.Join(homeDir, ".pi", "agent")
	}
	safe := projectDir
	if strings.HasPrefix(safe, "/") || strings.HasPrefix(safe, `\`) {
		safe = safe[1:]
	}
	safe = strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(safe)
	return filepath.Join(agentDir, "sessions", "--"+safe+"--")
}

// PiSessionTokens returns the input plus output tokens recorded in one Pi
// session file, the per-session figure MaxSessionTokens tracks. An unreadable
// file counts as zero.
func PiSessionTokens(path string) int {
	agg := &Aggregation{ByModel: map[string]Usage{}}
	scanPiSession(path, time.Time{}, map[piEntryKey]bool{}, agg)
	return agg.MaxSessionTokens
}

// PiUsage aggregates the usage Pi logged within since in sessionDir. One
// .jsonl file counts as one session.
func PiUsage(sessionDir string, since time.Duration) *Aggregation {
	agg := &Aggregation{ByModel: map[string]Usage{}, Period: since.String()}
	scanPiSessionDir(sessionDir, time.Now().Add(-since), map[piEntryKey]bool{}, agg)
	finishTotals(agg)
	return agg
}

// scanPiSessions adds projectDir's Pi sessions, or every project's when
// projectDir is empty.
func scanPiSessions(homeDir string, cutoff time.Time, projectDir string, agg *Aggregation) {
	dir := PiSessionDir(homeDir, projectDir)
	seen := map[piEntryKey]bool{}
	if projectDir != "" {
		scanPiSessionDir(dir, cutoff, seen, agg)
		return
	}
	root := filepath.Dir(dir)
	projects, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, p := range projects {
		scanPiSessionDir(filepath.Join(root, p.Name()), cutoff, seen, agg)
	}
}

// piEntryKey identifies an entry across files. Pi copies entries unchanged
// into the new file when a session is forked, and its short IDs are unique
// only within a file.
type piEntryKey struct{ id, timestamp string }

func scanPiSessionDir(dir string, cutoff time.Time, seen map[piEntryKey]bool, agg *Aggregation) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		if info, err := f.Info(); err != nil || info.ModTime().Before(cutoff) {
			continue
		}
		scanPiSession(filepath.Join(dir, f.Name()), cutoff, seen, agg)
	}
}

func scanPiSession(path string, cutoff time.Time, seen map[piEntryKey]bool, agg *Aggregation) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), claudeScanBufferSize)
	var tally sessionTally
	for scanner.Scan() {
		var e piEntry
		if err := json.Unmarshal(scanner.Bytes(), &e); err != nil {
			continue
		}
		u, model := e.Usage, e.Model
		if e.Type == "message" {
			u, model = e.Message.Usage, e.Message.Model
		}
		if u == nil || *u == (piUsage{}) {
			continue
		}
		r := pricing.Request{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, CacheWrite1h: min(u.CacheWrite1h, u.CacheWrite)}
		inWindow := !beforeCutoff(e.Timestamp, cutoff)
		tally.add(model, r, inWindow)
		if !inWindow {
			continue
		}
		if key := (piEntryKey{e.ID, e.Timestamp}); e.ID != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		agg.addRequest(model, r)
	}
	agg.addSession(&tally)
}
