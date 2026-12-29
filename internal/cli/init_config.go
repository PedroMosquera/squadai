package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

// methodologyDescription returns a one-line description for a methodology.
func methodologyDescription(m domain.Methodology) string {
	switch m {
	case domain.MethodologyTDD:
		return "Test-Driven Development — red/green/refactor cycle with 6 specialized roles"
	case domain.MethodologySDD:
		return "Spec-Driven Development — spec-first approach with 8 roles including reviewers"
	case domain.MethodologyConventional:
		return "Conventional workflow — 4 balanced roles for general software development"
	default:
		return string(m)
	}
}

// buildSmartProjectConfig creates a rich project.json from detected metadata, adapters,
// an optional methodology selection, optional MCP server selections, optional plugin selections,
// and an optional model tier selection.
// mcpSelections is a list of MCP server IDs to enable (nil/empty = all defaults).
// pluginSelections is a list of plugin IDs to enable (nil/empty = none).
func buildSmartProjectConfig(meta domain.ProjectMeta, adapters []domain.Adapter, methodology domain.Methodology, mcpSelections []string, pluginSelections []string, modelTier domain.ModelTier) *domain.ProjectConfig {
	proj := &domain.ProjectConfig{
		Version: 1,
		Meta:    meta,
		Adapters: map[string]domain.AdapterConfig{
			string(domain.AgentOpenCode): {Enabled: true},
		},
		Components: map[string]domain.ComponentConfig{
			string(domain.ComponentMemory): {Enabled: true},
			"copilot":                      {Enabled: true},
			string(domain.ComponentRules): {
				Enabled: true,
				Settings: map[string]interface{}{
					"team_standards_file": "templates/team-standards.md",
				},
			},
			string(domain.ComponentSkills):      {Enabled: true},
			string(domain.ComponentWorkflows):   {Enabled: true},
			string(domain.ComponentPermissions): {Enabled: true},
			string(domain.ComponentBrand):       {Enabled: false},
		},
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "standard",
		},
		Memory:  domain.DefaultMemoryConfig(),
		Context: domain.DefaultContextConfig(),
		Usage:   domain.DefaultUsageConfig(),
		Models:  domain.DefaultModelsConfig(),
		Skills: map[string]domain.SkillDef{
			"code-review": {
				Description: "Structured code review",
				ContentFile: "skills/code-review.md",
			},
			"testing": {
				Description: "Test writing protocol",
				ContentFile: "skills/testing.md",
			},
			"pr-description": {
				Description: "PR description generation",
				ContentFile: "skills/pr-description.md",
			},
			"find-skills": {
				Description: "Find and load available skills",
				ContentFile: "skills/find-skills.md",
			},
		},
	}

	// Set model tier when explicitly provided (non-empty).
	if modelTier != "" {
		proj.ModelTier = modelTier
	}

	// Enable ALL detected personal-lane adapters.
	for _, a := range adapters {
		proj.Adapters[string(a.ID())] = domain.AdapterConfig{Enabled: true}
	}

	// Enable settings component only when at least one adapter has non-empty Settings.
	hasSettings := false
	for _, ac := range proj.Adapters {
		if len(ac.Settings) > 0 {
			hasSettings = true
			break
		}
	}
	if hasSettings {
		proj.Components[string(domain.ComponentSettings)] = domain.ComponentConfig{Enabled: true}
	}

	// Apply methodology and generate team composition if specified.
	if methodology != "" {
		proj.Methodology = methodology
		proj.Team = domain.DefaultTeam(methodology)
		proj.Commands = defaultCommandsForMethodology(methodology)
		// Enable agent and command components when methodology is active.
		proj.Components[string(domain.ComponentAgents)] = domain.ComponentConfig{Enabled: true}
		proj.Components[string(domain.ComponentCommands)] = domain.ComponentConfig{Enabled: true}
	}

	// Without a choice, only the servers that start on their own: one that needs
	// Docker or a token fails in every session until somebody sets it up.
	if len(mcpSelections) == 0 {
		for _, s := range domain.DefaultMCPCatalog() {
			if s.PreChecked {
				mcpSelections = append(mcpSelections, s.Name)
			}
		}
	}
	proj.MCP = DefaultMCPServers()
	maps.DeleteFunc(proj.MCP, func(name string, _ domain.MCPServerDef) bool { return !slices.Contains(mcpSelections, name) })
	// Without servers it says so: SquadAI only takes out what the setup switches
	// off, not what it leaves open.
	proj.Components[string(domain.ComponentMCP)] = domain.ComponentConfig{Enabled: len(proj.MCP) > 0}

	// Apply plugin selections if provided.
	if len(pluginSelections) > 0 {
		allPlugins := AvailablePlugins()
		selSet := make(map[string]bool, len(pluginSelections))
		for _, s := range pluginSelections {
			selSet[s] = true
		}
		selected := make(map[string]domain.PluginDef)
		for name, def := range allPlugins {
			if selSet[name] {
				d := def
				d.Enabled = true
				selected[name] = d
			}
		}
		if len(selected) > 0 {
			proj.Plugins = selected
			proj.Components[string(domain.ComponentPlugins)] = domain.ComponentConfig{Enabled: true}
		}
	}

	return proj
}

