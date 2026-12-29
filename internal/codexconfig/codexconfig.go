// Package codexconfig edits the MCP servers that SquadAI keeps in a marked
// block of Codex's config.toml. The user, Codex and all projects share that
// file, also inside the block, and Codex does not start when it cannot read it.
package codexconfig

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/PedroMosquera/squadai/internal/marker"
)

// RootKey is the table that holds the MCP servers.
const RootKey = "mcp_servers"

const sectionID = "mcp"

// Codex refuses the keys of one kind of server on the other.
var (
	localKeys  = []string{"command", "args", "env", "env_vars", "cwd"}
	remoteKeys = []string{"url", "bearer_token", "bearer_token_env_var", "http_headers", "env_http_headers", "http_headers_helper", "http_headers_helper_env_vars", "oauth_resource", "auth", "oauth"}
	// anyKind fit both. A key that is not listed goes when another server comes.
	anyKind = []string{"enabled", "required", "name", "scopes", "environment_id", "startup_readiness", "startup_timeout_sec", "startup_timeout_ms", "tool_timeout_sec",
		"tool_input_schema_max_bytes", "tools", "enabled_tools", "disabled_tools", "omit_tools_from", "default_tools_approval_mode", "supports_parallel_tool_calls"}
	// startKeys say what a server is. With another value it is another server.
	startKeys = []string{"command", "args", "url"}
)

var errOtherSettings = errors.New("SquadAI cannot change its servers there without changing other settings")

// Result is what Set makes of a file.
type Result struct {
	Content string
	// Kept are the servers it left out, because the user has one of that name.
	Kept []string
	// Dropped are the settings of the user that it left out, by server: they were
	// made for a server that runs something else, or for one that is not there.
	Dropped map[string][]string
	// Stayed are the keys and approvals of the user that it left in a server that
	// has other values now, by server.
	Stayed map[string][]string
}

// Set returns doc with exactly servers as SquadAI's servers, each given as its
// complete table. wrote are the tables that SquadAI wrote there before, empty
// for a name of which only the leftovers may still be there. A server that
// starts another way is the user's and stays, and so does what they added to one
// of SquadAI's as long as that is there. When it starts another way now, or is one
// of moved, keys and approvals do not go to the new one. When SquadAI cannot change
// doc safely, it returns doc and an error that says why.
func Set(doc string, servers, wrote map[string]string, moved []string) (Result, error) {
	unchanged := Result{Content: doc}
	f, err := split(doc)
	if err != nil {
		return unchanged, err
	}
	ours := map[string]table{}
	for _, t := range f.tables {
		name := t.server()
		if _, mayBe := wrote[name]; !mayBe || len(t.path) != 2 {
			continue
		}
		was := serverIn(wrote[name])
		is := serverIn(f.serverText(name, &t))
		// Versions before 0.11 wrote servers that start nothing, and Codex refuses those.
		empty := was == nil && len(StartOf(is)) == 0 && (servers[name] != "" || len(is) == 0)
		if t.inBlock && (sameStart(is, was) || empty) {
			ours[name] = t
		}
		// Codex deletes a marker together with the server below it, and adds the
		// approvals of tools. Apart from those it has to be what SquadAI wrote.
		delete(is, "tools")
		if wrote[name] != "" && !f.hasBlock() && reflect.DeepEqual(is, was) {
			ours[name] = t
		}
	}
	isOurs := func(t table) bool {
		o, ok := ours[t.server()]
		return ok && (o.header == t.header || f.isRemains(t, o))
	}

	before, err := read(f.textWithout(isOurs))
	if err != nil {
		return unchanged, err
	}
	rest, _ := before[RootKey].(map[string]any)
	// A table with only the approval of a tool belongs to a server elsewhere.
	isTheirs := func(name string) bool {
		def, _ := rest[name].(map[string]any)
		return def["command"] != nil || def["url"] != nil
	}

	res := Result{Dropped: map[string][]string{}, Stayed: map[string][]string{}}
	note := func(in map[string][]string, name string, settings []string) {
		if len(settings) > 0 {
			in[name] = slices.Sorted(slices.Values(append(in[name], settings...)))
		}
	}
	own := map[string]*merged{}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		if isTheirs(name) {
			res.Kept = append(res.Kept, name)
			continue
		}
		var old *table
		if t, ok := ours[name]; ok {
			old = &t
		}
		if own[name], err = f.merge(name, servers[name], wrote[name], old, slices.Contains(moved, name)); err != nil {
			return unchanged, err
		}
		note(res.Dropped, name, own[name].dropped)
		note(res.Stayed, name, own[name].stayed)
	}
	mayBeOurs := func(name string) bool {
		_, known := wrote[name]
		return (known || own[name] != nil) && !isTheirs(name)
	}
	for name := range wrote {
		_, there := ours[name]
		if left, _ := rest[name].(map[string]any); !there && own[name] == nil && !isTheirs(name) {
			for key, value := range left {
				note(res.Dropped, name, missing(key, value, nil))
			}
		}
	}
	if res.Content, err = f.rebuild(own, isOurs, mayBeOurs); err != nil {
		return unchanged, err
	}

	after, err := read(res.Content)
	if err != nil {
		return unchanged, fmt.Errorf("SquadAI cannot add its servers to %s as it is written there", RootKey)
	}
	maps.DeleteFunc(rest, func(name string, _ any) bool { return mayBeOurs(name) })
	left, _ := after[RootKey].(map[string]any)
	for name, m := range own {
		if err := Problem(m.server); err != nil {
			return unchanged, fmt.Errorf("Codex would refuse the %s server: %w", name, err)
		}
		if !reflect.DeepEqual(left[name], any(m.server)) {
			return unchanged, errOtherSettings
		}
		delete(left, name)
	}
	for _, m := range []map[string]any{before, after} {
		if servers, _ := m[RootKey].(map[string]any); len(servers) == 0 {
			delete(m, RootKey)
		}
	}
	if !reflect.DeepEqual(before, after) {
		return unchanged, errOtherSettings
	}
	return res, nil
}

