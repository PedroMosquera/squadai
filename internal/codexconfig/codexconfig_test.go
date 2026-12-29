package codexconfig

import (
	"maps"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const (
	context7 = "[mcp_servers.context7]\ncommand = \"npx\"\nargs = [\"-y\", \"@upstash/context7-mcp@4.3.0\"]"
	squadai  = "[mcp_servers.squadai]\ncommand = \"squadai\"\nargs = [\"mcp-server\"]"
	begin    = "# squadai:mcp:start\n"
	end      = "# squadai:mcp:end\n"
)

func both() map[string]string {
	return map[string]string{"context7": context7, "squadai": squadai}
}

func decode(t *testing.T, doc string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := toml.Unmarshal([]byte(strings.TrimPrefix(doc, "\ufeff")), &out); err != nil {
		t.Fatalf("Codex could not read this file: %v\n%s", err, doc)
	}
	return out
}

func serversIn(t *testing.T, doc string) map[string]any {
	t.Helper()
	servers, _ := decode(t, doc)["mcp_servers"].(map[string]any)
	return servers
}

// wrote returns the tables of the named servers as SquadAI last wrote them.
func wrote(names ...string) map[string]string {
	out := map[string]string{}
	for _, name := range names {
		out[name] = both()[name]
	}
	return out
}

func set(t *testing.T, doc string, servers map[string]string, written ...string) Result {
	t.Helper()
	res, err := Set(doc, servers, wrote(written...), nil)
	if err != nil {
		t.Fatalf("Set: %v\n%s", err, doc)
	}
	next := wrote(written...)
	maps.Copy(next, servers)
	again, err := Set(res.Content, servers, next, nil)
	if err != nil {
		t.Fatalf("second Set: %v\n%s", err, res.Content)
	}
	if again.Content != res.Content {
		t.Errorf("a second run changes the file\nfirst:\n%s\nsecond:\n%s", res.Content, again.Content)
	}
	return res
}

func TestSet_KeepsTheUsersServerOfTheSameName(t *testing.T) {
	for name, doc := range map[string]string{
		"table":              "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n",
		"quoted name":        "[mcp_servers.\"context7\"]\nurl = \"https://mcp.context7.com/mcp\"\n",
		"spaces in header":   "[ mcp_servers . context7 ]\nurl = \"https://mcp.context7.com/mcp\"\n",
		"dotted keys":        "mcp_servers.context7.url = \"https://mcp.context7.com/mcp\"\n",
		"inline child":       "[mcp_servers]\ncontext7 = { url = \"https://mcp.context7.com/mcp\" }\n",
		"no final newline":   "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"",
		"windows newlines":   "model = \"x\"\r\n\r\n[mcp_servers.context7]\r\nurl = \"https://mcp.context7.com/mcp\"\r\n",
		"byte order mark":    "\ufeff[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n",
		"with an approval":   "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n",
		"broken by v0.11":    "[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n\n" + begin + context7 + "\n\n" + squadai + "\n" + end,
		"inside our markers": begin + squadai + "\n" + end + "\n[mcp_servers.context7]\nurl = \"https://mcp.context7.com/mcp\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			res := set(t, doc, both(), "context7", "squadai")
			if !slices.Equal(res.Kept, []string{"context7"}) {
				t.Errorf("kept %v", res.Kept)
			}
			servers := serversIn(t, res.Content)
			if got, _ := servers["context7"].(map[string]any); got["url"] != "https://mcp.context7.com/mcp" || got["command"] != nil {
				t.Errorf("the user's context7 changed: %v", got)
			}
			if servers["squadai"] == nil {
				t.Errorf("squadai is missing:\n%s", res.Content)
			}
		})
	}
}

