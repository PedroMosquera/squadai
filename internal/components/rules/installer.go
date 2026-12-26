package rules

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/PedroMosquera/squadai/internal/assets"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/marker"
)

const (
	// SectionID is the marker section identifier for team standards content.
	SectionID = "team-standards"
)

// Installer implements domain.ComponentInstaller for the rules component.
// It manages the team standards section in the project instructions file
// (the shared AGENTS.md for every built-in adapter). An adapter that declares
// RulesFrontmatter gets a structured rules file written whole instead.
type Installer struct {
	// content is the resolved team standards content to inject.
	content string

	// agentFrontmatter caches adapter-declared frontmatter per agent, populated during Plan.
	agentFrontmatter map[domain.AgentID]string
}

// New returns a rules component installer with the resolved team standards content.
// The content is resolved once at construction from RulesConfig:
//   - If TeamStandards is non-empty, use it directly (inline content).
//   - If TeamStandardsFile is non-empty, read from .squadai/<path> in projectDir.
//   - If both are empty, the installer produces no actions.
func New(cfg domain.RulesConfig, projectDir string) (*Installer, error) {
	content, err := resolveContent(cfg, projectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve rules content: %w", err)
	}
	return &Installer{content: content, agentFrontmatter: make(map[domain.AgentID]string)}, nil
}

// ID returns the component identifier.
func (i *Installer) ID() domain.ComponentID {
	return domain.ComponentRules
}

// Content returns the resolved team standards content. Empty means no rules configured.
func (i *Installer) Content() string {
	return i.content
}

// SummaryContent returns the condensed team standards used when the budget
// fitter selects summary mode for the rules component.
func SummaryContent() string {
	return assets.MustRead("standards/summary.md")
}

// ContentForMode returns the content Apply would inject for the given action
// mode: the condensed summary for "summary", the full standards otherwise.
func (i *Installer) ContentForMode(mode string) string {
	if mode == "summary" {
		return SummaryContent()
	}
	return i.content
}

// Plan determines what actions are needed for this adapter.
func (i *Installer) Plan(adapter domain.Adapter, homeDir, projectDir string) ([]domain.PlannedAction, error) {
	if !adapter.SupportsComponent(domain.ComponentRules) {
		return nil, nil
	}

	if i.content == "" {
		return nil, nil
	}

	targetPath := adapter.ProjectRulesFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	existing, err := fileutil.ReadTarget(projectDir, targetPath)
	if err != nil {
		return nil, fmt.Errorf("read rules file: %w", err)
	}

	owner := domain.BlockOwner(adapter.ID(), projectDir, targetPath)
	actionID := domain.BlockActionPrefix(owner) + "-rules"

	// Cache adapter-declared frontmatter for use during Apply.
	fm := adapter.RulesFrontmatter()
	i.agentFrontmatter[owner] = fm

	// Structured rules (Windsurf/Cursor) use frontmatter comparison, not markers.
	if fm != "" {
		expectedContent := fm + i.content
		if !strings.HasSuffix(expectedContent, "\n") {
			expectedContent += "\n"
		}

		desc := "write structured rules file"
		if cap := adapter.RulesFileSizeCap(); cap > 0 && len(expectedContent) > cap {
			desc = fmt.Sprintf("write structured rules file (WARNING: content is %d chars, exceeds %d-char cap, Devin Desktop (Windsurf) will truncate)", len(expectedContent), cap)
		}

		if string(existing) == expectedContent {
			return []domain.PlannedAction{
				{
					ID:          actionID,
					Agent:       owner,
					Component:   domain.ComponentRules,
					Action:      domain.ActionSkip,
					TargetPath:  targetPath,
					Description: "structured rules file already up to date",
				},
			}, nil
		}
		action := domain.ActionCreate
		if len(existing) > 0 {
			action = domain.ActionUpdate
		}
		return []domain.PlannedAction{
			{
				ID:          actionID,
				Agent:       owner,
				Component:   domain.ComponentRules,
				Action:      action,
				TargetPath:  targetPath,
				Description: desc,
			},
		}, nil
	}

	if marker.HasSection(string(existing), SectionID) {
		current := marker.ExtractSection(string(existing), SectionID)
		if current == i.content {
			return []domain.PlannedAction{
				{
					ID:          actionID,
					Agent:       owner,
					Component:   domain.ComponentRules,
					Action:      domain.ActionSkip,
					TargetPath:  targetPath,
					Description: "team standards section already up to date",
				},
			}, nil
		}
		return []domain.PlannedAction{
			{
				ID:          actionID,
				Agent:       owner,
				Component:   domain.ComponentRules,
				Action:      domain.ActionUpdate,
				TargetPath:  targetPath,
				Description: "update team standards section",
			},
		}, nil
	}

	action := domain.ActionCreate
	if len(existing) > 0 {
		action = domain.ActionUpdate
	}

	return []domain.PlannedAction{
		{
			ID:          actionID,
			Agent:       owner,
			Component:   domain.ComponentRules,
			Action:      action,
			TargetPath:  targetPath,
			Description: "inject team standards section",
		},
	}, nil
}

