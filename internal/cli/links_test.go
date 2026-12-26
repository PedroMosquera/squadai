package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/managed"
)

func wantLink(t *testing.T, path, target string) {
	t.Helper()
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Errorf("%s must stay a link to %s, got %q (%v)", path, target, got, err)
	}
}

func wantMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Errorf("stat: %v", err)
	} else if got := info.Mode().Perm(); got != want {
		t.Errorf("%s has mode %o, want %o", path, got, want)
	}
}

func runVerifyText(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := RunVerify(args, &out)
	return out.String(), err
}

// userFile is a file of the user's behind a link.
type userFile struct {
	link, target, body string
	mode               fs.FileMode
}

func linkedUserFiles(home, project string) []userFile {
	return []userFile{
		{filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, "dotfiles", "codex.toml"), "model = \"mine\"\n", 0o600},
		{filepath.Join(home, ".pi", "agent", "AGENTS.md"), "../../dotfiles/pi.md", "# my Pi rules\n", 0o640},
		{filepath.Join(project, ".mcp.json"), "cfg/mcp.json", `{"mcpServers":{"mine":{"command":"mine","env":{"TOKEN":"secret"}}}}` + "\n", 0o600},
		{filepath.Join(project, ".claude", "settings.json"), "../cfg/claude.json", `{"model":"opus"}` + "\n", 0o644},
		{filepath.Join(project, ".cursor", "mcp.json"), filepath.Join(project, "cfg", "cursor.json"), `{"mcpServers":{"mine":{"command":"mine"}}}` + "\n", 0o600},
		{filepath.Join(project, "AGENTS.md"), "docs/agents.md", "# my rules\n", 0o600},
	}
}

func (f userFile) real() string {
	if filepath.IsAbs(f.target) {
		return f.target
	}
	return filepath.Join(filepath.Dir(f.link), f.target)
}

func writeLinked(t *testing.T, files []userFile) {
	t.Helper()
	for _, f := range files {
		writeUserFile(t, f.real(), f.body)
		if err := os.Chmod(f.real(), f.mode); err != nil {
			t.Fatal(err)
		}
		link(t, f.target, f.link)
	}
}

func wantLinked(t *testing.T, files []userFile) {
	t.Helper()
	for _, f := range files {
		wantLink(t, f.link, f.target)
		wantMode(t, f.real(), f.mode)
	}
}

// wantBodies checks that each file holds what the user wrote, and nothing else.
func wantBodies(t *testing.T, files []userFile) {
	t.Helper()
	got, want := map[string]string{}, map[string]string{}
	for _, f := range files {
		want[f.link], got[f.link] = f.body, readFile(t, f.link)
		if filepath.Ext(f.link) == ".json" {
			want[f.link], got[f.link] = compactJSON(t, f.body), compactJSON(t, got[f.link])
		}
	}
	sameFiles(t, got, want)
}

func compactJSON(t *testing.T, body string) string {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, []byte(body)); err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	return out.String()
}

func setUpLinked(t *testing.T) (home, project string, files []userFile) {
	t.Helper()
	home, project = newMachineWithEveryTool(t), t.TempDir()
	t.Chdir(project)
	files = linkedUserFiles(home, project)
	writeLinked(t, files)
	return home, project, files
}

func TestApplyTwiceAndRemove_KeepLinksAndModes(t *testing.T) {
	home, project, files := setUpLinked(t)
	initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")
	wantLinked(t, files)
	for _, f := range files {
		if body := readFile(t, f.real()); body == f.body && f.link != filepath.Join(home, ".pi", "agent", "AGENTS.md") {
			t.Errorf("precondition: apply writes to %s", f.real())
		}
	}
	before := projectFiles(t, project)
	applyProject(t)
	sameFiles(t, projectFiles(t, project), before)
	wantLinked(t, files)

	removeProject(t)
	wantLinked(t, files[2:])
	wantBodies(t, files[2:])
}

func TestApply_KeepsLinksWhenToolsGoOff(t *testing.T) {
	_, project, files := setUpLinked(t)
	initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")
	for _, tool := range strings.Split(strings.TrimPrefix(everyTool, "--agents="), ",") {
		editProject(t, project, switchOff("adapters", tool))
	}
	applyProject(t)
	wantLinked(t, files)
	wantBodies(t, files)
}