func TestSet_KeepsWhatCodexWroteIntoTheBlock(t *testing.T) {
	mine := "[mcp_servers.mine]\ncommand = \"my-server\"\nargs = [\n  \"--flag\",\n]"
	trust := "[projects.\"/tmp/a\"]\ntrust_level = \"trusted\""
	doc := "model = \"x\"\n\n" + begin + context7 + "\n\n" + mine + "\n\n" + trust + "\n\n" + squadai + "\n" + end + "\n[tui]\ntheme = \"dark\"\n"
	want := decode(t, "model = \"x\"\n"+mine+"\n"+trust+"\n[tui]\ntheme = \"dark\"\n")

	for name, servers := range map[string]map[string]string{
		"update": {"context7": strings.Replace(context7, "4.3.0", "5.0.0", 1)},
		"remove": nil,
	} {
		t.Run(name, func(t *testing.T) {
			res := set(t, doc, servers, "context7", "squadai")
			got := decode(t, res.Content)
			left := got["mcp_servers"].(map[string]any)
			for n := range servers {
				if left[n] == nil {
					t.Errorf("%s is missing", n)
				}
				delete(left, n)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the user's settings changed\ngot  %v\nwant %v\n%s", got, want, res.Content)
			}
		})
	}
}

func TestSet_ToolApprovalLivesAndGoesWithItsServer(t *testing.T) {
	older := strings.Replace(context7, "4.3.0", "4.2.0", 1)
	approval := "[mcp_servers.context7.tools.query-docs]\napproval_mode = \"approve\""
	for name, doc := range map[string]string{
		"in the block":     begin + older + "\n\n" + approval + "\n\n" + squadai + "\n" + end,
		"after the block":  begin + older + "\n\n" + squadai + "\n" + end + "\n" + approval + "\n",
		"before the block": approval + "\n\n" + begin + older + "\n\n" + squadai + "\n" + end,
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Set(doc, both(), map[string]string{"context7": older, "squadai": squadai}, nil)
			if err != nil {
				t.Fatal(err)
			}
			c7, _ := serversIn(t, res.Content)["context7"].(map[string]any)
			if c7["tools"] == nil || !strings.Contains(res.Content, "4.3.0") {
				t.Errorf("the approval is gone or the server is old:\n%s", res.Content)
			}

			res, err = Set(doc, map[string]string{"squadai": squadai}, map[string]string{"context7": older, "squadai": squadai}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(serversIn(t, res.Content))); !slices.Equal(got, []string{"squadai"}) {
				t.Errorf("servers after dropping context7: %v\n%s", got, res.Content)
			}
		})
	}
}

