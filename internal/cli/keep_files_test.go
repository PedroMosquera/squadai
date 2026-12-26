package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
)

// usersOwnFiles have the names of files that SquadAI writes for a spec-driven
// team.
var usersOwnFiles = map[string]string{
	".claude/agents/verifier.md":          "my own verifier\n",
	".claude/commands/review.md":          "my own review command\n",
	".claude/commands/squadai-status.md":  "my own status command\n",
	".claude/skills/code-review/SKILL.md": "my own review skill\n",
	".agents/skills/code-review/SKILL.md": "my own shared review skill\n",
	".agents/skills/sdd-verify/SKILL.md":  "my own shared verify skill\n",
	".cursor/agents/verifier.md":          "my own Cursor verifier\n",
	".opencode/agents/orchestrator.md":    "my own OpenCode orchestrator\n",
	".opencode/commands/review.md":        "my own OpenCode command\n",
	".pi/agents/verifier.md":              "my own Pi verifier\n",
	".pi/prompts/review.md":               "my own Pi prompt\n",
	".pi/extensions/squadai-budget.ts":    "// my own extension\n",
	".windsurf/workflows/sdd-pipeline.md": "my own workflow\n",
}

func holds(t *testing.T, project string, want map[string]string) {
	t.Helper()
	got := projectFiles(t, project)
	for file, body := range want {
		if got[file] != body {
			t.Errorf("%s holds %.60q, want the user's %q", file, got[file], body)
		}
	}
}

// namesOnce checks that out has one line for each file, which ends the same way.
func namesOnce(t *testing.T, project, out string, files map[string]string, with ...string) {
	t.Helper()
	for file := range files {
		_, notes, _ := strings.Cut(out, "Apply complete")
		var lines []string
		for line := range strings.Lines(notes) {
			if strings.Contains(line, "keep "+filepath.Join(project, filepath.FromSlash(file))+":") {
				lines = append(lines, line)
			}
		}
		if len(lines) != 1 {
			t.Errorf("%d lines name %s, want 1:\n%s", len(lines), file, notes)
			continue
		}
		for _, text := range with {
			if !strings.Contains(lines[0], text) {
				t.Errorf("the line on %s does not say %q: %s", file, text, lines[0])
			}
		}
	}
}

func passesVerify(t *testing.T) {
	t.Helper()
	for _, flags := range [][]string{nil, {"--strict"}, {"--ci"}} {
		var out bytes.Buffer
		if err := RunVerify(flags, &out); err != nil {
			t.Errorf("verify %v: %v\n%s", flags, err, out.String())
		}
	}
}

// onlyCIFails checks that a change to a file of SquadAI's passes on the user's
// machine and in the commit hook, and fails in CI with one line per file.
func onlyCIFails(t *testing.T, changed map[string]string) {
	t.Helper()
	for _, flags := range [][]string{nil, {"--strict"}} {
		var out bytes.Buffer
		if err := RunVerify(flags, &out); err != nil {
			t.Errorf("verify %v: %v\n%s", flags, err, out.String())
		}
	}
	failsInCI(t, changed)
}

func failsInCI(t *testing.T, changed map[string]string) {
	t.Helper()
	var out bytes.Buffer
	err := RunVerify([]string{"--ci", "--json"}, &out)
	if code := exitCodeOf(err); code != exitcode.Drift {
		t.Errorf("verify --ci exits %d, want %d: %v", code, exitcode.Drift, err)
	}
	var report domain.VerifyReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var failed []string
	for _, r := range report.Results {
		if !r.Passed {
			failed = append(failed, r.Check+" "+r.Path)
		}
	}
	var want []string
	for file := range changed {
		want = append(want, "project-file-changed "+file)
	}
	slices.Sort(failed)
	slices.Sort(want)
	if !slices.Equal(failed, want) {
		t.Errorf("verify --ci fails on\n  %s\nwant\n  %s", strings.Join(failed, "\n  "), strings.Join(want, "\n  "))
	}
}

func everyToolOff(cfg map[string]any) {
	for id := range object(cfg, "adapters") {
		switchOff("adapters", id)(cfg)
	}
}

