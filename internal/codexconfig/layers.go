package codexconfig

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const configFile = ".codex/config.toml"

// clashes returns those of servers that Codex would refuse to combine with one of
// the same name in the config file of a project, each with that file. Codex reads
// it next to this one in every project it trusts, and asks about a new project.
func (p *Plan) clashes(servers map[string]map[string]any) map[string]string {
	out := map[string]string{}
	home, err := os.Stat(p.Path)
	for _, path := range p.projectConfigs() {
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
		for name, server := range servers {
			own, _ := theirs[name].(map[string]any)
			if own == nil || server == nil || out[name] != "" {
				continue
			}
			both := maps.Clone(server)
			if maps.Copy(both, own); Problem(both) != nil {
				out[name] = path
			}
		}
	}
	return out
}

// Clash says why Codex refuses a server because of file, the config of a project.
func Clash(name, file string) string {
	return fmt.Sprintf("Codex does not start in a project with two %s servers of a different kind, one with a command and one with a URL, and %s has the other one", name, file)
}

// Check reports whether there is a config at path, and says why Codex would not
// start with it in project or in a project that it trusts.
func Check(path, project string) (found bool, err error) {
	data, err := fileutil.ReadText(path)
	if err != nil {
		return !os.IsNotExist(err), err
	}
	doc, err := read(string(data))
	if err != nil {
		return true, err
	}
	all, _ := doc[RootKey].(map[string]any)
	servers := map[string]map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		servers[name], _ = all[name].(map[string]any)
		if err := Problem(servers[name]); err != nil {
			return true, fmt.Errorf("the %s server: %w", name, err)
		}
	}
	p := Plan{Path: path, Now: string(data), project: realDir(project)}
	clashes := p.clashes(servers)
	for _, name := range slices.Sorted(maps.Keys(clashes)) {
		return true, errors.New(Clash(name, clashes[name]))
	}
	return true, nil
}

// projectConfigs returns the places of config files that Codex reads beside this
// one: in a project it trusts, in its git worktrees and in two levels of subfolders.
func (p *Plan) projectConfigs() []string {
	home, sep := realDir(filepath.Dir(filepath.Dir(p.Path))), string(filepath.Separator)
	var paths []string
	for _, dir := range p.trustedProjects() {
		paths = append(paths, filepath.Join(dir, configFile))
		root := os.DirFS(dir)
		links, _ := fs.Glob(root, ".git/worktrees/*/gitdir")
		for _, link := range links {
			data, err := fs.ReadFile(root, link)
			if err != nil {
				continue
			}
			git := strings.TrimSpace(string(data))
			if !filepath.IsAbs(git) {
				git = filepath.Join(dir, filepath.Dir(link), git)
			}
			paths = append(paths, filepath.Join(filepath.Dir(git), configFile))
		}
		// macOS asks the user before a program lists some folders of their home.
		if _, err := fs.Stat(root, ".git"); err != nil || strings.HasPrefix(home+sep, strings.TrimSuffix(realDir(dir), sep)+sep) {
			continue
		}
		for _, level := range []string{"[^.]*/", "[^.]*/[^.]*/"} {
			found, _ := fs.Glob(root, level+configFile)
			for _, name := range found {
				paths = append(paths, filepath.Join(dir, name))
			}
		}
	}
	return paths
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
