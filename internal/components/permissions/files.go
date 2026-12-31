package permissions

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// openCodeFile is one of the files that OpenCode reads, or an object in it.
type openCodeFile struct {
	doc   map[string]any
	order *fileutil.KeyOrder
	path  string // empty for an object
	bad   string // why its rules are not known, or empty
	own   bool   // the project's opencode.json
	newer bool   // version 1 does not start with it
}

// variable and fileText are what OpenCode puts something else in for, before it reads a file as JSON.
var (
	variable = regexp.MustCompile(`\{env:[^}]+\}`)
	fileText = regexp.MustCompile(`\{file:[^}]+\}`)
)

const maxFile = 1 << 20

const hasVariables = "has {env:...} or {file:...} in its rules"

// unknown stands for text that is not known here. It is valid JSON only inside quotes, and is in no
// text that people write.
const unknown = "\uFDD0"

// readRules returns the content of path, or why it is not known. A repository can hold a link to
// a file that never ends.
func readRules(path string) (data []byte, bad string, err error) {
	info, err := os.Stat(path)
	switch {
	case err != nil || info.IsDir():
	case !info.Mode().IsRegular():
		return nil, "is not a regular file", nil
	case info.Size() > maxFile:
		return nil, "is larger than 1 MB", nil
	}
	if err == nil {
		data, err = os.ReadFile(path)
	}
	if errors.Is(err, fs.ErrPermission) {
		bad = "cannot be read"
	}
	return data, bad, err
}

// files returns what v reads for the project, in that order. own is the content of the project's
// opencode.json, or nil for the one on disk. Another file that is missing is left out.
func (v openCodeVersion) files(homeDir, projectDir string, own *openCodeFile) (files []openCodeFile) {
	real := realPaths()
	target := real(filepath.Join(projectDir, "opencode.json"))
	for _, path := range v.paths(homeDir, projectDir, real) {
		if own != nil && real(path) == target {
			files = append(files, openCodeFile{doc: own.doc, order: own.order, path: path, own: true})
			continue
		}
		data, bad, err := readRules(path)
		if bad != "" {
			files = append(files, openCodeFile{path: path, bad: bad})
		}
		if bad != "" || err != nil {
			continue
		}
		file := asRead(data).deciding()
		if filepath.Base(path) == "config" && file.bad == "" {
			continue // version 1 takes it for TOML, which JSON is not, and ignores it
		}
		file.path = path
		files = append(files, file)
	}
	return files
}

// asRead returns what OpenCode reads in a file with data. Its rules count with comments too. The
// value of a variable can hold a secret, so it is in no rule here and only decides whether the
// rules are known.
func asRead(data []byte) openCodeFile {
	file := parsed(replaced(data, func(name string) string {
		if v := os.Getenv(name); v == "true" || v == "false" {
			return v // as in "enabled": {env:NAME}
		}
		return unknown
	}))
	switch hasVariable := variable.Match(data); {
	case file.bad != "" && (hasVariable || fileText.Match(data)):
		file.bad += " without the values of {env:...} and {file:...}"
		return file
	case file.unclear() != "" || !hasVariable:
		return file
	}
	// Version 2 tries again with the values as JSON writes them, and version 1 gives up.
	inJSON := func(name string) string {
		text, _ := json.Marshal(os.Getenv(name))
		return string(text[1 : len(text)-1])
	}
	for _, with := range []func(string) string{os.Getenv, inJSON} {
		text := replaced(data, with)
		if text == nil {
			file.bad = "gets more than 1 MB larger with the values of {env:...}"
			return file
		}
		if actual := parsed(text); actual.bad == "" {
			if !actual.sameRules(file) {
				file.bad = "has rules that depend on the value of {env:...}"
			}
			return file
		}
	}
	file.bad = "is not valid JSON with the values of {env:...}"
	return file
}

func parsed(text []byte) (file openCodeFile) {
	if file.doc, _ = fileutil.DecodeJSONObject(text); file.doc == nil {
		file.bad = "is not valid JSON"
	}
	file.order = fileutil.ReadKeyOrder(text)
	return file
}

func (f openCodeFile) sameRules(other openCodeFile) bool {
	f, other = f.deciding(), other.deciding()
	a, err := f.order.Marshal(f.doc)
	b, err2 := other.order.Marshal(other.doc)
	return err == nil && err2 == nil && bytes.Equal(a, b) && f.newer == other.newer
}