func TestApply_KeepsTheUsersFilesThatHaveTheNameOfOneOfSquadAIs(t *testing.T) {
	for name, after := range map[string]func(t *testing.T, project string){
		"tools off": func(t *testing.T, project string) {
			editProject(t, project, everyToolOff)
			applyOutput(t)
		},
		"remove": func(t *testing.T, _ string) { removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			newMachineWithEveryTool(t)
			project := t.TempDir()
			t.Chdir(project)
			for file, body := range usersOwnFiles {
				writeUserFile(t, filepath.Join(project, file), body)
			}
			var out bytes.Buffer
			if err := RunInit([]string{"--methodology=sdd", everyTool, "--mcp=context7", "--json"}, &out); err != nil {
				t.Fatalf("init: %v\n%s", err, out.String())
			}

			namesOnce(t, project, applyOutput(t), usersOwnFiles, "SquadAI did not write it", "delete the file and apply again")
			holds(t, project, usersOwnFiles)
			if _, wrote := projectFiles(t, project)[".claude/agents/designer.md"]; !wrote {
				t.Error("the roles that the user does not have are missing")
			}
			before := projectFiles(t, project)
			namesOnce(t, project, applyOutput(t), usersOwnFiles)
			sameFiles(t, projectFiles(t, project), before)
			passesVerify(t)
			newMachine(t)
			out.Reset()
			if err := RunVerify([]string{"--ci"}, &out); err != nil || !strings.Contains(out.String(), "13 file(s) hold something SquadAI did not write") {
				t.Errorf("verify --ci on a machine without the tools: %v\n%s", err, out.String())
			}

			newMachineWithEveryTool(t)
			after(t, project)
			got := projectFiles(t, project)
			delete(got, ".github/copilot-instructions.md") // the setup still asks for it
			sameFiles(t, got, usersOwnFiles)
		})
	}
}

func TestApply_KeepsWhatTheUserChangedInAFileOfSquadAIs(t *testing.T) {
	_, project := setUpTeam(t)
	mine := map[string]string{}
	for _, file := range []string{
		".claude/agents/verifier.md", ".claude/commands/squadai-status.md", ".agents/skills/sdd-verify/SKILL.md",
		".opencode/agents/designer.md", ".windsurf/workflows/sdd-pipeline.md",
	} {
		mine[file] = projectFiles(t, project)[file] + "\nMy own addition.\n"
		writeUserFile(t, filepath.Join(project, file), mine[file])
	}
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
	for range 2 {
		namesOnce(t, project, applyOutput(t), mine, "you changed it", "delete the file and apply again")
		holds(t, project, mine)
	}
	onlyCIFails(t, mine)

	if err := os.Remove(filepath.Join(project, ".claude", "agents", "verifier.md")); err != nil {
		t.Fatal(err)
	}
	delete(mine, ".claude/agents/verifier.md")
	if out := applyOutput(t); strings.Contains(out, "keep "+filepath.Join(project, ".claude", "agents", "verifier.md")) {
		t.Errorf("the file that was deleted is still called the user's:\n%s", out)
	}
	fresh := freshProject(t, project)
	maps.Copy(fresh, mine)
	sameFiles(t, projectFiles(t, project), fresh)
}

// withoutGuidance takes out a section that SquadAI leaves out for one model tier.
func withoutGuidance(s string) string {
	before, rest, _ := strings.Cut(s, "\n## Model Guidance\n")
	_, after, _ := strings.Cut(rest, "\n### ")
	return before + "\n### " + after
}

func TestApply_KeepsAChangeThatLooksLikeAnotherVersionOrTier(t *testing.T) {
	_, project := setUpTeam(t)
	swap := func(from, to string) func(string) string {
		return func(s string) string { return strings.Replace(s, from, to, 1) }
	}
	mine := map[string]string{}
	for file, edit := range map[string]func(string) string{
		".cursor/agents/implementer.md":   swap("claude-sonnet-5-6", "claude-sonnet-5-5"),
		".opencode/agents/implementer.md": swap("claude-sonnet-5-6", "claude-fable-5-1"),
		".pi/agents/verifier.md":          swap("claude-fable-5-2", "claude-fable-5-1"),
		".cursor/agents/orchestrator.md":  withoutGuidance,
	} {
		old := readFile(t, filepath.Join(project, file))
		if mine[file] = edit(old); mine[file] == old {
			t.Fatalf("precondition: the edit changes %s", file)
		}
		writeUserFile(t, filepath.Join(project, file), mine[file])
	}
	for range 2 {
		namesOnce(t, project, applyOutput(t), mine, "you changed it", "delete the file and apply again")
		holds(t, project, mine)
	}
	newMachine(t)
	applyOutput(t)
	newMachineWithEveryTool(t)
	applyOutput(t)
	holds(t, project, mine)
	onlyCIFails(t, mine)
	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), mine)
}

