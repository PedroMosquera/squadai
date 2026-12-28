package planner

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/memory"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
)

// agreement collects which values of one setting fit what every role shows.
type agreement struct {
	fits  []string
	roles int
}

func (a *agreement) add(fits ...string) {
	if a.roles++; a.roles == 1 {
		a.fits = fits
		return
	}
	a.fits = slices.DeleteFunc(a.fits, func(value string) bool { return !slices.Contains(fits, value) })
}

// value returns the only value that fits all roles, or current. A difference
// between two roles is a change of the user's, and so may be what one role says.
func (a *agreement) value(current string) string {
	if a.roles < 2 || len(a.fits) != 1 {
		return current
	}
	return a.fits[0]
}

var metaNames = []string{"language", "framework", "package manager", "test command", "build command", "lint command"}

// metaValues returns the fields that metaNames names.
func metaValues(m *domain.ProjectMeta) []*string {
	return []*string{&m.Language, &m.Framework, &m.PackageManager, &m.TestCommand, &m.BuildCommand, &m.LintCommand}
}

// placeholder stands for the value of a setting. No setting can contain it.
func placeholder(i int) string { return "\x00" + strconv.Itoa(i) + "\x00" }

// earlierSetup returns the setup that roles, those without a record, agree on, and
// its values that differ from the present one, or nil when there is none.
func (w *wholeFiles) earlierSetup(roles map[string]string) (*domain.MergedConfig, []string) {
	if len(roles) == 0 {
		return nil, nil
	}
	patterns := w.rolePatterns()

	meta, scope := make([]agreement, len(metaNames)), agreement{}
	for path, text := range roles {
		text = w.plainText(path, []byte(text))
		pattern := closest(patterns[path], text)
		for i := range meta {
			if value, shown := shownValue(pattern, text, i); shown {
				meta[i].add(value)
			}
		}
		if section := marker.ExtractSection(pattern, agents.MemorySectionID); section != "" {
			scope.add(shownScopes(path, section, marker.ExtractSection(text, agents.MemorySectionID))...)
		}
	}

	earlier, differs := *w.cfg, []string(nil)
	take := func(name, now, then string) string {
		if then != now {
			differs = append(differs, fmt.Sprintf("%s %q", name, then))
		}
		return then
	}
	for i, value := range metaValues(&earlier.Meta) {
		*value = take(metaNames[i], *value, meta[i].value(*value))
	}
	now := memoryScope(w.cfg)
	earlier.ActiveContextProfile = &domain.ContextProfile{MemoryScope: take("memory scope", now, scope.value(now))}
	if len(differs) == 0 {
		return nil, nil
	}
	return &earlier, differs
}

// rolesWithoutRecord is empty once a version that keeps records has written to
// the project: what that version left without a record is the user's.
func (w *wholeFiles) rolesWithoutRecord() map[string]string {
	files, err := managed.ListRecordedFiles(w.projectDir)
	if err != nil {
		return nil
	}
	roles := map[string]string{}
	for _, rel := range files {
		path := filepath.Join(w.projectDir, filepath.FromSlash(rel))
		component := cleanup.WholeFileComponent(w.projectDir, path)
		if component == "" || fileutil.LeadsOutside(w.projectDir, path) {
			continue
		}
		data, err := fileutil.ReadText(path)
		if err != nil {
			continue
		}
		record, err := cleanup.Lookup(w.projectDir, path, data)
		if err != nil || record.Known {
			return nil
		}
		if record.Kept {
			continue
		}
		if component == domain.ComponentAgents {
			roles[path] = string(data)
		}
	}
	return roles
}

// rolePatterns returns each role by path as every way of working writes it, with
// everything on and a placeholder for the value of each setting.
func (w *wholeFiles) rolePatterns() map[string][]string {
	setup := *w.cfg
	for i, value := range metaValues(&setup.Meta) {
		*value = placeholder(i)
	}
	setup.ActiveContextProfile = nil
	patterns := map[string][]string{}
	for _, method := range methods {
		w.render(&setup, method, func(a domain.PlannedAction, text []byte, _ string) {
			if a.Component == domain.ComponentAgents {
				patterns[a.TargetPath] = append(patterns[a.TargetPath], w.plainText(a.TargetPath, text))
			}
		})
	}
	return patterns
}

// closest returns the pattern that shares most lines with text, or "" when
// there is no pattern.
func closest(patterns []string, text string) string {
	lines := map[string]bool{}
	for line := range strings.Lines(text) {
		lines[line] = true
	}
	best, most := "", -1
	for _, pattern := range patterns {
		shared := 0
		for line := range strings.Lines(pattern) {
			if lines[line] {
				shared++
			}
		}
		if shared > most {
			best, most = pattern, shared
		}
	}
	return best
}

var anyPlaceholder = regexp.MustCompile("\x00[0-9]+\x00")

// shownValue returns the value of setting i in text, which is empty when the
// line for it is missing. shown is false when the role never shows the setting.
func shownValue(pattern, text string, i int) (value string, shown bool) {
	for line := range strings.Lines(pattern) {
		line = strings.TrimSuffix(line, "\n")
		if !strings.Contains(line, placeholder(i)) {
			continue
		}
		shown = true
		expr, group := "(?m)^", 0
		rest := line
		for n := 1; ; n++ {
			at := anyPlaceholder.FindStringIndex(rest)
			if at == nil {
				break
			}
			if group == 0 && rest[at[0]:at[1]] == placeholder(i) {
				group = n
			}
			expr += regexp.QuoteMeta(rest[:at[0]]) + "(.*?)"
			rest = rest[at[1]:]
		}
		if found := regexp.MustCompile(expr + regexp.QuoteMeta(rest) + "$").FindStringSubmatch(text); found != nil {
			return found[group], true
		}
	}
	return "", shown
}

// shownScopes returns the memory scopes that a role with this memory section may
// have been written with. full is the section with everything on.
func shownScopes(path, full, section string) []string {
	orchestrator := filepath.Base(path) == agents.OrchestratorAgent+".md"
	switch {
	case section == "":
		return []string{memory.ScopeNone}
	case section == full && orchestrator:
		return []string{memory.ScopeProject}
	case section == full:
		return []string{memory.ScopeProject, memory.ScopeSummary}
	case orchestrator:
		return []string{memory.ScopeSummary}
	}
	return nil
}

func memoryScope(cfg *domain.MergedConfig) string {
	if p := cfg.ActiveContextProfile; p != nil && (p.MemoryScope == memory.ScopeNone || p.MemoryScope == memory.ScopeSummary) {
		return p.MemoryScope
	}
	return memory.ScopeProject
}
