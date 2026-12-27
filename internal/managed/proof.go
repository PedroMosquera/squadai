package managed

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"

	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// A record can come with a repository or from an older version, and then a name in
// it does not prove that SquadAI wrote the value that the file has there. The
// functions below tell what does.

// entryShapes has, by key, what the objects look like that SquadAI writes there.
var entryShapes = map[string]func(value map[string]any) bool{}

// RegisterEntryShape says which objects under key can be SquadAI's. Call it from
// init only.
func RegisterEntryShape(key string, fits func(value map[string]any) bool) { entryShapes[key] = fits }

// StartsAsSetUp reports whether server starts what the project's setup or the list
// of SquadAI's own servers has under name, in any version of its package.
func StartsAsSetUp(projectRoot, name string, server map[string]any) bool {
	return startsAs(setupOf(projectRoot), name, server)
}

// projectSetup is what project.json says that ends up in JSON files.
type projectSetup struct {
	Adapters map[string]domain.AdapterConfig
	MCP      map[string]domain.MCPServerDef
}

// setupOf returns nothing for a setup that cannot be read: then it proves nothing.
func setupOf(projectRoot string) (setup projectSetup) {
	data, err := fileutil.ReadTarget(projectRoot, filepath.Join(projectRoot, sidecarDir, "project.json"))
	if err != nil || json.Unmarshal(data, &setup) != nil {
		return projectSetup{}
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

func startsAs(setup projectSetup, name string, server map[string]any) bool {
	is := codexconfig.StartOf(server)
	if address, _ := server["serverUrl"].(string); address != "" {
		is = append([]string{address}, is...)
	}
	starts := func(command ...string) bool {
		return len(is) > 0 && slices.Equal(codexconfig.AnyVersion(is), codexconfig.AnyVersion(command))
	}
	if def, ok := setup.MCP[name]; ok && (starts(def.Command...) || starts(def.URL)) {
		return true
	}
	return slices.ContainsFunc(domain.DefaultMCPCatalog(), func(s domain.CuratedMCPServer) bool {
		return s.Name == name && starts(append([]string{s.Command}, s.Args...)...)
	})
}

// proven splits paths, which entry has for key, into those that may go from
// current and the names of what stays because it can be the user's.
func (entry managedFileEntry) proven(setup func() projectSetup, key string, current any, paths [][]string) (sure [][]string, left []string) {
	if rule, legacy := legacyOwned[key]; legacy && entry.ManagedPaths[key] == nil && slices.Contains(entry.ManagedKeys, rule.marker) {
		return paths, nil // rule.owned compares the values
	}
	for _, path := range paths {
		value, isObject := valueBelow(current, path)
		if !isObject || value == nil {
			sure = append(sure, path) // removePath compares the text itself
			continue
		}
		_, known := entry.EntryFields[key][path[0]]
		if known && len(path) == 1 || key == rulesKey && len(path) == 2 || wroteEntry(setup, key, path[len(path)-1], value) {
			sure = append(sure, path)
		} else {
			left = append(left, key+"."+path[0])
		}
	}
	return sure, left
}

// valueBelow returns the child of an object that path leads to. isObject is false
// when the last part of path is a text to compare or an element of a list.
func valueBelow(value any, path []string) (child any, isObject bool) {
	for _, name := range path {
		object, isMap := value.(map[string]any)
		if !isMap {
			return nil, false
		}
		value = object[name]
	}
	return value, len(path) > 0
}

func wroteEntry(setup func() projectSetup, key, name string, value any) bool {
	switch v := value.(type) {
	case bool:
		return true
	case map[string]any:
		if fits := entryShapes[key]; fits != nil {
			return fits(v)
		}
		return startsAs(setup(), name, v)
	}
	return false
}

// withoutProven returns the value of a key that is on record by its name alone,
// without what the setup or SquadAI has for it, and names what stays.
func withoutProven(setup projectSetup, key string, value any) (rest any, left []string) {
	if isMark(key) {
		return nil, nil
	}
	rest = clone(value)
	for _, tool := range setup.Adapters {
		rest = without(key, rest, unprotected(key, tool.Settings[key]))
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
