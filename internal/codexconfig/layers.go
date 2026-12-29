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

// layer holds the servers in the config file of a project. Codex combines that
// file with the one in the home folder.
type layer struct {
	path    string
	servers map[string]any
}

// layersIn reads the config files of dirs and of their git worktrees. home is the
// file that all projects share.
func layersIn(dirs []string, home string) []layer {
	shared, homeErr := os.Stat(home)
	var layers []layer
	for _, dir := range dirs {
		for _, path := range append([]string{filepath.Join(dir, configFile)}, worktreeConfigs(dir)...) {
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || homeErr == nil && os.SameFile(info, shared) {
				continue
			}
			data, err := fileutil.ReadText(path)
			if err != nil {
				continue
			}
			doc, _ := read(string(data))
			if servers, _ := doc[RootKey].(map[string]any); len(servers) > 0 {
				layers = append(layers, layer{path, servers})
			}
		}
	}
	return layers
}

func worktreeConfigs(dir string) []string {
	root := os.DirFS(dir)
	links, _ := fs.Glob(root, ".git/worktrees/*/gitdir")
	var paths []string
	for _, link := range links {
		if info, err := fs.Stat(root, link); err != nil || !info.Mode().IsRegular() {
			continue
		}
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
	return paths
}

// refusedIn returns the file with a server of the same name that Codex would
// refuse to combine with server, or "".
func refusedIn(layers []layer, name string, server map[string]any) string {
	for _, l := range layers {
		theirs, _ := l.servers[name].(map[string]any)
		if theirs == nil || server == nil {
			continue
		}
		both := maps.Clone(server)
		if maps.Copy(both, theirs); Problem(both) != nil {
			return l.path
		}
	}
	return ""
}

// leansOn reports whether a project only changes a setting of the server name, so
// that Codex does not start there without the one in the home folder.
func leansOn(layers []layer, name string) bool {
	return slices.ContainsFunc(layers, func(l layer) bool {
		theirs, _ := l.servers[name].(map[string]any)
		return theirs != nil && theirs["command"] == nil && theirs["url"] == nil
	})
}

// projectsIn returns the projects that Codex trusts according to doc, and those of
// others that it was not told to distrust: it asks about a new one.
func projectsIn(doc string, others []string) []string {
	config, _ := read(doc)
	projects, _ := config["projects"].(map[string]any)
	var dirs, refused []string
	for _, dir := range slices.Sorted(maps.Keys(projects)) {
		settings, _ := projects[dir].(map[string]any)
		switch settings["trust_level"] {
		case "trusted":
			dirs = append(dirs, dir)
		case "untrusted":
			refused = append(refused, dir)
		}
	}
	for _, dir := range others {
		if !slices.ContainsFunc(refused, func(no string) bool { return sameDir(no, dir) }) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// Clash says why Codex refuses a server because of file, the config of a project.
func Clash(name, file string) string {
	return fmt.Sprintf("Codex does not start in a project with two %s servers of a different kind, one with a command and one with a URL, and %s has the other one", name, file)
}

// Clashing reports whether Codex would refuse a server of SquadAI's in text, as the
// config at path, because of one that project or a trusted project has itself.
func Clashing(text, path, project string) bool {
	f, err := split(text)
	if err != nil {
		return false
	}
	layers := layersIn(projectsIn(text, []string{realDir(project)}), path)
	return slices.ContainsFunc(f.tables, func(t table) bool {
		return t.inBlock && t.isServer() && refusedIn(layers, t.server(), serverIn(f.serverText(t.server(), &t))) != ""
	})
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
	layers := layersIn(projectsIn(string(data), []string{realDir(project)}), path)
	servers, _ := doc[RootKey].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		server, _ := servers[name].(map[string]any)
		if err := Problem(server); err != nil {
			return true, fmt.Errorf("the %s server: %w", name, err)
		}
		if file := refusedIn(layers, name, server); file != "" {
			return true, errors.New(Clash(name, file))
		}
	}
	return true, nil
}