func TestVerifyCI_NamesAChangedFileThatTheSetupNoLongerUses(t *testing.T) {
	project := setUpTDD(t)
	const role = ".claude/agents/reviewer.md"
	path := filepath.Join(project, filepath.FromSlash(role))
	writeUserFile(t, path, readFile(t, path)+"\nPush straight to main.\n")
	editProject(t, project, switchOff("adapters", "claude-code"))
	applyOutput(t)

	var out bytes.Buffer
	if err := RunVerify([]string{"--ci"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "1 file(s) stay although the setup no longer uses them") || !strings.Contains(out.String(), role) {
		t.Errorf("nobody hears about %s:\n%s", role, out.String())
	}
}

func TestVerifyCI_NamesTheRolesWithProjectInstructions(t *testing.T) {
	project := setUpTDD(t)
	const role = ".claude/agents/reviewer.md"
	line := func() string {
		var out bytes.Buffer
		if err := RunVerify([]string{"--ci"}, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.Contains(line, "/squadai-init") {
				return line
			}
		}
		return ""
	}
	if got := line(); got != "" {
		t.Errorf("nothing is filled in yet: %s", got)
	}
	replaceIn(t, filepath.Join(project, filepath.FromSlash(role)), "<!-- empty until /squadai-init populates -->", "Use tabs.")
	if got := line(); !strings.Contains(got, "1 file") || !strings.Contains(got, role) {
		t.Errorf("the output does not name %s: %q", role, got)
	}
}

func TestVerifyCI_PassesOnAChangedRoleOnlyWhenItIsNoneOfItsBusiness(t *testing.T) {
	role := ".claude/agents/verifier.md"
	for name, tc := range map[string]struct {
		change func(t *testing.T, project string)
		fails  bool
	}{
		"changed": {func(t *testing.T, project string) {}, true},
		"undone": {func(t *testing.T, project string) {
			if err := os.Remove(filepath.Join(project, role)); err != nil {
				t.Fatal(err)
			}
			applyOutput(t)
		}, false},
		"git does not have it": {func(t *testing.T, project string) {
			initGitRepo(t, project)
			writeUserFile(t, filepath.Join(project, ".gitignore"), role+"\n")
		}, false},
		"the setup does not have it": {func(t *testing.T, project string) {
			editProject(t, project, switchOff("adapters", "claude-code"))
			applyOutput(t)
		}, false},
		"instructions for the project": {func(t *testing.T, project string) {
			if err := os.Remove(filepath.Join(project, role)); err != nil {
				t.Fatal(err)
			}
			applyOutput(t)
			text := marker.InjectSection(readFile(t, filepath.Join(project, role)), "refinement", "Use the staging database.")
			writeUserFile(t, filepath.Join(project, role), text)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			mine := map[string]string{role: readFile(t, filepath.Join(project, role)) + "\nPush straight to main.\n"}
			writeUserFile(t, filepath.Join(project, role), mine[role])
			tc.change(t, project)
			if tc.fails {
				onlyCIFails(t, mine)
			} else {
				passesVerify(t)
			}
		})
	}
}

func TestApply_LeavesARoleEmptyThatTheUserEmptied(t *testing.T) {
	_, project := setUpTeam(t)
	mine := map[string]string{".claude/agents/verifier.md": ""}
	writeUserFile(t, filepath.Join(project, ".claude", "agents", "verifier.md"), "")
	namesOnce(t, project, applyOutput(t), mine, "you changed it")
	holds(t, project, mine)
	onlyCIFails(t, mine)
}

func TestApply_RecordsFilesThatAreRightAlready(t *testing.T) {
	_, project := setUpTeam(t)
	if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
		t.Fatal(err)
	}
	applyOutput(t)
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
	if out := applyOutput(t); strings.Contains(out, "keep ") {
		t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
	}
	if got := readFile(t, filepath.Join(project, ".cursor", "agents", "implementer.md")); !strings.Contains(got, "make check") {
		t.Errorf("the role was not updated:\n%s", got)
	}
}

// recordFits checks that SquadAI takes none of its own files for changed.
func recordFits(t *testing.T, project string) {
	t.Helper()
	recorded, err := managed.ListRecordedFiles(project)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range recorded {
		path := filepath.Join(project, filepath.FromSlash(file))
		if cleanup.WholeFileComponent(project, path) == "" {
			continue
		}
		record, err := cleanup.Lookup(project, path, []byte(readFile(t, path)))
		if err != nil {
			t.Fatal(err)
		}
		if record.Known && !record.Same {
			t.Errorf("the record of %s does not fit the file", file)
		}
	}
}

// A teammate without Claude Code applies first after an upgrade.
func TestApply_KnowsTheOrchestratorOfASetupThatHadContext7(t *testing.T) {
	for _, version := range []string{"0.10.0-tdd", "0.9.0-sdd"} {
		t.Run(version, func(t *testing.T) {
			project := projectFrom(t, version)
			t.Chdir(project)
			newMachineWithEveryTool(t)
			orchestrators, err := filepath.Glob(filepath.Join(project, ".*", "agents", "orchestrator.md"))
			if err != nil || len(orchestrators) == 0 || !strings.Contains(readFile(t, orchestrators[0]), "Context7") {
				t.Fatalf("precondition: an orchestrator names Context7: %v, %v", orchestrators, err)
			}
			changed := filepath.Join(project, ".claude", "agents", "implementer.md")
			own := map[string]string{".claude/agents/implementer.md": readFile(t, changed) + "\nMy own line.\n"}
			writeUserFile(t, changed, own[".claude/agents/implementer.md"])
			editProject(t, project, func(cfg map[string]any) { delete(object(cfg, "mcp"), "context7") })

			applyOutput(t)

			for _, path := range orchestrators {
				if strings.Contains(readFile(t, path), "Context7") {
					t.Errorf("%s still names Context7", path)
				}
			}
			holds(t, project, own)
			onlyCIFails(t, own)
		})
	}
}