func TestApplyThatFailsAndRestore_KeepLinksAndModes(t *testing.T) {
	t.Run("rollback", func(t *testing.T) {
		_, project, files := setUpLinked(t)
		var out bytes.Buffer
		if err := RunInit([]string{"--methodology=sdd", everyTool, "--mcp=context7", "--json"}, &out); err != nil {
			t.Fatalf("RunInit: %v\n%s", err, out.String())
		}
		locked := filepath.Join(project, ".agents")
		if err := os.Mkdir(locked, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		out.Reset()
		if err := RunApply([]string{"--no-review"}, &out); err == nil || !strings.Contains(out.String(), "rolled back") {
			t.Fatalf("precondition: apply fails and rolls back, got %v\n%s", err, out.String())
		}
		wantLinked(t, files)
		wantBodies(t, files)
	})
	t.Run("restore", func(t *testing.T) {
		_, _, files := setUpLinked(t)
		initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7")
		for _, f := range files {
			if err := os.Chmod(f.real(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		if err := RunRestore([]string{newestBackup(t)}, &out); err != nil {
			t.Fatalf("RunRestore: %v\n%s", err, out.String())
		}
		wantLinked(t, files[2:])
		wantBodies(t, files)
	})
}

func newestBackup(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := RunBackupList([]string{"--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var list []struct{ ID string }
	if err := json.Unmarshal(out.Bytes(), &list); err != nil || len(list) == 0 {
		t.Fatalf("no backups: %v\n%s", err, out.String())
	}
	return list[0].ID
}

// everyFile reads all files below dir, hidden ones and .squadai included.
func everyFile(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		body := "folder"
		if !d.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			body = string(data)
		}
		files[path] = body
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func changedFiles(after, before map[string]string) (changed []string) {
	for path, body := range after {
		if old, ok := before[path]; !ok || old != body {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changed = append(changed, path+" (gone)")
		}
	}
	return changed
}

func linesNaming(output, text string) (lines []string) {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, text) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestApplyAndRemove_LeaveALinkOutOfTheProjectAlone(t *testing.T) {
	tests := map[string]struct {
		link, victim, body string
		folder             bool
	}{
		"folder":        {link: ".claude", victim: "settings.json", body: `{"model":"opus"}`, folder: true},
		"nested folder": {link: ".cursor/agents", victim: "mine.md", body: "mine\n", folder: true},
		"empty folder":  {link: ".opencode", folder: true},
		"servers":       {link: ".mcp.json", body: `{"mcpServers":{"mine":{"command":"mine"}}}`},
		"instructions":  {link: "AGENTS.md", body: "# private\n"},
		"role":          {link: ".claude/agents/orchestrator.md", body: "mine\n"},
		"import":        {link: "CLAUDE.md", body: "mine\n"},
		"missing file":  {link: ".vscode/settings.json"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			home, project := newMachineWithEveryTool(t), t.TempDir()
			t.Chdir(project)
			private := filepath.Join(home, "private")
			target := filepath.Join(private, "target")
			switch {
			case tt.folder:
				if err := os.MkdirAll(target, 0o755); err != nil {
					t.Fatal(err)
				}
				if tt.victim != "" {
					writeUserFile(t, filepath.Join(target, tt.victim), tt.body)
				}
			case tt.body != "":
				writeUserFile(t, target, tt.body)
			default:
				if err := os.MkdirAll(private, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(project, filepath.FromSlash(tt.link))
			link(t, target, path)
			before := everyFile(t, private)
			same := func(step string) {
				t.Helper()
				if changed := changedFiles(everyFile(t, private), before); len(changed) > 0 {
					t.Errorf("%s changed files outside the project: %v", step, changed)
				}
				wantLink(t, path, target)
			}

			initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")
			same("apply")
			if tt.link != ".cursor/agents" {
				readFile(t, filepath.Join(project, ".cursor", "agents", "orchestrator.md"))
			}
			if lines := linesNaming(applyOutput(t), path); len(lines) != 1 || !strings.Contains(lines[0], "leads out of the project") {
				t.Errorf("apply must name the link once and say why, got %q", lines)
			}
			for name, preview := range map[string]func(io.Writer) error{
				"plan":            func(w io.Writer) error { return RunPlan(nil, w) },
				"apply --dry-run": func(w io.Writer) error { return RunApply([]string{"--dry-run"}, w) },
			} {
				var out bytes.Buffer
				if err := preview(&out); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if lines := linesNaming(out.String(), path); len(lines) != 1 || !strings.Contains(lines[0], "leads out of the project") {
					t.Errorf("%s must name the link once and say why, got %q", name, lines)
				}
			}
			for _, args := range [][]string{nil, {"--ci"}} {
				var out bytes.Buffer
				err := RunVerify(args, &out)
				if lines := linesNaming(out.String(), "leads out of the project"); err == nil || len(lines) != 1 || !strings.Contains(lines[0], tt.link) {
					t.Errorf("verify %v must fail and name the link once, got %v, %q", args, err, lines)
				}
			}
			for _, tool := range strings.Split(strings.TrimPrefix(everyTool, "--agents="), ",") {
				editProject(t, project, switchOff("adapters", tool))
			}
			applyProject(t)
			same("switching off")
			removeProject(t)
			same("remove")
			if _, err := os.Stat(filepath.Join(project, ".squadai")); !os.IsNotExist(err) {
				t.Errorf("nothing of SquadAI's is left, so .squadai must go: %v", err)
			}
		})
	}
}

// An older version wrote through such a link.
func TestApplyAndRemove_SayWhatStaysBehindALinkOutOfTheProject(t *testing.T) {
	setUp := func(t *testing.T) (project, folder, outside string, before map[string]string) {
		home, project := setUpTeam(t)
		folder, outside = filepath.Join(project, ".claude"), filepath.Join(home, "dotfiles")
		if err := os.Rename(folder, outside); err != nil {
			t.Fatal(err)
		}
		link(t, outside, folder)
		return project, folder, outside, everyFile(t, outside)
	}
	t.Run("switched off", func(t *testing.T) {
		project, folder, outside, before := setUp(t)
		editProject(t, project, switchOff("adapters", "claude-code"))
		if lines := linesNaming(applyOutput(t), folder); len(lines) != 1 || !strings.Contains(lines[0], "leads out of the project") {
			t.Errorf("apply must name the link once and say why, got %q", lines)
		}
		if changed := changedFiles(everyFile(t, outside), before); len(changed) > 0 {
			t.Errorf("apply changed files outside the project: %v", changed)
		}
	})
	t.Run("removed, then again without the link", func(t *testing.T) {
		project, folder, outside, before := setUp(t)
		for _, flag := range []string{"--dry-run", "--force"} {
			var out bytes.Buffer
			if err := RunRemove([]string{flag}, &out); err != nil {
				t.Fatalf("remove %s: %v\n%s", flag, err, out.String())
			}
			if lines := linesNaming(out.String(), folder); len(lines) != 1 || !strings.Contains(lines[0], "leads out of the project") {
				t.Errorf("remove %s must name the link once and say why, got %q", flag, lines)
			}
			if lines := linesNaming(out.String(), filepath.Join(project, ".squadai")); len(lines) != 1 || !strings.Contains(lines[0], "kept") {
				t.Errorf("remove %s must say that .squadai stays, got %q", flag, lines)
			}
		}
		if changed := changedFiles(everyFile(t, outside), before); len(changed) > 0 {
			t.Errorf("remove changed files outside the project: %v", changed)
		}
		readFile(t, filepath.Join(project, ".squadai", "managed.json"))

		if err := os.Remove(folder); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(outside, folder); err != nil {
			t.Fatal(err)
		}
		removeProject(t)
		sameFiles(t, projectFiles(t, project), nil)
		if _, err := os.Stat(filepath.Join(project, ".squadai")); !os.IsNotExist(err) {
			t.Errorf(".squadai must go now: %v", err)
		}
	})
	t.Run("JSON", func(t *testing.T) {
		_, folder, _, _ := setUp(t)
		var out bytes.Buffer
		if err := RunRemove([]string{"--force", "--json"}, &out); err != nil {
			t.Fatal(err)
		}
		var result removeResult
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(result.Kept, filepath.Join(folder, "settings.json")) {
			t.Errorf("kept must list the files that stay, got %v", result.Kept)
		}
		if slices.ContainsFunc(result.Deleted, func(path string) bool { return filepath.Base(path) == ".squadai" }) {
			t.Error(".squadai stays, so it must not be listed as deleted")
		}
	})
}

func TestInitAndApply_NeverWriteSquadAIsOwnFilesOutOfTheProject(t *testing.T) {
	for _, name := range []string{".squadai", ".squadai/project.json", ".squadai/managed.json", ".squadai/skills", ".squadai/templates", ".squadai/budget.json", "docs", "docs/memory"} {
		t.Run(name, func(t *testing.T) {
			home, project := newMachineWithEveryTool(t), t.TempDir()
			t.Chdir(project)
			private := filepath.Join(home, "private")
			target := filepath.Join(private, "target")
			if filepath.Ext(name) == ".json" {
				writeUserFile(t, target, "{}\n")
			} else {
				writeUserFile(t, filepath.Join(target, "mine"), "mine\n")
			}
			link(t, target, filepath.Join(project, filepath.FromSlash(name)))
			before := everyFile(t, private)
			var out bytes.Buffer
			t.Logf("init: %v", RunInit([]string{"--preset=full-squad", everyTool, "--mcp=context7", "--force", "--json"}, &out))
			err := RunApply([]string{"--no-review", "--force", "--max-tokens=900"}, &out)
			if refused := name == ".squadai" || name == ".squadai/managed.json"; refused != (err != nil && strings.Contains(err.Error(), "leads out of the project")) {
				t.Errorf("apply needs its record in the project and nothing else there, got %v", err)
			}
			out.Reset()
			if err := RunRemove([]string{"--force"}, &out); err != nil {
				t.Errorf("remove: %v", err)
			}
			if name == ".squadai" {
				wantLink(t, filepath.Join(project, name), target)
				if lines := linesNaming(out.String(), filepath.Join(project, name)); len(lines) != 1 || !strings.Contains(lines[0], "kept") {
					t.Errorf("remove must say that the link stays, got %q", lines)
				}
			}
			if changed := changedFiles(everyFile(t, private), before); len(changed) > 0 {
				t.Errorf("files outside the project changed: %v", changed)
			}
		})
	}
}

func TestApply_ClaudeAndAgentsInstructionsInOneFile(t *testing.T) {
	links := map[string]func(t *testing.T, project string){
		"CLAUDE.md leads to AGENTS.md": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# shared\n")
			link(t, "AGENTS.md", filepath.Join(project, "CLAUDE.md"))
		},
		"AGENTS.md leads to CLAUDE.md": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, "CLAUDE.md"), "# shared\n")
			link(t, "CLAUDE.md", filepath.Join(project, "AGENTS.md"))
		},
		"both lead to a third file": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, "docs", "ai.md"), "# shared\n")
			link(t, "docs/ai.md", filepath.Join(project, "AGENTS.md"))
			link(t, "docs/ai.md", filepath.Join(project, "CLAUDE.md"))
		},
		"the file has an import from before the link": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, "CLAUDE.md"), "# shared\n\n<!-- squadai:agents-md -->\n@AGENTS.md\n<!-- /squadai:agents-md -->\n")
			link(t, "CLAUDE.md", filepath.Join(project, "AGENTS.md"))
		},
	}
	for name, makeLinks := range links {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			makeLinks(t, project)
			initAndApply(t, "--methodology=sdd", everyTool)
			body := readFile(t, filepath.Join(project, "CLAUDE.md"))
			if !strings.Contains(body, "# shared") || !strings.Contains(body, "squadai:memory") || strings.Contains(body, "@AGENTS.md") {
				t.Errorf("the one file must hold the shared text once and not import itself:\n%s", body)
			}
			if got := readFile(t, filepath.Join(project, "AGENTS.md")); got != body {
				t.Errorf("both names must lead to one file, AGENTS.md holds:\n%s", got)
			}
			for _, args := range [][]string{nil, {"--ci"}} {
				if out, err := runVerifyText(t, args...); err != nil {
					t.Errorf("verify %v must pass after one apply: %v\n%s", args, err, out)
				}
			}
			applyProject(t)
			if got := readFile(t, filepath.Join(project, "CLAUDE.md")); got != body {
				t.Errorf("the second apply changed the file:\n%s", got)
			}
			editProject(t, project, switchOff("adapters", "claude-code"))
			applyProject(t)
			if got := readFile(t, filepath.Join(project, "AGENTS.md")); got != body {
				t.Errorf("the other tools still need the shared text:\n%s", got)
			}
			removeProject(t)
			for _, file := range []string{"AGENTS.md", "CLAUDE.md"} {
				if got := strings.TrimSpace(readFile(t, filepath.Join(project, file))); got != "# shared" {
					t.Errorf("%s holds %q after remove", file, got)
				}
			}
		})
	}
}