// mergeProjectConfigs merges a freshly-detected config on top of an existing one,
// preserving user customizations while adding newly-detected items.
//
// Merge rules:
//   - Version: always taken from fresh
//   - Meta: existing values are kept, missing ones are filled in from fresh
//   - Adapters, Components, Skills, MCP, Plugins: map-merge — new keys from fresh are
//     added, but existing keys are never overwritten (user customizations preserved)
//   - Methodology: if methodologyExplicit is true, overwrite from fresh; otherwise preserve
//   - Team, Commands: if methodologyExplicit is true and the methodology changes or the
//     project has none, take them from fresh; otherwise preserve existing values
//   - ModelTier: if modelTierExplicit is true, overwrite from fresh; otherwise preserve
//   - Preset and roadmap blocks: preserve existing values unless fresh explicitly sets them
//   - Copilot, Rules: always preserved from existing (user-managed)
func mergeProjectConfigs(existing, fresh *domain.ProjectConfig, methodologyExplicit bool, modelTierExplicit bool) *domain.ProjectConfig {
	result := *existing

	result.Version = fresh.Version
	result.Meta = mergeMeta(existing.Meta, fresh.Meta)
	if fresh.Preset != "" {
		result.Preset = fresh.Preset
	}

	// Map-merge Adapters: add new keys from fresh, never overwrite existing.
	result.Adapters = make(map[string]domain.AdapterConfig, len(existing.Adapters))
	for k, v := range existing.Adapters {
		result.Adapters[k] = v
	}
	for k, v := range fresh.Adapters {
		if _, exists := result.Adapters[k]; !exists {
			result.Adapters[k] = v
		}
	}

	// Map-merge Components: add new keys from fresh, never overwrite existing.
	result.Components = make(map[string]domain.ComponentConfig, len(existing.Components))
	for k, v := range existing.Components {
		result.Components[k] = v
	}
	for k, v := range fresh.Components {
		if _, exists := result.Components[k]; !exists {
			result.Components[k] = v
		}
	}

	// Map-merge Skills: default skills added if not present, user-added preserved.
	result.Skills = make(map[string]domain.SkillDef, len(existing.Skills))
	for k, v := range existing.Skills {
		result.Skills[k] = v
	}
	for k, v := range fresh.Skills {
		if _, exists := result.Skills[k]; !exists {
			result.Skills[k] = v
		}
	}

	// Map-merge MCP: default servers added if not present, user servers preserved.
	result.MCP = make(map[string]domain.MCPServerDef, len(existing.MCP))
	for k, v := range existing.MCP {
		result.MCP[k] = v
	}
	for k, v := range fresh.MCP {
		if _, exists := result.MCP[k]; !exists {
			result.MCP[k] = v
		}
	}

	// Map-merge Plugins: new plugins added, existing preserved.
	result.Plugins = make(map[string]domain.PluginDef, len(existing.Plugins))
	for k, v := range existing.Plugins {
		result.Plugins[k] = v
	}
	for k, v := range fresh.Plugins {
		if _, exists := result.Plugins[k]; !exists {
			result.Plugins[k] = v
		}
	}

	if methodologyExplicit {
		changed := fresh.Methodology != existing.Methodology
		result.Methodology = fresh.Methodology
		if changed || len(existing.Team) == 0 {
			result.Team = fresh.Team
		}
		if changed || len(existing.Commands) == 0 {
			result.Commands = fresh.Commands
		}
	}

	// ModelTier-aware: if explicit flag given, overwrite; otherwise preserve.
	if modelTierExplicit {
		result.ModelTier = fresh.ModelTier
	}

	if isZeroMemoryConfig(result.Memory) && !isZeroMemoryConfig(fresh.Memory) {
		result.Memory = fresh.Memory
	}
	if isZeroContextConfig(result.Context) && !isZeroContextConfig(fresh.Context) {
		result.Context = fresh.Context
	}
	if isZeroUsageConfig(result.Usage) && !isZeroUsageConfig(fresh.Usage) {
		result.Usage = fresh.Usage
	}
	if isZeroModelsConfig(result.Models) && !isZeroModelsConfig(fresh.Models) {
		result.Models = fresh.Models
	}

	// Copilot and Rules are always preserved from existing (user-managed).
	result.Copilot = existing.Copilot
	result.Rules = existing.Rules

	// Agents are preserved from existing (user-managed definitions).
	// Map-merge to add fresh agent defs if not already present.
	result.Agents = make(map[string]domain.AgentDef, len(existing.Agents))
	for k, v := range existing.Agents {
		result.Agents[k] = v
	}
	for k, v := range fresh.Agents {
		if _, exists := result.Agents[k]; !exists {
			result.Agents[k] = v
		}
	}

	return &result
}

