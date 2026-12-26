package cli

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
)

// checkOutWithCRLF gives every file of project the line endings that git
// writes on Windows, and returns them by path.
func checkOutWithCRLF(t *testing.T, project string) map[string]string {
	t.Helper()
	files := treeOf(t, project)
	for rel, content := range files {
		files[rel] = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
		if err := os.WriteFile(filepath.Join(project, rel), []byte(files[rel]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func treeOf(t *testing.T, project string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(project, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		rel, _ := filepath.Rel(project, path)
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestLineEndings_AWindowsCheckoutIsUpToDateAndStaysAsItIs(t *testing.T) {
	for _, methodology := range []string{"tdd", "sdd", "conventional"} {
		t.Run(methodology, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology="+methodology, everyTool, "--mcp=context7", "--plugins=superpowers,code-review")
			writeUserFile(t, filepath.Join(project, ".squadai", "team.md"), "Our standards.\n\nBe kind.\n")
			writeUserFile(t, filepath.Join(project, ".squadai", "skill.md"), "Do this.\n\nThen that.\n")
			writeUserFile(t, filepath.Join(project, "CLAUDE.md"), "My own notes.\n\nTwo lines.\n")
			editProjectConfig(t, project, func(cfg map[string]any) {
				cfg["rules"] = map[string]any{"team_standards_file": "team.md"}
				cfg["skills"] = map[string]any{"mine": map[string]any{"description": "Mine", "content_file": "skill.md"}}
				cfg["agents"] = map[string]any{"helper": map[string]any{"description": "Helps", "mode": "subagent", "prompt": "Help.\n\nWell.\n"}}
				cfg["components"].(map[string]any)["plugins"] = map[string]any{"enabled": true}
				cfg["plugins"] = map[string]any{"added-skill": map[string]any{
					"description": "Reviews", "enabled": true, "supported_agents": []string{"claude-code", "opencode", "pi"}, "install_method": "skill_files",
				}}
			})
			setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "1"}})
			mustRun(t, runApply, "--no-review")
			mustRun(t, runVerify, "--ci")

			want := checkOutWithCRLF(t, project)
			for _, args := range [][]string{{"--ci"}, {"--strict"}, nil} {
				var out bytes.Buffer
				if err := runVerify(args, &out); err != nil {
					t.Errorf("verify %v: %v\n%s", args, err, out.String())
				}
			}
			mustRun(t, runApply, "--no-review")
			got := treeOf(t, project)
			for rel, content := range want {
				if got[rel] != content {
					t.Errorf("apply changed %s", rel)
				}
			}
			for rel := range got {
				if _, was := want[rel]; !was {
					t.Errorf("apply created %s", rel)
				}
			}

			setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "2"}})
			editProjectConfig(t, project, func(cfg map[string]any) {
				cfg["mcp"] = map[string]any{"added": map[string]any{"type": "stdio", "command": []string{"added-server"}, "enabled": true}}
				cfg["rules"] = map[string]any{"team_standards": "Other standards."}
				cfg["plugins"] = map[string]any{"another": map[string]any{
					"description": "x", "enabled": true, "supported_agents": []string{"claude-code"}, "install_method": "claude_plugin", "plugin_id": "another@claude-plugins-official",
				}}
			})
			diff := func(args []string, out *bytes.Buffer) error {
				out.WriteString(reviewDiffs(t))
				return RunDiff(args, out)
			}
			windows := mustRun(t, diff)
			for rel, content := range treeOf(t, project) {
				writeUserFile(t, filepath.Join(project, rel), strings.ReplaceAll(content, "\r\n", "\n"))
			}
			if plain := mustRun(t, diff); windows != plain || !strings.Contains(plain, "added-server") || !strings.Contains(plain, "FOO") {
				t.Errorf("diff with Windows line endings:\n%q\nwith plain ones:\n%q", windows, plain)
			}
		})
	}
}

func TestLineEndings_AnUpdateAndARemoveKeepThoseOfTheUser(t *testing.T) {
	const notes = "My own notes.\r\n\r\nTwo lines.\r\n"
	project := setupHooksProject(t, map[string]string{"AGENTS.md": notes, "CLAUDE.md": notes})
	mustRun(t, runApply, "--no-review")
	sections := 0
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		written := treeOf(t, project)[name]
		if strings.Count(written, "\n") != strings.Count(written, "\r\n") {
			t.Errorf("%s has both kinds of line endings:\n%q", name, written)
		}
		sections += strings.Count(written, "<!-- squadai:")
	}
	if sections == 0 {
		t.Error("no file has a section, so this test proves nothing")
	}
	mustRun(t, runRemove, "--force")
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if got := treeOf(t, project)[name]; got != notes {
			t.Errorf("%s after remove: %q", name, got)
		}
	}
}

// reviewDiffs returns the changes that the review of an apply shows.
func reviewDiffs(t *testing.T) string {
	t.Helper()
	origHook, origTTY := ReviewPromptHook, IsTTYHook
	defer func() { ReviewPromptHook, IsTTYHook = origHook, origTTY }()
	IsTTYHook = func() bool { return true }
	var all strings.Builder
	ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
		for _, e := range entries {
			all.WriteString(e.Diff)
		}
		return domain.ReviewDecision{}, nil
	}
	_ = RunApply(nil, io.Discard)
	if all.Len() == 0 {
		t.Error("the review shows no change")
	}
	return all.String()
}

