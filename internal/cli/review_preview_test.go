package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/planner"
)

// writeUserFile writes a pre-existing user-owned file, creating parents.
func writeUserFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// The pre-apply review preview (the default `squadai apply` path on a TTY)
// must never fail, whatever pre-existing user files it meets. This guards the
// whole previewer surface across every adapter at once — the Codex TOML
// config parsed as JSON ("invalid character 'o' in literal null") escaped
// because nothing exercised collectPreviewEntries.
func TestCollectPreviewEntries_AllAdapters_WithExistingUserFiles(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(project)

	// Make every detection-gated adapter detectable.
	for _, dir := range []string{".pi/agent", ".codex", ".claude", ".cursor", ".codeium/windsurf", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Realistic pre-existing user files — valid for their own format, hostile
	// to wrong-format parsers.
	writeUserFile(t, filepath.Join(home, ".codex", "config.toml"),
		"notify = true\nmodel = \"gpt-5.2\"\n")
	writeUserFile(t, filepath.Join(project, "opencode.json"),
		`{"$schema": "https://opencode.ai/config.json", "theme": "dark"}`)
	writeUserFile(t, filepath.Join(project, ".mcp.json"),
		`{"mcpServers": {"my-custom": {"command": "my-server", "args": []}}}`)
	writeUserFile(t, filepath.Join(project, "AGENTS.md"),
		"# My project\n\nUser-authored instructions that must survive.\n")
	writeUserFile(t, filepath.Join(project, "CLAUDE.md"),
		"# Notes\n\nHand-written Claude guidance.\n")
	writeUserFile(t, filepath.Join(project, ".vscode", "mcp.json"),
		`{"servers": {}}`)

	var out bytes.Buffer
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,pi,codex,claude-code,cursor,vscode-copilot,windsurf", "--json"}, &out); err != nil {
		t.Fatalf("RunInit: %v\n%s", err, out.String())
	}

	buildEntries := func(stage string) {
		t.Helper()
		merged, err := loadAndMerge(home, project)
		if err != nil {
			t.Fatalf("[%s] loadAndMerge: %v", stage, err)
		}
		adapters := DetectAdapters(home)
		p := planner.New()
		if _, err := p.Plan(merged, adapters, home, project); err != nil {
			t.Fatalf("[%s] Plan: %v", stage, err)
		}
		entries, err := collectPreviewEntries(p.ComponentInstallers(), adapters, home, project)
		if err != nil {
			t.Fatalf("[%s] collectPreviewEntries must not fail: %v", stage, err)
		}
		if len(entries) == 0 {
			t.Fatalf("[%s] expected preview entries for a planned install", stage)
		}
	}

	// Stage 1: first run — creates/updates against pre-existing user files.
	buildEntries("pre-apply")

	// Stage 2: after apply plus fresh user edits — update/conflict paths.
	var applyOut bytes.Buffer
	// --overwrite-unmanaged mirrors the review prompt's "overwrite" decision
	// for the user-owned .mcp.json root key planted above.
	if err := RunApply([]string{"--no-review", "--overwrite-unmanaged", "--json"}, &applyOut); err != nil {
		t.Fatalf("RunApply: %v\n%s", err, applyOut.String())
	}
	writeUserFile(t, filepath.Join(home, ".codex", "config.toml"),
		"notify = false\nmodel = \"gpt-5.2\"\n# user comment\n"+readFileString(t, filepath.Join(home, ".codex", "config.toml"), "# squadai:mcp:start"))
	buildEntries("post-apply-with-user-edits")
}

// readFileString returns the file content from the first occurrence of marker
// onward, so tests can keep a managed block while replacing user content.
func readFileString(t *testing.T, path, marker string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if idx := bytes.Index(data, []byte(marker)); idx >= 0 {
		return s[idx:]
	}
	return ""
}