func TestSet_KeepsOptionsAddedToOurServer(t *testing.T) {
	doc := begin + "# slow on this machine\n" + context7 + "\nstartup_timeout_sec = 120\nenabled = false\n" + end

	res := set(t, doc, map[string]string{"context7": strings.Replace(context7, "4.3.0", "5.0.0", 1)}, "context7")
	c7 := serversIn(t, res.Content)["context7"].(map[string]any)
	if c7["enabled"] != false || c7["startup_timeout_sec"] != int64(120) || !strings.Contains(res.Content, "# slow on this machine") {
		t.Errorf("the user's options are gone:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "5.0.0") || strings.Contains(res.Content, "4.3.0") {
		t.Errorf("the server was not updated:\n%s", res.Content)
	}

	// Codex refuses options of a local server on a remote one.
	res = set(t, doc, map[string]string{"context7": "[mcp_servers.context7]\nurl = \"https://a.b\""}, "context7")
	c7 = serversIn(t, res.Content)["context7"].(map[string]any)
	if want := map[string]any{"url": "https://a.b", "enabled": false, "startup_timeout_sec": int64(120)}; !reflect.DeepEqual(c7, want) {
		t.Errorf("remote server = %v", c7)
	}
}

func TestSet_RemovalGivesTheFileBack(t *testing.T) {
	for name, doc := range map[string]string{
		"empty":             "",
		"keys":              "model = \"x\"\n",
		"tables":            "model = \"x\"\n\n# mine\n[mcp_servers.mine]\ncommand = \"y\" # why\n\n[tui]\ntheme = \"dark\"\n",
		"same name":         "[mcp_servers.context7]\nurl = \"https://a.b\"\n",
		"windows newlines":  "model = \"x\"\r\n",
		"text like a table": "note = \"\"\"\n[mcp_servers.context7]\n# squadai\n\"\"\"\nlist = [\n  [\"a\"],\n  [\"b\"],\n]\n",
	} {
		t.Run(name, func(t *testing.T) {
			res := set(t, doc, both())
			if serversIn(t, res.Content)["squadai"] == nil {
				t.Fatalf("squadai is missing:\n%s", res.Content)
			}
			back := set(t, res.Content, nil, "context7", "squadai")
			if back.Content != doc {
				t.Errorf("file after removal\ngot  %q\nwant %q", back.Content, doc)
			}
		})
	}
}

func TestSet_DropsOnlyServersKnownToBeOurs(t *testing.T) {
	doc := begin + context7 + "\n\n[mcp_servers.old]\ncommand = \"old\"\n\n# not theirs\n[mcp_servers.unknown]\ncommand = \"z\"\n" + end

	res, err := Set(doc, map[string]string{"squadai": squadai}, map[string]string{"context7": context7, "old": "[mcp_servers.old]\ncommand = \"old\""}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := slices.Sorted(maps.Keys(serversIn(t, res.Content))); !slices.Equal(got, []string{"squadai", "unknown"}) || !strings.Contains(res.Content, "# not theirs\n[mcp_servers.unknown]") {
		t.Errorf("servers = %v\n%s", got, res.Content)
	}
}

func TestSet_ALoneMarkerNeverSwallowsTheRest(t *testing.T) {
	for name, doc := range map[string]string{
		"start only": begin + "[mcp_servers.mine]\ncommand = \"y\"\n\n[tui]\ntheme = \"dark\"\n",
		"end only":   "[mcp_servers.mine]\ncommand = \"y\"\n" + end + "\n[tui]\ntheme = \"dark\"\n",
		"swapped":    end + "[mcp_servers.mine]\ncommand = \"y\"\n" + begin + "\n[tui]\ntheme = \"dark\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			got := decode(t, set(t, set(t, doc, both()).Content, nil, "context7", "squadai").Content)
			if want := decode(t, doc); !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestSet_LeavesAFileItCannotEditSafely(t *testing.T) {
	for name, c := range map[string]struct{ doc, why string }{
		"syntax error":              {"model = \"x\"\n\n[tui\ntheme = 1\n", "line 3"},
		"defined twice by the user": {"[mcp_servers.a]\ncommand = \"x\"\n[mcp_servers.a]\ncommand = \"y\"\n", "line 3"},
		"servers in one line":       {"mcp_servers = { mine = { command = \"x\" } }\n", "mcp_servers"},
		"servers of another type":   {"mcp_servers = \"none\"\n", "mcp_servers"},
		"start marker in a text":    {"notes = \"\"\"first \\\n" + begin + "last\"\"\"\n", "marker"},
		"key twice, lone marker":    {"model = \"x\"\n" + end + "\n[tui]\na = 1\na = 2\n", "line 6"},
		"end marker in a text":      {"notes = \"\"\"first \\\n" + end + "last\"\"\"\n", "marker"},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Set(c.doc, both(), nil, nil)
			if err == nil || !strings.Contains(err.Error(), c.why) {
				t.Errorf("err = %v, want one that says %q", err, c.why)
			}
			if res.Content != c.doc {
				t.Errorf("content = %q", res.Content)
			}
		})
	}
}

func TestSet_RemovalRepairsAFileThatV011Broke(t *testing.T) {
	user := "[mcp_servers.context7]\nurl = \"https://a.b\"\n"
	res := set(t, user+"\n"+begin+context7+"\n\n"+squadai+"\n"+end, nil, "context7", "squadai")
	if res.Content != user {
		t.Errorf("got %q, want %q", res.Content, user)
	}
}

func TestSet_LeavesTheFileWhenAKeyRightAfterTheBlockWouldMove(t *testing.T) {
	doc := begin + squadai + "\n" + end + "model = \"x\"\n"
	if res, err := Set(doc, nil, wrote("squadai"), nil); err == nil || res.Content != doc {
		t.Errorf("err = %v, content:\n%s", err, res.Content)
	}
}

// Any mix of what the user and Codex write, anywhere, stays as it means, and
// Codex can read the file after an update and after a removal.
func TestSet_RandomFilesKeepTheUsersSettings(t *testing.T) {
	pieces := []string{
		"[mcp_servers.mine]\ncommand = \"y\"\n",
		"# about mine too\n[mcp_servers.\"mine too\"]\nurl = \"https://a.b\" # why\n",
		"[mcp_servers.mine.tools.t]\napproval_mode = \"approve\"\n",
		"[mcp_servers.context7]\nurl = \"https://mine\"\n",
		"[projects.\"/a b\"]\ntrust_level = \"trusted\"\n",
		"[tui]\nnote = \"\"\"\n[mcp_servers.squadai]\n# not a comment\n\"\"\"\n",
		"[[things]]\nlist = [\n  [1], # one\n  [2],\n]\n",
		"[[things]]\nx = 1\n",
		"# a comment on its own\n\n",
		"[windows]\r\nsandbox = \"on\"\r\n",
	}
	ourTables := []string{
		context7 + "\n",
		squadai + "\nenabled = false\n",
		"[mcp_servers.squadai.tools.plan]\napproval_mode = \"approve\"\n",
		"[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n",
	}
	rnd := rand.New(rand.NewSource(1))
	for n := range 3000 {
		var user, all []string
		for _, i := range rnd.Perm(len(pieces))[:rnd.Intn(len(pieces))] {
			user = append(user, pieces[i])
		}
		inside := rnd.Perm(len(ourTables))
		at, size := 0, 0
		if len(user) > 0 {
			at = rnd.Intn(len(user) + 1)
			size = rnd.Intn(len(user) + 1 - at)
		}
		if i := slices.Index(user, pieces[3]); i >= at && i < at+size {
			at, size = i+1, 0 // in the block it would be SquadAI's
		}
		all = append(all, "model = \"x\"\n")
		all = append(all, user[:at]...)
		all = append(all, begin)
		block := slices.Clone(user[at : at+size])
		for _, i := range inside {
			block = slices.Insert(block, rnd.Intn(len(block)+1), ourTables[i])
		}
		all = append(all, block...)
		all = append(all, end)
		all = append(all, user[at+size:]...)
		doc := strings.Join(all, []string{"", "\n"}[rnd.Intn(2)])

		want := decode(t, "model = \"x\"\n"+strings.Join(user, ""))
		hasOwn := slices.Contains(user, pieces[3])
		if hasOwn && !strings.Contains(doc, "[mcp_servers.context7]\nurl") {
			t.Fatal("the test lost the user's server")
		}

		res, err := Set(doc, both(), both(), nil)
		if err != nil {
			t.Fatalf("%d: %v\n%s", n, err, doc)
		}
		updated := decode(t, res.Content)
		servers := updated["mcp_servers"].(map[string]any)
		if s, _ := servers["squadai"].(map[string]any); s["enabled"] != false || s["tools"] == nil {
			t.Fatalf("%d: options of squadai are gone: %v\n%s", n, s, res.Content)
		}
		if hasOwn != slices.Contains(res.Kept, "context7") {
			t.Fatalf("%d: kept %v\n%s", n, res.Kept, doc)
		}
		again, err := Set(res.Content, both(), both(), nil)
		if err != nil || again.Content != res.Content {
			t.Fatalf("%d: a second run changes the file: %v\nfirst:\n%s\nsecond:\n%s", n, err, res.Content, again.Content)
		}

		for step, from := range map[string]string{"removed": doc, "updated and removed": res.Content} {
			gone, err := Set(from, nil, both(), nil)
			if err != nil {
				t.Fatalf("%d %s: %v\n%s", n, step, err, from)
			}
			got := decode(t, gone.Content)
			if hasOwn {
				mine := got["mcp_servers"].(map[string]any)["context7"].(map[string]any)
				delete(mine, "tools")
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%d %s: got %v\nwant %v\nfrom:\n%s\nto:\n%s", n, step, got, want, from, gone.Content)
			}
		}
	}
}

func TestSet_KeepsCommentsAndKeysThatOnlyThePositionTies(t *testing.T) {
	doc := "[tui]\n\n" + begin + "notifications = true\n[mcp_servers.context7]\n# do not touch\ncommand = \"npx\" # pinned\nargs = [\"-y\", \"@upstash/context7-mcp@4.3.0\"] # by me\n# rate limited\n\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n# asked twice\n" + end
	for name, c := range map[string]struct {
		servers map[string]string
		want    []string
	}{
		"same":   {both(), []string{"# do not touch\n", "# pinned\n", "# by me\n", "# rate limited\n", "# asked twice\n"}},
		"newer":  {map[string]string{"context7": strings.Replace(context7, "4.3.0", "5.0.0", 1)}, []string{"# do not touch\n", "# pinned\n", "# rate limited\n", "# asked twice\n", "5.0.0"}},
		"remove": {nil, []string{"# rate limited\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			res := set(t, doc, c.servers, "context7")
			for _, want := range append(c.want, "[tui]\nnotifications = true\n") {
				if !strings.Contains(strings.ReplaceAll(res.Content, "\n\n", "\n"), want) {
					t.Errorf("%q is gone:\n%s", want, res.Content)
				}
			}
		})
	}
}

// Codex and the user may add anything to a server of SquadAI's.
func TestSet_KeepsWhatTheUserAddedToOurServer(t *testing.T) {
	const api = "[mcp_servers.api]\nurl = \"https://a.b\"\nhttp_headers = { X = \"1\" }"
	const tool = "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv = { A = \"1\" }\nenv_vars = [\"T\"]"
	remote := "[mcp_servers.tool]\nurl = \"https://t\""
	newer := strings.Replace(tool, "A = \"1\"", "A = \"2\"", 1)
	for name, c := range map[string]struct{ in, now, was, want string }{
		"key of its own":       {tool + "\ncwd = \"/x\"", newer, tool, newer + "\ncwd = \"/x\""},
		"another version":      {tool + "\nenabled = false\ncwd = \"/x\"", strings.Replace(tool, "1.0.0", "2.0.0", 1), tool, strings.Replace(tool, "1.0.0", "2.0.0", 1) + "\nenabled = false"},
		"env changed":          {strings.Replace(tool, "A = \"1\"", "A = \"1\", KEY = \"s\"", 1), newer, tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv = { A = \"2\", KEY = \"s\" }\nenv_vars = [\"T\"]"},
		"env value changed":    {strings.Replace(tool, "A = \"1\"", "A = \"mine\"", 1), newer, tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv = { A = \"mine\" }\nenv_vars = [\"T\"]"},
		"one env var goes":     {strings.Replace(tool, "A = \"1\"", "A = \"1\", KEY = \"s\"", 1), "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]", tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv = { KEY = \"s\" }"},
		"env_vars added":       {strings.Replace(tool, "[\"T\"]", "[\"MINE\", \"T\"]", 1), strings.Replace(tool, "[\"T\"]", "[\"T2\"]", 1), tool, strings.Replace(tool, "[\"T\"]", "[\"MINE\", \"T2\"]", 1)},
		"env as dotted keys":   {"[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv.KEY = \"s\"\nenv.B = \"2\"", newer, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]", "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv = { A = \"2\", KEY = \"s\", B = \"2\" }\nenv_vars = [\"T\"]"},
		"our env as a table":   {"[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv_vars = [\"T\"]\n\n[mcp_servers.tool.env]\nA = \"1\"", newer, tool, newer},
		"their env as a table": {"[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv_vars = [\"T\"]\n\n[mcp_servers.tool.env]\nA = \"9\"", newer, tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\nenv_vars = [\"T\"]\nenv = { A = \"9\" }"},
		"env we no longer set": {tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]", tool, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]"},
		"local to remote":      {tool + "\nenabled = false\ncwd = \"/x\"\n\n[mcp_servers.tool.tools.a]\napproval_mode = \"approve\"", remote, tool, remote + "\nenabled = false"},
		"local to remote, env": {"[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]\n\n[mcp_servers.tool.env]\nK = \"s\"", remote, "[mcp_servers.tool]\ncommand = \"npx\"\nargs = [\"x@1.0.0\"]", remote},
		"remote to local":      {api + "\nbearer_token_env_var = \"T\"\nrequired = true\n\n[mcp_servers.api.env_http_headers]\nK = \"s\"", "[mcp_servers.api]\ncommand = \"a\"", api, "[mcp_servers.api]\ncommand = \"a\"\nrequired = true"},
		"header helper":        {api + "\nhttp_headers_helper = \"/usr/local/bin/tok\"\nsome_new_key = 1", "[mcp_servers.api]\ncommand = \"a\"", api, "[mcp_servers.api]\ncommand = \"a\""},
		"leftover env table":   {"[mcp_servers.tool.env]\nK = \"s\"\n\n[mcp_servers.tool.tools.a]\napproval_mode = \"approve\"", remote, remote, remote},
	} {
		for place, doc := range map[string]string{"in the block": begin + c.in + "\n" + end, "behind it": strings.Replace(begin+c.in+"\n", "\n\n[", "\n"+end+"\n[", 1)} {
			if !strings.Contains(doc, end) {
				continue
			}
			t.Run(name+", "+place, func(t *testing.T) {
				id := "tool"
				if strings.Contains(c.in, "servers.api") {
					id = "api"
				}
				res, err := Set(doc, map[string]string{id: c.now}, map[string]string{id: c.was}, nil)
				if err != nil {
					t.Fatal(err)
				}
				if got, want := serversIn(t, res.Content)[id], serversIn(t, c.want)[id]; !reflect.DeepEqual(got, want) {
					t.Errorf("got  %v\nwant %v\n%s", got, want, res.Content)
				}
				again, err := Set(res.Content, map[string]string{id: c.now}, map[string]string{id: c.now}, nil)
				if err != nil || again.Content != res.Content {
					t.Errorf("a second run changes the file (%v):\n%s\nfirst:\n%s", err, again.Content, res.Content)
				}
			})
		}
	}
}

// Codex deletes a marker together with the server right below it.
func TestSet_KnowsItsServersWithoutAnIntactBlock(t *testing.T) {
	const mine = "[mcp_servers.mine]\ncommand = \"y\"\n"
	const approval = "\n[mcp_servers.squadai.tools.q]\napproval_mode = \"approve\"\n"
	for name, doc := range map[string]string{
		"end":                    mine + "\n" + context7 + "\n\n" + squadai + "\n" + end,
		"end, tool approved":     mine + "\n" + squadai + "\n" + approval + end,
		"start":                  mine + "\n" + begin + context7 + "\n\n" + squadai + "\n",
		"start, tool approved":   mine + "\n" + begin + squadai + "\n" + approval,
		"start, tables below it": begin + context7 + "\n\n" + squadai + "\n\n" + mine,
		"none":                   mine + "\n" + context7 + "\n\n" + squadai + "\n",
		"none, tables below it":  context7 + "\n\n" + squadai + "\n" + approval + "\n" + mine,
		"an empty one":           mine + "\n" + context7 + "\n\n" + squadai + "\n\n" + begin + end,
		"two ends":               mine + "\n" + context7 + "\n" + end + "\n" + squadai + "\n" + end,
	} {
		t.Run(name, func(t *testing.T) {
			if res := set(t, doc, both(), "context7", "squadai"); len(res.Kept) != 0 || strings.Count(res.Content, "squadai:mcp") != 2 {
				t.Errorf("kept %v:\n%s", res.Kept, res.Content)
			}
			if gone := set(t, doc, nil, "context7", "squadai"); strings.TrimSpace(gone.Content) != strings.TrimSpace(mine) {
				t.Errorf("after removal: %q", gone.Content)
			}
		})
	}
}

func TestSet_OutsideTheBlockAServerWithTheSameStartIsTheUsers(t *testing.T) {
	const key = "\nenv = { CONTEXT7_API_KEY = \"mine\" }"
	for name, doc := range map[string]string{
		"no marker":          context7 + key + "\n",
		"end marker below":   context7 + key + "\n" + end,
		"as Codex writes it": context7 + "\n\n[mcp_servers.context7.env]\nCONTEXT7_API_KEY = \"mine\"\n" + end,
		"start marker above": begin + context7 + key + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if res := set(t, doc, nil, "context7"); !strings.Contains(res.Content, strings.TrimSuffix(doc[strings.Index(doc, "["):], end)[:len(context7)]) {
				t.Errorf("the server is gone:\n%s", res.Content)
			}
			if res := set(t, doc, one("context7", context7), "context7"); !slices.Equal(res.Kept, []string{"context7"}) {
				t.Errorf("kept = %v:\n%s", res.Kept, res.Content)
			}
		})
	}
}

func TestSet_CommentsOfTheUserStayWhenAValueIsMerged(t *testing.T) {
	const wrote = "[mcp_servers.tool]\ncommand = \"t\"\nenv = { A = \"1\" }\nenv_vars = [\"T\"]"
	const now = "[mcp_servers.tool]\ncommand = \"t\"\nenv = { A = \"2\" }\nenv_vars = [\"T2\"]"
	for name, table := range map[string]string{
		"own value":   "[mcp_servers.tool]\ncommand = \"t\"\n# MINE\nenv = { A = \"1\" } # note one\nenv_vars = [\"T\"] # note two # more",
		"list":        "[mcp_servers.tool]\ncommand = \"t\"\nenv = { A = \"1\" }\nenv_vars = [\n  \"T\",\n  # note one\n  \"MINE\", # note two # more\n]",
		"dotted keys": "[mcp_servers.tool]\ncommand = \"t\"\nenv.A = \"1\"\nenv.MINE = \"#x\" # note one\nenv.B = \"b\" # note two # more\nenv_vars = [\"T\"]",
		"table":       "[mcp_servers.tool]\ncommand = \"t\"\nenv_vars = [\"T\"]\n\n[mcp_servers.tool.env]\nA = \"1\"\n# note one\nMINE = \"#x\" # note two # more",
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Set(begin+table+"\n"+end, map[string]string{"tool": now}, map[string]string{"tool": wrote}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, note := range []string{"# note one\n", "# note two # more\n", "MINE"} {
				if strings.Count(res.Content, note) != 1 {
					t.Errorf("%q is not there once:\n%s", note, res.Content)
				}
			}
			again, err := Set(res.Content, map[string]string{"tool": now}, map[string]string{"tool": now}, nil)
			if err != nil || again.Content != res.Content {
				t.Errorf("a second run changes it (%v):\n%s", err, again.Content)
			}
		})
	}
}

func TestSet_ACommentBelowATableThatGoesStays(t *testing.T) {
	doc := begin + context7 + "\n\n[mcp_servers.context7.tools.q]\napproval_mode = \"approve\"\n# ask the team first\n\n" + squadai + "\n" + end
	if res := set(t, doc, map[string]string{"squadai": squadai}, "context7", "squadai"); !strings.Contains(res.Content, "# ask the team first\n") {
		t.Errorf("got:\n%s", res.Content)
	}
}

func TestSet_AServerInTheBlockThatSquadAIDidNotWriteIsTheUsers(t *testing.T) {
	mine := "[mcp_servers.context7]\nurl = \"https://mine\"\nbearer_token_env_var = \"T\""
	doc := begin + mine + "\n\n" + squadai + "\n" + end
	for name, was := range map[string]map[string]string{
		"replaced ours": both(),
		"never ours":    wrote("squadai"),
		"no record":     {"squadai": squadai, "context7": ""},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Set(doc, both(), was, nil)
			if err != nil || !slices.Equal(res.Kept, []string{"context7"}) || !strings.Contains(res.Content, mine) {
				t.Errorf("err = %v, kept %v:\n%s", err, res.Kept, res.Content)
			}
			gone, err := Set(res.Content, nil, both(), nil)
			if err != nil || strings.TrimSpace(gone.Content) != mine {
				t.Errorf("after removal (%v):\n%s", err, gone.Content)
			}
		})
	}
}