// replaced does with data what both versions do: first the variables, everywhere, and then the
// files, but not on a line that starts with "//". Files are not read, and one can hold the end of
// a comment. It returns nil when the values add more than maxFile.
func replaced(data []byte, value func(name string) string) []byte {
	added := 0
	data = variable.ReplaceAllFunc(data, func(reference []byte) []byte {
		if added > maxFile {
			return nil
		}
		text := value(string(reference[len("{env:") : len(reference)-1]))
		added += len(text) - len(reference)
		return []byte(text)
	})
	if added > maxFile {
		return nil
	}
	var out []byte
	from, seen, comment := 0, 0, false
	for _, at := range fileText.FindAllIndex(data, -1) {
		if n := bytes.LastIndexByte(data[seen:at[0]], '\n'); n >= 0 || seen == 0 {
			line := bytes.TrimLeftFunc(data[seen+n+1:at[0]], func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
			comment = bytes.HasPrefix(line, []byte("//"))
		}
		if seen = at[0]; !comment {
			out = append(append(out, data[from:at[0]]...), "*/"+unknown...)
			from = at[1]
		}
	}
	return append(out, data[from:]...)
}

// realPaths returns a function that says where a path leads to, in the same letters for each path
// to one place. Parts of the path may be missing. It looks at each folder once, because the paths
// have most of them in common.
func realPaths() func(path string) string {
	known, folders := map[string]string{}, map[string]fs.FileInfo{}
	var real func(path string) string
	real = func(path string) string {
		if to, ok := known[path]; ok || filepath.Dir(path) == path {
			return cmp.Or(to, path)
		}
		known[path] = path // for links in a circle
		dir := real(filepath.Dir(path))
		to := filepath.Join(dir, filepath.Base(path))
		if next, err := os.Readlink(to); err == nil {
			disk := filepath.VolumeName(next)
			if to = dir; filepath.IsAbs(next) {
				to = disk + string(filepath.Separator)
			}
			// Name by name, because a ".." is the folder above the one that a link leads to.
			for _, name := range strings.Split(filepath.ToSlash(next[len(disk):]), "/") {
				to = real(filepath.Join(to, name))
			}
		} else if info, err := os.Lstat(to); err == nil {
			if !info.IsDir() {
				to = filepath.Join(dir, nameOnDisk(dir, filepath.Base(path), info))
			} else {
				for folder, other := range folders {
					if os.SameFile(info, other) {
						to = folder
					}
				}
				folders[to] = info
			}
		}
		known[path] = to
		return to
	}
	return real
}

// nameOnDisk returns the name in dir of the file info, which can be reached as name. A disk can
// take capital and small letters for the same, and the two ways to write an accent.
func nameOnDisk(dir, name string, info fs.FileInfo) string {
	folder, err := os.Open(dir)
	if err != nil {
		return name
	}
	defer folder.Close()
	names, _ := folder.Readdirnames(-1)
	if slices.Contains(names, name) {
		return name
	}
	same := func(other string) bool {
		found, err := os.Lstat(filepath.Join(dir, other))
		return err == nil && os.SameFile(found, info)
	}
	if n := slices.IndexFunc(names, same); n >= 0 {
		return names[n]
	}
	return name
}

// unclear returns why the rules in f are not known, or nothing.
func (f openCodeFile) unclear() string {
	if f.bad != "" {
		return f.bad
	}
	sections := slices.Collect(maps.Keys(f.doc))
	rules, err := json.Marshal([]any{sections, f.doc["permission"], f.doc["tools"], f.doc["permissions"]})
	if err != nil || bytes.Contains(rules, []byte(unknown)) {
		return hasVariables
	}
	return ""
}

func (v openCodeVersion) paths(homeDir, projectDir string, real func(path string) string) (paths []string) {
	add := func(dir string, names ...string) {
		for _, name := range append(names, "opencode.json", "opencode.jsonc") {
			paths = append(paths, filepath.Join(dir, name))
		}
	}
	// verify --ci plans against an empty home, and must not depend on the machine.
	home, err := os.UserHomeDir()
	machine := err == nil && home == homeDir
	config := filepath.Join(homeDir, ".config", "opencode")
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" && machine {
		config = filepath.Join(xdg, "opencode")
	}
	if v == 1 {
		add(config, "config", "config.json") // it turns an old config into config.json when it starts
	} else {
		add(config)
	}
	// Version 2 leaves out what leads back to a global folder or file.
	global := map[string]bool{}
	if v == 2 {
		for _, path := range append(slices.Clone(paths), config, filepath.Join(homeDir, ".claude"), filepath.Join(homeDir, ".agents")) {
			global[real(path)] = true
		}
	}
	// Version 1 stops at the root of the repository, version 2 goes on. Both go up from the
	// folder that a link leads to.
	folders := []string{projectDir}
	dir, root := real(projectDir), ""
	if v == 1 || !machine {
		root = fileutil.FolderAbove(dir, func(dir string) bool { _, err := os.Stat(filepath.Join(dir, ".git")); return err == nil })
	}
	if root != "" && machine && hasOpenCodeFileAbove(root) {
		root = repositoryOf(root, real)
	}
	if root == "" && !machine {
		root = dir
	}
	for ; dir != filepath.Dir(dir) && dir != root; folders = append(folders, dir) {
		dir = filepath.Dir(dir)
	}
	first := len(paths)
	for _, dir := range slices.Backward(folders) {
		add(dir)
	}
	paths = append(paths[:first], slices.DeleteFunc(slices.Clone(paths[first:]), func(path string) bool { return global[real(path)] })...)
	if v == 2 {
		slices.Reverse(folders)
	}
	for _, dir := range folders {
		if dir = filepath.Join(dir, ".opencode"); !global[real(dir)] {
			add(dir)
		}
	}
	if !machine { // a link can lead out of the repository
		paths = append(paths[:first], slices.DeleteFunc(slices.Clone(paths[first:]), func(path string) bool {
			below, err := filepath.Rel(root, real(path))
			return err != nil || !filepath.IsLocal(below)
		})...)
	}
	if v == 1 && !slices.ContainsFunc(folders, func(dir string) bool { return real(dir) == real(homeDir) }) {
		add(filepath.Join(homeDir, ".opencode"))
	}
	return paths
}

