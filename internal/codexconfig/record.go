package codexconfig

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// record is what SquadAI knows about one Codex config. It has a file of its
// own, because versions up to 0.11 drop what they do not know from the others.
type record struct {
	// Wrote are the tables of the servers that SquadAI has in the file.
	Wrote map[string]string `json:"wrote"`
	// Projects are the tables that each project asks for, by its folder. Codex
	// has one server of a name for all of them.
	Projects map[string]map[string]string `json:"projects,omitempty"`
}

// Plan is what SquadAI would make of one Codex config on behalf of one project.
type Plan struct {
	Path   string
	Exists bool
	// Now is the content of the file, and Next what it should be.
	Now, Next string
	// Kept are the servers left out because the user has one of that name.
	Kept []string
	// Shared says for a server that another project set up differently, and
	// first, which project that is.
	Shared map[string]string
	// Replaced says the same for a server that SquadAI's own one now replaces.
	Replaced map[string]string
	// Dropped are the settings of the user that Next leaves out, by server.
	Dropped map[string][]string
	// Stayed are the keys and approvals of the user that stay although this project
	// gives its server other values now.
	Stayed map[string][]string
	// Unknown are the values that stay in a server although an older version of
	// SquadAI may have put them there for another project.
	Unknown map[string][]string
	// Adopted are the servers that this project changes although it did not set them
	// up: a project that is gone did, or an older version, which kept no record.
	Adopted []string
	// Clashes names, for a server that is left out, the config file of a project
	// with one of that name. Codex reads both files there and would refuse them.
	Clashes map[string]string
	// Stuck says the same for a server that stays all the same: the user added
	// settings to it, or another project only changes a setting of it.
	Stuck map[string]string
	// Problem says why the file has to stay as it is.
	Problem error

	records   map[string]record
	project   string
	was, next record
	// known says whether there was a record, and mine is what it has for project.
	known bool
	mine  map[string]string
}

// PlanFor returns the plan for the config at path when the project asks for
// servers, each given as its complete table. It writes nothing.
func PlanFor(path, project string, servers map[string]string) (Plan, error) {
	return Plan{Path: path, project: realDir(project)}.fill(project, servers)
}

func (p Plan) fill(projectDir string, servers map[string]string) (Plan, error) {
	path := p.Path
	data, err := fileutil.ReadText(path)
	if link, _ := fileutil.LinkProblem(projectDir, path); link != "" {
		data, err = nil, os.ErrNotExist // it cannot be written either
	}
	if err != nil && !os.IsNotExist(err) {
		return p, fmt.Errorf("read the Codex configuration: %w", err)
	}
	p.Exists, p.Now, p.Next = err == nil, string(data), string(data)

	if p.records, err = readRecords(); err != nil {
		p.Problem = err
		return p, nil
	}
	p.was, p.known = p.records[path]
	p.Unknown = map[string][]string{}
	wrote := p.wrote(servers)
	leftovers := map[string]string{}
	for name := range maps.Keys(servers) {
		leftovers[name] = ""
	}
	if !p.known && HasBlock(p.Now) {
		for _, s := range domain.DefaultMCPCatalog() {
			leftovers[s.Name] = ""
		}
	}
	maps.Copy(leftovers, wrote)

	want := p.resolve(servers, wrote, leftovers)
	res, err := Set(p.Now, want, leftovers, p.Adopted)
	if err != nil {
		p.Problem = err
		return p, nil
	}
	p.Next, p.Dropped, p.Stayed = res.Content, res.Dropped, res.Stayed
	p.Adopted = slices.DeleteFunc(p.Adopted, func(name string) bool { return slices.Contains(res.Kept, name) })
	for _, name := range res.Kept {
		if _, mine := servers[name]; mine {
			p.Kept = append(p.Kept, name)
		}
		delete(want, name)
		delete(p.Shared, name)
		delete(p.Replaced, name)
		delete(p.Clashes, name)
		delete(p.Stuck, name)
	}
	maps.DeleteFunc(p.Unknown, func(name string, settings []string) bool {
		return len(settings) == 0 || len(p.Dropped[name]) > 0 || slices.Contains(res.Kept, name)
	})
	for _, settings := range p.Unknown {
		slices.Sort(settings)
	}
	p.next.Wrote = want
	return p, nil
}