// mergeMeta fills in what mine leaves open. The commands that belong to a
// language come only with that language.
func mergeMeta(mine, found domain.ProjectMeta) domain.ProjectMeta {
	mine.Name = cmp.Or(mine.Name, found.Name)
	if mine.Language != "" && !strings.EqualFold(mine.Language, found.Language) {
		return mine
	}
	mine.Language = cmp.Or(mine.Language, found.Language)
	if len(mine.Languages) == 0 {
		mine.Languages = found.Languages
	}
	mine.Framework = cmp.Or(mine.Framework, found.Framework)
	mine.TestCommand = cmp.Or(mine.TestCommand, found.TestCommand)
	mine.BuildCommand = cmp.Or(mine.BuildCommand, found.BuildCommand)
	mine.LintCommand = cmp.Or(mine.LintCommand, found.LintCommand)
	mine.PackageManager = cmp.Or(mine.PackageManager, found.PackageManager)
	return mine
}

// keptNotes names the values that stay although the project looks different now.
func keptNotes(mine, found domain.ProjectMeta) (notes []string) {
	for _, v := range []struct {
		name, mine, found string
		same              func(a, b string) bool
	}{
		{name: "name", mine: mine.Name, found: found.Name},
		{"language", mine.Language, found.Language, strings.EqualFold},
		{"languages", strings.Join(mine.Languages, ", "), strings.Join(found.Languages, ", "), strings.EqualFold},
		{"framework", mine.Framework, found.Framework, strings.EqualFold},
		{name: "test_command", mine: mine.TestCommand, found: found.TestCommand},
		{name: "build_command", mine: mine.BuildCommand, found: found.BuildCommand},
		{name: "lint_command", mine: mine.LintCommand, found: found.LintCommand},
		{"package_manager", mine.PackageManager, found.PackageManager, strings.EqualFold},
	} {
		same := v.mine == v.found || v.same != nil && v.same(v.mine, v.found)
		if v.mine != "" && v.found != "" && !same {
			notes = append(notes, fmt.Sprintf("kept    %s %q (found %q)", v.name, v.mine, v.found))
		}
	}
	if len(notes) > 0 {
		notes = append(notes, "        To use what was found, change it under \"meta\" in .squadai/project.json.")
	}
	return notes
}

// addedItems names what a merge brought in.
func addedItems(before, after *domain.ProjectConfig) (lines []string) {
	add := func(kind, hint string, names []string) {
		if len(names) > 0 {
			slices.Sort(names)
			lines = append(lines, fmt.Sprintf("added   %s: %s%s", kind, strings.Join(names, ", "), hint))
		}
	}
	add("tools", " (for one that SquadAI should leave out, set \"enabled\": false in .squadai/project.json)", newKeys(before.Adapters, after.Adapters))
	add("parts", "", newKeys(before.Components, after.Components))
	add("servers", "", newKeys(before.MCP, after.MCP))
	add("skills", "", newKeys(before.Skills, after.Skills))
	add("plugins", "", newKeys(before.Plugins, after.Plugins))
	return lines
}

func newKeys[V any](before, after map[string]V) (names []string) {
	for name := range after {
		if _, had := before[name]; !had {
			names = append(names, name)
		}
	}
	return names
}

// sameConfig compares what a and b look like in the file, where an empty map and
// none are the same.
func sameConfig(a, b *domain.ProjectConfig) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// unknownKey returns the first key in project.json at path that has no place in
// domain.ProjectConfig, in quotes, or "". Writing the file drops it.
func unknownKey(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(new(domain.ProjectConfig)); err != nil {
		_, name, _ := strings.Cut(err.Error(), "unknown field ")
		return name
	}
	return ""
}

