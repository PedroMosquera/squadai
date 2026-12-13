package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/planner"
)

// workflowPullRequestPaths returns the entries under on.pull_request.paths.
func workflowPullRequestPaths(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "squadai-check.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	inPR, inPaths := false, false
	for _, line := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case indent == 0 && trim != "" && !strings.HasPrefix(trim, "#"):
			inPR, inPaths = false, false
		case indent == 2 && strings.HasPrefix(trim, "pull_request:"):
			inPR, inPaths = true, false
		case inPR && indent == 4 && strings.HasPrefix(trim, "paths:"):
			inPaths = true
		case inPR && indent == 4 && inPaths:
			inPaths = false
		case inPaths && strings.HasPrefix(trim, "- "):
			paths = append(paths, strings.Trim(strings.TrimPrefix(trim, "- "), `'"`))
		}
	}
	return paths
}

// globMatches implements the GitHub Actions path filter subset used here:
// ** crosses directories, * does not.
func globMatches(pattern, path string) bool {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case pattern[i] == '*':
			b.WriteString("[^/]*")
		default:
			b.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String()).MatchString(path)
}

func triggeredBy(patterns []string, path string) bool {
	for _, p := range patterns {
		if globMatches(p, path) {
			return true
		}
	}
	return false
}

func TestSquadaiCheckWorkflow_TriggersOnManagedInstructionsAndSources_AC_5(t *testing.T) {
	patterns := workflowPullRequestPaths(t)
	if len(patterns) == 0 {
		t.Fatal("no pull_request paths parsed from squadai-check.yml")
	}
	samples := []string{
		".squadai/project.json",
		"AGENTS.md",
		"CLAUDE.md",
		".claude/agents/verifier.md",
		".claude/skills/sdd-verify/SKILL.md",
		"internal/assets/teams/sdd/verifier.md",
		"internal/adapters/claude/adapter.go",
		"internal/components/agents/installer.go",
		"internal/planner/planner.go",
		"internal/verify/verify.go",
	}
	for _, s := range samples {
		if !triggeredBy(patterns, s) {
			t.Errorf("a PR editing only %s does not trigger squadai-check (paths: %v)", s, patterns)
		}
	}
}

// Every file verify --ci can compare must be able to trigger the check
// that compares it.
func TestSquadaiCheckWorkflow_CoversEveryManagedProjectFile_AC_5(t *testing.T) {
	patterns := workflowPullRequestPaths(t)
	project := setupCIProjectWith(t, func(c *domain.ProjectConfig) {
		for _, a := range allAdapters() {
			c.Adapters[string(a.ID())] = domain.AdapterConfig{Enabled: true}
		}
		for _, id := range []domain.ComponentID{
			domain.ComponentMemory, domain.ComponentRules, domain.ComponentSettings,
			domain.ComponentMCP, domain.ComponentAgents, domain.ComponentSkills,
			domain.ComponentCommands, domain.ComponentPlugins, domain.ComponentWorkflows,
			domain.ComponentPermissions, domain.ComponentHooks, domain.ComponentAgentTeams,
			domain.ComponentInstructions, domain.ComponentBrand, domain.ComponentEfficiency,
		} {
			c.Components[string(id)] = domain.ComponentConfig{Enabled: true}
		}
		c.Usage = domain.DefaultUsageConfig()
	})
	merged, err := loadAndMerge(t.TempDir(), project)
	if err != nil {
		t.Fatal(err)
	}
	applyDefaultProfile(merged)
	actions, err := planner.New().Plan(merged, allAdapters(), t.TempDir(), project)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, a := range actions {
		if a.TargetPath == "" || !insideDir(project, a.TargetPath) {
			continue
		}
		rel := filepath.ToSlash(relPath(project, a.TargetPath))
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if !triggeredBy(patterns, rel) {
			t.Errorf("managed file %s is checked by verify --ci but editing it does not trigger squadai-check", rel)
		}
	}
	if len(seen) == 0 {
		t.Fatal("planner produced no project files; fixture is wrong")
	}
	for _, must := range []string{".codex/hooks.json", ".vscode/settings.json"} {
		if !seen[must] {
			t.Errorf("fixture no longer plans %s, so the coverage check above cannot see it", must)
		}
	}
}

// Packages and files that render or compare managed output: a PR touching
// only one of them can change what verify --ci reports, so it must trigger.
func TestSquadaiCheckWorkflow_TriggersOnGeneratorSources_AC_5(t *testing.T) {
	patterns := workflowPullRequestPaths(t)
	for _, s := range []string{
		"internal/marker/marker.go",
		"internal/templates/render.go",
		"internal/managed/cleanup.go",
		"internal/config/merge.go",
		"internal/cli/verify_ci.go",
		"internal/domain/types.go",
		"internal/fileutil/atomic.go",
		"internal/model/model.go",
		"internal/modelcatalog/catalog.go",
		"cmd/squadai/main.go",
		"go.mod",
	} {
		if !triggeredBy(patterns, s) {
			t.Errorf("a PR editing only %s does not trigger squadai-check (paths: %v)", s, patterns)
		}
	}
}

func TestVerifyCI_ManagedBlockEditExitsDrift_C_3(t *testing.T) {
	project := setupCIProject(t)
	handEditClaudeMD(t, project)
	out, err := runVerifyCIForTest(t)
	requireDrift(t, err, out)
}

func TestVerifyCI_ReportNamesEveryIgnoredFile_AC_5(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	gitPath, _ := exec.LookPath("git")
	project := setupCIProject(t)
	bin := t.TempDir()
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ignored := []string{"AGENTS.md", "CLAUDE.md"}
	for _, f := range ignored {
		if err := os.Remove(filepath.Join(project, f)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", project, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(project, ".gitignore"), []byte(strings.Join(ignored, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runVerifyCIForTest(t, "--json")
	if err != nil {
		t.Fatalf("ignored files must not fail CI: %v\n%s", err, out)
	}
	var report domain.VerifyReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("not a verify report: %v\n%s", err, out)
	}
	var skippedText string
	for _, r := range report.Results {
		if r.Check == "project-content-gitignored" {
			skippedText += r.Path + " " + r.Message + "\n"
		}
	}
	for _, f := range ignored {
		if !strings.Contains(skippedText, f) {
			t.Errorf("report does not say %s was ignored and not checked; ignored entries:\n%s", f, skippedText)
		}
	}
}
