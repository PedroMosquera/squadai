package permissions

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// layers writes files below a new folder. It returns the home in it and the project p/sub in that,
// with p as the root of a Git repository.
func layers(t *testing.T, git bool, files map[string]string) (home, project string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	root := t.TempDir()
	in := func(name string) string {
		if strings.HasPrefix(name, "p/") {
			name = "home/" + name
		}
		return filepath.Join(root, filepath.FromSlash(name))
	}
	dirs := []string{"p/sub"}
	if git {
		dirs = append(dirs, "p/.git/objects", "p/.git/refs")
		files = maps.Clone(files)
		if files == nil {
			files = map[string]string{}
		}
		files["p/.git/HEAD"] = "ref: refs/heads/main\n"
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(in(dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		path := in(name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	home, project = in("home"), in("p/sub")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home, project
}

// The orders are those in which OpenCode 1.19.6 and 2.5.1 print the rules of these files.
func TestFiles_AC_12_AreThoseThatOpenCodeReads(t *testing.T) {
	files := map[string]string{}
	for name, id := range map[string]string{
		"opencode.json": "above", ".opencode/opencode.json": "dotabove", "home/opencode.json": "athome", "p/config.json": "none",
		"p/opencode.json": "upj", "p/opencode.jsonc": "upc", "p/sub/opencode.json": "subj", "p/sub/opencode.jsonc": "subc",
		"p/.opencode/opencode.json": "dotj", "p/.opencode/opencode.jsonc": "dotc",
		"p/sub/.opencode/opencode.json": "subdotj", "p/sub/.opencode/opencode.jsonc": "subdotc",
		"home/.config/opencode/config.json": "gconf", "home/.config/opencode/opencode.json": "gj", "home/.config/opencode/opencode.jsonc": "gc",
		"home/.opencode/opencode.json": "hj", "home/.opencode/opencode.jsonc": "hc",
	} {
		same := map[bool]string{true: "allow", false: "deny"}[id == "dotabove"]
		files[name] = fmt.Sprintf("{\n// own\n\"permission\": {\"bash\": {%q: \"deny\", \"same\": %q,}}}", id, same)
	}
	for _, tc := range []struct {
		v    openCodeVersion
		git  bool
		want string
		same string
	}{
		{1, true, "gconf gj gc upj upc subj subc subdotj subdotc dotj dotc hj hc", "deny"},
		{1, false, "gconf gj gc above athome upj upc subj subc subdotj subdotc dotj dotc hj hc dotabove", "allow"},
		{2, true, "gj gc above athome upj upc subj subc dotabove hj hc dotj dotc subdotj subdotc", "deny"},
		{2, false, "gj gc above athome upj upc subj subc dotabove hj hc dotj dotc subdotj subdotc", "deny"},
	} {
		home, project := layers(t, tc.git, files)
		var got []string
		same := ""
		for _, r := range tc.v.rulesOf(tc.v.files(home, project, nil)) {
			if r.glob == "same" {
				same = r.effect
				continue
			}
			got = append(got, r.glob)
		}
		if got := strings.Join(got, " "); got != tc.want || same != tc.same {
			t.Errorf("version %d, git %v\n got %s, %s\nwant %s, %s", tc.v, tc.git, got, same, tc.want, tc.same)
		}
	}
}

func TestFiles_AC_12_TakesTheConfigFolderOfTheSystem(t *testing.T) {
	home, project := layers(t, true, map[string]string{
		"xdg/opencode/opencode.json": `{"permission": "deny"}`, "home/.config/opencode/opencode.json": `{"permission": "ask"}`,
	})
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(filepath.Dir(home), "xdg"))
	for of, want := range map[string]string{home: "deny", t.TempDir(): "ask"} {
		t.Setenv("HOME", of)
		t.Setenv("USERPROFILE", of)
		for _, v := range []openCodeVersion{1, 2} {
			if got := v.rulesOf(v.files(home, project, nil)); len(got) != 1 || got[0].effect != want {
				t.Errorf("version %d reads %v, want %s: XDG_CONFIG_HOME belongs to the home of this user only", v, got, want)
			}
		}
	}
}

const (
	globalFile  = "home/.config/opencode/opencode.json"
	projectFile = "p/sub/opencode.json"
	shown       = "~/.config/opencode/opencode.json"

	fromElsewhere = " may deny (the file has {env:...} or {file:...} in its rules)"
	notAlone      = " may deny (the file is not valid JSON without the values of {env:...} and {file:...})"
	denyLast      = `{"permission": {"bash": {"*": "deny"}}}`
	denyThoseLast = `{"permission": {"bash": {"*z": "deny"}}}` // those of manyPatterns
)

func planOpenCode(t *testing.T, i *Installer, home, project string) domain.PlannedAction {
	t.Helper()
	actions, err := i.Plan(opencode.New(), home, project)
	if err != nil || len(actions) != 1 {
		t.Fatalf("Plan returned %v and %v, want one action", actions, err)
	}
	return actions[0]
}

func manyPatterns(n int) string {
	var rules []string
	for i := range n {
		rules = append(rules, fmt.Sprintf(`"*%s*z": "deny"`, strings.Repeat(string(rune('a'+i)), 3)))
	}
	return strings.Join(rules, ", ")
}

func manyCommands(n int) string {
	var rules []string
	for i := range n {
		rules = append(rules, fmt.Sprintf(`"npm run x%d*": "allow"`, i))
	}
	return strings.Join(rules, ", ")
}

func manySwitches(n int) string {
	var switches []string
	for i := range n {
		switches = append(switches, fmt.Sprintf(`"github_%05d_create_pull_request": false`, i))
	}
	return strings.Join(switches, ", ")
}

func TestPlan_AC_12_FollowsALinkToTheProject(t *testing.T) {
	for name, tc := range map[string]struct {
		above string
		asks  bool
	}{
		"above the folder it leads to": {"p/opencode.json", true},
		"above the link":               {"short/opencode.json", false},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, map[string]string{"short/x": "", tc.above: `{"permission": {"bash": "deny"}}`})
			link := filepath.Join(filepath.Dir(home), "short", "p")
			if err := os.Symlink(project, link); err != nil {
				t.Skip(err)
			}
			if a := planOpenCode(t, New(), home, link); a.NeedsYes() != tc.asks {
				t.Errorf("planned %s %q, want a question: %v", a.Action, a.Description, tc.asks)
			}
		})
	}
}