func isZeroMemoryConfig(c domain.MemoryConfig) bool {
	return c.Backend == "" && !c.AutoCapture && c.ProjectKeyStrategy == "" && c.ExportPath == "" && !c.CaptureOnStop
}

func isZeroContextConfig(c domain.ContextConfig) bool {
	return c.DefaultProfile == "" && len(c.Profiles) == 0
}

func isZeroUsageConfig(c domain.UsageConfig) bool {
	return c.DailyTokenBudget == 0 && c.SessionTokenBudget == 0 &&
		c.DailyCostBudget == 0 && c.SessionCostBudget == 0 &&
		c.Enforcement == "" && c.Currency == "" && c.PriceCatalogSource == "" &&
		len(c.ProfileTiers) == 0
}

func isZeroModelsConfig(c domain.ModelsConfig) bool {
	return len(c.Profiles) == 0 && len(c.Overrides) == 0
}

// defaultCommandsForMethodology returns a set of command definitions appropriate
// for the given methodology. All methodologies include a base "review" command;
// TDD adds "run-tests" and "tdd-cycle"; SDD adds "spec"; Conventional adds "implement".
// Empty or unknown methodology returns only the base review command.
func defaultCommandsForMethodology(m domain.Methodology) map[string]domain.CommandDef {
	base := map[string]domain.CommandDef{
		"review": {
			Description: "Run structured code review on staged changes",
			Template:    "Review the staged changes using the code-review skill.",
		},
	}
	switch m {
	case domain.MethodologyTDD:
		base["run-tests"] = domain.CommandDef{
			Description: "Run full test suite and report failures",
			Template:    "Run the test suite. Report each failure with file, line, and a fix suggestion.",
		}
		base["tdd-cycle"] = domain.CommandDef{
			Description: "Execute one red-green-refactor cycle",
			Template:    "Using the test-driven-development skill, execute one complete red-green-refactor cycle.",
		}
	case domain.MethodologySDD:
		base["spec"] = domain.CommandDef{
			Description: "Generate a formal spec document for a feature",
			Template:    "Using the sdd-spec skill, write a formal specification for the requested feature.",
		}
	case domain.MethodologyConventional:
		base["implement"] = domain.CommandDef{
			Description: "Implement a feature with inline review",
			Template:    "Implement the requested feature, then self-review before presenting the result.",
		}
	}
	return base
}

// selectStandards returns the content of the language-specific standards asset.
func selectStandards(language string) string {
	switch language {
	case "Go":
		return assets.MustRead("standards/go.md")
	case "TypeScript", "TypeScript/JavaScript":
		return assets.MustRead("standards/javascript.md")
	case "Python":
		return assets.MustRead("standards/python.md")
	case "Rust":
		return assets.MustRead("standards/rust.md")
	case "Java", "Kotlin":
		return assets.MustRead("standards/java.md")
	case "Ruby":
		return assets.MustRead("standards/ruby.md")
	case "C#":
		return assets.MustRead("standards/csharp.md")
	case "PHP":
		return assets.MustRead("standards/php.md")
	case "Swift":
		return assets.MustRead("standards/swift.md")
	case "C/C++":
		return assets.MustRead("standards/cpp.md")
	case "Dart":
		return assets.MustRead("standards/dart.md")
	case "Elixir":
		return assets.MustRead("standards/elixir.md")
	case "Scala":
		return assets.MustRead("standards/scala.md")
	default:
		return assets.MustRead("standards/generic.md")
	}
}