func TestSet_WindowsNewlines(t *testing.T) {
	doc := "model = \"x\"\r\n\r\n[tui]\r\ntheme = \"dark\"\r\n"
	added := set(t, doc, both())
	crlf := strings.ReplaceAll(strings.ReplaceAll(added.Content, "\r\n", "\n"), "\n", "\r\n")
	for name, text := range map[string]string{"block as written": added.Content, "saved by an editor": crlf, "with text behind": crlf + "\r\n[projects.a]\r\ntrust_level = \"trusted\"\r\n"} {
		t.Run(name, func(t *testing.T) {
			want := doc + strings.TrimPrefix(text, crlf)
			if name == "block as written" {
				want = doc
			}
			set(t, text, map[string]string{"squadai": squadai}, "context7", "squadai")
			if gone := set(t, text, nil, "context7", "squadai"); gone.Content != want {
				t.Errorf("got  %q\nwant %q", gone.Content, want)
			}
		})
	}
}

func TestSet_AMarkerInsideAnotherCommentIsText(t *testing.T) {
	doc := "# see # squadai:mcp:start\nmodel = \"x\"\n# keep me\n\n" + begin + context7 + "\n" + end
	if gone := set(t, doc, nil, "context7"); gone.Content != "# see # squadai:mcp:start\nmodel = \"x\"\n# keep me\n" {
		t.Errorf("got %q", gone.Content)
	}
}