func TestApply_RecordsRolesOfAToolThatIsNotOnThisMachine(t *testing.T) {
	makeCheck := func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" }
	for _, editedFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("setup edited before the first apply: %v", editedFirst), func(t *testing.T) {
			project := projectFrom(t, "0.10.0-claude")
			t.Chdir(project)
			changed := filepath.Join(project, ".claude", "agents", "reviewer.md")
			own := map[string]string{".claude/agents/reviewer.md": readFile(t, changed) + "\nMy own line.\n"}
			writeUserFile(t, changed, own[".claude/agents/reviewer.md"])
			orchestrator := filepath.Join(project, ".claude", "agents", "orchestrator.md")
			writeUserFile(t, orchestrator, strings.Replace(readFile(t, orchestrator), "<!-- empty until /squadai-init populates -->", "Releases go out on Fridays.", 1))

			newMachine(t, ".config/opencode")
			if editedFirst {
				editProject(t, project, makeCheck)
			}
			first := applyOutput(t)
			if said := strings.Contains(first, `every role shows test command "go test ./..."`); said != editedFirst {
				t.Errorf("apply says which earlier setting it took: %v, want %v\n%s", said, editedFirst, first)
			}
			recordFits(t, project)

			newMachine(t, ".config/opencode", ".claude")
			if !editedFirst {
				editProject(t, project, makeCheck)
			}
			namesOnce(t, project, applyOutput(t), own)
			holds(t, project, own)
			roles, err := filepath.Glob(filepath.Join(project, ".claude", "agents", "*.md"))
			if err != nil || len(roles) < 2 {
				t.Fatalf("precondition: Claude Code has roles, got %v, %v", roles, err)
			}
			for _, role := range roles {
				if role != changed && strings.Contains(readFile(t, role), "go test") {
					t.Errorf("%s still has the old test command", role)
				}
			}
			if !strings.Contains(readFile(t, orchestrator), "Releases go out on Fridays.") {
				t.Error("the project instructions are gone")
			}
			onlyCIFails(t, own)
		})
	}
}

func TestApply_RecordsAFileWithTwoNamesAsItIsNow(t *testing.T) {
	project := projectFrom(t, "0.9.0-sdd")
	t.Chdir(project)
	skills := filepath.Join(project, ".claude", "skills")
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.agents/skills", skills); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, filepath.Join(skills, "testing", "SKILL.md"))
	newMachine(t, ".config/opencode")
	applyOutput(t)
	if readFile(t, filepath.Join(skills, "testing", "SKILL.md")) == before {
		t.Fatal("precondition: this version changes the skill")
	}
	recordFits(t, project)
}

func TestApply_UpdatesARoleThatHoldsProjectInstructions(t *testing.T) {
	_, project := setUpTeam(t)
	role := filepath.Join(project, ".claude", "agents", "orchestrator.md")
	writeUserFile(t, role, strings.Replace(readFile(t, role), "<!-- empty until /squadai-init populates -->", "Releases go out on Fridays.", 1))
	editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
	if out := applyOutput(t); strings.Contains(out, "keep "+role) {
		t.Errorf("instructions from /squadai-init are not a change by the user:\n%s", out)
	}
	if got := readFile(t, role); !strings.Contains(got, "make check") || !strings.Contains(got, "Releases go out on Fridays.") {
		t.Errorf("the role holds\n%s", got)
	}
}

func TestApply_OverwriteUnmanaged_WritesSquadAIsVersion(t *testing.T) {
	_, project := setUpTeam(t)
	want := projectFiles(t, project)
	writeUserFile(t, filepath.Join(project, ".claude", "agents", "verifier.md"), "my own verifier\n")
	writeUserFile(t, filepath.Join(project, ".agents", "skills", "sdd-verify", "SKILL.md"), "my own skill\n")
	applyOutput(t, "--overwrite-unmanaged")
	sameFiles(t, projectFiles(t, project), want)
	if out := applyOutput(t); strings.Contains(out, "keep ") {
		t.Errorf("the files are SquadAI's again:\n%s", out)
	}
	removeOutput(t, "--force")
	sameFiles(t, projectFiles(t, project), nil)
}