func TestLineEndings_AppendingAPlainLineToAWindowsCheckout(t *testing.T) {
	setUp := func(t *testing.T) string {
		project := setupHooksProject(t, map[string]string{"AGENTS.md": "My notes.\n"})
		writeUserFile(t, filepath.Join(project, ".squadai", "skill.md"), "Do this.\n")
		writeUserFile(t, filepath.Join(project, ".squadai", "prompt.md"), "Help.\n")
		editProjectConfig(t, project, func(cfg map[string]any) {
			cfg["skills"] = map[string]any{"mine": map[string]any{"description": "Mine", "content_file": "skill.md"}}
			cfg["agents"] = map[string]any{"helper": map[string]any{"description": "Helps", "mode": "subagent", "prompt_file": "prompt.md"}}
		})
		mustRun(t, runApply, "--no-review")
		checkOutWithCRLF(t, project)
		return project
	}
	for _, source := range []string{"skill.md", "prompt.md"} {
		t.Run("to "+source, func(t *testing.T) {
			project := setUp(t)
			appendTo(t, filepath.Join(project, ".squadai", source), "One more rule.\n")
			if _, err := runVerifyOutput("--strict"); exitCodeOf(err) != exitcode.Drift {
				t.Fatalf("precondition: want the new line to be drift, got %v", err)
			}
			mustRun(t, runApply, "--no-review")
			mustRun(t, runVerify, "--strict")
			mustRun(t, runVerify, "--ci")
		})
	}
	t.Run("to a file with SquadAI's section", func(t *testing.T) {
		project := setUp(t)
		path := filepath.Join(project, "AGENTS.md")
		appendTo(t, path, "My own line.\n")
		want := readFile(t, path)
		mustRun(t, runVerify, "--strict")
		mustRun(t, runVerify, "--ci")
		mustRun(t, runApply, "--no-review")
		if got := readFile(t, path); got != want {
			t.Errorf("apply changed the file from\n%q\nto\n%q", want, got)
		}
		mustRun(t, runRemove, "--force")
		if got := readFile(t, path); got != "My notes.\r\nMy own line.\n" {
			t.Errorf("after remove: %q", got)
		}
	})
}

func TestLineEndings_OfTheTextsInTheSetup(t *testing.T) {
	for name, ending := range map[string]string{"windows": "\r\n", "converted twice": "\r\r\n", "last newline cut": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			project := setUpTDD(t)
			text, description := "a rule"+ending+"and another"+ending, "First"+ending+"second"
			if name == "last newline cut" {
				text, description = strings.TrimSuffix(text, "\n"), description+"\r"
			}
			writeUserFile(t, filepath.Join(project, ".squadai", "text.md"), text)
			editProjectConfig(t, project, func(cfg map[string]any) {
				cfg["skills"] = map[string]any{
					"inline": map[string]any{"description": description, "content": text},
					"file":   map[string]any{"description": description, "content_file": "text.md"},
				}
				cfg["agents"] = map[string]any{
					"inline": map[string]any{"description": description, "mode": "subagent", "prompt": text},
					"file":   map[string]any{"description": description, "mode": "subagent", "prompt_file": "text.md"},
				}
				cfg["commands"] = map[string]any{"mine": map[string]any{"description": description, "template": text}}
				cfg["rules"] = map[string]any{"team_standards": text}
				cfg["copilot"] = map[string]any{"instructions_template": "custom", "custom_content": text}
			})
			mustRun(t, runApply, "--no-review")
			written := treeOf(t, project)
			for path, part := range map[string]string{
				".claude/skills/inline/SKILL.md": "and another", ".claude/skills/file/SKILL.md": "and another",
				".claude/agents/inline.md": "and another", ".claude/agents/file.md": "and another",
				".opencode/commands/mine.md": "and another", "AGENTS.md": "and another",
				".github/copilot-instructions.md": "and another",
			} {
				if !strings.Contains(written[path], part) {
					t.Errorf("precondition: %s does not have the text", path)
				}
			}
			passesEveryVerify(t)
			mustRun(t, runApply, "--no-review")
			if !maps.Equal(treeOf(t, project), written) {
				t.Error("a second apply changes files")
			}
		})
	}
}

func TestCopilotInstructions_ThatEndInNewlinesAreUpToDateAfterAnApply(t *testing.T) {
	project := setUpTDD(t)
	for name, text := range map[string]string{"file": "Be kind.\n", "custom": "Be brief.\n\n"} {
		writeUserFile(t, filepath.Join(project, ".squadai", "copilot.md"), text)
		template := map[string]string{"file": "file:copilot.md", "custom": "custom"}[name]
		editProjectConfig(t, project, func(cfg map[string]any) {
			cfg["copilot"] = map[string]any{"instructions_template": template, "custom_content": text}
		})
		mustRun(t, runApply, "--no-review")
		if got := readFile(t, filepath.Join(project, ".github", "copilot-instructions.md")); !strings.Contains(got, strings.TrimSpace(text)) {
			t.Errorf("%s: %q", name, got)
		}
		passesEveryVerify(t)
	}
}

func TestLineEndings_ASectionThatGoesKeepsThoseBelowIt(t *testing.T) {
	const own = "\r\nuser\r\n\nuser2\r\n\r\nuser3\n"
	project := setupHooksProject(t, map[string]string{"AGENTS.md": "My notes.\n"})
	mustRun(t, runApply, "--no-review")
	path := filepath.Join(project, "AGENTS.md")
	appendTo(t, path, own)
	before := readFile(t, path)
	editProjectConfig(t, project, func(cfg map[string]any) {
		cfg["components"].(map[string]any)["efficiency"] = map[string]any{"enabled": false}
	})
	mustRun(t, runApply, "--no-review")
	if got := readFile(t, path); got == before || !strings.HasSuffix(got, own) {
		t.Errorf("after the apply:\n%q", got)
	}
	mustRun(t, runRemove, "--force")
	if got := readFile(t, path); !strings.HasSuffix(got, own) {
		t.Errorf("after remove: %q", got)
	}
}