// Apply executes a single planned action.
func (i *Installer) Apply(action domain.PlannedAction) error {
	if action.Action == domain.ActionSkip {
		return nil
	}

	existing, err := fileutil.ReadFileOrEmpty(action.TargetPath)
	if err != nil {
		return fmt.Errorf("read target: %w", err)
	}

	var updated string
	content := i.ContentForMode(action.Mode)

	// Structured rules formats: Windsurf (.md with trigger frontmatter)
	// and Cursor (.mdc with alwaysApply frontmatter) use full-file replacement
	// with YAML frontmatter instead of marker-based injection.
	if fm := i.agentFrontmatter[action.Agent]; fm != "" {
		updated = fm + content
		if !strings.HasSuffix(updated, "\n") {
			updated += "\n"
		}
	} else {
		updated = marker.InjectSection(string(existing), SectionID, content)
	}

	_, err = fileutil.WriteAtomic(action.ProjectDir, action.TargetPath, []byte(updated), 0644)
	if err != nil {
		return fmt.Errorf("write target: %w", err)
	}

	return nil
}

// Verify checks post-apply state for the rules component.
func (i *Installer) Verify(adapter domain.Adapter, homeDir, projectDir string) ([]domain.VerifyResult, error) {
	if !adapter.SupportsComponent(domain.ComponentRules) {
		return nil, nil
	}

	if i.content == "" {
		return nil, nil
	}

	targetPath := adapter.ProjectRulesFile(projectDir)
	if targetPath == "" {
		return nil, nil
	}

	var results []domain.VerifyResult

	data, err := fileutil.ReadText(targetPath)
	if err != nil {
		results = append(results, domain.VerifyResult{
			Check:   "rules-file-exists",
			Passed:  false,
			Message: fmt.Sprintf("rules file not found: %s", targetPath),
		})
		return results, nil
	}
	results = append(results, domain.VerifyResult{
		Check:  "rules-file-exists",
		Passed: true,
	})

	doc := string(data)

	// Structured rules (Windsurf/Cursor) use frontmatter, not markers.
	if fm := adapter.RulesFrontmatter(); fm != "" {
		expectedContent := fm + i.content
		if !strings.HasSuffix(expectedContent, "\n") {
			expectedContent += "\n"
		}
		if doc == expectedContent {
			results = append(results, domain.VerifyResult{
				Check:  "rules-content-current",
				Passed: true,
			})
		} else {
			results = append(results, domain.VerifyResult{
				Check:   "rules-content-current",
				Passed:  false,
				Message: "structured rules content is outdated",
			})
		}

		// Warn when the file content exceeds the adapter's documented cap.
		if cap := adapter.RulesFileSizeCap(); cap > 0 && len(expectedContent) > cap {
			results = append(results, domain.VerifyResult{
				Check:    "rules-file-size-cap",
				Passed:   false,
				Severity: domain.SeverityWarning,
				Message: fmt.Sprintf("rules content is %d chars, exceeds %d-char cap for %s, Devin Desktop (Windsurf) will truncate content beyond the limit",
					len(expectedContent), cap, adapter.ID()),
			})
		} else if cap := adapter.RulesFileSizeCap(); cap > 0 {
			results = append(results, domain.VerifyResult{
				Check:  "rules-file-size-cap",
				Passed: true,
			})
		}

		return results, nil
	}

	if !marker.HasSection(doc, SectionID) {
		results = append(results, domain.VerifyResult{
			Check:   "rules-markers-present",
			Passed:  false,
			Message: "team standards marker section not found",
		})
		return results, nil
	}
	results = append(results, domain.VerifyResult{
		Check:  "rules-markers-present",
		Passed: true,
	})

	current := marker.ExtractSection(doc, SectionID)
	switch current {
	case i.content:
		results = append(results, domain.VerifyResult{
			Check:  "rules-content-current",
			Passed: true,
		})
	case SummaryContent():
		// The budget fitter may have degraded the section to the condensed
		// standards — a legitimate installed state, not drift.
		results = append(results, domain.VerifyResult{
			Check:    "rules-content-current",
			Passed:   true,
			Severity: domain.SeverityWarning,
			Message:  "team standards installed in summary mode (token budget)",
		})
	default:
		results = append(results, domain.VerifyResult{
			Check:   "rules-content-current",
			Passed:  false,
			Message: "team standards content is outdated",
		})
	}

	return results, nil
}

// resolveContent resolves team standards content from RulesConfig.
func resolveContent(cfg domain.RulesConfig, projectDir string) (string, error) {
	// Inline content takes precedence.
	if cfg.TeamStandards != "" {
		return strings.TrimRight(cfg.TeamStandards, "\n"), nil
	}

	// File reference: relative to .squadai/ in projectDir.
	if cfg.TeamStandardsFile != "" && projectDir != "" {
		data, err := fileutil.ReadInside(projectDir, filepath.Join(".squadai", cfg.TeamStandardsFile))
		if errors.Is(err, fileutil.ErrNotInside) {
			return "", nil // config.LeaveOut reports it
		}
		if err != nil {
			return "", fmt.Errorf("read team standards file: %w", err)
		}
		return strings.TrimRight(string(data), "\n"), nil
	}

	return "", nil
}
