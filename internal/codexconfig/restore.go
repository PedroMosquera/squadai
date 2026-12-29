package codexconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// ConfigPath returns the config that Codex reads in every project.
func ConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, filepath.FromSlash(configFile)), nil
}

// AskedThen returns the servers that project asked for when the config at path held was
// and records had the content saved. ok is false when nobody can tell which servers were
// whose, then or now: SquadAI has its block there and no record of it, as in versions
// before 0.11.1. sameTime says whether saved is as old as was. A later record counts only
// when it fits the servers in was.
func AskedThen(path, project, was string, saved []byte, sameTime bool) (servers map[string]string, ok bool) {
	now, _ := fileutil.ReadText(path)
	records, err := readRecords()
	if _, known := records[path]; err == nil && !known && HasBlock(string(now)) {
		return nil, false
	}
	var then map[string]record
	if len(saved) > 0 && json.Unmarshal(saved, &then) != nil {
		return nil, false
	}
	r, known := then[path]
	for dir, tables := range r.Projects {
		if sameDir(dir, realDir(project)) {
			return tables, sameTime || r.fits(tables, was)
		}
	}
	return nil, known && sameTime || !HasBlock(was)
}

// fits reports whether the servers that SquadAI has in the config was are those on record,
// and those that a project asks for are among them.
func (r record) fits(asked map[string]string, was string) bool {
	f, err := split(was)
	if err != nil {
		return false
	}
	had := map[string]bool{}
	for _, t := range f.tables {
		if !t.inBlock || !t.isServer() {
			continue
		}
		name := t.server()
		had[name] = true
		has, wrote := serverIn(f.serverText(name, &t)), r.Wrote[name]
		if !sameStart(has, serverIn(wrote)) {
			return false
		}
		for key, value := range settingsOf(wrote) {
			if !slices.Contains(keyHolders, key) && len(missing(key, value, has[key])) > 0 {
				return false
			}
		}
	}
	for name := range asked {
		if !had[name] {
			return false
		}
	}
	return true
}

// Unusable says why nobody can read the config when SquadAI cannot repair it either.
func (p Plan) Unusable() error {
	if _, err := read(p.Now); err == nil {
		return nil
	}
	return p.Problem
}

// Asked reports whether the project of the plan asks for the server name.
func (p Plan) Asked(name string) bool { return p.next.Projects[p.project][name] != "" }

// Write writes Next and what the record says about it. The file goes when Next is empty
// and mayGo is set.
func (p Plan) Write(projectDir string, mayGo bool) error {
	var err error
	switch {
	case p.Next == p.Now:
	case mayGo && strings.TrimSpace(p.Next) == "":
		err = fileutil.Remove(projectDir, p.Path)
	default:
		_, err = fileutil.WriteAtomic(projectDir, p.Path, []byte(p.Next), 0o644)
	}
	if err != nil {
		return fmt.Errorf("write MCP TOML config: %w", err)
	}
	return p.Record()
}

// Asks reports whether project has servers on record for the config at path.
func Asks(path, project string) bool {
	records, _ := readRecords()
	for dir, tables := range records[path].Projects {
		if len(tables) > 0 && sameDir(dir, realDir(project)) {
			return true
		}
	}
	return false
}