// A tool can be installed here and switched off in the setup, and so can a
// component. Apply writes nothing for them, so the review must not list them.
func TestReviewEntries_ListOnlyWhatThePlanHolds(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(project)
	for _, dir := range []string{".claude", ".cursor", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code", "--no-permissions"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	merged, err := loadAndMerge(home, project)
	if err != nil {
		t.Fatal(err)
	}
	adapters := DetectAdapters(home)
	p := planner.New(planner.Options{})
	actions, err := p.Plan(merged, adapters, home, project)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := reviewEntries(p, actions, adapters, home, project)
	if err != nil {
		t.Fatal(err)
	}

	listed, seen := make(map[string]bool), make(map[string]bool)
	for _, e := range entries {
		if change := string(e.Component) + " " + e.TargetPath; seen[change] {
			t.Errorf("the review lists %s twice", change)
		} else {
			seen[change] = true
		}
		if e.Action != domain.ActionSkip {
			listed[e.TargetPath] = true
		}
	}
	planned := make(map[string]bool)
	for _, a := range actions {
		if a.Action != domain.ActionSkip {
			planned[a.TargetPath] = true
			if !listed[a.TargetPath] {
				t.Errorf("apply writes %s, but the review does not list it", a.TargetPath)
			}
		}
	}
	for path := range listed {
		if !planned[path] {
			t.Errorf("the review lists %s, but apply does not write it", path)
		}
	}
	if !listed[filepath.Join(project, ".mcp.json")] {
		t.Error("the review must list the server file of a tool that is on")
	}
}

func TestReviewEntries_ShowTheTextThatApplyWrites(t *testing.T) {
	for name, tokens := range map[string]int{"everything": 0, "a token cap": 9000} {
		t.Run(name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(project)
			for _, dir := range []string{".claude", ".config/opencode", ".codeium/windsurf"} {
				if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			notes := "<!-- squadai:refinement -->\nnotes about this project\n<!-- /squadai:refinement -->\n"
			if err := os.WriteFile("CLAUDE.md", []byte("My own text\n\n"+notes), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := RunInit([]string{"--preset=solo-power", "--agents=opencode,claude-code,windsurf", "--mcp=context7"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadProject(project)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Copilot = domain.CopilotConfig{InstructionsTemplate: "custom", CustomContent: "our own Copilot rules"}
			if err := config.SaveProject(project, cfg); err != nil {
				t.Fatal(err)
			}
			plan, err := planApply(home, project, applyOptions{maxTokens: tokens})
			if err != nil {
				t.Fatal(err)
			}
			entries, err := reviewEntries(plan.planner, plan.actions, plan.adapters, home, project)
			if err != nil {
				t.Fatal(err)
			}
			shortened := slices.ContainsFunc(plan.actions, func(a domain.PlannedAction) bool { return a.Mode != "" })
			if shortened != (tokens > 0) {
				t.Errorf("with a cap of %d tokens, shortened files: %v", tokens, shortened)
			}
			for _, a := range plan.actions {
				if a.Action == domain.ActionSkip || a.Component == domain.ComponentCleanup {
					continue
				}
				old, proposed, err := plan.planner.RenderAction(a, home, project)
				if err != nil {
					t.Fatal(err)
				}
				want := fileutil.UnifiedDiff(a.TargetPath, string(old), string(proposed))
				if !slices.ContainsFunc(entries, func(e domain.PreviewEntry) bool { return e.TargetPath == a.TargetPath && e.Diff == want }) {
					t.Errorf("no entry of the review shows what %s writes to %s", a.ID, a.TargetPath)
				}
			}
			before, writers := make(map[string]string), make(map[string]int)
			for _, e := range entries {
				raw, _ := os.ReadFile(e.TargetPath)
				before[e.TargetPath] = string(raw)
				writers[e.TargetPath]++
			}
			if err := RunApply([]string{fmt.Sprintf("--max-tokens=%d", tokens)}, io.Discard); err != nil {
				t.Fatal(err)
			}
			compared := 0
			for _, e := range entries {
				if writers[e.TargetPath] > 1 {
					continue // each entry shows only its own part
				}
				raw, _ := os.ReadFile(e.TargetPath)
				if want := fileutil.UnifiedDiff(e.TargetPath, before[e.TargetPath], string(raw)); want != e.Diff {
					t.Errorf("%s: the review shows\n%.600s\nbut apply changes\n%.600s", e.TargetPath, e.Diff, want)
				}
				compared++
			}
			if compared == 0 {
				t.Error("no file could be compared")
			}
			if raw, _ := os.ReadFile("CLAUDE.md"); !strings.Contains(string(raw), "notes about this project") || !strings.Contains(string(raw), "My own text") {
				t.Errorf("CLAUDE.md lost the user's text or the notes of /squadai-init:\n%s", raw)
			}
		})
	}
}

func TestReview_AC_4_WhatItShowsAndAnswersIsWhatApplyDoes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		overwrite func(domain.Conflict) bool
	}{
		{"keep", nil, func(domain.Conflict) bool { return false }},
		{"start from overwrite", []string{"--overwrite-unmanaged"}, func(c domain.Conflict) bool { return c.Overwrite }},
		{"start from overwrite, then keep", []string{"--overwrite-unmanaged"}, func(domain.Conflict) bool { return false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(project)
			writeUserFile(t, filepath.Join(home, ".claude", "x"), "")
			mine := map[string]string{
				".mcp.json": `{
  "mcpServers": {
    "context7": {
      "command": "my-own"
    }
  }
}
`,
				".claude/settings.json": `{
  "theme": "mine",
  "enabledPlugins": {
    "superpowers@claude-plugins-official": false
  }
}
`,
				"opencode.json": `{
  "mcp": {
    "context7": {
      "type": "local",
      "command": [
        "my-own"
      ]
    }
  }
}
`,
			}
			for file, content := range mine {
				writeUserFile(t, filepath.Join(project, file), content)
			}
			if err := RunInit([]string{"--methodology=sdd", "--agents=opencode,claude-code", "--mcp=context7", "--plugins=superpowers"}, io.Discard); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadProject(project)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Adapters["claude-code"] = domain.AdapterConfig{Enabled: true, Settings: map[string]any{"theme": "ours", "extra": "ours"}}
			cfg.Components["settings"] = domain.ComponentConfig{Enabled: true}
			if err := config.SaveProject(project, cfg); err != nil {
				t.Fatal(err)
			}

			origHook, origTTY := ReviewPromptHook, IsTTYHook
			t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
			IsTTYHook = func() bool { return true }
			var shown []domain.PreviewEntry
			ReviewPromptHook = func(entries []domain.PreviewEntry, _ []AdapterSelection) (domain.ReviewDecision, error) {
				shown = entries
				chosen := make(map[string]map[string]bool)
				for _, e := range entries {
					for _, c := range e.Conflicts {
						if tc.overwrite(c) {
							if chosen[e.TargetPath] == nil {
								chosen[e.TargetPath] = make(map[string]bool)
							}
							chosen[e.TargetPath][c.Key] = true
						}
					}
				}
				return domain.ReviewDecision{Confirmed: true, Policy: domain.ApplyPolicy{Overrides: chosen}}, nil
			}
			var out bytes.Buffer
			if err := RunApply(tc.args, &out); err != nil {
				t.Fatalf("apply: %v\n%s", err, out.String())
			}

			conflicts, overwritten := 0, tc.name == "start from overwrite"
			for _, e := range shown {
				for _, c := range e.Conflicts {
					conflicts++
					if c.Overwrite != (len(tc.args) > 0) {
						t.Errorf("%s in %s starts as overwrite: %v", c.Key, e.TargetPath, c.Overwrite)
					}
				}
				if len(e.Conflicts) == 0 {
					continue
				}
				for _, line := range strings.Split(e.Diff, "\n") {
					if strings.HasPrefix(line, "-") && (strings.Contains(line, "my-own") || strings.Contains(line, "mine") || strings.Contains(line, "false")) {
						t.Errorf("%s: the comparison takes out a value that is kept:\n%s", e.TargetPath, e.Diff)
						break
					}
				}
			}
			if conflicts != 4 {
				t.Errorf("the review listed %d values of the user, want 4", conflicts)
			}
			for file, own := range map[string]string{".mcp.json": "my-own", "opencode.json": "my-own", ".claude/settings.json": `"theme": "mine"`} {
				raw, err := os.ReadFile(filepath.Join(project, file))
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(string(raw), own); got == overwritten {
					t.Errorf("%s holds the user's value: %v\n%s", file, got, raw)
				}
			}
			raw, _ := os.ReadFile(filepath.Join(project, ".claude", "settings.json"))
			if !strings.Contains(string(raw), `"extra": "ours"`) {
				t.Errorf("the settings without a conflict must be written:\n%s", raw)
			}
		})
	}
}

func TestApply_StopsWhenAFileChangesDuringTheReview(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=claude-code")
	editProjectConfig(t, project, func(cfg map[string]any) { cfg["meta"].(map[string]any)["test_command"] = "make other" })
	role, added := filepath.Join(project, ".claude", "agents", "planner.md"), filepath.Join(project, ".claude", "agents", "debugger.md")
	if err := os.Remove(added); err != nil {
		t.Fatal(err)
	}
	mine := readFile(t, role) + "\nMINE\n"

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	IsTTYHook = func() bool { return true }
	edits := map[string]string{role: mine, added: "my own debugger\n"}
	ReviewPromptHook = func([]domain.PreviewEntry, []AdapterSelection) (domain.ReviewDecision, error) {
		for path, content := range edits {
			writeUserFile(t, path, content)
		}
		return domain.ReviewDecision{Confirmed: true}, nil
	}
	before := treeOf(t, project)
	err := RunApply(nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "planner.md") || !strings.Contains(err.Error(), "debugger.md") {
		t.Errorf("want apply to stop and name both files, got %v", err)
	}
	for path, content := range edits {
		if got := readFile(t, path); got != content {
			t.Errorf("the edit of %s is gone:\n%s", path, got)
		}
		rel, _ := filepath.Rel(project, path)
		before[rel] = content
	}
	sameFiles(t, treeOf(t, project), before)
}

func TestApply_AnEditDuringTheReviewOfAFileThatWasRightStays(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	initAndApply(t, "--methodology=tdd", "--agents=claude-code")
	setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": "1"}})

	origHook, origTTY := ReviewPromptHook, IsTTYHook
	t.Cleanup(func() { ReviewPromptHook, IsTTYHook = origHook, origTTY })
	IsTTYHook = func() bool { return true }
	for _, rel := range []string{".claude/agents/planner.md", ".claude/skills/code-review/SKILL.md", ".claude/commands/memory-add.md"} {
		path := filepath.Join(project, rel)
		mine := readFile(t, path) + "\nMINE\n"
		ReviewPromptHook = func([]domain.PreviewEntry, []AdapterSelection) (domain.ReviewDecision, error) {
			writeUserFile(t, path, mine)
			return domain.ReviewDecision{Confirmed: true}, nil
		}
		if err := RunApply(nil, io.Discard); err == nil || !strings.Contains(err.Error(), filepath.Base(path)) {
			t.Errorf("want apply to stop and name %s, got %v", rel, err)
		}
		mustRun(t, runApply, "--no-review")
		if got := readFile(t, path); got != mine {
			t.Errorf("the edit of %s is gone", rel)
		}
		setClaudeAdapter(t, project, "settings", map[string]any{"env": map[string]any{"FOO": rel}})
	}
}