func TestSet_AC_8_AServerInTheBlockThatStartsNothingIsSquadAIs(t *testing.T) {
	const empty = "[mcp_servers.context7]\n"
	wrote := map[string]string{"context7": "", "squadai": squadai}
	for name, c := range map[string]struct {
		doc     string
		servers map[string]string
		want    string
	}{
		"it gets a command":        {begin + empty + "\n" + squadai + "\n" + end, map[string]string{"context7": context7, "squadai": squadai}, context7 + "\n\n" + squadai},
		"the user's setting stays": {begin + empty + "tool_timeout_sec = 9\n\n" + squadai + "\n" + end, map[string]string{"context7": context7, "squadai": squadai}, context7 + "\ntool_timeout_sec = 9\n\n" + squadai},
		"no project asks for it":   {begin + empty + "\n" + squadai + "\n" + end, map[string]string{"squadai": squadai}, squadai},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Set(c.doc, c.servers, wrote, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := decode(t, res.Content), decode(t, c.want); !reflect.DeepEqual(got, want) {
				t.Errorf("got:\n%s\nwant:\n%s", res.Content, c.want)
			}
			if len(res.Dropped)+len(res.Kept) > 0 {
				t.Errorf("dropped %v, kept %v", res.Dropped, res.Kept)
			}
		})
	}
}

func TestSet_RefusesAServerThatStopsCodex(t *testing.T) {
	for name, table := range map[string]string{
		"nothing to start":  "[mcp_servers.x]\nenv = { A = \"1\" }",
		"env on a remote":   "[mcp_servers.x]\nurl = \"https://a.b\"\nenv = { A = \"1\" }",
		"local and remote":  "[mcp_servers.x]\nurl = \"https://a.b\"\ncommand = \"c\"",
		"headers on a tool": "[mcp_servers.x]\ncommand = \"c\"\nhttp_headers = { A = \"1\" }",
	} {
		t.Run(name, func(t *testing.T) {
			if res, err := Set("model = \"x\"\n", map[string]string{"x": table}, nil, nil); err == nil || res.Content != "model = \"x\"\n" {
				t.Errorf("err = %v, content:\n%s", err, res.Content)
			}
		})
	}
}