func TestPlan_AC_12_GoesOnAboveAFolderThatIsNoRepository(t *testing.T) {
	home, project := layers(t, false, map[string]string{"p/opencode.json": `{"permission": {"bash": "ask"}}`})
	if err := os.Mkdir(filepath.Join(project, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if a := planOpenCode(t, New(), home, project); !a.NeedsYes() {
		t.Errorf("planned %s %q, but OpenCode 1 reads the folder above an empty .git too", a.Action, a.Description)
	}
}

func TestPlan_C_1_AsksGitForTheRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		asks  bool
	}{
		"a repository":                 {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/objects/x": "", ".git/refs/x": ""}, false},
		"a worktree":                   {map[string]string{".git": "gitdir: ../main/.git\n", "../main/.git/HEAD": "ref: refs/heads/main\n", "../main/.git/objects/x": "", "../main/.git/refs/x": ""}, false},
		"a worktree of what has moved": {map[string]string{".git": "gitdir: ../main/.git/worktrees/sub\n"}, true},
		"a format that Git refuses":    {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/objects/x": "", ".git/refs/x": "", ".git/config": "[core]\n\trepositoryformatversion = 99\n"}, true},
		"a root further up":            {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/objects/x": "", ".git/refs/x": "", ".git/config": "[core]\n\trepositoryformatversion = 0\n\tworktree = ../../../..\n"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"opencode.json": `{"permission": {"bash": "deny"}}`}
			for path, content := range tc.files {
				files[filepath.Join("p/sub", path)] = content
			}
			home, project := layers(t, false, files)
			t.Setenv("GIT_DIR", filepath.Join(home, "none"))
			if a := planOpenCode(t, New(), home, project); strings.Contains(a.Description, "OpenCode 1") != tc.asks {
				t.Errorf("planned %s %q, want OpenCode 1 in it: %v", a.Action, a.Description, tc.asks)
			}
			t.Setenv("PATH", t.TempDir())
			if a := planOpenCode(t, New(), home, project); !strings.Contains(a.Description, "OpenCode 1") {
				t.Errorf("planned %s %q, but without Git OpenCode 1 reads all folders above", a.Action, a.Description)
			}
		})
	}
}

func TestPlan_AC_12_DoesNotDependOnTheMachineForAnotherHome(t *testing.T) {
	_, project := layers(t, true, map[string]string{"opencode.json": `{"permission": {"bash": "deny"}}`})
	for range 2 {
		if a := planOpenCode(t, New(), t.TempDir(), project); a.NeedsYes() {
			t.Errorf("planned %s %q because of a file outside the repository", a.Action, a.Description)
		}
		// Whether Git takes the folder for a repository depends on the machine too.
		if err := os.WriteFile(filepath.Join(project, "../.git/config"), []byte("[core]\n\trepositoryformatversion = 99\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlan_C_1_ALinkToTheGlobalFolderHidesNothing(t *testing.T) {
	for name, link := range map[string][2]string{
		"in the home":                {"home/.config/opencode", "home/.opencode"},
		"in the project":             {"home/.config/opencode", "home/p/.opencode"},
		"a file of the project":      {globalFile, "home/p/opencode.jsonc"},
		"the folder of another tool": {"home/.claude", "home/p/.opencode"},
		"through another link":       {"way/.config/opencode", "home/p/.opencode"},
	} {
		t.Run(name, func(t *testing.T) {
			home, _ := layers(t, true, map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, "home/.claude/opencode.json": denyLast, "home/p/x": ""})
			root := filepath.Dir(home)
			for _, link := range [][2]string{{"home", "way"}, link} {
				if err := os.Symlink(filepath.Join(root, link[0]), filepath.Join(root, link[1])); err != nil {
					t.Skip(err)
				}
			}
			a := planOpenCode(t, New(), home, filepath.Join(home, "p"))
			if !a.NeedsYes() || !strings.Contains(a.Description, "with them, OpenCode 2 asks") {
				t.Errorf("planned %s %q, but OpenCode 2 does not read a file of the global folder again", a.Action, a.Description)
			}
		})
	}
}

func TestRealPaths_C_1_AreThoseOfTheSystem(t *testing.T) {
	root := t.TempDir()
	const name = "caf\u00e9"
	for _, dir := range []string{name + "/opencode", "other"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, name, name+".json")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{
		"link": filepath.Join(root, name, "opencode"), "other/back": "../link/../opencode", "other/case": "../CAF\u00c9/OpenCode", "other/parts": "../cafe\u0301/opencode",
	} {
		if err := os.Symlink(to, filepath.Join(root, from)); err != nil {
			t.Skip(err)
		}
	}
	real := realPaths()
	want := real(filepath.Join(root, name, "opencode"))
	for _, path := range []string{"link", "other/back", "other/case", "other/parts", name + "/OPENCODE", "other/../link"} {
		path = root + "/" + path
		if _, err := os.Stat(path); err != nil {
			continue // the names differ on this disk
		}
		if got := real(path); got != want {
			t.Errorf("%s leads to %s, want %s", path, got, want)
		}
		if got := real(path + "/missing/file"); got != want+"/missing/file" {
			t.Errorf("a missing file in %s leads to %s", path, got)
		}
	}
	want = filepath.Join(real(filepath.Dir(file)), filepath.Base(file))
	for _, other := range []string{"CAF\u00c9.JSON", "cafe\u0301.json"} {
		path := filepath.Join(filepath.Dir(file), other)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if got := realPaths()(path); filepath.Base(got) != filepath.Base(want) {
			t.Errorf("%s leads to %s, want the name on the disk", path, got)
		}
	}
	twin := filepath.Join(root, "other", "twin.json")
	if err := os.Link(file, twin); err != nil {
		t.Skip(err)
	}
	if real(file) != want || filepath.Base(real(twin)) != "twin.json" {
		t.Errorf("two names of one file lead to %s and %s", real(file), real(twin))
	}
}

func TestPlan_C_1_ALinkToTheFileOfTheProjectGetsTheRulesToo(t *testing.T) {
	for name, own := range map[string]string{"the file is there": "{}", "there is no file yet": ""} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"p/sub/opencode.jsonc": `{"permission": {"bash": "deny"}}`, "p/sub/.opencode/x": ""}
			if own != "" {
				files[projectFile] = own
			}
			home, project := layers(t, true, files)
			if err := os.Symlink(filepath.Join("..", "opencode.json"), filepath.Join(project, ".opencode", "opencode.json")); err != nil {
				t.Skip(err)
			}
			if a := planOpenCode(t, New(), home, project); !a.NeedsYes() {
				t.Errorf("planned %s %q, but OpenCode reads SquadAI's rules after the deny too", a.Action, a.Description)
			}
		})
	}
}

func TestPlan_C_1_LinksInACircleAreNoFiles(t *testing.T) {
	home, project := layers(t, true, map[string]string{globalFile: `{"permission": {"bash": "deny"}}`})
	for from, to := range map[string]string{".opencode": "other", "other": ".opencode"} {
		if err := os.Symlink(to, filepath.Join(project, from)); err != nil {
			t.Skip(err)
		}
	}
	if a := planOpenCode(t, New(), home, project); !a.NeedsYes() {
		t.Errorf("planned %s %q, want a question about the global file", a.Action, a.Description)
	}
}

func TestPlan_AC_12_AsksWhenAFileCannotBeRead(t *testing.T) {
	home, project := layers(t, true, map[string]string{globalFile: `{"permission": {"bash": "deny"}}`})
	file := filepath.Join(filepath.Dir(home), globalFile)
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); err == nil {
		t.Skip("this user can read every file")
	}
	a := planOpenCode(t, New(), home, project)
	if !a.NeedsYes() || !strings.Contains(filepath.ToSlash(a.Description), shown+" may deny (the file cannot be read)") {
		t.Fatalf("planned %s %q, want a question", a.Action, a.Description)
	}
	if !strings.Contains(a.Waits.Instead, "SquadAI can compare when each file is valid JSON that it can read") {
		t.Errorf("says %q, not what the file needs", a.Waits.Instead)
	}
}

