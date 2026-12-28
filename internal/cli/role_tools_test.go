package cli

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// frontLines returns the lines of the front matter of the file at path.
func frontLines(t *testing.T, path string) []string {
	t.Helper()
	front, _, closed := strings.Cut(strings.TrimPrefix(readFile(t, path), "---\n"), "\n---\n")
	if !closed {
		t.Fatalf("%s has no closed front matter:\n%.300s", path, readFile(t, path))
	}
	return strings.Split(front, "\n")
}

func rolesOf(t *testing.T, folder string) []string {
	t.Helper()
	roles, err := filepath.Glob(filepath.Join(folder, "agents", "*.md"))
	if err != nil || len(roles) < 4 {
		t.Fatalf("precondition: %s has roles, got %v, %v", folder, roles, err)
	}
	return roles
}

// OpenCode applies the last rule that matches, and those of a role come last.
func TestOpenCodeRoles_NeverSwitchAToolOn(t *testing.T) {
	setups := map[string]func(t *testing.T){
		"0.9.0-sdd":  func(t *testing.T) { t.Chdir(projectFrom(t, "0.9.0-sdd")) },
		"0.10.0-tdd": func(t *testing.T) { t.Chdir(projectFrom(t, "0.10.0-tdd")) },
	}
	for _, method := range []string{"tdd", "sdd", "conventional"} {
		setups[method] = func(t *testing.T) {
			t.Chdir(t.TempDir())
			initAndApply(t, "--methodology="+method, "--agents=opencode,claude-code,cursor", "--mcp=none")
		}
	}
	for name, setUp := range setups {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			setUp(t)
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out)
			}
			limited := 0
			for _, role := range rolesOf(t, ".opencode") {
				lines := frontLines(t, role)
				if slices.ContainsFunc(lines, func(line string) bool { return strings.HasSuffix(line, ": true") }) {
					t.Errorf("%s switches a tool on: %q", role, lines)
				}
				at, off := slices.Index(lines, "tools:"), slices.Index(lines, "  edit: false")
				if at >= 0 && (at+1 == len(lines) || !strings.HasPrefix(lines[at+1], "  ")) {
					t.Errorf("%s has an empty list of tools: %q", role, lines)
				}
				if off >= 0 {
					limited++
					if at < 0 || off < at {
						t.Errorf("%s switches editing off outside its tools: %q", role, lines)
					}
				}
			}
			if limited == 0 {
				t.Error("no role is kept from editing files any more")
			}
			reader := "reviewer.md"
			if strings.Contains(name, "sdd") {
				reader = "verifier.md"
			}
			if claude := frontLines(t, filepath.Join(".claude", "agents", reader)); !slices.Contains(claude, "tools: Read, Grep, Glob, Bash") {
				t.Errorf("the tools of Claude Code's %s changed: %q", reader, claude)
			}
			passesVerify(t)
		})
	}
}

func TestApply_KeepsAToolThatTheUserSwitchedInARoleOfAnOlderVersion(t *testing.T) {
	for name, change := range map[string][2]string{
		"lets it edit":     {"  edit: false\n", "  edit: true\n"},
		"no limit on edit": {"  edit: false\n", ""},
		"another tool":     {"  bash: true\n", "  bash: true\n  webfetch: true\n"},
		"no commands":      {"  bash: true\n", "  bash: false\n"},
		"one line less":    {"  bash: true\n", ""},
		"on beside off":    {"  edit: false\n", "  edit: false\n  edit: true\n"},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			role := filepath.Join(project, ".opencode", "agents", "reviewer.md")
			before := readFile(t, role)
			if !strings.Contains(before, change[0]) {
				t.Fatalf("precondition: the role has %q", change[0])
			}
			own := map[string]string{".opencode/agents/reviewer.md": strings.Replace(before, change[0], change[1], 1)}
			writeUserFile(t, role, own[".opencode/agents/reviewer.md"])

			namesOnce(t, project, applyOutput(t), own)
			holds(t, project, own)
			onlyCIFails(t, own)
		})
	}
}

// Closing the front matter for OpenCode would make version 1 read its permission, which
// counts over a deny of the user for all roles.
func TestDeclaredRole_IsWrittenAsInEarlierVersions(t *testing.T) {
	open := "---\ndescription: Finds things\nmode: subagent\npermission:\n  bash: allow---\n\nSearch.\n"
	want := map[string]string{
		".claude/agents/helper.md":   "---\nname: helper\ndescription: Finds things\ncolor: blue\nmodel: inherit\nmaxTurns: 5\nmemory: project\n---\n\nSearch.\n",
		".cursor/agents/helper.md":   open,
		".opencode/agents/helper.md": open,
		".pi/agents/helper.md":       open,
	}
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	editProject(t, project, func(cfg map[string]any) {
		maps.Copy(object(cfg, "agents", "helper"), map[string]any{
			"description": "Finds things", "mode": "subagent", "prompt": "Search.",
			"tools": []any{"Read", "Grep"}, "max_turns": 5, "permission": map[string]any{"bash": "allow"},
		})
	})
	applyOutput(t)
	holds(t, project, want)
	passesVerify(t)
}
