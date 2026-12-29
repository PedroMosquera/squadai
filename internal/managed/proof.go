package managed

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// A record can come with a repository or from an older version, and then a name in
// it does not prove that SquadAI wrote the value that the file has there. The
// functions below tell what does.

// ownEntries has, by key, what tells an entry that SquadAI writes there.
var ownEntries = map[string]func(setup ProjectSetup, path []string, value any) bool{}

// RegisterOwnEntries says which entries of key are SquadAI's by their path beneath
// it and their value. Without it only servers can be. Call it from init only.
func RegisterOwnEntries(key string, own func(setup ProjectSetup, path []string, value any) bool) {
	ownEntries[key] = own
}

// StartsAsSetUp reports whether server starts what the project's setup or the list
// of SquadAI's own servers has under name, in any version of its package.
func StartsAsSetUp(projectRoot, name string, server map[string]any) bool {
	return startsAs(setupOf(projectRoot), name, server)
}

// ProjectSetup has what project.json and policy.json say that ends up in JSON
// files.
type ProjectSetup []setupPart

type setupPart struct {
	Adapters map[string]domain.AdapterConfig
	MCP      map[string]domain.MCPServerDef
	Plugins  map[string]domain.PluginDef
}

// HasPlugin reports whether the setup has a plugin that fits.
func (s ProjectSetup) HasPlugin(fits func(domain.PluginDef) bool) bool {
	return slices.ContainsFunc(s, func(part setupPart) bool {
		return slices.ContainsFunc(slices.Collect(maps.Values(part.Plugins)), fits)
	})
}

// setupOf leaves out a file that cannot be read: then it proves nothing.
func setupOf(projectRoot string) (setup ProjectSetup) {
	read := func(name string, into any) bool {
		data, err := fileutil.ReadTarget(projectRoot, filepath.Join(projectRoot, sidecarDir, name))
		return err == nil && json.Unmarshal(data, into) == nil
	}
	var project setupPart
	if read("project.json", &project) {
		setup = append(setup, project)
	}
	var policy struct{ Required setupPart }
	if read("policy.json", &policy) {
		setup = append(setup, policy.Required)
	}
	known := domain.DefaultPlugins()
	for _, part := range setup {
		for name, def := range part.Plugins {
			part.Plugins[name] = def.From(known[name])
		}
	}
	return setup
}

// isMark reports whether key only says that a file is SquadAI's, or what it is.
func isMark(key string) bool {
	for _, rule := range legacyOwned {
		if rule.marker == key {
			return true
		}
	}
	return key == "$schema"
}

func startsAs(setup ProjectSetup, name string, server map[string]any) bool {
	if len(server) == 0 {
		return true // nothing in it can be the user's
	}
	is := codexconfig.StartOf(server)
	starts := func(command ...string) bool {
		return len(is) > 0 && slices.Equal(codexconfig.AnyVersion(is), codexconfig.AnyVersion(command))
	}
	for _, part := range setup {
		if def, ok := part.MCP[name]; ok && (starts(def.Command...) || starts(def.URL)) {
			return true
		}
	}
	return slices.ContainsFunc(domain.DefaultMCPCatalog(), func(s domain.CuratedMCPServer) bool {
		return s.Name == name && starts(append([]string{s.Command}, s.Args...)...)
	})
}

// proven splits paths, which entry has for key, into those that may go from
// current and the names of what stays because it can be the user's.
func (entry managedFileEntry) proven(setup func() ProjectSetup, key string, current any, paths [][]string) (sure [][]string, left []string) {
	if rule, legacy := legacyOwned[key]; legacy && entry.ManagedPaths[key] == nil && slices.Contains(entry.ManagedKeys, rule.marker) {
		return paths, nil // rule.owned compares the values
	}
	for _, path := range paths {
		value, isObject := valueBelow(current, path)
		if value == nil || !isObject && ownEntries[key] == nil {
			sure = append(sure, path) // removePath compares the text itself
			continue
		}
		server, isServer := value.(map[string]any)
		wrote := isServer && len(path) == 1 && entry.EntryFields[key][path[0]].Started(server)
		if wrote || isOwn(setup, key, path, value) {
			sure = append(sure, path)
		} else {
			left = append(left, key+"."+strings.Join(path, "."))
		}
	}
	return sure, left
}

// valueBelow returns the child of an object that path leads to. isObject is false
// when the last part of path is a text to compare or an element of a list, which
// is the value then if it is there.
func valueBelow(value any, path []string) (child any, isObject bool) {
	for i, name := range path {
		object, isMap := value.(map[string]any)
		if list, _ := value.([]any); i == len(path)-1 && (value == name || slices.Contains(list, any(name))) {
			return name, false
		}
		if !isMap {
			return nil, false
		}
		value = object[name]
	}
	return value, len(path) > 0
}

func isOwn(setup func() ProjectSetup, key string, path []string, value any) bool {
	if own := ownEntries[key]; own != nil {
		return own(setup(), path, value)
	}
	server, isServer := value.(map[string]any)
	return isServer && startsAs(setup(), path[len(path)-1], server)
}

// withoutProven returns the value of a key that is on record by its name alone,
// without what the setup or SquadAI has for it, and names what stays.
func withoutProven(setup ProjectSetup, key string, value any) (rest any, left []string) {
	if isMark(key) {
		return nil, nil
	}
	rest = clone(value)
	for _, part := range setup {
		for _, tool := range part.Adapters {
			rest = without(key, rest, unprotected(key, tool.Settings[key]))
		}
	}
	children, isMap := rest.(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(children)) {
		if server, isServer := children[name].(map[string]any); isServer && startsAs(setup, name, server) {
			delete(children, name)
		} else {
			left = append(left, key+"."+name)
		}
	}
	if isMap && len(children) == 0 {
		return nil, nil
	}
	if !isMap && rest != nil {
		left = []string{key}
	}
	return rest, left
}

// unprotected returns value without its deny and ask rules: the user can have the
// same ones.
func unprotected(key string, value any) any {
	doc := make(map[string]any)
	for _, p := range partsOf(key, value) {
		if !p.protects() {
			p.set(doc, nil)
		}
	}
	return doc[key]
}
