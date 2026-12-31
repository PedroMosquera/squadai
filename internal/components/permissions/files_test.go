package permissions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/fileutil"
)

func openCodeFileOf(t *testing.T, content string) openCodeFile {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatal(err)
	}
	return openCodeFile{doc: doc, order: fileutil.ReadKeyOrder([]byte(content))}
}

// The rules are what OpenCode 1.19.6 and 2.5.1 print, without their own.
func TestRulesOf_AC_12_ReadsTheFilesAsOpenCodeDoes(t *testing.T) {
	for name, tc := range map[string]struct{ global, project, first, second string }{
		"word then rules":          {`{"permission": {"bash": "deny"}}`, `{"permission": {"bash": {"rm*": "ask"}}}`, "bash rm* ask", "shell * deny; shell rm* ask"},
		"rules then word":          {`{"permission": {"bash": {"rm*": "deny"}}}`, `{"permission": {"bash": "ask"}}`, "bash * ask", "shell rm* deny; shell * ask"},
		"rules and rules":          {`{"permission": {"bash": {"git push*": "deny", "b*": "deny"}}}`, `{"permission": {"bash": {"a*": "ask", "git push*": "ask"}}}`, "bash git push* ask; bash b* deny; bash a* ask", "shell git push* deny; shell b* deny; shell a* ask; shell git push* ask"},
		"order of sections":        {`{"permission": {"webfetch": "deny", "bash": {"x*": "deny"}}}`, `{"permission": {"bash": {"y*": "ask"}, "webfetch": "ask"}}`, "webfetch * ask; bash x* deny; bash y* ask", "webfetch * deny; shell x* deny; shell y* ask; webfetch * ask"},
		"word for all":             {`{"permission": "deny"}`, `{"permission": {"bash": {"y*": "ask"}}}`, "* * deny; bash y* ask", "* * deny; shell y* ask"},
		"star":                     {`{"permission": {"*": "deny"}}`, `{"permission": {"bash": {"y*": "ask"}}}`, "* * deny; bash y* ask", "* * deny; shell y* ask"},
		"switch off":               {`{"tools": {"bash": false}}`, `{"permission": {"bash": {"y*": "ask"}}}`, "bash y* ask", "shell * deny; shell y* ask"},
		"switch and rule":          {`{"permission": {"bash": {"x*": "deny"}}}`, `{"tools": {"bash": true}}`, "bash x* deny", "shell x* deny; shell * allow"},
		"switch write":             {`{"tools": {"write": false}}`, `{"permission": {"edit": {"y*": "ask"}}}`, "edit y* ask", "edit * deny; edit y* ask"},
		"switch write word":        {`{}`, `{"tools": {"write": false, "patch": true, "webfetch": false}}`, "edit * allow; webfetch * deny", "edit * deny; edit * allow; webfetch * deny"},
		"switch star":              {`{}`, `{"tools": {"*": false, "bash": true}, "permission": {"read": {"x*": "deny"}}}`, "* * deny; bash * allow; read x* deny", "* * deny; shell * allow; read x* deny"},
		"rule words":               {`{"permission": {"edit": {"a*": "deny"}, "write": "deny", "task": "deny"}}`, `{"permission": {"shell": {"q*": "ask"}, "bash": "ask"}}`, "edit a* deny; write * deny; task * deny; shell q* ask; bash * ask", "edit a* deny; edit * deny; subagent * deny; shell q* ask; shell * ask"},
		"two switches":             {`{"tools": {"bash": false}}`, `{"tools": {"bash": true}}`, "bash * allow", "shell * deny; shell * allow"},
		"word above rules":         {`{"permission": {"bash": {"x*": "deny"}}}`, `{"permission": "ask"}`, "bash x* deny; * * ask", "shell x* deny; * * ask"},
		"rules above word":         {`{"permission": "ask"}`, `{"permission": "deny"}`, "* * deny", "* * ask; * * deny"},
		"misspelt answers":         {`{"permission": {"bash": {"x*": "deny", "*": "alow"}}}`, `{"permission": {"bash": {"y*": "", "z*": "ask"}}}`, "bash x* deny; bash z* ask", "shell x* deny; shell z* ask"},
		"same file: switch, rules": {`{}`, `{"tools": {"bash": false}, "permission": {"bash": {"z*": "ask"}}}`, "bash z* ask", "shell * deny; shell z* ask"},
		"__proto__ is no rule":     {`{"permission": {"bash": {"__proto__": "deny", "b": "ask"}, "__proto__": {"b": "deny"}}}`, `{}`, "bash b ask", "shell b ask"},
		"whole numbers come first": {`{"permission": {"bash": {"b": "ask", "7": "deny"}}}`, `{"permission": {"bash": {"4294967296": "ask", "001": "ask", "4294967295": "ask", "-1": "ask", "4294967294": "ask", "0": "allow"}}}`,
			"bash 0 allow; bash 7 deny; bash 4294967294 ask; bash b ask; bash 4294967296 ask; bash 001 ask; bash 4294967295 ask; bash -1 ask",
			"shell 7 deny; shell b ask; shell 0 allow; shell 4294967294 ask; shell 4294967296 ask; shell 001 ask; shell 4294967295 ask; shell -1 ask"},
	} {
		t.Run(name, func(t *testing.T) {
			files := []openCodeFile{openCodeFileOf(t, tc.global), openCodeFileOf(t, tc.project)}
			for v, want := range map[openCodeVersion]string{1: tc.first, 2: tc.second} {
				var got []string
				for _, r := range v.rulesOf(files) {
					got = append(got, strings.Join([]string{v.section(r.section), slashes(r.glob), r.effect}, " "))
				}
				if got := strings.Join(got, "; "); got != want {
					t.Errorf("version %d\n got %s\nwant %s", v, got, want)
				}
			}
		})
	}
}