// repositoryOf returns the root of the repository that OpenCode 1 finds in dir, a folder with a
// .git: the one that Git names, and none when Git refuses it.
func repositoryOf(dir string, real func(path string) string) string {
	for _, folder := range []string{"--git-dir", "--git-common-dir"} {
		if _, err := fileutil.GitOutput(dir, "rev-parse", folder); err != nil {
			return ""
		}
	}
	if root, err := fileutil.GitOutput(dir, "rev-parse", "--show-toplevel"); err == nil && root != "" {
		return real(filepath.FromSlash(root))
	}
	return dir
}

// hasOpenCodeFileAbove spares asking Git where its answer makes no difference.
func hasOpenCodeFileAbove(dir string) bool {
	for ; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode"} {
			if _, err := os.Lstat(filepath.Join(filepath.Dir(dir), name)); err == nil {
				return true
			}
		}
	}
	return false
}

// deciding returns f with only what can decide about the tools that SquadAI has rules for, so that
// nothing else in a file costs work each time it is compared.
func (f openCodeFile) deciding() openCodeFile {
	f.bad, f.newer = f.unclear(), onlyVersion2(f.doc)
	tools := ruledTools()
	doc, order := map[string]any{}, &fileutil.KeyOrder{}
	for _, key := range []string{"tools", "permission", "permissions"} {
		value, places := f.doc[key], f.order.Child(key)
		if sections, isMap := value.(map[string]any); isMap && key != "permissions" {
			kept := map[string]any{}
			for _, name := range places.Keys() {
				section, there := sections[name]
				if !there || !isAbout(name, tools) {
					continue
				}
				if _, isMap := section.(map[string]any); isMap {
					order.Child(key).Child(name).Insert(0, places.Child(name).Keys()...)
				}
				kept[name] = section
				order.Child(key).Insert(len(kept)-1, name)
			}
			value = kept
		}
		if value != nil {
			doc[key] = value
			order.Insert(len(doc)-1, key)
		}
	}
	f.doc, f.order = doc, order
	return f
}

// onlyVersion2 reports whether doc is sure to have "permissions", at the top or for an agent.
// Version 1 refuses such a file.
func onlyVersion2(doc map[string]any) bool {
	_, found := doc["permissions"]
	for _, key := range []string{"agents", "agent", "mode"} {
		agents, _ := doc[key].(map[string]any)
		refused, sure := false, true
		for name, agent := range agents {
			settings, _ := agent.(map[string]any)
			_, has := settings["permissions"]
			refused = refused || has && name != "__proto__" // no name in JavaScript
			sure = sure && !strings.Contains(name, unknown) // it may be the name of another one
		}
		found = found || refused && sure
	}
	return found
}

// isAbout reports whether the section or switch name can be for one of tools.
func isAbout(name string, tools []string) bool {
	return slices.ContainsFunc([]openCodeVersion{1, 2}, func(v openCodeVersion) bool {
		return slices.ContainsFunc(tools, func(tool string) bool {
			return Covers(v.section(openCodeVersion(1).switched(name)), v.section(tool))
		})
	})
}

// rulesOf returns the rules that files hold for all roles, in the order in which v reads them.
// files have that order too. Version 1 merges the files key by key, version 2 reads one after
// the other. The rules of a role come after these in both. A rule with an answer that OpenCode
// does not know is none: version 2 ignores it, and version 1 does not start.
func (v openCodeVersion) rulesOf(files []openCodeFile) (rules []rule) {
	if v == 1 {
		var all openCodeFile
		for _, file := range files {
			all = all.with(file.ruleSet())
		}
		return valid(all.replacingSwitches())
	}
	for _, file := range files {
		tools, permission := file.ruleSet().at("tools"), file.ruleSet().at("permission")
		rules = append(append(rules, inOrder(tools.doc, tools.order)...), inOrder(permission.doc, permission.order)...)
		rules = append(rules, listed(file.doc["permissions"])...)
	}
	return valid(rules)
}

