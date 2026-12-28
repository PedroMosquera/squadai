package codexconfig

import (
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// clashes returns those of servers that Codex would refuse to combine with one of
// the same name in the config file of a project, each with that file. Codex reads
// it next to this one in every project it trusts, and asks about a new project.
func (p *Plan) clashes(servers map[string]string) map[string]string {
	out := map[string]string{}
	home, err := os.Stat(p.Path)
	for _, dir := range p.trustedProjects() {
		path := filepath.Join(dir, ".codex", "config.toml")
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() || err == nil && os.SameFile(info, home) {
			continue
		}
		data, readErr := fileutil.ReadText(path)
		if readErr != nil {
			continue
		}
		doc, _ := read(string(data))
		theirs, _ := doc[RootKey].(map[string]any)
		for name, table := range servers {
			own, _ := theirs[name].(map[string]any)
			both := serverIn(table)
			if own == nil || both == nil || out[name] != "" {
				continue
			}
			if maps.Copy(both, own); Problem(both) != nil {
				out[name] = path
			}
		}
	}
	return out
}

func (p *Plan) trustedProjects() []string {
	doc, _ := read(p.Now)
	projects, _ := doc["projects"].(map[string]any)
	var dirs []string
	refused := false
	for _, dir := range slices.Sorted(maps.Keys(projects)) {
		settings, _ := projects[dir].(map[string]any)
		switch settings["trust_level"] {
		case "trusted":
			dirs = append(dirs, dir)
		case "untrusted":
			refused = refused || sameDir(dir, p.project)
		}
	}
	if refused {
		return dirs
	}
	return append([]string{p.project}, dirs...)
}
