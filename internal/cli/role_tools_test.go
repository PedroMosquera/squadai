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
				if at := slices.Index(lines, "tools:"); at >= 0 && (at+1 == len(lines) || !strings.HasPrefix(lines[at+1], "  ")) {
					t.Errorf("%s has an empty list of tools: %q", role, lines)
				}
				if slices.Contains(lines, "  edit: false") {
					limited++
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

// customRole declares a role that may only read and search.
func customRole(cfg map[string]any) {
	maps.Copy(object(cfg, "agents", "helper"), map[string]any{
		"description": "Finds things", "mode": "subagent", "prompt": "Search.", "tools": []any{"Read", "Grep", "WebFetch", "Agent"},
	})
}

func TestCustomRole_MayUseOnlyTheToolsThatTheSetupLists(t *testing.T) {
	const head = "description: Finds things\nmode: subagent\n"
	older := map[string]string{ // what versions up to 0.11.0 wrote
		".claude/agents/helper.md":   "---\nname: helper\ndescription: Finds things\ncolor: blue\nmodel: inherit\nmemory: project\n---\n\nSearch.\n",
		".cursor/agents/helper.md":   "---\n" + strings.TrimSuffix(head, "\n") + "---\n\nSearch.\n",
		".opencode/agents/helper.md": "---\n" + strings.TrimSuffix(head, "\n") + "---\n\nSearch.\n",
		".pi/agents/helper.md":       "---\n" + strings.TrimSuffix(head, "\n") + "---\n\nSearch.\n",
	}
	want := map[string]string{
		".claude/agents/helper.md":   "---\nname: helper\ndescription: Finds things\ntools: Read, Grep, WebFetch, Agent\ncolor: blue\nmodel: inherit\nmemory: project\n---\n\nSearch.\n",
		".cursor/agents/helper.md":   "---\n" + head + "---\n\nSearch.\n",
		".opencode/agents/helper.md": "---\n" + head + "permission:\n  bash: deny\n  edit: deny\n  glob: deny\n  list: deny\n  lsp: deny\n  question: deny\n  skill: deny\n  todowrite: deny\n  websearch: deny\n---\n\nSearch.\n",
		".pi/agents/helper.md":       "---\n" + head + "---\n\nSearch.\n",
	}
	for _, upgrade := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "upgrade"}[upgrade], func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			editProject(t, project, customRole)
			if upgrade {
				for file, text := range older {
					writeUserFile(t, filepath.Join(project, filepath.FromSlash(file)), text)
				}
			}
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out)
			}
			holds(t, project, want)
			passesVerify(t)
		})
	}
}

func TestCustomRole_ADeclaredPermissionStandsAgainstTheListOfTools(t *testing.T) {
	project := projectFrom(t, "0.10.0-tdd")
	newMachineWithEveryTool(t)
	t.Chdir(project)
	editProject(t, project, func(cfg map[string]any) {
		customRole(cfg)
		helper := object(cfg, "agents", "helper")
		helper["tools"] = []any{"Read", "Write"}
		helper["permission"] = map[string]any{"bash": "ask"}
	})
	applyOutput(t)
	lines := frontLines(t, filepath.Join(project, ".opencode", "agents", "helper.md"))
	if !slices.Contains(lines, "  bash: ask") || slices.Contains(lines, "  bash: deny") {
		t.Errorf("the declared permission is gone: %q", lines)
	}
	if slices.Contains(lines, "  edit: deny") {
		t.Errorf("a role that may write cannot, because OpenCode has one permission for both: %q", lines)
	}
}
