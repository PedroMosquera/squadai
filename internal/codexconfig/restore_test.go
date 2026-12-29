package codexconfig

import (
	"path/filepath"
	"testing"
)

func TestAskedThen_AC_11_ALaterRecordHasToFitTheConfigOfThatTime(t *testing.T) {
	const (
		one  = "[mcp_servers.one]\ncommand = \"npx\"\nargs = [\"one\"]\n"
		more = one + "startup_timeout_sec = 9\n"
	)
	inBlock := func(text string) string { return "# squadai:mcp:start\n" + text + "# squadai:mcp:end\n" }
	for name, tc := range map[string]struct {
		was          string
		asked, wrote map[string]string
		want         bool
	}{
		"the same":                          {inBlock(one), map[string]string{"one": one}, map[string]string{"one": one}, true},
		"another project has one more":      {inBlock(one), map[string]string{"one": one}, map[string]string{"one": one, "two": "[mcp_servers.two]\ncommand = \"x\"\n"}, true},
		"the user added a setting":          {inBlock(more), map[string]string{"one": one}, map[string]string{"one": one}, true},
		"the user has a server too":         {inBlock(one) + "[mcp_servers.mine]\ncommand = \"x\"\n", map[string]string{"one": one}, map[string]string{"one": one}, true},
		"the user filled a key in":          {inBlock(one + "[mcp_servers.one.env]\nKEY = \"secret\"\n"), map[string]string{"one": one}, map[string]string{"one": one + "[mcp_servers.one.env]\nKEY = \"\"\n"}, true},
		"a setting is newer":                {inBlock(one), map[string]string{"one": more}, map[string]string{"one": more}, false},
		"a server is gone from the record":  {inBlock(one), map[string]string{}, map[string]string{}, false},
		"the project asks for one more now": {inBlock(one), map[string]string{"one": one, "two": one}, map[string]string{"one": one}, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := (record{Wrote: tc.wrote}).fits(tc.asked, tc.was); got != tc.want {
				t.Errorf("fits = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClashing_AC_10_OnlyAServerOfSquadAIs(t *testing.T) {
	const server = "[mcp_servers.srv]\ncommand = \"npx\"\n"
	for name, tc := range map[string]struct {
		text string
		want bool
	}{
		"SquadAI's":        {"# squadai:mcp:start\n" + server + "# squadai:mcp:end\n", true},
		"the user's":       {server, false},
		"nobody can parse": {"oops = = 1\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			path, dir := home(t, ""), project(t)
			writeFile(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.srv]\nurl = \"https://example.com\"\n")
			if got := Clashing(tc.text, path, dir); got != tc.want {
				t.Errorf("Clashing = %v, want %v", got, tc.want)
			}
		})
	}
}
