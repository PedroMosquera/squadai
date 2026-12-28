package app

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/components/agents"
)

// everyTool names all seven tools, whether they are installed or not.
const everyTool = "--agents=claude-code,opencode,cursor,pi,codex,vscode-copilot,windsurf"

// setUp writes a project for every tool and returns its folder.
func setUp(t *testing.T, methodology string) string {
	t.Helper()
	home, project, bin := t.TempDir(), t.TempDir(), t.TempDir()
	for _, tool := range []string{"claude", "opencode", "cursor", "pi", "codex", "code", "windsurf"} {
		if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Chdir(project)
	var out bytes.Buffer
	if err := cli.RunInit([]string{"--methodology=" + methodology, everyTool}, &out); err != nil {
		t.Fatalf("init: %v\n%s", err, out.String())
	}
	if err := cli.RunApply([]string{"--no-review"}, &out); err != nil {
		t.Fatalf("apply: %v\n%s", err, out.String())
	}
	return project
}

// texts returns the installed Markdown files by path relative to project.
func texts(t *testing.T, project string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(project, path)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var roleMention = regexp.MustCompile("(?:^|[\\s`(])@([a-z][a-z-]+)(?:[^a-z/@-]|$)")

func TestInstalledTexts_AC_7_SendNobodyToARoleThatTheToolDoesNotGet(t *testing.T) {
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			files := texts(t, setUp(t, methodology))
			roles := map[string][]string{}
			for path := range files {
				if dir, name := filepath.Split(path); strings.HasSuffix(dir, "/agents/") {
					tool, _, _ := strings.Cut(path, "/")
					roles[tool] = append(roles[tool], strings.TrimSuffix(name, ".md"))
				}
			}
			if len(roles) != 4 {
				t.Fatalf("roles of %d tools, want 4: %v", len(roles), roles)
			}
			mentions := 0
			for path, text := range files {
				tool, _, _ := strings.Cut(path, "/")
				for _, m := range roleMention.FindAllStringSubmatch(text, -1) {
					mentions++
					if !slices.Contains(roles[tool], m[1]) {
						t.Errorf("%s names @%s, but %s has the roles %v", path, m[1], tool, roles[tool])
					}
				}
			}
			if mentions == 0 {
				t.Error("no text names a role, so this test checks nothing")
			}
		})
	}
}

func TestMemoryTexts_AC_7_NameNoRole(t *testing.T) {
	files, err := fs.Glob(assets.FS, "memory/*.md")
	if err != nil || len(files) == 0 {
		t.Fatalf("precondition: there are texts, got %v (%v)", files, err)
	}
	for _, file := range files {
		if m := roleMention.FindStringSubmatch(assets.MustRead(file)); m != nil {
			t.Errorf("%s names @%s, and not every tool that reads it has that role", file, m[1])
		}
	}
}

var refinementTarget = regexp.MustCompile("(?m)^\\| `[^|]*\\| (?:native|solo) \\|(.*)\\|$")

func TestInstalledTexts_AC_7_ThePlaybookNamesFilesWithARefinementBlock(t *testing.T) {
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			files := texts(t, setUp(t, methodology))
			named := map[string]bool{}
			for _, row := range refinementTarget.FindAllStringSubmatch(files[".agents/skills/squadai-init-playbook/SKILL.md"], -1) {
				for i, target := range strings.Split(row[1], "`") {
					if i%2 == 0 || target == ".md" {
						continue
					}
					found := false
					for path, text := range files {
						if strings.HasPrefix(path, target) && strings.Contains(text, "<!-- squadai:refinement -->") {
							found, named[path] = true, true
						}
					}
					if !found {
						t.Errorf("no file under %s has a refinement block", target)
					}
				}
			}
			for path, text := range files {
				if strings.Contains(text, "<!-- squadai:refinement -->\n") && !strings.Contains(path, "/skills/") && !strings.Contains(path, "/commands/") && !named[path] {
					t.Errorf("%s has a refinement block, but the playbook does not name it", path)
				}
			}
		})
	}
}

var slashMention = regexp.MustCompile("(?:^|[\\s(])`?/([a-z]+(?:-[a-z]+)+)\\b[^/.]")

func TestInstalledTexts_AC_7_NameOnlySlashCommandsThatTheToolGets(t *testing.T) {
	folders := map[string]string{".claude": ".claude/commands/", ".opencode": ".opencode/commands/", ".cursor": ".cursor/commands/", ".pi": ".pi/prompts/"}
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			files := texts(t, setUp(t, methodology))
			mentions := 0
			for path, text := range files {
				tool, _, _ := strings.Cut(path, "/")
				if strings.HasSuffix(path, "/squadai-init-playbook/SKILL.md") {
					continue // the command loads it, and it describes the command
				}
				text = strings.ReplaceAll(text, agents.RefinementPlaceholder, "")
				for _, m := range slashMention.FindAllStringSubmatch(text, -1) {
					mentions++
					if _, ok := files[folders[tool]+m[1]+".md"]; !ok {
						t.Errorf("%s names /%s, which %s does not have", path, m[1], tool)
					}
				}
			}
			if mentions == 0 {
				t.Error("no text names a slash command, so this test checks nothing")
			}
		})
	}
}

var commandMention = regexp.MustCompile("(?m)(?:`|^\\s*|\\$ )squadai ([a-z][a-z-]*)((?: +[^`\\n]*)?)")

var plainWord = regexp.MustCompile("^[a-z][a-z-]*$")

func TestInstalledTexts_AC_7_NameOnlyCommandsAndFlagsThatExist(t *testing.T) {
	commands := map[string]cmdEntry{}
	for _, c := range buildCommandRegistry().Commands {
		commands[c.Name] = c
	}
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			mentions := 0
			for path, text := range texts(t, setUp(t, methodology)) {
				for _, m := range commandMention.FindAllStringSubmatch(text, -1) {
					mentions++
					command, ok := commands[m[1]]
					if !ok {
						t.Errorf("%s names the command %q, which does not exist: %s", path, m[1], strings.TrimSpace(m[0]))
						continue
					}
					words := strings.Fields(strings.Trim(m[2], "`.,)"))
					if len(command.Subcommands) > 0 && len(words) > 0 && plainWord.MatchString(words[0]) &&
						!slices.ContainsFunc(command.Subcommands, func(s cmdEntry) bool { return s.Name == words[0] }) {
						t.Errorf("%s names %q of %q, which does not exist", path, words[0], m[1])
					}
					for _, word := range words {
						flag, _, _ := strings.Cut(strings.Trim(word, "`.,)"), "=")
						if strings.HasPrefix(flag, "--") && !hasFlag(command, flag) {
							t.Errorf("%s names %s of %q, which does not exist", path, flag, m[1])
						}
					}
				}
			}
			if mentions == 0 {
				t.Error("no text names a command, so this test checks nothing")
			}
		})
	}
}

func hasFlag(c cmdEntry, name string) bool {
	is := func(f cmdFlag) bool { return f.Name == name }
	return slices.ContainsFunc(c.Flags, is) ||
		slices.ContainsFunc(c.Subcommands, func(s cmdEntry) bool { return hasFlag(s, name) })
}