// inHome returns the pattern that v compares for r, with the folder home for a "~" or "$HOME" at
// its start. Version 2 does that only for tools that take a path, and tidies the path up.
func (v openCodeVersion) inHome(home string, r rule) string {
	below, found := strings.CutPrefix(r.glob, "$HOME")
	if !found {
		below, found = strings.CutPrefix(r.glob, "~")
		found = found && (below == "" || below[0] == '/')
	}
	if v == 2 {
		found = found && (below == "" || below[0] == '/' || below[0] == '\\') &&
			slices.Contains([]string{"external_directory", "read", "edit"}, v.section(r.section))
	}
	if !found {
		return r.glob
	}
	if v == 1 || below == "" {
		return home + below
	}
	joined := pathpkg.Join(filepath.ToSlash(home), below[1:])
	if strings.HasSuffix(below[1:], "/") {
		joined += "/"
	}
	return joined
}

func valid(rules []rule) []rule {
	return slices.DeleteFunc(rules, func(r rule) bool { return managed.RuleStrength(r.effect) < 0 })
}

// listed returns the rules of a "permissions" list, which only version 2 has. Its names are those
// of version 2, and an older one is for no tool.
func listed(permissions any) (rules []rule) {
	list, _ := permissions.([]any)
	for _, entry := range list {
		fields, _ := entry.(map[string]any)
		action, _ := fields["action"].(string)
		resource, _ := fields["resource"].(string)
		effect, _ := fields["effect"].(string)
		if managed.ToolOf(action) == action {
			rules = append(rules, rule{action, resource, effect})
		}
	}
	return rules
}

// at returns the object under key.
func (f openCodeFile) at(key string) openCodeFile {
	doc, _ := f.doc[key].(map[string]any)
	if doc == nil {
		return openCodeFile{order: &fileutil.KeyOrder{}}
	}
	return openCodeFile{doc: doc, order: f.order.Child(key).Clone()}
}

// ruleSet returns "tools" of f as words, and "permission" with a single word as a rule.
func (f openCodeFile) ruleSet() openCodeFile {
	set := openCodeFile{doc: map[string]any{}, order: &fileutil.KeyOrder{}}
	tools := f.at("tools")
	permission := openCodeFile{order: &fileutil.KeyOrder{}}
	if f.doc["permission"] != nil {
		permission.order = f.order.Child("permission").Clone()
		permission.doc = openCodeSection(f.doc["permission"], permission.order)
	}
	for key, value := range map[string]openCodeFile{"tools": {doc: switches(tools.doc), order: tools.order}, "permission": permission} {
		set.doc[key], *set.order.Child(key) = value.doc, *value.order
	}
	set.order.Insert(0, "tools", "permission")
	return set
}

// replacingSwitches lists the rules of f, a ruleSet, where rules for the very name of a
// switch take its place.
func (f openCodeFile) replacingSwitches() []rule {
	words := openCodeFile{doc: map[string]any{}, order: &fileutil.KeyOrder{}}
	tools := f.at("tools")
	for _, name := range tools.order.Keys() {
		section := openCodeVersion(1).switched(name)
		if _, there := words.doc[section]; !there {
			words.order.Insert(len(words.doc), section)
		}
		words.doc[section] = tools.doc[name]
	}
	all := words.with(f.at("permission"))
	return inOrder(all.doc, all.order)
}

// with returns f with what later has: objects under one key are merged, and anything else
// gives way. A key keeps its place.
func (f openCodeFile) with(later openCodeFile) openCodeFile {
	out := openCodeFile{doc: maps.Clone(f.doc), order: &fileutil.KeyOrder{}}
	if f.order != nil {
		out.order = f.order.Clone()
	}
	if out.doc == nil {
		out.doc = map[string]any{}
	}
	if later.order == nil {
		return out
	}
	for _, key := range later.order.Keys() {
		value, there := later.doc[key]
		if !there {
			continue
		}
		if _, there := out.doc[key]; !there {
			out.order.Insert(len(out.doc), key)
		}
		child := openCodeFile{order: later.order.Child(key).Clone()}
		if own, isMap := value.(map[string]any); isMap {
			child.doc = own
			if _, isMap := out.doc[key].(map[string]any); isMap {
				child = out.at(key).with(child)
			}
			value = child.doc
		}
		out.doc[key], *out.order.Child(key) = value, *child.order
	}
	return out
}