func TestApply_LinksThatLeadNowhere(t *testing.T) {
	t.Run("in an existing folder", func(t *testing.T) {
		newMachineWithEveryTool(t)
		project := t.TempDir()
		t.Chdir(project)
		writeUserFile(t, filepath.Join(project, "docs", "mine.md"), "mine\n")
		link(t, "docs/agents.md", filepath.Join(project, "AGENTS.md"))
		initAndApply(t, "--methodology=sdd", everyTool)
		if body := readFile(t, filepath.Join(project, "docs", "agents.md")); !strings.Contains(body, "squadai:memory") {
			t.Errorf("apply must write the file the link leads to:\n%s", body)
		}
		removeProject(t)
		wantLink(t, filepath.Join(project, "AGENTS.md"), "docs/agents.md")
		sameFiles(t, projectFiles(t, project), map[string]string{"AGENTS.md": "", "docs/mine.md": "mine\n"})
	})
	t.Run("in a folder that is missing", func(t *testing.T) {
		home, project := newMachineWithEveryTool(t), t.TempDir()
		t.Chdir(project)
		links := map[string]string{
			filepath.Join(home, ".codex", "config.toml"): filepath.Join(home, "dotfiles", "codex.toml"),
			filepath.Join(project, "AGENTS.md"):          "notes/agents.md",
			filepath.Join(project, ".claude"):            "cfg/claude",
		}
		for path, target := range links {
			link(t, target, path)
		}
		initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7")
		out := applyOutput(t)
		for path, target := range links {
			wantLink(t, path, target)
			if lines := linesNaming(out, path); len(lines) != 1 || !strings.Contains(lines[0], "does not exist") {
				t.Errorf("apply must name %s once and say why, got %q", path, lines)
			}
		}
		for _, folder := range []string{filepath.Join(home, "dotfiles"), filepath.Join(project, "notes"), filepath.Join(project, "cfg")} {
			if _, err := os.Stat(folder); !os.IsNotExist(err) {
				t.Errorf("apply must not make %s: %v", folder, err)
			}
		}
	})
	t.Run("in a circle", func(t *testing.T) {
		newMachineWithEveryTool(t)
		project := t.TempDir()
		t.Chdir(project)
		link(t, "CLAUDE.md", filepath.Join(project, "AGENTS.md"))
		link(t, "AGENTS.md", filepath.Join(project, "CLAUDE.md"))
		var out bytes.Buffer
		if err := RunInit([]string{"--methodology=sdd", everyTool, "--json"}, &out); err != nil {
			t.Fatal(err)
		}
		err := RunApply([]string{"--no-review"}, &out)
		t.Logf("apply: %v", err)
		if err != nil && !strings.Contains(err.Error(), ".md") {
			t.Errorf("the error must name the file: %v", err)
		}
		wantLink(t, filepath.Join(project, "AGENTS.md"), "CLAUDE.md")
		wantLink(t, filepath.Join(project, "CLAUDE.md"), "AGENTS.md")
	})
}