// HasBlock reports whether doc holds SquadAI's block.
func HasBlock(doc string) bool { return marker.HasHashSection(doc, sectionID) }

// Problem says why Codex would refuse to start with server, or returns nil.
func Problem(server map[string]any) error {
	other := localKeys
	switch {
	case server["command"] == nil && server["url"] == nil:
		return errors.New("it has neither a command nor a URL")
	case server["url"] == nil:
		other = remoteKeys
	}
	for _, key := range other {
		if server[key] != nil {
			return fmt.Errorf("%s does not fit this kind of server", key)
		}
	}
	return nil
}

func read(text string) (map[string]any, error) {
	var out map[string]any
	err := toml.Unmarshal([]byte(blankBOM(text)), &out)
	var at *toml.DecodeError
	if errors.As(err, &at) {
		row, _ := at.Position()
		return nil, fmt.Errorf("line %d: %s", row, strings.TrimPrefix(at.Error(), "toml: "))
	}
	return out, err
}

// blankBOM replaces a byte order mark, which Codex accepts and the parser does
// not, without moving the text.
func blankBOM(text string) string {
	const bom = "\ufeff"
	if rest, ok := strings.CutPrefix(text, bom); ok {
		return strings.Repeat(" ", len(bom)) + rest
	}
	return text
}

// serverIn returns the one server that the tables in text define, or nil.
func serverIn(text string) map[string]any {
	doc, _ := read(text)
	servers, _ := doc[RootKey].(map[string]any)
	for _, s := range servers {
		server, _ := s.(map[string]any)
		return server
	}
	return nil
}

func sameStart(a, b map[string]any) bool {
	return a != nil && b != nil && reflect.DeepEqual(a["url"], b["url"]) && slices.Equal(words(a), words(b))
}

// words returns the command of server and its arguments, which can be in one list,
// and an empty list of arguments says the same as none.
func words(server map[string]any) []string {
	return StartOf(map[string]any{"command": server["command"], "args": server["args"]})
}

// merged is one of SquadAI's servers together with what the user added to it.
type merged struct {
	// table is the text of its main table, with the comments above and below.
	table string
	// server is what Codex should read.
	server map[string]any
	// drop are the keys whose text goes, also a table such as [mcp_servers.x.env].
	drop map[string]bool
	// dropped names the user's settings that are left out, and stayed their keys
	// and approvals that stay next to new values.
	dropped, stayed []string
}