// resolve returns the servers that Codex should have, over all projects. The
// first definition of a name stays while another project asks for it, so that
// projects neither take turns nor change each other's servers. Only the one that
// SquadAI itself offers beats it. A project gets the definition it lost out with
// when it applies again, never through another project. A definition that would
// stop Codex in one of the projects does not count.
func (p *Plan) resolve(servers, wrote, leftovers map[string]string) map[string]string {
	p.next.Projects = map[string]map[string]string{}
	for dir, tables := range p.was.Projects {
		if sameDir(dir, p.project) {
			p.mine = tables
		} else if tables := stillAsked(dir, tables); len(tables) > 0 {
			p.next.Projects[dir] = tables
		}
	}
	dirs := slices.Sorted(maps.Keys(p.next.Projects))
	holder := func(name, table string) string {
		for _, dir := range dirs {
			if t := p.next.Projects[dir][name]; t != "" && t == table {
				return dir
			}
		}
		return ""
	}
	if len(servers) > 0 {
		p.next.Projects[p.project] = maps.Clone(servers)
	}
	// All projects look at the same files, or they would take turns.
	layers := layersIn(projectsIn(p.Now, slices.Sorted(maps.Keys(p.next.Projects))), p.Path)
	refused := p.refusal(layers, servers, wrote, leftovers)

	want := map[string]string{}
	p.Shared, p.Replaced = map[string]string{}, map[string]string{}
	for name, table := range servers {
		if refused(name, table) {
			continue
		}
		want[name] = table
		now := wrote[name]
		dir := holder(name, now)
		switch {
		case now == table:
		case dir != "" && refused(name, now):
			p.Adopted = append(p.Adopted, name)
		case dir == "":
			if now != "" && p.mine[name] != now && !isOffer(name, table, false) && differs(now, table) {
				p.Adopted = append(p.Adopted, name)
			}
		case isOffer(name, table, false):
			p.Replaced[name] = dir
		default:
			want[name], p.Shared[name] = now, dir
		}
	}
	for _, dir := range dirs {
		for name := range p.next.Projects[dir] {
			if want[name] == "" && !refused(name, wrote[name]) && (holder(name, wrote[name]) != "" || isOffer(name, wrote[name], true)) {
				want[name] = wrote[name]
				if servers[name] != "" {
					p.Shared[name] = cmp.Or(holder(name, wrote[name]), dir)
				}
			}
		}
	}

	p.Clashes, p.Stuck = map[string]string{}, map[string]string{}
	for _, tables := range p.next.Projects {
		for name, table := range tables {
			if servers[name] == "" && wrote[name] == "" {
				continue
			}
			file := refusedIn(layers, name, serverIn(cmp.Or(want[name], servers[name], table)))
			switch {
			case file == "":
			case want[name] == "":
				p.Clashes[name] = file
			default:
				p.Stuck[name] = file
			}
		}
	}
	return want
}

// refusal returns a function that says whether a definition of a server must not
// count, because Codex would not start with it in a project. A server in the file
// that cannot go without a loss, and one of the user's, count as before.
func (p *Plan) refusal(layers []layer, servers, wrote, leftovers map[string]string) func(name, table string) bool {
	if len(layers) == 0 {
		return func(string, string) bool { return false }
	}
	theirs, _ := Set(p.Now, servers, leftovers, nil)
	now, err := split(p.Now)
	stays := func(name string) bool {
		return err == nil && now.mainTable(name) != nil && (leansOn(layers, name) || len(now.added(name, wrote[name])) > 0)
	}
	return func(name, table string) bool {
		server, was := serverIn(table), serverIn(wrote[name])
		if refusedIn(layers, name, server) == "" || slices.Contains(theirs.Kept, name) {
			return false
		}
		sameKind := was != nil && (was["url"] == nil) == (server["url"] == nil)
		return !sameKind || !stays(name)
	}
}

// StartsAsBefore reports whether Next has the server name with the command or
// address that it has in Now.
func (p Plan) StartsAsBefore(name string) bool {
	in := func(text string) map[string]any {
		doc, _ := read(text)
		servers, _ := doc[RootKey].(map[string]any)
		server, _ := servers[name].(map[string]any)
		return server
	}
	return sameStart(in(p.Now), in(p.Next))
}