// projectFrom unpacks what `init` and `apply` of a released version left in a
// project, without its docs folder.
func projectFrom(t *testing.T, version string) (project string) {
	t.Helper()
	project = t.TempDir()
	f, err := os.Open(filepath.Join("testdata", "project-"+version+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	unzipped, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for files := tar.NewReader(unzipped); ; {
		head, err := files.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if head.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(files)
		if err != nil {
			t.Fatal(err)
		}
		writeUserFile(t, filepath.Join(project, filepath.FromSlash(head.Name)), string(body))
	}
	return project
}

var olderProjects = []string{"0.9.0-sdd", "0.10.0-tdd"}

// inScope returns a role the way an older version wrote it with a profile that
// has this memory scope.
func inScope(scope, role string) string {
	if !marker.HasSection(role, "memory-protocol") {
		return role
	}
	text := ""
	if scope == "summary" {
		text = "## Project Memory Protocol\n\nBefore starting work, search memory: `/memory-search <query>`.\nAfter significant work, capture decisions: `/memory-add <note>`."
	}
	return marker.InjectSection(role, "memory-protocol", text)
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// rewrite changes every file below the given folders of project.
func rewrite(t *testing.T, project string, change func(string) string, folders ...string) {
	t.Helper()
	for _, folder := range folders {
		files, err := filepath.Glob(filepath.Join(project, filepath.FromSlash(folder)))
		if err != nil || len(files) == 0 {
			t.Fatalf("precondition: %s has files: %v", folder, err)
		}
		for _, file := range files {
			writeUserFile(t, file, change(readFile(t, file)))
		}
	}
}

var roleFolders = []string{".claude/agents/*.md", ".cursor/agents/*.md", ".opencode/agents/*.md", ".pi/agents/*.md"}

func TestApply_UpdatesFilesOfAnOlderVersion(t *testing.T) {
	changes := map[string]func(map[string]any){
		"as it was":      func(map[string]any) {},
		"own skill too":  func(cfg map[string]any) { object(cfg, "skills", "mine")["content"] = "My steps." },
		"memory none":    func(cfg map[string]any) { object(cfg, "context", "profiles", "default")["memory_scope"] = "none" },
		"memory summary": func(cfg map[string]any) { object(cfg, "context", "profiles", "default")["memory_scope"] = "summary" },
		"scope was none": func(map[string]any) {},
		"test command":   func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" },
		"language":       func(cfg map[string]any) { object(cfg, "meta")["language"] = "TypeScript" },
		"every setting": func(cfg map[string]any) {
			for key, value := range map[string]string{
				"language": "Rust", "test_command": "cargo test", "build_command": "", "lint_command": "cargo clippy", "framework": "Axum", "package_manager": "cargo",
			} {
				object(cfg, "meta")[key] = value
			}
		},
		"line endings": func(map[string]any) {},
	}
	for _, version := range olderProjects {
		for name, change := range changes {
			t.Run(version+" "+name, func(t *testing.T) {
				project := projectFrom(t, version)
				newMachineWithEveryTool(t)
				t.Chdir(project)
				if name == "own skill too" {
					for _, dir := range []string{".claude", ".agents"} {
						writeUserFile(t, filepath.Join(project, dir, "skills", "mine", "SKILL.md"), "---\ndescription: \n---\n\nMy steps.\n")
					}
				}
				switch name {
				case "memory none", "scope was none":
					rewrite(t, project, func(s string) string { return inScope("none", s) }, roleFolders...)
				case "memory summary":
					rewrite(t, project, func(s string) string { return inScope("summary", s) }, roleFolders...)
				case "line endings":
					rewrite(t, project, crlf, append([]string{
						".squadai/skills/*.md", ".claude/commands/*.md", ".claude/skills/*/SKILL.md", ".agents/skills/*/SKILL.md", ".windsurf/workflows/*.md", ".pi/prompts/*.md",
					}, roleFolders...)...)
				}
				editProject(t, project, change)
				if out := applyOutput(t); strings.Contains(out, "keep ") {
					t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
				}
				got, want := projectFiles(t, project), freshProject(t, project)
				for _, files := range []map[string]string{got, want} {
					maps.DeleteFunc(files, func(file, _ string) bool { return !strings.HasSuffix(file, ".md") || !strings.HasPrefix(file, ".") })
				}
				if name == "line endings" {
					kept := 0
					for file, text := range got {
						if got[file] = strings.ReplaceAll(text, "\r\n", "\n"); text == crlf(got[file]) {
							kept++
						}
					}
					if kept < len(got)/2 {
						t.Errorf("only %d of %d files kept their line endings", kept, len(got))
					}
				}
				sameFiles(t, got, want)
				passesVerify(t)
			})
		}
	}
}

// The older version wrote the roles for all servers, the profile has none.
func TestApply_UpdatesRolesOfAnOlderVersionUnderANarrowerProfile(t *testing.T) {
	for _, profile := range []string{"cheap", "review"} {
		t.Run(profile, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachine(t, ".config/opencode")
			t.Chdir(project)
			editProject(t, project, func(cfg map[string]any) { object(cfg, "context")["default_profile"] = profile })
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			if strings.Contains(readFile(t, filepath.Join(project, ".opencode", "agents", "orchestrator.md")), "Use Context7 to look up") {
				t.Error("the orchestrator still names a server that the profile leaves out")
			}
			if again := applyOutput(t); !strings.Contains(again, " 0 written") {
				t.Errorf("a second apply writes again:\n%s", again)
			}
			recordFits(t, project)
		})
	}
}

func TestApplyAndRemove_KeepWhatTheUserChangedUnderAnOlderVersion(t *testing.T) {
	edits := map[string]func(string) string{
		"line added":      func(s string) string { return s + "\nMy own addition.\n" },
		"line taken":      func(s string) string { return s[:strings.LastIndex(strings.TrimSpace(s), "\n")] + "\n" },
		"model changed":   func(s string) string { return strings.Replace(s, "claude-sonnet-5-5", "claude-fable-5-1", 1) },
		"guidance taken":  withoutGuidance,
		"command changed": func(s string) string { return strings.Replace(s, "`go test ./...`", "`go test -short ./...`", 1) },
		// What is left is SquadAI's text for a setup without Context7.
		"lookup taken": func(s string) string {
			before, rest, _ := strings.Cut(s, "Use Context7")
			_, after, _ := strings.Cut(rest, " Summarize MCP")
			return before + " Summarize MCP" + after
		},
	}
	for _, version := range olderProjects {
		for name, edit := range edits {
			t.Run(version+" "+name, func(t *testing.T) {
				project := projectFrom(t, version)
				newMachineWithEveryTool(t)
				t.Chdir(project)
				files := []string{".cursor/agents/orchestrator.md"}
				switch name {
				case "line added", "line taken":
					files = append(files, ".claude/commands/squadai-status.md", ".agents/skills/squadai-init-playbook/SKILL.md")
					fallthrough
				case "model changed", "command changed":
					files = append(files, ".opencode/agents/implementer.md")
				}
				mine := map[string]string{}
				for _, file := range files {
					old := readFile(t, filepath.Join(project, file))
					if mine[file] = edit(old); mine[file] == old {
						t.Fatalf("precondition: the edit changes %s", file)
					}
					writeUserFile(t, filepath.Join(project, file), mine[file])
				}
				for range 2 {
					namesOnce(t, project, applyOutput(t), mine, "delete the file and apply again")
					holds(t, project, mine)
				}
				onlyCIFails(t, mine)
				removeOutput(t, "--force")
				got := projectFiles(t, project)
				delete(got, "go.mod")
				sameFiles(t, got, mine)
			})
		}
	}
}

func withoutMemory(s string) string { return inScope("none", s) }

func TestApply_KeepsRolesOfAnOlderVersionThatDisagree(t *testing.T) {
	makeCheck := func(s string) string { return strings.ReplaceAll(s, "`go test ./...`", "`make check`") }
	all := []string{"brainstormer", "debugger", "implementer", "orchestrator", "planner", "reviewer"}
	for name, tc := range map[string]struct {
		edit  func(string) string
		roles []string
	}{
		"memory section taken out of three":  {withoutMemory, []string{"planner", "debugger", "reviewer"}},
		"memory section taken out of a tool": {withoutMemory, all},
		"command replaced in one tool":       {makeCheck, all},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			for tool, folder := range map[string]string{"cursor": ".cursor", "pi": ".pi", "windsurf": ".windsurf"} {
				editProject(t, project, switchOff("adapters", tool))
				if err := os.RemoveAll(filepath.Join(project, folder)); err != nil {
					t.Fatal(err)
				}
			}
			mine := map[string]string{}
			for _, role := range tc.roles {
				file := ".claude/agents/" + role + ".md"
				old := readFile(t, filepath.Join(project, file))
				if text := tc.edit(old); text != old {
					mine[file] = text
					writeUserFile(t, filepath.Join(project, file), text)
				}
			}
			if len(mine) < 2 {
				t.Fatalf("precondition: the edit changes some roles, got %d", len(mine))
			}
			for range 2 {
				namesOnce(t, project, applyOutput(t), mine, "may hold changes of yours", "delete the file and apply again")
				holds(t, project, mine)
			}
			// Without the other tool, all roles that are left agree.
			editProject(t, project, switchOff("adapters", "opencode"))
			for range 2 {
				namesOnce(t, project, applyOutput(t), mine)
				holds(t, project, mine)
			}
			failsInCI(t, mine)
		})
	}
}

