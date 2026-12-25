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