// merge brings the server name up to date. A value that is not the one SquadAI
// wrote is the user's and stays, unless Codex would refuse it now or it was meant
// for a server that starts another way. old is the main table of the server, nil
// when it is new.
func (f *file) merge(name, now, wrote string, old *table, moved bool) (*merged, error) {
	notes := map[string]string{}
	if old != nil {
		for i, k := range old.keys {
			notes[k.name] += commentsIn(f.between(k.line, f.keyEnd(*old, i)))
		}
	}
	for _, t := range f.tables {
		if t.server() == name && len(t.path) > 2 {
			notes[t.path[2]] += commentsIn(f.text(t))
		}
	}
	has, err := read(f.serverText(name, old))
	if err != nil {
		return nil, errOtherSettings
	}
	servers, _ := has[RootKey].(map[string]any)
	in, _ := servers[name].(map[string]any)
	want, was := serverIn(now), serverIn(wrote)
	header, order, lines, err := keyLines(now)
	if err != nil {
		return nil, err
	}

	m := &merged{server: map[string]any{}, drop: map[string]bool{}}
	another := moved || !SameServer(name, in, serverIn(now), isOffer(name, now, false))
	changed := !reflect.DeepEqual(settingsOf(wrote), settingsOf(now))
	for key, value := range in {
		next := want[key]
		if !slices.Contains(startKeys, key) {
			stays := value
			if another {
				stays = withoutTrust(key, value)
			}
			if stays != nil {
				next = mergeValue(stays, want[key], was[key])
			}
			theirs := mergeValue(value, nil, was[key])
			m.dropped = append(m.dropped, missing(key, theirs, next)...)
			if !another && changed && theirs != nil {
				m.stayed = append(m.stayed, missing(key, theirs, withoutTrust(key, theirs))...)
			}
		}
		if next != nil {
			m.server[key] = next
		}
		if reflect.DeepEqual(next, value) {
			delete(lines, key)
			continue
		}
		m.drop[key] = true
		if next == nil {
			continue
		}
		if !reflect.DeepEqual(next, want[key]) {
			if lines[key], err = keyLine(key, next); err != nil {
				return nil, err
			}
			order = append(order, key)
		}
		lines[key] = notes[key] + lines[key]
	}
	for key := range lines {
		if m.server[key] == nil {
			m.server[key] = want[key]
		}
	}
	take := func(key string) string {
		line := lines[key]
		delete(lines, key)
		return line
	}

	var b strings.Builder
	if old == nil {
		b.WriteString(header)
	} else {
		b.WriteString(strings.Join(f.lines[old.first:old.header+1], ""))
		next := old.header + 1
		for i, k := range old.keys {
			b.WriteString(f.between(next, k.line))
			next = f.keyEnd(*old, i)
			if m.drop[k.name] {
				b.WriteString(take(k.name))
			} else {
				b.WriteString(f.between(k.line, next))
			}
		}
		if !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
	}
	for _, key := range order {
		b.WriteString(take(key))
	}
	if old != nil {
		b.WriteString(f.between(f.lastLine(*old), f.inside(*old)))
	}
	m.table = strings.TrimRight(b.String(), "\r\n")
	return m, nil
}

// SameServer reports whether what the user gave the server was may go to now. The
// command of a project has to be the same, also in its version. Only a server that
// is offered, which is SquadAI's own, can be newer.
func SameServer(name string, was, now map[string]any, offered bool) bool {
	if sameStart(was, now) {
		return true
	}
	from := AnyVersion(StartOf(was))
	return offered && (slices.Equal(from, AnyVersion(offer(name))) || name == "github" && slices.Equal(from, oldGitHub))
}

// withoutTrust returns the part of a setting of the user that may go to a server
// other than the one it was made for: no keys, and no approvals of tools.
func withoutTrust(key string, value any) any {
	const approved = "approve"
	switch {
	case !slices.Contains(anyKind, key), key == "default_tools_approval_mode" && value == approved:
		return nil
	case key != "tools":
		return value
	}
	tools, _ := value.(map[string]any)
	tools = maps.Clone(tools)
	maps.DeleteFunc(tools, func(_ string, tool any) bool {
		settings, _ := tool.(map[string]any)
		return settings["approval_mode"] == approved
	})
	if len(tools) == 0 {
		return nil
	}
	return tools
}

// missing names what the setting key has in had and not in next.
func missing(key string, had, next any) []string {
	if had == nil || reflect.DeepEqual(had, next) {
		return nil
	}
	if list, ok := had.([]any); ok {
		all, _ := next.([]any)
		if !slices.ContainsFunc(list, func(v any) bool { return !contains(all, v) }) {
			return nil
		}
	}
	parts, ok := had.(map[string]any)
	if !ok {
		return []string{key}
	}
	var out []string
	has, _ := next.(map[string]any)
	for part, value := range parts {
		if !reflect.DeepEqual(value, has[part]) {
			out = append(out, key+"."+part)
		}
	}
	return out
}