// selectMultiStandards composes standards for all detected languages.
// When multiple languages are detected each section is prefixed with a
// "## {Language} Standards" heading and the sections are joined with a
// horizontal rule separator. When only one language is detected the output
// is identical to selectStandards(). When languages is empty the generic
// standards are returned.
func selectMultiStandards(languages []string) string {
	if len(languages) == 0 {
		return assets.MustRead("standards/generic.md")
	}
	if len(languages) == 1 {
		return selectStandards(languages[0])
	}
	var parts []string
	for _, lang := range languages {
		content := selectStandards(lang)
		parts = append(parts, "## "+lang+" Standards\n\n"+content)
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// starterSkills are the skills that init writes into .squadai/skills.
var starterSkills = []string{"code-review", "testing", "pr-description", "find-skills"}

// backupSetup backs up the files that init writes: when it replaces some, and when there are
// backups of the project, because a restore of one has to know what came later. The
// function that it returns is for afterwards: it gives the id of the backup, or drops the
// backup when no file has changed. In a new project there is nothing to back up.
func backupSetup(homeDir, projectDir string, replaces, withPolicy bool) (func() (string, error), error) {
	dir := filepath.Join(projectDir, config.ProjectConfigDir)
	paths := []string{config.ProjectConfigPath(projectDir), filepath.Join(dir, ".gitignore-suggestion"), filepath.Join(dir, "templates", "team-standards.md")}
	for _, skill := range starterSkills {
		paths = append(paths, filepath.Join(dir, "skills", skill+".md"))
	}
	if withPolicy {
		paths = append(paths, config.PolicyConfigPath(projectDir))
	}
	present := false
	paths = slices.DeleteFunc(paths, func(path string) bool {
		info, err := os.Stat(path)
		present = present || err == nil && !info.IsDir()
		return err == nil && info.IsDir()
	})
	store := backupStore(homeDir)
	if !replaces || !present {
		all, err := store.List()
		if err != nil || len(backup.Of(all, projectDir)) == 0 {
			return func() (string, error) { return "", nil }, nil
		}
	}
	manifest, err := store.SnapshotFiles(projectDir, paths, "init")
	if err != nil {
		return nil, err
	}
	return func() (string, error) {
		for _, f := range manifest.AffectedFiles {
			if now, err := backup.ChecksumFile(f.Path); f.ExistedBefore != (err == nil) || now != f.ChecksumBefore {
				return manifest.ID, nil
			}
		}
		return "", store.Delete(manifest.ID)
	}, nil
}

// writeInitFile writes content to path, respecting the force flag.
// Reports status to stdout.
func writeInitFile(stdout io.Writer, projectDir, path, content string, force bool) {
	rel := relPath(projectDir, path)
	_, existsErr := os.Stat(path)
	existed := existsErr == nil

	if existed && !force {
		fmt.Fprintf(stdout, "  exists  %s\n", rel)
		return
	}

	if _, err := fileutil.WriteAtomic(projectDir, path, []byte(content), 0644); err != nil {
		fmt.Fprintf(stdout, "  error   %s: %v\n", rel, err)
		return
	}

	if existed && force {
		fmt.Fprintf(stdout, "  overwritten %s\n", rel)
	} else {
		fmt.Fprintf(stdout, "  created %s\n", rel)
	}
}

// writeMemoryScaffold creates the docs/memory/ directory structure from embedded scaffold files.
// Files that already exist are skipped (no overwrites). Prints a single summary line on creation.
func writeMemoryScaffold(stdout io.Writer, projectDir string) error {
	type scaffoldEntry struct {
		asset string // embedded asset path (relative to assets FS root)
		dest  string // destination path relative to projectDir
	}
	entries := []scaffoldEntry{
		{"projectmemory/scaffold/memory-README.md", filepath.Join("docs", "memory", "README.md")},
		{"projectmemory/scaffold/inbox-README.md", filepath.Join("docs", "memory", "_inbox", "README.md")},
		{"projectmemory/scaffold/decisions-README.md", filepath.Join("docs", "memory", "decisions", "README.md")},
		{"projectmemory/scaffold/learnings-README.md", filepath.Join("docs", "memory", "learnings", "README.md")},
		{"projectmemory/scaffold/incidents-README.md", filepath.Join("docs", "memory", "incidents", "README.md")},
	}

	anyCreated := false
	for _, e := range entries {
		destPath := filepath.Join(projectDir, e.dest)
		if _, statErr := os.Stat(destPath); statErr == nil {
			// File already exists — preserve it.
			continue
		}
		content, readErr := assets.Read(e.asset)
		if readErr != nil {
			return fmt.Errorf("read scaffold asset %s: %w", e.asset, readErr)
		}
		if _, writeErr := fileutil.WriteAtomic(projectDir, destPath, []byte(content), 0644); writeErr != nil {
			return fmt.Errorf("write scaffold file %s: %w", e.dest, writeErr)
		}
		anyCreated = true
	}

	if anyCreated {
		fmt.Fprintf(stdout, "  Memory scaffold created at docs/memory/\n")
	}
	return nil
}

// adapterSummary returns a comma-separated list of adapter names.
func adapterSummary(adapters []domain.Adapter) string {
	if len(adapters) == 0 {
		return ""
	}
	names := ""
	for i, a := range adapters {
		if i > 0 {
			names += ", "
		}
		names += string(a.ID())
	}
	return names
}

// relPath returns a relative path from base, falling back to abs on error.
func relPath(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return target
	}
	return rel
}