func TestInHome_C_1_PutsTheHomeFolderWhereOpenCodeDoes(t *testing.T) {
	const home = "/home/me"
	for glob, want := range map[string]struct{ first, second string }{
		"~":         {"/home/me", "/home/me"},
		"~/":        {"/home/me/", "/home/me"},
		"~/a/*":     {"/home/me/a/*", "/home/me/a/*"},
		"~/a/":      {"/home/me/a/", "/home/me/a/"},
		"~//a":      {"/home/me//a", "/home/me/a"},
		"~/../a":    {"/home/me/../a", "/home/a"},
		"$HOME":     {"/home/me", "/home/me"},
		"$HOME/a":   {"/home/me/a", "/home/me/a"},
		"$HOME\\a":  {"/home/me\\a", "/home/me/a"},
		"$HOMEa":    {"/home/mea", "$HOMEa"},
		"~a":        {"~a", "~a"},
		"~\\a":      {"~\\a", "~\\a"},
		" ~/a":      {" ~/a", " ~/a"},
		"rm -rf ~*": {"rm -rf ~*", "rm -rf ~*"},
	} {
		for _, section := range []string{"read", "edit", "write", "external_directory"} {
			for v, want := range map[openCodeVersion]string{1: want.first, 2: want.second} {
				if got := v.inHome(home, rule{section, glob, "deny"}); got != want {
					t.Errorf("version %d compares %s %q as %q, want %q", v, section, glob, got, want)
				}
			}
		}
		for _, section := range []string{"bash", "shell", "*", "re*", "glob"} {
			for v, want := range map[openCodeVersion]string{1: want.first, 2: glob} {
				if got := v.inHome(home, rule{section, glob, "deny"}); got != want {
					t.Errorf("version %d compares %s %q as %q, want %q", v, section, glob, got, want)
				}
			}
		}
	}
}

func TestRuleBehind_C_1_NamesTheRuleThatMatchesAsItIsWritten(t *testing.T) {
	c := comparison{Installer: &Installer{homeDir: "/home/me"}, target: "/p/opencode.json"}
	file := openCodeFileOf(t, `{"permission": {"read": {"?/a/*": "deny", "~/a/*": "deny"}}}`)
	file.path = "/home/me/opencode.json"
	for request, want := range map[string]string{"/home/me/a/x": "~/a/*", "~/a/x": "?/a/*"} {
		for _, v := range []openCodeVersion{1, 2} {
			if by, path := c.ruleBehind(v, []openCodeFile{file}, looser{tool: "read", request: request, was: "deny"}); by.glob != want || path != file.path {
				t.Errorf("version %d names %q in %s for %s, want %q", v, by.glob, path, request, want)
			}
		}
	}
}