// mergeValue returns what has becomes when SquadAI wrote was and now wants want,
// each nil for no value. Tables and lists are merged part by part.
func mergeValue(has, want, was any) any {
	if reflect.DeepEqual(has, was) {
		return want
	}
	if want == nil && was == nil {
		return has
	}
	switch has := has.(type) {
	case map[string]any:
		want, _ := want.(map[string]any)
		was, _ := was.(map[string]any)
		out := maps.Clone(want)
		if out == nil {
			out = map[string]any{}
		}
		for key, value := range has {
			delete(out, key)
			if next := mergeValue(value, want[key], was[key]); next != nil {
				out[key] = next
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	case []any:
		want, _ := want.([]any)
		was, _ := was.([]any)
		var out []any
		for _, value := range has {
			if contains(want, value) || !contains(was, value) {
				out = append(out, value)
			}
		}
		for _, value := range want {
			if !contains(out, value) {
				out = append(out, value)
			}
		}
		if len(out) > 0 {
			return out
		}
		return nil
	}
	return has
}

func contains(list []any, value any) bool {
	return slices.ContainsFunc(list, func(v any) bool { return reflect.DeepEqual(v, value) })
}

// commentsIn returns the comments in text, each on a line of its own.
func commentsIn(text string) string {
	var found []*unstable.Node
	var walk func(n *unstable.Node)
	walk = func(n *unstable.Node) {
		for ; n != nil; n = n.Next() {
			if n.Kind == unstable.Comment {
				found = append(found, n)
			}
			walk(n.Child())
		}
	}
	var out strings.Builder
	p := unstable.Parser{KeepComments: true}
	p.Reset([]byte(text))
	for p.NextExpression() {
		found = nil
		walk(p.Expression())
		slices.SortFunc(found, func(a, b *unstable.Node) int { return int(a.Raw.Offset) - int(b.Raw.Offset) })
		for _, n := range found {
			out.WriteString(strings.TrimSpace(string(n.Data)) + "\n")
		}
	}
	return out.String()
}

func keyLine(key string, value any) (string, error) {
	var b strings.Builder
	err := toml.NewEncoder(&b).SetTablesInline(true).Encode(map[string]any{key: value})
	return b.String(), err
}

// keyLines returns the header of a table that SquadAI wrote, its keys in order,
// and the lines of each.
func keyLines(text string) (header string, order []string, lines map[string]string, err error) {
	f, err := split(text + "\n")
	if err != nil {
		return "", nil, nil, err
	}
	t := f.tables[len(f.tables)-1]
	lines = map[string]string{}
	for i, k := range t.keys {
		if lines[k.name] == "" {
			order = append(order, k.name)
		}
		lines[k.name] += f.between(k.line, f.keyEnd(t, i))
	}
	return f.lines[t.header], order, lines, nil
}

// rebuild returns the file with the servers of own in the block. isOurs says
// whether a table is the main table of a server of SquadAI's, and mayBeOurs
// whether a table below a server of that name can only be a leftover of one.
func (f *file) rebuild(own map[string]*merged, isOurs func(table) bool, mayBeOurs func(string) bool) (string, error) {
	drop := make([]bool, len(f.lines))
	below := map[string][]string{}
	var foreign []string
	takeOut := func(t table) {
		f.mark(t, f.lastLine(t), drop)
		if note := strings.TrimSpace(f.between(f.lastLine(t), f.inside(t))); t.inBlock && note != "" {
			foreign = append(foreign, note)
			f.mark(t, f.inside(t), drop)
		}
	}
	for _, t := range f.tables {
		name := t.server()
		m := own[name]
		switch {
		case isOurs(t) && m != nil && (t.inBlock || !f.hasBlock()):
			f.mark(t, f.inside(t), drop)
		case isOurs(t):
			if f.lastLine(t) > f.close {
				return "", errOtherSettings
			}
			takeOut(t)
		case len(t.path) > 2 && mayBeOurs(name) && (m == nil || m.drop[t.path[2]]):
			takeOut(t)
		case len(t.path) > 2 && m != nil:
			if t.inBlock {
				below[name] = append(below[name], strings.TrimRight(f.between(t.first, f.inside(t)), "\r\n"))
				f.mark(t, f.inside(t), drop)
			}
		case t.inBlock:
			foreign = append(foreign, strings.TrimSpace(f.between(t.first, min(t.end, f.close))))
		}
	}
	var tables []string
	for _, name := range slices.Sorted(maps.Keys(own)) {
		tables = append(append(tables, own[name].table), below[name]...)
	}
	return f.join(drop, strings.Join(tables, "\n\n"), foreign), nil
}