// UserFields names what the user added to or changed in the servers of SquadAI
// that Next leaves out, by server.
func (p Plan) UserFields() map[string][]string {
	now, err := split(p.Now)
	if err != nil {
		return nil
	}
	next, err := split(p.Next)
	if err != nil {
		return nil
	}
	fields := map[string][]string{}
	for name, table := range p.wrote(nil) {
		if now.mainTable(name) == nil || next.mainTable(name) != nil {
			continue
		}
		if added := now.added(name, table); len(added) > 0 {
			fields[name] = added
		}
	}
	return fields
}

// mainTable returns the table of the server name itself, or nil.
func (f *file) mainTable(name string) *table {
	if i := slices.IndexFunc(f.tables, func(t table) bool { return t.server() == name && len(t.path) == 2 }); i >= 0 {
		return &f.tables[i]
	}
	return nil
}

// added names what the user added to or changed in the server name since SquadAI
// wrote it as table. A tool that is only approved does not count: Codex asks again.
func (f *file) added(name, table string) []string {
	was := serverIn(table)
	var fields []string
	for key, value := range serverIn(f.serverText(name, f.mainTable(name))) {
		if reflect.DeepEqual(value, was[key]) {
			continue
		}
		parts, _ := value.(map[string]any)
		had, _ := was[key].(map[string]any)
		for part, v := range parts {
			approval := key == "tools" && reflect.DeepEqual(v, map[string]any{"approval_mode": "approve"})
			if !approval && !reflect.DeepEqual(v, had[part]) {
				fields = append(fields, key+"."+part)
			}
		}
		if len(parts) == 0 {
			fields = append(fields, key)
		}
	}
	slices.Sort(fields)
	return fields
}

// Current reports whether the file has the servers that this project asks for, and
// none that only it asked for before. What others left does not count. A server of
// SquadAI's that somebody replaced in the block does, until apply says so.
func (p Plan) Current() bool {
	if p.Next == p.Now {
		return true
	}
	now, err := read(p.Now)
	if err != nil || !p.known {
		return false
	}
	if f, err := split(p.Now); err != nil || slices.ContainsFunc(f.tables, func(t table) bool { return t.inBlock && slices.Contains(p.Kept, t.server()) }) {
		return false
	}
	next, _ := read(p.Next)
	has, _ := now[RootKey].(map[string]any)
	want, _ := next[RootKey].(map[string]any)
	for _, names := range []map[string]string{p.mine, p.next.Projects[p.project]} {
		for name := range names {
			if !reflect.DeepEqual(has[name], want[name]) {
				return false
			}
		}
	}
	return true
}

// OnRecord reports whether the record already has what this plan would change.
func (p Plan) OnRecord() bool {
	return maps.Equal(p.was.Wrote, p.next.Wrote) && maps.Equal(p.mine, p.next.Projects[p.project])
}

// Record writes down what the plan leaves in the file. Call it after writing Next.
func (p Plan) Record() error {
	if p.Problem != nil {
		return p.Problem
	}
	path, err := RecordPath()
	if err != nil {
		return err
	}
	if !p.known && len(p.next.Wrote)+len(p.next.Projects) == 0 {
		return nil
	}
	if p.records == nil {
		p.records = map[string]record{}
	}
	p.records[p.Path] = p.next
	data, err := json.MarshalIndent(p.records, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := fileutil.WriteAtomic("", path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	// A server's table may hold a secret.
	return os.Chmod(path, 0o600)
}

// Release records that project asks for no server any more. It leaves the file at
// path as it is, and what SquadAI still has there on record.
func Release(path, project string) error {
	p, err := Plan{Path: path, project: realDir(project)}.fill(project, nil)
	if err != nil || p.Problem != nil {
		return err
	}
	if p.Next != p.Now {
		p.next.Wrote = p.was.Wrote
	}
	return p.Record()
}

// IsConfig reports whether path is a file that the records are about. A backup
// holds both or neither, because a record without its file is wrong.
func IsConfig(path string) bool { return strings.EqualFold(filepath.Ext(path), ".toml") }

// RecordPath returns the file that holds the records.
func RecordPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".squadai", "codex-servers.json"), nil
}

func readRecords() (map[string]record, error) {
	path, err := RecordPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	var out map[string]record
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("%s, where SquadAI records its servers, cannot be read (%w), delete it to start a new one", path, err)
	}
	return out, nil
}