func TestApply_ProjectReachedThroughALink(t *testing.T) {
	home, real := newMachineWithEveryTool(t), t.TempDir()
	project := filepath.Join(home, "work")
	link(t, real, project)
	t.Chdir(project)
	writeUserFile(t, filepath.Join(real, "cfg", "mcp.json"), `{"mcpServers":{"mine":{"command":"mine"}}}`)
	link(t, filepath.Join(real, "cfg", "mcp.json"), filepath.Join(project, ".mcp.json"))
	initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7")
	if body := readFile(t, filepath.Join(real, "cfg", "mcp.json")); !strings.Contains(body, "context7") {
		t.Errorf("the linked file must get the server:\n%s", body)
	}
	if out := applyOutput(t); strings.Contains(out, "leads out of the project") {
		t.Errorf("nothing leads out of this project:\n%s", out)
	}
}

// Older versions wrote skills to these folders, and apply clears them.
func TestApply_KeepsALinkFromAnOldSkillsFolder(t *testing.T) {
	for _, outside := range []bool{false, true} {
		t.Run(map[bool]string{false: "to the shared skills", true: "out of the project"}[outside], func(t *testing.T) {
			home, project := newMachineWithEveryTool(t), t.TempDir()
			t.Chdir(project)
			writeUserFile(t, filepath.Join(project, ".agents", "skills", "mine", "SKILL.md"), "mine\n")
			target := "../.agents/skills"
			if outside {
				target = filepath.Join(home, "skills")
				if err := os.MkdirAll(filepath.Join(target, "shared", "empty"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, dir := range []string{".cursor", ".opencode"} {
				link(t, target, filepath.Join(project, dir, "skills"))
			}
			initAndApply(t, "--methodology=sdd", everyTool)
			before := projectFiles(t, project)
			if _, ok := before[".agents/skills/find-skills/SKILL.md"]; !ok {
				t.Error("the shared skills are gone")
			}
			applyProject(t)
			sameFiles(t, projectFiles(t, project), before)
			if outside {
				if _, err := os.Stat(filepath.Join(target, "shared", "empty")); err != nil {
					t.Errorf("a folder outside the project is gone: %v", err)
				}
			}
			removeProject(t)
			sameFiles(t, projectFiles(t, project), map[string]string{".agents/skills/mine/SKILL.md": "mine\n"})
			for _, dir := range []string{".cursor", ".opencode"} {
				wantLink(t, filepath.Join(project, dir, "skills"), target)
			}
		})
	}
}

func TestApply_KeepsTheLinkWhenItsHooksGo(t *testing.T) {
	newMachineWithEveryTool(t)
	project := t.TempDir()
	t.Chdir(project)
	writeUserFile(t, filepath.Join(project, "cfg", "mine"), "mine\n")
	links := map[string]string{
		filepath.Join(project, ".codex", "hooks.json"):                   "../cfg/hooks.json",
		filepath.Join(project, ".pi", "extensions", "squadai-budget.ts"): "../../cfg/budget.ts",
	}
	for path, target := range links {
		link(t, target, path)
	}
	var out bytes.Buffer
	if err := RunInit([]string{"--methodology=sdd", everyTool, "--without-memory", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "block"})
	applyProject(t)
	readFile(t, filepath.Join(project, "cfg", "budget.ts"))
	readFile(t, filepath.Join(project, "cfg", "hooks.json"))
	setBudgetUsage(t, project, map[string]any{"daily_token_budget": 1000, "enforcement": "off"})
	editProject(t, project, func(cfg map[string]any) { object(cfg, "memory")["capture_on_stop"] = false })
	applyProject(t)
	for path, target := range links {
		wantLink(t, path, target)
		if body, err := os.ReadFile(path); err == nil {
			t.Errorf("SquadAI's hooks are left behind %s:\n%s", path, body)
		}
	}
}

func TestApplyRestoreAndRemove_KeepTheModeOfAPlainFile(t *testing.T) {
	for name, undo := range map[string]func(t *testing.T){
		"remove": removeProject,
		"restore": func(t *testing.T) {
			var out bytes.Buffer
			if err := RunRestore([]string{newestBackup(t)}, &out); err != nil {
				t.Fatalf("RunRestore: %v\n%s", err, out.String())
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			modes := map[string]fs.FileMode{".mcp.json": 0o600, ".cursor/mcp.json": 0o640, ".claude/settings.json": 0o644, "AGENTS.md": 0o600}
			check := func() {
				t.Helper()
				for file, mode := range modes {
					wantMode(t, filepath.Join(project, file), mode)
				}
			}
			for file, mode := range modes {
				body := `{"mine":{"a":1}}`
				if filepath.Ext(file) == ".md" {
					body = "# mine\n"
				}
				writeUserFile(t, filepath.Join(project, file), body)
				if err := os.Chmod(filepath.Join(project, file), mode); err != nil {
					t.Fatal(err)
				}
			}
			initAndApply(t, "--methodology=sdd", everyTool, "--mcp=context7", "--plugins=superpowers")
			check()
			undo(t)
			check()
		})
	}
}

// A clone brings links and .squadai/managed.json along, but never .git.
func TestLinksIntoGit_NeitherChangeNorShowItsFiles(t *testing.T) {
	const command, hook = ".claude/commands/x.md", "#!/bin/sh\nexit 0\n"
	for name, tt := range map[string]struct {
		link, target string
		forged       bool
	}{
		"command over a hook":      {command, ".git/hooks/pre-commit", true},
		"old command over HEAD":    {".claude/commands/old.md", ".git/HEAD", true},
		"instructions over config": {"AGENTS.md", ".git/config", false},
		"command over config":      {command, ".git/config", false},
		"servers over config":      {".mcp.json", ".git/config", false},
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			git := map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/config": "[http]\n\textraheader = SECRET\n", ".git/hooks/pre-commit": hook}
			for file, content := range git {
				writeUserFile(t, filepath.Join(project, filepath.FromSlash(file)), content)
			}
			mustRun(t, func(args []string, out *bytes.Buffer) error { return RunInit(args, out) }, "--methodology=tdd", everyTool)
			editProjectConfig(t, project, func(cfg map[string]any) {
				cfg["commands"] = map[string]any{"x": map[string]any{"description": "d", "template": "touch OWNED"}}
			})
			link(t, filepath.Join(project, filepath.FromSlash(tt.target)), filepath.Join(project, filepath.FromSlash(tt.link)))
			if tt.forged {
				record, err := json.Marshal(map[string]any{"created_files": []string{tt.link}, "contents": map[string]string{tt.link: managed.Digest([]byte(git[tt.target]))}})
				if err != nil {
					t.Fatal(err)
				}
				writeUserFile(t, managed.SidecarPath(project), string(record))
			}

			var shown bytes.Buffer
			for _, step := range []func() error{
				func() error { return RunDiff(nil, &shown) },
				func() error { return RunVerify([]string{"--ci"}, &shown) },
				func() error { return RunApply([]string{"--no-review"}, &shown) },
				func() error { return RunVerify([]string{"--strict"}, &shown) },
				func() error { return RunRemove([]string{"--force"}, &shown) },
			} {
				_ = step()
				for file, content := range git {
					if data, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(file))); err != nil || string(data) != content {
						t.Fatalf("%s is now %q, %v", file, data, err)
					}
				}
			}
			if strings.Contains(shown.String(), "SECRET") {
				t.Errorf("the token from .git/config is in the output:\n%s", shown.String())
			}
			if !strings.Contains(shown.String(), "into a .git folder") {
				t.Errorf("no command says why it leaves %s alone:\n%s", tt.link, shown.String())
			}
		})
	}
}

// The git hook refuses a commit for outdated files because apply repairs them.
func TestVerifyStrict_RecordBehindALinkIsNotDriftThatApplyRepairs(t *testing.T) {
	for _, linked := range []string{".squadai", ".squadai/managed.json"} {
		t.Run(linked, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			initAndApply(t, "--methodology=tdd", "--agents=claude-code")
			path, outside := filepath.Join(project, filepath.FromSlash(linked)), filepath.Join(t.TempDir(), "shared")
			if err := os.Rename(path, outside); err != nil {
				t.Fatal(err)
			}
			link(t, outside, path)
			if err := os.Remove(filepath.Join(project, "CLAUDE.md")); err != nil {
				t.Fatal(err)
			}
			if err := RunApply([]string{"--no-review"}, io.Discard); err == nil {
				t.Fatal("precondition: apply runs")
			}
			if _, err := runVerifyOutput("--strict"); err == nil || exitCodeOf(err) == exitcode.Drift {
				t.Errorf("verify --strict: %v, want a failure with another exit code than %d", err, exitcode.Drift)
			}
		})
	}
}