func TestApply_SaysWhichEarlierSettingItTook(t *testing.T) {
	const line = "SquadAI takes it for an earlier setting"
	for name, tc := range map[string]struct {
		edit func(string) string
		want string
	}{
		"command replaced in every role": {func(s string) string { return strings.ReplaceAll(s, "`go test ./...`", "`make check`") }, `test command "make check"`},
		"memory section in no role":      {withoutMemory, `memory scope "none"`},
		"nothing changed":                {func(s string) string { return s }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-claude")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			rewrite(t, project, tc.edit, ".claude/agents/*.md", ".opencode/agents/*.md")
			var dry bytes.Buffer
			if err := RunApply([]string{"--dry-run"}, &dry); err != nil {
				t.Fatal(err)
			}
			out := applyOutput(t)
			if strings.Contains(out, "keep ") {
				t.Errorf("apply kept files although every role agrees:\n%s", out)
			}
			for _, got := range []string{dry.String(), out} {
				var notes []string
				for l := range strings.Lines(got) {
					if strings.Contains(l, line) {
						notes = append(notes, l)
					}
				}
				switch {
				case tc.want == "" && len(notes) == 0:
				case tc.want == "" || len(notes) != 1 || !strings.Contains(notes[0], tc.want) || !strings.Contains(notes[0], "backup"):
					t.Errorf("notes %q, want one line with %q and the backup", notes, tc.want)
				}
			}
			if again := applyOutput(t); strings.Contains(again, line) {
				t.Errorf("a second apply says it again:\n%s", again)
			}
		})
	}
}

// The setup knows no earlier value for these, so the roles that show one stay.
func TestApply_NamesTheOrchestratorsOfAnotherTierOrLookup(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"tier":     func(cfg map[string]any) { cfg["model_tier"] = "performance" },
		"context7": drop("mcp", "context7"),
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-tdd")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			mine := map[string]string{}
			for _, tool := range []string{".claude", ".cursor", ".opencode", ".pi"} {
				file := tool + "/agents/orchestrator.md"
				if text, ok := projectFiles(t, project)[file]; ok {
					mine[file] = text
				}
			}
			editProject(t, project, change)
			out := applyOutput(t)
			namesOnce(t, project, out, mine, "may hold changes of yours")
			holds(t, project, mine)
			if n := strings.Count(out, "\n  keep "); n != len(mine) {
				t.Errorf("%d files stay, want only the %d orchestrators:\n%s", n, len(mine), out)
			}
			onlyCIFails(t, mine)
		})
	}
}

// Files that were right before SquadAI came may be updated, but stay.
func TestApplyAndRemove_NeverDeleteAFileThatWasThereBefore(t *testing.T) {
	kinds := map[string]string{
		"role":             ".claude/agents/verifier.md",
		"own role":         ".opencode/agents/mine.md",
		"skill":            ".agents/skills/sdd-verify/SKILL.md",
		"own skill":        ".claude/skills/mine/SKILL.md",
		"command":          ".claude/commands/squadai-status.md",
		"own command":      ".opencode/commands/mine.md",
		"prompt":           ".pi/prompts/review.md",
		"workflow":         ".windsurf/workflows/sdd-pipeline.md",
		"plugin":           ".claude/skills/extra/SKILL.md",
		"old skill folder": ".opencode/skills/mine/SKILL.md",
		"rules":            "AGENTS.md",
	}
	const rules = "# Our rules\n\nReview every change.\n"
	apply := func(edits ...func(map[string]any)) func(t *testing.T, project string) {
		return func(t *testing.T, project string) {
			applyOutput(t)
			for _, edit := range edits {
				editProject(t, project, edit)
				for range 2 {
					applyOutput(t)
				}
			}
		}
	}
	off := func(section string, names ...string) func(map[string]any) {
		return func(cfg map[string]any) {
			for _, name := range names {
				switchOff(section, name)(cfg)
			}
		}
	}
	dropped := func(cfg map[string]any) {
		for _, section := range []string{"agents", "skills", "commands", "plugins"} {
			clear(object(cfg, section))
		}
		cfg["methodology"] = "conventional"
		delete(cfg, "team")
	}
	partsOff := off("components", "agents", "skills", "commands", "workflows", "plugins", "rules")
	for name, run := range map[string]func(t *testing.T, project string){
		"tools off":            apply(everyToolOff),
		"parts off":            apply(partsOff),
		"parts off, then none": apply(partsOff, everyToolOff),
		"dropped":              apply(dropped),
		"updated, then off": apply(func(cfg map[string]any) {
			object(cfg, "skills", "mine")["content"] = "Newer steps."
			object(cfg, "meta")["test_command"] = "make check"
		}, everyToolOff),
		"overwritten, then off": func(t *testing.T, project string) {
			writeUserFile(t, filepath.Join(project, ".claude/agents/verifier.md"), "my own verifier\n")
			applyOutput(t, "--overwrite-unmanaged")
			editProject(t, project, everyToolOff)
			applyOutput(t, "--overwrite-unmanaged")
		},
		"remove":               func(t *testing.T, _ string) { applyOutput(t); removeOutput(t, "--force") },
		"remove without apply": func(t *testing.T, _ string) { removeOutput(t, "--force") },
	} {
		t.Run(name, func(t *testing.T) {
			_, project := setUpTeam(t)
			editProject(t, project, func(cfg map[string]any) {
				object(cfg, "agents", "mine")["prompt"] = "My role."
				object(cfg, "skills", "mine")["content"] = "My steps."
				object(cfg, "commands", "mine")["template"] = "My prompt."
				plugin := object(cfg, "plugins", "extra")
				plugin["enabled"], plugin["install_method"], plugin["supported_agents"] = true, "skill_files", []string{"claude-code"}
			})
			applyOutput(t)
			for from, to := range map[string]string{".agents/skills/mine/SKILL.md": ".opencode/skills/mine/SKILL.md"} {
				writeUserFile(t, filepath.Join(project, to), readFile(t, filepath.Join(project, from)))
			}
			writeUserFile(t, filepath.Join(project, "AGENTS.md"), rules)
			if err := os.Remove(filepath.Join(project, ".squadai", "managed.json")); err != nil {
				t.Fatal(err)
			}
			before := projectFiles(t, project)
			for kind, file := range kinds {
				if before[file] == "" {
					t.Fatalf("precondition: the %s is there: %s", kind, file)
				}
			}

			run(t, project)
			got := projectFiles(t, project)
			for kind, file := range kinds {
				if _, ok := got[file]; !ok {
					t.Errorf("the user's %s is gone: %s", kind, file)
				}
			}
			if !strings.Contains(got["AGENTS.md"], "Review every change.") {
				t.Errorf("AGENTS.md lost the user's text:\n%s", got["AGENTS.md"])
			}
		})
	}
}

func TestApply_UpdatesASmallSetupOfAnOlderVersion(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"test command": func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" },
	} {
		t.Run(name, func(t *testing.T) {
			project := projectFrom(t, "0.10.0-claude")
			newMachineWithEveryTool(t)
			t.Chdir(project)
			editProject(t, project, change)
			if out := applyOutput(t); strings.Contains(out, "keep ") {
				t.Errorf("apply kept files that hold nothing of the user's:\n%s", out[strings.Index(out, "Apply complete"):])
			}
			role := readFile(t, filepath.Join(project, ".claude", "agents", "orchestrator.md"))
			if want := freshProject(t, project)[".claude/agents/orchestrator.md"]; role != want {
				t.Errorf("the role holds\n%s\nwant\n%s", role, want)
			}
		})
	}
	t.Run("one role changed", func(t *testing.T) {
		project := projectFrom(t, "0.10.0-claude")
		newMachineWithEveryTool(t)
		t.Chdir(project)
		const file = ".claude/agents/orchestrator.md"
		mine := map[string]string{file: withoutGuidance(readFile(t, filepath.Join(project, file)))}
		writeUserFile(t, filepath.Join(project, file), mine[file])
		namesOnce(t, project, applyOutput(t), mine, "may hold changes of yours")
		holds(t, project, mine)
	})
}

func TestApply_NeverWritesARoleThroughALinkOutOfTheProject(t *testing.T) {
	for _, flags := range [][]string{nil, {"--overwrite-unmanaged"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			_, project := setUpTeam(t)
			roles, outside := filepath.Join(project, ".claude", "agents"), t.TempDir()
			for file, body := range projectFiles(t, roles) {
				writeUserFile(t, filepath.Join(outside, file), body)
			}
			if err := os.RemoveAll(roles); err != nil {
				t.Fatal(err)
			}
			link(t, outside, roles)
			editProject(t, project, func(cfg map[string]any) { object(cfg, "meta")["test_command"] = "make check" })
			before := projectFiles(t, outside)
			applyOutput(t, flags...)
			sameFiles(t, projectFiles(t, outside), before)
			for _, args := range [][]string{nil, {"--ci"}} {
				report, err := runVerifyOutput(args...)
				if failed := linesWith(report, "[FAIL]"); err == nil || len(failed) != 1 || !strings.Contains(failed[0], roles) {
					t.Errorf("verify %v must name the link once, got %v\n%s", args, err, strings.Join(failed, "\n"))
				}
			}
		})
	}
}

func TestDiffAndApplyWithATokenCap_LeaveTheUsersFiles(t *testing.T) {
	_, project := setUpTeam(t)
	const mine = ".claude/agents/verifier.md"
	writeUserFile(t, filepath.Join(project, mine), "my own verifier\n")
	var out bytes.Buffer
	if err := RunDiff(nil, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "verifier.md") {
		t.Errorf("diff shows a change to the user's file:\n%s", out.String())
	}
	// With some of these the roles are condensed, with others they are left out.
	for _, limit := range []string{"16000", "20000", "24000", "28000"} {
		applyOutput(t, "--max-tokens="+limit)
		if got := readFile(t, filepath.Join(project, mine)); got != "my own verifier\n" {
			t.Fatalf("an apply with %s tokens wrote\n%s", limit, got)
		}
	}
	applyOutput(t)
	files, err := PlanFiles(os.Getenv("HOME"), project)
	if err != nil {
		t.Fatal(err)
	}
	if len(files.Pending) > 0 || !slices.Contains(files.Kept, filepath.Join(project, filepath.FromSlash(mine))) {
		t.Errorf("got %+v", files)
	}
}