// stillAsked returns those of tables that the setup in dir still asks for. A
// project that is gone asks for nothing. What the setup does not mention can
// come from the settings of the user, so it counts.
func stillAsked(dir string, tables map[string]string) map[string]string {
	data, err := os.ReadFile(filepath.Join(dir, ".squadai", "project.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	type part map[string]struct{ Enabled bool }
	var setup struct{ Adapters, Components, MCP part }
	if err != nil || json.Unmarshal(data, &setup) != nil {
		return tables
	}
	off := func(p part, name string) bool { v, ok := p[name]; return ok && !v.Enabled }
	if off(setup.Adapters, string(domain.AgentCodex)) || off(setup.Components, string(domain.ComponentMCP)) {
		return nil
	}
	tables = maps.Clone(tables)
	maps.DeleteFunc(tables, func(name, _ string) bool { return off(setup.MCP, name) })
	return tables
}

// wrote returns the servers that SquadAI has in the file: those on record. When there
// is no record, or a server is there twice, which stops Codex and is a fault of
// versions up to 0.11.0, one of those wrote the block. Then these in it count as well:
// the one that is there twice, what SquadAI offers when it names its version, as SquadAI
// does and people rarely do, and without a record what the project asks for in any version.
func (p *Plan) wrote(servers map[string]string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, p.was.Wrote)
	f, err := split(p.Now)
	if err != nil {
		return out
	}
	twice := func(name string) bool {
		return slices.ContainsFunc(f.tables, func(o table) bool { return !o.inBlock && o.isServer() && o.server() == name })
	}
	older := !p.known || slices.ContainsFunc(f.tables, func(t table) bool { return t.inBlock && t.isServer() && twice(t.server()) })
	for _, t := range f.tables {
		name := t.server()
		if !t.inBlock || !t.isServer() {
			continue
		}
		in := serverIn(f.text(t))
		if sameStart(in, serverIn(out[name])) {
			continue
		}
		asked := serverIn(servers[name])
		start := StartOf(in)
		same := func(other []string) bool { return slices.Equal(AnyVersion(other), AnyVersion(start)) }
		named := name == "squadai" || !slices.Equal(AnyVersion(start), start)
		offered := named && (same(offer(name)) || name == "github" && same(oldGitHub))
		if twice(name) || older && offered || !p.known && same(StartOf(asked)) {
			out[name] = f.common(t, asked)
			known, all := serverIn(out[name]), serverIn(f.serverText(name, &t))
			for _, key := range keyHolders {
				for _, setting := range missing(key, all[key], known[key]) {
					if asked != nil && slices.Contains(missing(key, all[key], asked[key]), setting) {
						p.Unknown[name] = append(p.Unknown[name], setting)
					}
				}
			}
		}
	}
	if !f.hasBlock() {
		for name := range out {
			if !p.asked(name) {
				out[name] = ""
			}
		}
	}
	return out
}

// asked reports whether a project had this server the last time it applied, and
// still asks for it unless it is the one of this plan.
func (p *Plan) asked(name string) bool {
	for dir, tables := range p.was.Projects {
		if tables[name] != "" && (sameDir(dir, p.project) || stillAsked(dir, tables)[name] != "") {
			return true
		}
	}
	return false
}

// differs reports whether two definitions of a server start something else or have
// other settings.
func differs(a, b string) bool {
	return !sameStart(serverIn(a), serverIn(b)) || !reflect.DeepEqual(settingsOf(a), settingsOf(b))
}

// settingsOf returns what table has next to the command. The names of forwarded
// variables do not count: older versions did not write them, and their values are
// the user's.
func settingsOf(table string) map[string]any {
	server := serverIn(table)
	maps.DeleteFunc(server, func(key string, _ any) bool { return key == "env_vars" || slices.Contains(startKeys, key) })
	return server
}

// common returns t with what starts the server, and of its other values the parts
// that server has too, whatever their value: without a record nobody can say who
// changed one, and older versions replaced it at every apply. A variable or header
// that differs is not what SquadAI wrote: people fill in their keys there.
func (f *file) common(t table, server map[string]any) string {
	out := f.lines[t.header]
	in := serverIn(f.serverText(t.server(), &t))
	for _, key := range slices.Sorted(maps.Keys(in)) {
		value := in[key]
		if parts, ok := value.(map[string]any); ok {
			has, _ := server[key].(map[string]any)
			maps.DeleteFunc(parts, func(part string, _ any) bool { return has[part] == nil })
			if slices.Contains(keyHolders, key) {
				for part := range parts {
					parts[part] = has[part]
				}
			}
		} else if _, ok := value.([]any); ok && !slices.Contains(startKeys, key) {
			value = server[key]
		}
		if value == nil || !slices.Contains(startKeys, key) && server[key] == nil {
			continue
		}
		line, err := keyLine(key, value)
		if err != nil {
			continue
		}
		out += line
	}
	return out
}

// keyHolders are the settings in which people fill in their keys.
var keyHolders = []string{"env", "http_headers"}

// oldGitHub is how versions before 0.10 started the github server.
var oldGitHub = []string{"npx", "-y", "@modelcontextprotocol/server-github"}

// offer returns how SquadAI starts the server name, or nil.
func offer(name string) []string {
	for _, s := range domain.DefaultMCPCatalog() {
		if s.Name == name {
			return append([]string{s.Command}, s.Args...)
		}
	}
	return nil
}

// isOffer reports whether table is the server name just as SquadAI offers it, or
// with orOther in another version.
func isOffer(name, table string, orOther bool) bool {
	server := serverIn(table)
	for _, s := range domain.DefaultMCPCatalog() {
		if s.Name != name {
			continue
		}
		var forward []string
		list, _ := server["env_vars"].([]any)
		for _, v := range list {
			forward = append(forward, fmt.Sprint(v))
		}
		extra := slices.ContainsFunc(slices.Collect(maps.Keys(server)), func(key string) bool {
			return !slices.Contains(startKeys, key) && key != "env_vars"
		})
		is, start := StartOf(server), offer(name)
		if orOther {
			is, start = AnyVersion(is), AnyVersion(start)
		}
		same := slices.Equal(forward, s.RequiredEnvVars) || orOther && slices.Equal(forward, s.FormerEnvVars)
		return !extra && slices.Equal(is, start) && same
	}
	return false
}

// StartOf returns what says which program or address server is. A command can be
// one text or, as in OpenCode, the list with its arguments.
func StartOf(server map[string]any) []string {
	var out []string
	for _, key := range []string{"url", "serverUrl", "command", "args"} {
		switch v := server[key].(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, a := range v {
				out = append(out, fmt.Sprint(a))
			}
		}
	}
	return out
}

// runner is a program that downloads the package or image that it runs.
type runner struct {
	// name is what the package looks like, with its version at the end.
	name *regexp.Regexp
	// first is the word in front of the package, if there has to be one.
	first string
	// options may stand in front of the package, and those in valued take the next
	// word. Another option could take it too, so the package is not looked for
	// behind one.
	options, valued []string
}

// A version counts only in the name of the package, not in another argument.
var (
	npm = runner{
		name:    regexp.MustCompile(`^((?:@[\w.-]+/)?[\w.-]+)@(?:latest|v?\d+(?:\.\d+){0,2}(?:[-+][\w.+-]+)?)$`),
		options: []string{"-y", "--yes", "-p", "--package", "--from"},
	}
	docker = runner{
		name:    regexp.MustCompile(`^([\w.-]+(?::\d+)?(?:/[\w.-]+)*):(?:latest|v?\d+(?:\.\d+){1,2}(?:-[\w.-]+)?)$`),
		first:   "run",
		options: []string{"-i", "-t", "-it", "--interactive", "--tty", "--rm", "--init"},
		valued:  []string{"-e", "--env", "-v", "--volume"},
	}
	runners = map[string]runner{"npx": npm, "bunx": npm, "uvx": npm, "docker": docker, "podman": docker}
)

// AnyVersion returns start without the version of the package that it runs.
func AnyVersion(start []string) []string {
	out := slices.Clone(start)
	if len(out) < 2 {
		return out
	}
	r, ok := runners[filepath.Base(out[0])]
	args := out[1:]
	if r.first != "" {
		ok, args = ok && args[0] == r.first, args[1:]
	}
	if !ok {
		return out
	}
	i := 0
	for i < len(args) && (slices.Contains(r.options, args[i]) || slices.Contains(r.valued, args[i])) {
		if slices.Contains(r.valued, args[i]) {
			i++
		}
		i++
	}
	if i < len(args) {
		args[i] = r.name.ReplaceAllString(args[i], "$1")
	}
	return out
}

func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return filepath.Clean(dir)
}

func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}
