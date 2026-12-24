package agents

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/PedroMosquera/squadai/internal/domain"
)

// TemplateData holds all variables for rendering team orchestrator and sub-agent templates.
type TemplateData struct {
	Methodology        string
	DelegationStrategy string
	Language           string
	Languages          []string
	TestCommand        string
	BuildCommand       string
	LintCommand        string
	SkillsDir          string
	AgentsDir          string
	TeamRoles          map[string]domain.TeamRole
	MCPServers         map[string]domain.MCPServerDef
	HasContext7        bool
	Framework          string
	PackageManager     string
	ModelTier          string
	ModelHint          string
	// RoleModel is the concrete model name resolved for the current role.
	// Populated per-role during planning/apply and injected into frontmatter.
	RoleModel string
}

// renderTemplate renders Go text/template content against TemplateData.
// The "missingkey=zero" option causes missing template keys to render as
// their zero value rather than returning an error.
func renderTemplate(name, content string, data TemplateData) (string, error) {
	t, err := template.New(name).Option("missingkey=zero").Parse(content)
	if err != nil {
		return "", fmt.Errorf("parse template %s: %w", name, err)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute template %s: %w", name, err)
	}
	return buf.String(), nil
}

// buildTemplateData constructs TemplateData from adapter + merged config.
func buildTemplateData(adapter domain.Adapter, cfg *domain.MergedConfig, homeDir, projectDir string) TemplateData {
	_, hasContext7 := cfg.MCP["context7"]
	tier := string(cfg.ModelTier)
	return TemplateData{
		Methodology:        string(cfg.Methodology),
		DelegationStrategy: string(adapter.DelegationStrategy()),
		Language:           cfg.Meta.Language,
		Languages:          cfg.Meta.Languages,
		TestCommand:        cfg.Meta.TestCommand,
		BuildCommand:       cfg.Meta.BuildCommand,
		LintCommand:        cfg.Meta.LintCommand,
		SkillsDir:          projectRelative(projectDir, adapter.ProjectSkillsDir(projectDir)),
		AgentsDir:          projectRelative(projectDir, adapter.ProjectAgentsDir(projectDir)),
		TeamRoles:          cfg.Team,
		MCPServers:         cfg.MCP,
		HasContext7:        hasContext7,
		Framework:          cfg.Meta.Framework,
		PackageManager:     cfg.Meta.PackageManager,
		ModelTier:          tier,
		ModelHint:          promptHintForTier(tier),
	}
}

// projectRelative returns dir relative to projectDir. Rendered files are
// committed and verified on other checkouts, so an absolute path would drift.
func projectRelative(projectDir, dir string) string {
	if projectDir == "" || dir == "" {
		return dir
	}
	rel, err := filepath.Rel(projectDir, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return dir
	}
	return filepath.ToSlash(rel)
}

// promptHintForTier returns the model advice rendered into orchestrator prompts.
// It names no model: the text is committed, and names go stale within weeks.
func promptHintForTier(tier string) string {
	switch tier {
	case "performance":
		return "Use the most capable model available. Prioritize quality over cost."
	case "starter":
		return "Use the cheapest model that can do the task. Prioritize budget over capability."
	case "balanced":
		return "Use a mid-tier model for everyday work. Move up to the most capable model for architecture decisions and hard debugging, and down to the cheapest for quick edits."
	default:
		return "" // manual or unknown — no hint
	}
}

// injectModelIntoFrontmatter inserts or replaces the "model:" line in the YAML
// frontmatter of a rendered agent file.  The frontmatter is delimited by leading
// and trailing "---" lines.  If modelName is empty the content is returned unchanged.
func injectModelIntoFrontmatter(content, modelName string) string {
	if modelName == "" {
		return content
	}
	// Locate the opening "---".
	if !strings.HasPrefix(content, "---") {
		return content
	}
	// Find the closing "---".
	rest := content[3:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return content
	}

	frontmatter := rest[:idx]
	body := rest[idx+1:] // starts with "---\n..."

	// Remove any existing "model:" line.
	lines := strings.Split(frontmatter, "\n")
	filtered := make([]string, 0, len(lines))
	for _, l := range lines {
		if !strings.HasPrefix(strings.TrimSpace(l), "model:") {
			filtered = append(filtered, l)
		}
	}
	newFrontmatter := strings.Join(filtered, "\n")
	newFrontmatter = strings.TrimRight(newFrontmatter, "\n")
	newFrontmatter += "\nmodel: " + modelName

	return "---" + newFrontmatter + "\n" + body
}