func TestPlan_AC_12_KeepsRulesOutThatWeakenAnotherFile(t *testing.T) {
	t.Setenv("AGENT_NAME", "build")
	t.Setenv("AGENT_NOTE", "\n\"steps\": 1 /*")
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"a word": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`, ` deny, such as bash "*" in ` + shown}},
		"the old file that OpenCode 1 still takes over": {map[string]string{"home/.config/opencode/config": "[permission]\nbash = \"deny\"\n"},
			[]string{`with them, OpenCode 1 may allow some of what ~/.config/opencode/config may deny (the file is not valid JSON)`}},
		"a config that OpenCode 1 ignores": {map[string]string{"home/.config/opencode/config": `{"permissions": [], "permission": "ask"}`, globalFile: `{"permission": {"bash": "deny"}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`, ` deny, such as bash "*" in ` + shown}},
		"an agent from a variable": {map[string]string{globalFile: `{"agent": {"{env:AGENT_NAME}": {"permissions": []}, "build": {}}, "permission": {"bash": "deny"}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`}},
		"an agent from a file": {map[string]string{globalFile: `{"agent": {"build": {"permissions": []}, "{file:./name}": {}}, "permission": {"bash": "deny"}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`}},
		"an agent that a value comments out": {map[string]string{globalFile: "{\"permission\": {\"bash\": \"deny\"}, // {env:AGENT_NOTE}\n\"agent\": {\"mine\": {\"permissions\": []}} /**/}"},
			[]string{`with them, OpenCode 1 and OpenCode 2 may allow some of what ` + shown + ` may deny`}},
		"an agent that is none": {map[string]string{globalFile: `{"agent": {"__proto__": {"permissions": []}}, "permission": {"bash": "deny"}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`}},
		"a project that OpenCode 1 may read again": {map[string]string{globalFile: `{"permission": {"bash": "ask"}}`, projectFile: `{"agents": {"build": {"permissions": []}}}`},
			[]string{`with them, OpenCode 1 allows some of what`, ` ask about, such as bash "*" in ` + shown}},
		"a project with a list that may go": {map[string]string{globalFile: `{"permission": {"bash": "ask"}}`, projectFile: `{"permissions": []}`},
			[]string{`with them, OpenCode 1 allows some of what`, ` ask about, such as bash "*" in ` + shown}},
		"agents of version 2 for no tool": {map[string]string{globalFile: `{"permission": {"bash": "deny"}, "agents": {"build": {"permissions": []}}}`},
			[]string{`with them, OpenCode 2 asks about some of what`}},
		"one command": {map[string]string{globalFile: `{"permission": {"bash": {"git push*": "deny"}}}`},
			[]string{`OpenCode 1 and OpenCode 2 ask about some of what`, ` deny, such as bash "git push*" in ` + shown}},
		"everything": {map[string]string{globalFile: `{"permission": "deny"}`},
			[]string{`OpenCode 1 and OpenCode 2 ask about some of what`, ` deny, such as * "*" in ` + shown}},
		"a switch": {map[string]string{globalFile: `{"tools": {"bash": false}}`},
			[]string{`OpenCode 1 allows and OpenCode 2 asks about some of what`, ` deny, such as bash "*" in ` + shown}},
		"a question": {map[string]string{globalFile: `{"permission": {"bash": "ask"}}`},
			[]string{`OpenCode 1 allows some of what`, ` ask about, such as bash "*" in ` + shown}},
		"a folder above": {map[string]string{"p/opencode.json": `{"permission": {"bash": "deny"}}`},
			[]string{` deny, such as bash "*" in ~/p/opencode.json`}},
		"beside a project file": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"model": "mine"}`},
			[]string{` deny, such as bash "*" in ` + shown}},
		"the later of two files": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, "p/opencode.json": `{"permission": {"bash": "deny"}}`},
			[]string{` deny, such as bash "*" in ~/p/opencode.json`}},
		"a file that does not decide": {map[string]string{globalFile: `{"permission": {"bash": {"dd*": "ask", "*": "deny"}}}`, "p/opencode.json": `{"permission": {"bash": {"dd*": "ask"}}}`},
			[]string{` deny, such as bash "*" in ` + shown}},
		"too many patterns": {map[string]string{globalFile: `{"permission": {"bash": {` + manyPatterns(16) + `}}}`, "p/sub/.opencode/opencode.json": denyThoseLast},
			[]string{`OpenCode 1 and OpenCode 2 may allow some of what your files deny, which have too many patterns`}},
		"patterns that can all be tried": {map[string]string{globalFile: `{"permission": {"bash": {` + manyPatterns(2) + `}}}`},
			[]string{` deny, such as bash "*aaa*z" in ` + shown}},
		"the list of version 2": {map[string]string{globalFile: `{"permissions": [{"action": "shell", "resource": "git push*", "effect": "deny"}]}`},
			[]string{`OpenCode 2 asks about some of what`, ` deny, such as shell "git push*" in ` + shown}},
		"a list without an answer": {map[string]string{globalFile: `{"permission": {"bash": "deny"}, "permissions": [{"action": "shell", "resource": "*"}]}`},
			[]string{`OpenCode 2 asks about some of what`, ` deny, such as bash "*" in ` + shown}},
		"the list after the rules": {map[string]string{globalFile: `{"permissions": [{"action": "shell", "resource": "*", "effect": "deny"}], "permission": {"bash": "allow"}}`},
			[]string{`OpenCode 2 asks about some of what`, ` deny, such as shell "*" in ` + shown}},
		"a variable": {map[string]string{globalFile: `{"permission": {"bash": "{env:BASH_RULE}"}}`},
			[]string{`OpenCode 1 and OpenCode 2 may allow some of what`, shown + fromElsewhere}},
		"the text of a file":                         {map[string]string{globalFile: `{"permission": {"bash": "{file:~/rule}"}}`}, []string{shown + fromElsewhere}},
		"a variable without quotes":                  {map[string]string{globalFile: `{"permission": {env:RULES}}`}, []string{shown + notAlone}},
		"a pattern from a variable":                  {map[string]string{globalFile: `{"permission": {"bash": {"{env:TOOL} *": "deny"}}}`}, []string{shown + fromElsewhere}},
		"a variable in the list":                     {map[string]string{globalFile: `{"permissions": [{"action": "shell", "resource": "*", "effect": "{env:RULE}"}]}`}, []string{shown + fromElsewhere}},
		"a switch from a variable":                   {map[string]string{globalFile: `{"tools": {"{env:TOOL}": false}}`}, []string{shown + fromElsewhere}},
		"a variable in a switch":                     {map[string]string{globalFile: `{"tools": {"bash": {env:HAS_BASH}}}`}, []string{shown + notAlone}},
		"a variable without quotes beside the rules": {map[string]string{globalFile: `{"mcp": {"jira": {"enabled": {env:JIRA}}}, "permission": {"bash": "deny"}}`}, []string{shown + notAlone}},
		"a text that can end its comment":            {map[string]string{globalFile: `{/* {file:./notes} */ "permission": {"bash": "deny"}}`}, []string{shown + notAlone}},
		"a variable in the project":                  {map[string]string{projectFile: `{"permission": {"bash": "{env:BASH_RULE}"}}`}, []string{`p/sub/opencode.json` + fromElsewhere}},
		"a variable behind a real deny":              {map[string]string{globalFile: `{"permission": {"*": "{env:RULE}", "read": "deny"}}`, projectFile: `{"permission": {"bash": "deny"}}`}, []string{shown + fromElsewhere}},
		"a variable in the name of the rules":        {map[string]string{globalFile: `{"{env:PREFIX}permission": {"bash": "deny"}}`}, []string{shown + fromElsewhere}},
		"a comment with half a variable":             {map[string]string{globalFile: "\uFEFF // from {file:name\n{\"permission\": {\"bash\": \"deny\"}\n}"}, []string{` deny, such as bash "*" in ` + shown}},
		"a variable beside the rules": {map[string]string{globalFile: `{"mcp": {"jira": {"url": "{env:JIRA}"}}, // {env:JIRA}` + "\n" + `"permission": {"bash": "deny"}}`},
			[]string{` deny, such as bash "*" in ` + shown}},
		"no JSON": {map[string]string{globalFile: `{"permission": {"bash": "deny"`}, []string{shown + ` may deny (the file is not valid JSON)`}},
		"no JSON, but only for OpenCode": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, "p/sub/.opencode/opencode.json": "{\"permission\": {\"bash\": \"deny\"}}\n/* mine"},
			[]string{`p/sub/.opencode/opencode.json may deny (the file is not valid JSON)`}},
		"a huge file": {map[string]string{globalFile: `{"permission": {"bash": "allow"}}` + strings.Repeat(" ", 1<<20)}, []string{shown + ` may deny (the file is larger than 1 MB)`}},
		"a comment that ends as on old Macs": {map[string]string{globalFile: "{// mine\r\"permission\": {\"bash\": \"deny\"},\n\"model\": \"x\"}"},
			[]string{` deny, such as bash "*" in ` + shown}},
		"a misspelt answer later": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"permission": {"bash": "Ask"}}`},
			[]string{`OpenCode 2 asks about some of what`, ` deny, such as bash "*" in ` + shown}},
		"a misspelt answer in the same file": {map[string]string{globalFile: `{"permission": {"bash": {"sudo *": "deny", "*": "alow"}}}`},
			[]string{` deny, such as bash "sudo *" in ` + shown}},
		"a misspelt answer in the list": {map[string]string{globalFile: `{"permission": {"bash": {"sudo *": "deny"}}, "permissions": [{"action": "shell", "resource": "*", "effect": "alow"}]}`},
			[]string{` deny, such as bash "sudo *" in ` + shown}},
		"the same rule in the project": {map[string]string{globalFile: `{"permission": {"bash": {"dd if=/dev/x": "deny"}}}`, projectFile: `{"permission": {"bash": {"dd if=/dev/x": "deny"}}}`},
			[]string{`OpenCode 1 asks about some of what`, ` deny, such as bash "dd if=/dev/x" in ` + shown}},
		"a rule of the project with an earlier place": {map[string]string{globalFile: `{"permission": {"bash": {"dd if=/dev/x": "allow"}}}`, projectFile: `{"permission": {"bash": {"dd if=/dev/x": "deny"}}}`},
			[]string{`OpenCode 1 asks about some of what`, ` deny, such as bash "dd if=/dev/x" in ~/p/sub/opencode.json`}},
		"a rest that is not optional": {map[string]string{globalFile: `{"permission": {"bash": {"git rebase *": "deny"}}}`, projectFile: `{"permission": {"bash": {"git rebase **": "deny"}}}`},
			[]string{`OpenCode 1 and OpenCode 2 ask about some of what`, ` deny, such as bash "git rebase *" in ` + shown}},
		"a name with an optional rest": {map[string]string{globalFile: `{"permission": {"bash *": "deny"}}`},
			[]string{` deny, such as bash * "*" in ` + shown}},
		"a backslash in version 1": {map[string]string{"home/.config/opencode/config.json": `{"permission": {"bash": {"rm -rf \\\\*": "deny"}}}`},
			[]string{`OpenCode 1 asks about some of what`, ` in ~/.config/opencode/config.json`}},
		"in version 2 only": {map[string]string{"opencode.json": `{"permission": {"bash": {"git push*": "deny"}}}`},
			[]string{`OpenCode 2 asks about some of what`, ` deny, such as bash "git push*" in `, `opencode.json`}},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, tc.files)
			a := planOpenCode(t, New(), home, project)
			if !a.Stays() || a.Action != domain.ActionSkip || len(a.Unmet) == 0 {
				t.Errorf("planned %s %q, want SquadAI's rules kept out", a.Action, a.Description)
			}
			for _, want := range tc.want {
				if !strings.Contains(filepath.ToSlash(a.Description), want) {
					t.Errorf("the plan says %q, want %q in it", a.Description, want)
				}
			}
		})
	}
}

func TestPlan_AC_12_AsksAboutEachKindOfAnswerThatGetsWeaker(t *testing.T) {
	const commands, inFile = `OpenCode 1 and OpenCode 2 ask about some of what your files deny, such as bash "rm*" in `, "~/.config/opencode/opencode.json"
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"reading denied, too": {map[string]string{globalFile: `{"permission": {"bash": {"rm*": "deny"}, "read": "deny"}}`},
			[]string{commands + inFile, `OpenCode 1 allows some of what your files deny, such as read "*" in ` + inFile}},
		"reading asked about": {map[string]string{globalFile: `{"permission": {"bash": {"rm*": "deny"}, "read": "ask"}}`},
			[]string{commands + inFile, `OpenCode 1 allows some of what your files ask about, such as read "*" in ` + inFile}},
		"beside too many patterns": {map[string]string{globalFile: `{"permission": {"bash": {"rm*": "deny", ` + manyPatterns(16) + `}}}`, "p/sub/.opencode/opencode.json": denyThoseLast},
			[]string{`OpenCode 1 asks about some of what your files deny, such as bash "rm*" in ` + inFile, `OpenCode 1 and OpenCode 2 may allow some of what your files deny, which have too many patterns to be sure`}},
		"beside a file that is not clear": {map[string]string{"home/.config/opencode/config.json": `{"permission"`, globalFile: `{"permission": {"bash": {"rm*": "deny"}}}`},
			[]string{`OpenCode 1 may allow some of what ~/.config/opencode/config.json may deny (the file is not valid JSON)`, `OpenCode 2 asks about some of what your files deny, such as bash "rm*" in ` + inFile}},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, tc.files)
			i := New()
			a := planOpenCode(t, i, home, project)
			if !a.NeedsYes() {
				t.Fatalf("planned %s %q, want a question", a.Action, a.Description)
			}
			if err := i.Apply(a.AfterYes()); err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if _, rule, _ := strings.Cut(want, " some of what "); !strings.Contains(filepath.ToSlash(a.Waits.Question.UserValue), rule) {
					t.Errorf("the question is about %q, want %q in it", a.Waits.Question.UserValue, rule)
				}
				for where, said := range map[string]string{"the plan": a.Description, "the question": a.Waits.Question.IncomingValue, "verify": weakenWarning(t, i, home, project)} {
					if !strings.Contains(filepath.ToSlash(said), want) {
						t.Errorf("%s says %q, want %q in it", where, said, want)
					}
				}
			}
		})
	}
}

func TestWeakened_AC_12_SaysTheLeastStrictAnswerForARule(t *testing.T) {
	for _, order := range [][]string{{"ask", "allow"}, {"allow", "ask"}} {
		var w weakened
		for _, effect := range order {
			w = w.with(loss{rule: "a rule"}, answer{1, effect})
		}
		if got := w.with(loss{rule: "a rule"}, answer{2, "ask"}).String(); got != "OpenCode 1 allows and OpenCode 2 asks about some of what a rule" {
			t.Errorf("%v: says %q", order, got)
		}
	}
}

func TestPlan_AC_12_ReadsOnlyRegularFiles(t *testing.T) {
	home, project := layers(t, true, map[string]string{"p/sub/.opencode/x": ""})
	path := filepath.Join(project, ".opencode", "opencode.jsonc")
	for name, create := range map[string]func() error{
		"a file without an end": func() error { return os.Symlink("/dev/zero", path) },
		"a pipe":                func() error { return exec.Command("mkfifo", path).Run() },
	} {
		if err := create(); err != nil {
			t.Skip(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Skip(err)
		}
		planned := make(chan domain.PlannedAction, 1)
		go func() { planned <- planOpenCode(t, New(), home, project) }()
		select {
		case a := <-planned:
			if !strings.Contains(a.Description, "opencode.jsonc may deny (the file is not a regular file)") {
				t.Errorf("%s: planned %s %q", name, a.Action, a.Description)
			}
		case <-time.After(2 * time.Second):
			panic(name + ": the plan does not end") // a failed test would go on reading without an end
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	if a := planOpenCode(t, New(), home, project); a.NeedsYes() {
		t.Errorf("a folder: planned %s %q", a.Action, a.Description)
	}
}

func TestPlan_AC_12_ASwitchFromAVariableIsAsClearAsItsValue(t *testing.T) {
	for value, clear := range map[string]bool{"true": true, "false": true, "yes": false, "": false} {
		home, project := layers(t, true, map[string]string{globalFile: `{"mcp": {"jira": {"enabled": {env:HAS_JIRA}}}, "permission": {"edit": "deny"}}`})
		t.Setenv("HAS_JIRA", value)
		if a := planOpenCode(t, New(), home, project); a.NeedsYes() == clear {
			t.Errorf("with %q it planned %s %q", value, a.Action, a.Description)
		}
	}
}

func TestPlan_AC_12_AValueCanChangeTheFileAroundIt(t *testing.T) {
	const inText, inLine, inBlock, asName = `{"username": "{env:SOME_NAME}"}`, "{// {env:SOME_NAME} \"permission\": {\"bash\": \"deny\"}\n}",
		`{/* "username": "{env:SOME_NAME}", */ "username": "me"}`, `{"permission": {"*": "allow", "bash": {{env:SOME_NAME}: "deny"}}}`
	for name, tc := range map[string]struct {
		content, value string
		clear          bool
	}{
		"a word":                       {inText, "dev", true},
		"a switch":                     {`{"autoupdate": {env:SOME_NAME}}`, "false", true},
		"no switch":                    {`{"autoupdate": {env:SOME_NAME}}`, "dev", false},
		"far more than the file":       {`{"username": "` + strings.Repeat("{env:SOME_NAME}", 300) + `"}`, strings.Repeat("a", 4096), false},
		"a pattern":                    {inText, "**/*.go", true},
		"rules":                        {inText, `dev", "permission": {"bash": "deny"}, "model": "a/b`, false},
		"a word in a comment":          {inLine, "dev", true},
		"a line end in a comment":      {inLine, "\n", false},
		"an old line end in a comment": {inLine, "\r", false},
		"two lines in a comment":       {inLine, "a\nb", true},
		"a credential":                 {inText, `{"type": "SECRET"}`, true},
		"a credential in lines":        {inText, "{\n  \"type\": \"SECRET\"\n}", true},
		"quotes":                       {inText, `Jo "J" S`, true},
		"a folder on Windows":          {inText, `C:\Users\`, true},
		"a word in a block":            {inBlock, "dev", true},
		"nothing in a block":           {inBlock, "", true},
		"the end of a block":           {inBlock, "*/", false},
		"rules behind a block":         {inBlock, `*/ "permission": {"bash": "deny"}, /*`, false},
		"a name in quotes":             {asName, `"SECRET"`, false},
		"a part of a name":             {`{"permission": {"bash": {"rm -rf /{env:SOME_NAME}": "deny"}}}`, `SECRET\"1`, false},
	} {
		for _, file := range []string{globalFile, projectFile, "p/sub/opencode.jsonc"} {
			if file == projectFile && tc.content != inText {
				continue // not plain JSON
			}
			home, project := layers(t, true, map[string]string{file: tc.content})
			t.Setenv("SOME_NAME", tc.value)
			a := planOpenCode(t, New(), home, project)
			if a.NeedsYes() == tc.clear {
				t.Errorf("%s in %s: planned %s %q", name, file, a.Action, a.Description)
			}
			if told := fmt.Sprintf("%+v %+v", a, a.Waits); strings.Contains(told, "SECRET") {
				t.Errorf("%s: the plan tells the value: %s", name, told)
			}
		}
	}
}

func TestPlan_AC_12_TheProjectsFileCountsAtAnySize(t *testing.T) {
	const global = `{"permission": {"bash": {"rm *": "deny", "git push*": "deny"}}}`
	for name, content := range map[string]string{
		"a long text":                 `{"command": {"big": {"template": "` + strings.Repeat("x", 1100000) + `"}}}`,
		"a long text and a variable":  `{"username": "{env:SOME_NAME}", "command": {"big": {"template": "` + strings.Repeat("x", 1100000) + `"}}}`,
		"small, but long with indent": `{"username": ` + strings.Repeat(`{"a":`, 800) + "1" + strings.Repeat("}", 800) + "}",
	} {
		t.Setenv("SOME_NAME", "a value longer than its reference")
		home, project := layers(t, true, map[string]string{globalFile: global, projectFile: content})
		a := planOpenCode(t, New(), home, project)
		if !a.NeedsYes() || !strings.Contains(a.Description, `bash "rm *"`) {
			t.Errorf("%s: planned %s %.300q, want a question about the global denies", name, a.Action, a.Description)
		}
		home, project = layers(t, true, map[string]string{projectFile: content})
		if a := planOpenCode(t, New(), home, project); a.NeedsYes() {
			t.Errorf("%s, nothing global: planned %s %.300q", name, a.Action, a.Description)
		}
	}
}

func TestPlan_AC_12_SmallFilesTakeLittleWork(t *testing.T) {
	many := func(format string) string {
		var all []string
		for i := range 15000 {
			all = append(all, fmt.Sprintf(format, i))
		}
		return strings.Join(all, ", ")
	}
	for name, content := range map[string]string{
		"nested":     `{"permission": ` + strings.Repeat(`{"a":`, 2000) + "1" + strings.Repeat("}", 2000) + "}",
		"sections":   `{"permission": {` + many(`"s%d": {"*": "deny"}`) + `}}`,
		"switches":   `{"tools": {` + many(`"s%d": false`) + `}}`,
		"variables":  `{"username": "` + strings.Repeat("{env:SOME_NAME}", 15000) + `"}`,
		"references": strings.Repeat(" ", 1<<18) + `{"username": "` + strings.Repeat("{file:a}", 80000) + `"}`,
		"a name":     `{"permission": {"b` + strings.Repeat("*", 100000) + `h": {` + many(`"p%d": "deny"`) + `}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{globalFile: `{"permission": {"bash": {"rm*": "deny"}}}`}
			for _, file := range []string{"p/sub/.opencode/opencode.json", "p/sub/.opencode/opencode.jsonc", "p/sub/opencode.jsonc"} {
				files[file] = content
			}
			home, project := layers(t, true, files)
			t.Setenv("SOME_NAME", strings.Repeat(`"`, 4096))
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			if a := planOpenCode(t, New(), home, project); !a.NeedsYes() {
				t.Errorf("planned %s %q, want a question about the global file", a.Action, a.Description)
			}
			runtime.ReadMemStats(&after)
			t.Logf("%d MB, %v", (after.TotalAlloc-before.TotalAlloc)>>20, time.Since(start))
			if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 1000 || time.Since(start) > 20*time.Second {
				t.Errorf("took %d MB and %v", used, time.Since(start))
			}
		})
	}
}

func TestAfterSettingsOnly_C_1_WaitsOnlyWhenRulesOfSquadAIDecide(t *testing.T) {
	const ours = `"dd if=*": "ask", "git rebase*": "ask"`
	many := manyPatterns(16)
	for name, tc := range map[string]struct {
		global, now, next string
		waits             bool
	}{
		"a question goes":                         {`{"permission": {"bash": "ask"}}`, `{"permission": {"bash": {"*": "ask", ` + ours + `}}}`, `{"permission": {"bash": {` + ours + `}}}`, true},
		"nothing is left":                         {`{"permission": {"bash": "ask"}}`, `{"permission": {"bash": {"*": "ask", ` + ours + `}}}`, `{"permission": {}}`, false},
		"a rule of the user's":                    {`{"permission": {"bash": "deny"}}`, `{"permission": {"bash": {"npm *": "allow", "*": "ask", ` + ours + `}}}`, `{"permission": {"bash": {"npm *": "allow", ` + ours + `}}}`, false},
		"the tool is switched off":                {`{"permission": {"bash": "ask"}}`, `{"permission": {"bash": {"*": "ask", ` + ours + `}}}`, `{"tools": {"bash": false}, "permission": {"bash": {` + ours + `}}}`, true},
		"a new rule for all tools":                {`{"permission": {"read": "ask", "*": "deny"}}`, `{"permission": {"read": {".env*": "deny"}}}`, `{"permission": {"*": {"git push *": "ask"}, "read": {".env*": "deny"}}}`, true},
		"no rule changes, and there are too many": {`{"permission": {"bash": {` + many + `}}}`, `{"autoupdate": true, "permission": {"bash": {` + ours + `, "*z": "deny"}}}`, `{"autoupdate": false, "permission": {"bash": {` + ours + `, "*z": "deny"}}}`, false},
		"too many, and a variable":                {`{"permission": {"bash": "{env:BASH_RULE}"}}`, `{"permission": {"bash": {` + many + `, "dd if=*": "ask", "*z": "deny"}}}`, `{"permission": {"bash": {` + many + `, ` + ours + `, "*z": "deny"}}}`, true},
	} {
		home, project := layers(t, true, map[string]string{globalFile: tc.global, projectFile: tc.now})
		settings := domain.PlannedAction{Agent: domain.AgentOpenCode, TargetPath: filepath.Join(project, "opencode.json")}
		if a, err := New().AfterSettingsOnly(settings, home, project, []byte(tc.next)); err != nil || a.NeedsYes() != tc.waits {
			t.Errorf("%s: planned %s %q and %v, want waits = %v", name, a.Action, a.Description, err, tc.waits)
		}
	}
}

func TestAfterSettingsOnly_C_1_AFileThatIsNotClearHidesNoOther(t *testing.T) {
	home, project := layers(t, true, map[string]string{
		"home/.config/opencode/config.json": `{"permission"`,
		globalFile:                          `{"permission": {"bash": {"git *": "deny"}}}`,
		projectFile:                         `{"autoupdate": true}`,
	})
	settings := domain.PlannedAction{Agent: domain.AgentOpenCode, TargetPath: filepath.Join(project, "opencode.json")}
	a, err := New().AfterSettingsOnly(settings, home, project, []byte(`{"permission": {"bash": {"git rebase*": "ask"}}}`))
	if err != nil || !strings.Contains(a.Description, "OpenCode 2 asks about some of what your files deny") {
		t.Errorf("planned %s %q and %v, want a question about OpenCode 2", a.Action, a.Description, err)
	}
}

func TestPlan_AC_12_NamesTheRulesOfSquadAIThatAreThere(t *testing.T) {
	home, project := layers(t, true, map[string]string{
		globalFile:  `{"permission": {"bash": "{env:BASH_RULE}"}}`,
		projectFile: `{"permission": {"read": {"secrets/**": "deny", ".env*": "deny"}, "bash": {"rm -rf /*": "ask", "npm *": "ask", "sudo rm*": "ask", "git rebase*": "ask", "dd if=*": "ask"}}}`,
	})
	const want = `delete them from "permission" in the project's opencode.json: "dd if=*", "git rebase*", "rm -rf /*", "sudo rm*" in "bash", and the whole section "read".`
	t.Setenv("BASH_RULE", "allow") // where OpenCode runs it can be another
	if a := planOpenCode(t, New(), home, project); !a.NeedsYes() || !strings.Contains(a.Waits.Instead, "SquadAI can compare when each file is valid JSON") || !strings.Contains(a.Waits.Instead, want) {
		t.Errorf("planned %+v, want %q", a.Waits, want)
	}
	results, err := New().Verify(opencode.New(), home, project)
	if err != nil || !slices.ContainsFunc(results, func(r domain.VerifyResult) bool { return strings.Contains(r.Message, want) }) {
		t.Errorf("verify says %v and %v, want %q", results, err, want)
	}
}

func TestVerify_AC_12_NamesEachRuleThatGoesOnce(t *testing.T) {
	p := olderProject(t, `{"tools": {"bash": false}, "permission": {"read": {"./.env*": "deny", ".env*": "deny"}, "bash": {"*": "deny", "dd if=*": "ask"}}}`, [][]string{{"read", oldEnv}, {"bash", "dd if=*"}})
	home := t.TempDir()
	global := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(global), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`{"permission": {"bash": "{env:BASH_RULE}"}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if said := weakenWarning(t, New(), home, p.dir); !strings.HasSuffix(said, `opencode.json: "dd if=*" in "bash", and the whole section "read".`) {
		t.Errorf("verify says %q", said)
	}
}

func TestPlan_AC_12_WritesRulesThatWeakenNothing(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no other file":                      nil,
		"another tool":                       {globalFile: `{"permission": {"webfetch": "deny", "edit": {"*.lock": "deny"}}}`},
		"a rule of the same strength":        {globalFile: `{"permission": {"bash": {"git push --force*": "ask"}}}`},
		"allowed":                            {globalFile: `{"permission": {"bash": "allow", "read": "allow"}}`},
		"denied again later":                 {globalFile: `{"permission": {"bash": "deny"}}`, "p/sub/.opencode/opencode.json": denyLast},
		"denied again later, a few patterns": {globalFile: `{"permission": {"bash": {` + manyPatterns(3) + `}}}`, "p/sub/.opencode/opencode.json": denyThoseLast},
		"denied in the project too":          {globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"permission": {"bash": "deny"}}`},
		"a few denied in the project too":    {globalFile: `{"permission": {"bash": {"rm *": "deny", "sudo *": "deny"}}}`, projectFile: `{"permission": {"bash": {"rm *": "deny", "sudo *": "deny"}}}`},
		"a question as a list":               {globalFile: `{"permission": {"bash": {"*": "ask"}}}`},
		"a question for reading, as a list":  {globalFile: `{"permission": {"read": {"*": "ask"}}}`},
		"a list before looser rules":         {globalFile: `{"permission": {"bash": "deny"}, "permissions": [{"action": "shell", "resource": "*", "effect": "allow"}]}`},
		"a list for no tool":                 {globalFile: `{"permissions": [{"action": "bash", "resource": "*", "effect": "deny"}, {"action": "shell", "effect": "deny"}, 1]}`},
		"weaker only where OpenCode 1 stops": {globalFile: `{"permission": {"bash": "ask"}, "permissions": []}`},
		"OpenCode 1 stops at an agent":       {globalFile: `{"permission": {"bash": "ask"}, "agents": {"build": {"permissions": []}}}`},
		"OpenCode 1 stops at an old agent":   {globalFile: `{"permission": {"bash": "ask"}, "agent": {"mine": {"permissions": [{"action": "shell", "resource": "*", "effect": "deny"}]}}}`},
		"OpenCode 1 stops at a mode":         {globalFile: `{"permission": {"bash": "ask"}, "mode": {"mine": {"permissions": null}}}`},
		"a config in JSON, which is no TOML": {"home/.config/opencode/config": `{"permission": {"bash": "deny"}}`},
		"an empty config":                    {"home/.config/opencode/config": "\n"},
		"a folder called config":             {"home/.config/opencode/config/notes.md": "bash = \"deny\""},
		"many allowed commands":              {globalFile: `{"permission": {"bash": {` + manyCommands(400) + `}}}`},
		"a long list and another deny":       {globalFile: longList("npm publish*")},
		"many switches for other tools":      {globalFile: `{"tools": {` + manySwitches(5000) + `}}`},
		"variables outside of the rules":     {globalFile: `{"model": "{env:MODEL}", "mcp": {"jira": {"url": "https://{env:JIRA}/{file:./path}"}}, "permission": {"edit": "deny"}}`},
		"a file named by a variable":         {globalFile: `{"agent": {"review": {"prompt": "{file:{env:HOME}/key}"}}, "permission": {"edit": "deny"}}`},
		"code in a text":                     {globalFile: `{"command": {"x": {"template": "use {env: {NODE_ENV: \"production\"}} and {file: \"a\"}"}}, "permission": {"edit": "deny"}}`},
		"rules that a reference takes away":  {globalFile: "{\"model\": \"a/b\", // from {file:name\n\"permission\": {\"bash\": \"deny\"},\n\"username\": \"me\"}"},
		"code in a comment":                  {globalFile: "{// {env:A or {env:B}\n\"command\": {\"x\": {\"template\": \"return {env: {\\\"A\\\": 1}} as JSON\"}}}"},
		"an escaped reference in a rule":     {globalFile: `{"permission": {"read": {"\u007benv:X}": "deny", "\u007bfile:y}": "deny"}}}`},
		"a file named like a placeholder":    {globalFile: `{"permission": {"read": {"**/VARIABLES.md": "deny", "*/VARIABLE": "deny"}}}`},
		"many words between stars":           {globalFile: `{"permission": {"bash": {"*curl*": "ask", "*wget*": "ask", "*ssh*": "ask", "*nc *": "ask", "*sudo*": "ask", "*docker*": "ask", "*kubectl*": "ask", "*helm*": "ask", "*aws*": "ask", "*gcloud*": "ask", "*npm publish*": "ask", "*terraform*": "ask", "*psql*": "ask", "*mysql*": "ask"}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, files)
			if a := planOpenCode(t, New(), home, project); a.Stays() || a.Action == domain.ActionSkip {
				t.Errorf("planned %s %q, want SquadAI's rules in the file", a.Action, a.Description)
			}
		})
	}
}

func TestVerify_AC_12_NamesRulesInTheProjectThatWeakenAnotherFile(t *testing.T) {
	rules := `{"permission": {"bash": {"git rebase*": "ask"}}}`
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a global deny":            {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: rules}, ` deny, such as bash "*" in ` + shown},
		"no other file":            {map[string]string{projectFile: rules}, ""},
		"another tool":             {map[string]string{globalFile: `{"permission": {"edit": "deny"}}`, projectFile: rules}, ""},
		"the section of version 2": {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"permission": {"shell": {"git rebase*": "ask"}}}`}, `OpenCode 2 asks about some of what your files deny, such as bash "*" in ` + shown},
		"a deny above the rules":   {map[string]string{globalFile: `{"permission": {"bash": {"git *": "deny"}}}`, projectFile: `{"permission": {"bash": {"git *": "deny", "git rebase*": "ask"}}}`}, ` deny, such as bash "git *" in ` + shown},
		"denies instead of them":   {map[string]string{globalFile: `{"permission": {"bash": {"git *": "deny"}}}`, projectFile: `{"permission": {"bash": {"git *": "deny"}}}`}, ""},
		"a rule of the user's":     {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"permission": {"bash": {"ls*": "allow"}}}`}, ""},
		"the project's own deny":   {map[string]string{projectFile: `{"permission": {"bash": {"*": "deny", "git rebase*": "ask"}}}`}, ""},
		"both":                     {map[string]string{globalFile: `{"permission": {"read": "deny"}}`, projectFile: `{"permission": {"bash": {"*": "deny", "git rebase*": "ask"}, "read": {".env*": "deny"}}}`}, ` deny, such as read "*" in ` + shown},
		"the list of version 2":    {map[string]string{globalFile: `{"permissions": [{"action": "shell", "resource": "*", "effect": "deny"}]}`, projectFile: rules}, ` deny, such as shell "*" in ` + shown},
		"a variable":               {map[string]string{globalFile: `{"permission": {"bash": "{env:BASH_RULE}"}}`, projectFile: rules}, shown + fromElsewhere},
		"a variable, no rule":      {map[string]string{globalFile: `{"permission": {"bash": "{env:BASH_RULE}"}}`, projectFile: `{"permission": {"bash": {"ls*": "allow"}}}`}, ""},
		"not certain":              {map[string]string{globalFile: `{"permission": {"bash": {` + manyPatterns(16) + `}}}`, "p/sub/.opencode/opencode.json": denyThoseLast, projectFile: rules}, ""},
		"the project denies, too":  {map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: `{"permission": {"bash": "deny"}}`}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, tc.files)
			results, err := New().Verify(opencode.New(), home, project)
			if err != nil {
				t.Fatal(err)
			}
			said := ""
			for _, r := range results {
				if r.Check == "permissions-weaken-another-file" {
					if said = filepath.ToSlash(r.Message); !r.Passed || r.Severity != domain.SeverityWarning {
						t.Errorf("got %+v, want a warning", r)
					}
				}
			}
			if (tc.want == "") != (said == "") || !strings.Contains(said, tc.want) {
				t.Errorf("verify says %q, want %q", said, tc.want)
			}
		})
	}
}

func TestAfter_AC_12_ChecksTheFileThatTheSettingsLeave(t *testing.T) {
	deny := `{"permission": {"bash": "deny"}}`
	home, project := layers(t, true, map[string]string{globalFile: deny, projectFile: deny})
	i := New()
	if err := i.Apply(planOpenCode(t, i, home, project)); err != nil {
		t.Fatal(err)
	}
	a := planOpenCode(t, i, home, project)
	if a.Action != domain.ActionSkip || a.Stays() {
		t.Fatalf("precondition: planned %s %q, want nothing to do", a.Action, a.Description)
	}
	got, err := i.After(a, []byte(`{}`))
	if err != nil || !got.NeedsYes() {
		t.Errorf("planned %s %q and %v once the project's deny is gone, want the rules kept out", got.Action, got.Description, err)
	}
}

func TestAfter_AC_12_ChecksAnUpdateToo(t *testing.T) {
	deny := `{"permission": {"bash": "deny"}}`
	home, project := layers(t, true, map[string]string{globalFile: deny, projectFile: deny})
	i := New()
	a := planOpenCode(t, i, home, project)
	if a.Action != domain.ActionUpdate {
		t.Fatalf("precondition: planned %s %q, want an update", a.Action, a.Description)
	}
	got, err := i.After(a, []byte(`{"autoupdate": false}`))
	if err != nil || !got.NeedsYes() {
		t.Errorf("planned %s %q and %v once the project's deny is gone, want the rules kept out", got.Action, got.Description, err)
	}
}

func TestAfter_AC_12_SeesADenyThatTheSettingsAdd(t *testing.T) {
	deny := `{"permission": {"bash": "deny"}}`
	home, project := layers(t, true, map[string]string{globalFile: deny})
	i := New()
	a := planOpenCode(t, i, home, project)
	if !a.NeedsYes() {
		t.Fatalf("precondition: planned %s %q, want the rules kept out", a.Action, a.Description)
	}
	got, err := i.After(a, []byte(deny))
	if err != nil || got.Stays() || got.Action != domain.ActionCreate || got.Waits != nil || len(got.Unmet) > 0 {
		t.Errorf("planned %+v and %v, want SquadAI's other rules in the file", got, err)
	}
}

func TestAfter_AC_12_ChecksBesideARuleThatTheSettingsAdd(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a new file":  {globalFile: `{"permission": {"bash": {"git *": "deny"}}}`},
		"a file here": {globalFile: `{"permission": {"bash": {"git *": "deny"}}}`, projectFile: `{"model": "x"}`},
	} {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, files)
			i := New()
			for _, settings := range []string{`{"permission": {"bash": {"ls *": "allow"}}}`, `{"permission": {"shell": {"ls *": "allow"}}}`, `{"permission": {"edit": "ask"}}`} {
				got, err := i.After(planOpenCode(t, i, home, project), []byte(settings))
				if err != nil || !got.NeedsYes() {
					t.Errorf("%s: planned %s %q and %v, want the rules kept out", settings, got.Action, got.Description, err)
				}
			}
		})
	}
}

func TestPlan_AC_12_HoldsWhatAYesWrites(t *testing.T) {
	home, project := layers(t, true, map[string]string{globalFile: `{"permission": {"bash": "deny"}}`})
	i := New()
	a := planOpenCode(t, i, home, project)
	a.ProjectDir = project
	got := a.AfterYes()
	if got.Action != domain.ActionCreate || got.Stays() || len(got.Unmet) > 0 || got.ProjectDir != project {
		t.Fatalf("after a yes: %+v, want the file created", got)
	}
	if err := i.Apply(got); err != nil {
		t.Fatal(err)
	}
	if a := planOpenCode(t, New(), home, project); a.Action != domain.ActionSkip || a.Stays() {
		t.Errorf("planned %s %q after a yes, want nothing more to do", a.Action, a.Description)
	}
}

func TestPlan_AC_12_ALinkIsNoQuestion(t *testing.T) {
	a := domain.PlannedAction{Mode: domain.ModeLeftAlone, Waits: &domain.Waiting{}}
	if a.NeedsYes() {
		t.Error("a file that SquadAI must not touch still waits for a yes")
	}
}

// longList is a global file with an allowed command for everything that people do every day.
func longList(denied string) string {
	var rules []string
	for _, tool := range []string{"git", "npm", "npm run", "pnpm", "yarn", "go", "cargo", "docker", "docker compose", "kubectl", "gh pr", "make", "python -m", "terraform", "rg", "sed -n"} {
		for _, command := range []string{"status", "diff", "log", "test", "build", "lint", "check", "list", "show", "format", "run dev", "get", "describe"} {
			rules = append(rules, fmt.Sprintf(`"%s %s*": "allow"`, tool, command))
		}
	}
	return `{"permission": {"bash": {"*": "ask", ` + strings.Join(rules, ", ") + `, "` + denied + `": "deny"}}}`
}

var stricterGlobalFiles = map[string]string{
	"a long list":           longList("rm *"),
	"a long list, a word":   longList("*--force*"),
	"a word":                `{"permission": {"bash": "deny"}}`,
	"a star":                `{"permission": {"bash": {"*": "deny"}}}`,
	"everything":            `{"permission": "deny"}`,
	"a switch":              `{"tools": {"bash": false}}`,
	"a question":            `{"permission": {"bash": "ask"}}`,
	"questions to read":     `{"permission": {"read": "ask"}}`,
	"wider than ours":       `{"permission": {"bash": {"rm *": "deny", "sudo *": "deny", "git push*": "deny"}}}`,
	"narrower than ours":    `{"permission": {"bash": {"git rebase -i*": "deny", "git push --force origin main*": "deny"}}}`,
	"one with a rest":       `{"permission": {"bash": {"git rebase -i *": "deny"}}}`,
	"an optional rest":      `{"permission": {"bash": {"git rebase *": "deny", "git push -f *": "deny"}}}`,
	"a word anywhere":       `{"permission": {"bash": {"*": "allow", "*secret*": "deny"}}}`,
	"many words":            `{"permission": {"bash": {"*curl*| sh*": "deny", "*sudo*": "deny", "*rm -rf*": "deny", "*--force*": "deny", "*mkfs*": "deny", "*/etc/*": "deny", "*.env*": "deny", "*secret*": "deny", "*shutdown*": "deny"}}}`,
	"an everyday list":      `{"permission": {"bash": {"*": "ask", "*sudo*": "deny", "*rm -rf*": "deny", "*--force*": "deny", "*reset --hard*": "deny", "*curl*": "deny", "*wget*": "deny", "*eval*": "deny", "*chmod 777*": "deny", "*mkfs*": "deny", "*dd *": "deny", "*shutdown*": "deny", "*reboot*": "deny", "*passwd*": "deny", "*ssh*": "deny", "* > /dev*": "deny", "*kill*": "deny", "*iptables*": "deny"}}}`,
	"a single command":      `{"permission": {"bash": {"rm -rf /": "deny"}}}`,
	"a name with an accent": `{"permission": {"bash": {"sudo rm café": "deny"}}}`,
	"across ours":           `{"permission": {"bash": {"*rm*": "deny", "git * --force*": "deny"}}}`,
	"allowed but for two":   `{"permission": {"bash": {"*": "allow", "rm *": "deny", "git rebase -i*": "deny"}}}`,
	"an allow list":         `{"permission": {"bash": {"*": "deny", "ls *": "allow", "git push --force-with-lease*": "allow"}}}`,
	"the list":              `{"permissions": [{"action": "shell", "resource": "*", "effect": "deny"}]}`,
	"some in the list":      `{"permissions": [{"action": "shell", "resource": "git rebase -i*", "effect": "deny"}]}`,
	"a question or a deny":  `{"permission": {"bash": "ask", "shell": "deny"}}`,
	"two answers":           `{"permission": {"bash": {"dd if=/dev/x": "ask"}, "shell": {"dd if=/dev/x": "deny"}}}`,
	"a question, a deny":    `{"permission": {"bash": "ask", "shell": {"rm *": "deny"}}}`,
	"another name":          `{"permission": {"shell": {"git push*": "deny"}, "bash": "deny"}}`,
}

func TestPlan_AC_12_AsksForEachKindOfStricterFile(t *testing.T) {
	for name, global := range stricterGlobalFiles {
		t.Run(name, func(t *testing.T) {
			home, project := layers(t, true, map[string]string{globalFile: global})
			i, was := New(), answersNow(home, project, nil)
			a := planOpenCode(t, i, home, project)
			if !a.NeedsYes() {
				t.Fatalf("planned %s %q, want the rules kept out", a.Action, a.Description)
			}
			if err := i.Apply(a.AfterYes()); err != nil {
				t.Fatal(err)
			}
			if answersNow(home, project, nil).looserThan(was) == "" {
				t.Errorf("asks without a reason: %s", a.Description)
			}
			if said := weakenWarning(t, i, home, project); said == "" {
				t.Error("verify says nothing after the yes")
			}
		})
	}
}

// someRules returns an OpenCode file with rules that overlap SquadAI's in all kinds of ways.
func someRules(rng *rand.Rand) string {
	one := func(from ...string) string { return from[rng.Intn(len(from))] }
	glob := func() string {
		return one("*", "git *", "rm *", "sudo *", "npm *", "*rm*", "*--force*", "git push --force origin*", "git rebase -i*", "dd if=/dev/x", ".env")
	}
	effect := func() string { return one("deny", "deny", "deny", "ask", "allow") }
	doc, order := map[string]any{}, &fileutil.KeyOrder{}
	for range 1 + rng.Intn(3) {
		section := one("bash", "bash", "bash", "shell", "bas*", "*", "read")
		if rng.Intn(3) == 0 {
			doc[section] = effect()
		} else {
			rules, places := map[string]any{}, &fileutil.KeyOrder{}
			for range 1 + rng.Intn(3) {
				g := glob()
				if rules[g] == nil {
					places.Insert(len(places.Keys()), g)
				}
				rules[g] = effect()
			}
			doc[section], *order.Child(section) = rules, *places
		}
		if !slices.Contains(order.Keys(), section) {
			order.Insert(len(order.Keys()), section)
		}
	}
	text, err := order.Marshal(doc)
	if err != nil {
		panic(err)
	}
	out := `{"permission": ` + string(text)
	if rng.Intn(6) == 0 {
		out += fmt.Sprintf(`, "permissions": [{"action": "shell", "resource": %q, "effect": %q}]`, glob(), effect())
	}
	return out + "}"
}

// withSomeOfOurs writes the project's file at path as if SquadAI had set it up without other files,
// and somebody had taken some of its rules out. It returns the content.
func withSomeOfOurs(t *testing.T, rng *rand.Rand, path, own string) string {
	t.Helper()
	if own == "" {
		own = "{}"
	}
	doc, err := fileutil.DecodeJSONObject([]byte(own))
	if err != nil {
		t.Fatal(err)
	}
	i := New()
	i.projectDir = filepath.Dir(path)
	c := comparison{Installer: i, target: path}
	file, _, err := c.withOurs(openCodeFile{doc: doc, order: fileutil.ReadKeyOrder([]byte(own))})
	if err != nil {
		t.Fatal(err)
	}
	for tool, rules := range overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any) {
		for _, pattern := range slices.Sorted(maps.Keys(rules.(map[string]any))) {
			if patterns, isMap := file.at("permission").doc[tool].(map[string]any); isMap && rng.Intn(4) == 0 {
				delete(patterns, pattern)
			}
		}
	}
	out, err := file.order.Marshal(file.doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0644); err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPlan_AC_12_NothingGetsWeakerForAnyRules(t *testing.T) {
	rng, asked, wrote := rand.New(rand.NewSource(1)), 0, 0
	for range 250 {
		files := map[string]string{globalFile: someRules(rng)}
		for _, name := range []string{projectFile, "home/.opencode/opencode.json", "p/opencode.json"} {
			if rng.Intn(3) == 0 {
				files[name] = someRules(rng)
			}
		}
		home, project := layers(t, true, files)
		i, path := New(), filepath.Join(project, "opencode.json")
		if rng.Intn(3) == 0 {
			files[projectFile] = withSomeOfOurs(t, rng, path, files[projectFile])
		}
		was, a := answersNow(home, project, nil), planOpenCode(t, i, home, project)
		waits := a.NeedsYes()
		if waits {
			asked++
			a = a.AfterYes()
		}
		if a.Action == domain.ActionSkip {
			continue
		}
		wrote++
		if err := i.Apply(a); err != nil {
			t.Fatal(err)
		}
		if looser := answersNow(home, project, nil).looserThan(was); (looser != "") != waits {
			t.Fatalf("%v\nasked: %v, and with the rules it is less strict in: %q", files, waits, looser)
		}
	}
	if asked < 60 || wrote-asked < 60 {
		t.Errorf("asked %d times and wrote %d, so this proves little", asked, wrote)
	}
}

func TestVerify_AC_12_WarnsWhenSquadAIsRulesWeakenAnyRules(t *testing.T) {
	rng, warned := rand.New(rand.NewSource(2)), 0
	for range 200 {
		files := map[string]string{}
		if rng.Intn(2) == 0 {
			files[projectFile] = someRules(rng)
		}
		home, project := layers(t, true, files)
		i := New()
		if err := i.Apply(planOpenCode(t, i, home, project)); err != nil {
			t.Fatal(err)
		}
		files[globalFile] = someRules(rng)
		global := filepath.Join(home, ".config", "opencode", "opencode.json")
		if err := os.MkdirAll(filepath.Dir(global), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(global, []byte(files[globalFile]), 0644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(project, "opencode.json")
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if glob := []string{"git *", "rm *", "*--force*", "*"}[rng.Intn(4)]; rng.Intn(2) == 0 && !strings.Contains(string(data), `"`+glob+`":`) {
			files["on top"] = fmt.Sprintf(`"bash": {%q: "deny",`, glob)
			if err := os.WriteFile(target, []byte(strings.Replace(string(data), `"bash": {`, files["on top"], 1)), 0644); err != nil {
				t.Fatal(err)
			}
		}
		file := readLayer(t, target)
		without := file.less(New().oursIn(file))
		looser := answersNow(home, project, &file).looserThan(answersNow(home, project, &without), answersNow(home, project, &openCodeFile{}))
		said := weakenWarning(t, i, home, project)
		if said != "" {
			warned++
		}
		if (said != "") != (looser != "") {
			t.Fatalf("%v\nwith SquadAI's rules it is less strict in: %q, and verify says %q", files, looser, said)
		}
	}
	if warned < 60 {
		t.Errorf("warned %d times, so this proves little", warned)
	}
}

func TestVerify_AC_12_StillWarnsWhenADenyInTheProjectDoesNotHelp(t *testing.T) {
	home, project := layers(t, true, map[string]string{
		globalFile:  `{"permission": {"bash": {"git rebase -i*": "deny"}}}`,
		projectFile: `{"permission": {"bash": {"git rebase*": "ask", "git rebase -i*": "deny"}}}`,
	})
	if said := weakenWarning(t, New(), home, project); !strings.Contains(said, "OpenCode 1 asks") || !strings.Contains(said, shown) {
		t.Errorf("verify says %q, but OpenCode 1 keeps the place that the global file gives the deny", said)
	}
}

func TestVerify_AC_12_WarnsAboutAFileThatItCannotWrite(t *testing.T) {
	for name, content := range map[string]string{
		"comment":        "{\n// own\n\"permission\": {\"bash\": {\"git rebase*\": \"ask\"}}}",
		"trailing comma": `{"permission": {"bash": {"git rebase*": "ask"}},}`,
	} {
		home, project := layers(t, true, map[string]string{globalFile: `{"permission": {"bash": "deny"}}`, projectFile: content})
		if said := weakenWarning(t, New(), home, project); !strings.Contains(said, "of what your files deny") {
			t.Errorf("%s: verify says %q", name, said)
		}
	}
}

func weakenWarning(t *testing.T, i *Installer, home, project string) (said string) {
	t.Helper()
	results, err := i.Verify(opencode.New(), home, project)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Check == "permissions-weaken-another-file" {
			said += r.Message
		}
	}
	return filepath.ToSlash(said)
}

// answers are the rules of each version for a home and a project.
type answers map[openCodeVersion][]rule

func answersNow(home, project string, own *openCodeFile) answers {
	now := answers{}
	for _, v := range []openCodeVersion{1, 2} {
		files := v.files(home, project, own)
		if v == 1 && slices.ContainsFunc(files, func(f openCodeFile) bool {
			return f.doc["permissions"] != nil && f.path != filepath.Join(project, "opencode.json")
		}) {
			continue // it does not start with such a file
		}
		now[v] = (&comparison{Installer: &Installer{homeDir: home}}).answering(v, files)
	}
	return now
}

// looserThan says what is less strict in now than in each of was.
func (now answers) looserThan(was ...answers) (all string) {
	for v := range was[0] {
		var changes []change
		for _, w := range was {
			changes = append(changes, change{before: w[v], after: now[v]})
		}
		left := maxWork
		if found, proven := loosened(v, &left, changes...); found != nil || !proven {
			all += fmt.Sprintf("OpenCode %d: %+v ", v, found)
		}
	}
	return all
}

func readLayer(t *testing.T, path string) openCodeFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return openCodeFile{doc: map[string]any{}, order: &fileutil.KeyOrder{}}
	}
	if err != nil {
		t.Fatal(err)
	}
	return parseLayer(t, string(data))
}

func parseLayer(t *testing.T, content string) openCodeFile {
	t.Helper()
	doc, err := fileutil.DecodeJSONObject([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return openCodeFile{doc: doc, order: fileutil.ReadKeyOrder([]byte(content))}
}
