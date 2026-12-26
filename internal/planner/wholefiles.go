package planner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/skills"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/scan"
)

// wholeFiles tells SquadAI's own text in the files that it writes as a whole
// from the user's.
type wholeFiles struct {
	cfg                 *domain.MergedConfig
	homeDir, projectDir string
	// Digests of SquadAI's texts for the present setup, and for the one that
	// roles without a record show. See recognizes.
	own, earlier map[string]bool
	// differs lists the values that only the earlier setup has. tookEarlier says
	// that they decided about a file.
	differs     []string
	tookEarlier bool
}

// EarlierValues returns the values that Plan took for the setup's own earlier
// ones to tell SquadAI's roles from the user's, or nil when it needed none.
func (p *Planner) EarlierValues() []string {
	if p.whole == nil || !p.whole.tookEarlier {
		return nil
	}
	return p.whole.differs
}

// KeptFiles returns why each file stays that SquadAI would write as a whole if
// the user had not written or changed it, by path.
func (p *Planner) KeptFiles(cfg *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) (map[string]string, error) {
	actions, err := p.Plan(cfg, adapters, homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	kept := map[string]string{}
	for _, a := range actions {
		if a.Mode == domain.ModeKeptForUser && a.Component != domain.ComponentCleanup {
			kept[a.TargetPath] = a.Description
		}
	}
	return kept, nil
}

// WhyKeep returns why the file at path, which SquadAI writes as a whole, must
// not be deleted, or "". Call it after Plan.
func (p *Planner) WhyKeep(path string) (string, error) {
	return p.whole.whyKeep(path, true, false)
}

// keepUserFiles returns actions without changes to a whole file that holds
// something SquadAI did not write. One skipped action per file says why.
func (w *wholeFiles) keepUserFiles(actions []domain.PlannedAction, overwrite bool) ([]domain.PlannedAction, error) {
	var out []domain.PlannedAction
	kept := map[string]bool{}
	for _, a := range actions {
		if a.Action == domain.ActionSkip || a.Component == domain.ComponentCleanup {
			out = append(out, a)
			continue
		}
		if cleanup.WholeFileComponent(w.projectDir, a.TargetPath) == "" {
			if writesWholeFile(a) {
				return nil, fmt.Errorf("%s is outside the folders for roles, skills, commands and workflows, so SquadAI does not write it", a.TargetPath)
			}
			out = append(out, a)
			continue
		}
		why, err := w.whyKeep(a.TargetPath, a.Action == domain.ActionDelete, overwrite)
		if err != nil {
			return nil, err
		}
		if why == "" {
			out = append(out, a)
			continue
		}
		if kept[a.TargetPath] {
			continue
		}
		kept[a.TargetPath] = true
		switch {
		case a.Action == domain.ActionDelete:
			a.Component = domain.ComponentCleanup
			a.Description = fmt.Sprintf("keep %s: the setup no longer uses it, but %s", a.TargetPath, why)
		case why == cleanup.OutsideProject:
			a.Description = fmt.Sprintf("keep %s: %s, so SquadAI does not write it", a.TargetPath, why)
		default:
			a.Description = fmt.Sprintf("keep %s: %s. SquadAI's version was not written; to get it, delete the file and apply again", a.TargetPath, why)
		}
		a.Action, a.Mode = domain.ActionSkip, domain.ModeKeptForUser
		out = append(out, a)
	}
	return out, nil
}

// writesWholeFile reports whether a replaces its file instead of a part of it.
func writesWholeFile(a domain.PlannedAction) bool {
	switch a.Component {
	case domain.ComponentSkills, domain.ComponentCommands, domain.ComponentWorkflows:
		return true
	case domain.ComponentAgents:
		return !agents.WritesPart(a)
	case domain.ComponentPlugins:
		return strings.HasPrefix(a.Description, "plugin:skill:")
	}
	return false
}

// whyKeep returns why SquadAI must not write the file at path, or not delete
// it, or "".
func (w *wholeFiles) whyKeep(path string, toDelete, overwrite bool) (string, error) {
	if w.leadsOutside(path) {
		return cleanup.OutsideProject, nil
	}
	if overwrite && !toDelete {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	record, err := cleanup.Lookup(w.projectDir, path, data)
	switch {
	case err != nil:
		return "", fmt.Errorf("read what earlier runs wrote: %w", err)
	case toDelete && !record.Created:
		return cleanup.ThereBefore, nil
	case overwrite, record.Same:
		return "", nil
	case record.Known:
		return cleanup.Changed, nil
	case len(data) == 0 && !record.Created || w.recognizes(path, data):
		return "", nil
	case record.Created:
		return cleanup.NoRecord, nil
	}
	return cleanup.NotWritten, nil
}

// leadsOutside is cleanup.LeadsOutside for a file that may not exist yet.
func (w *wholeFiles) leadsOutside(path string) bool {
	for ; strings.HasPrefix(path, w.projectDir+string(filepath.Separator)); path = filepath.Dir(path) {
		if _, err := os.Lstat(path); err == nil {
			return cleanup.LeadsOutside(w.projectDir, path)
		}
	}
	return false
}

// recognizes reports whether data, the content of the file at path, is exactly
// what SquadAI writes for the setup, or what an earlier version wrote. Do not
// ask it about a file that the record calls changed: a change of the user's may
// look like another version.
func (w *wholeFiles) recognizes(path string, data []byte) bool {
	digest := w.digest(path, data)
	if earlierTexts[digest] {
		return true
	}
	if w.own == nil {
		w.own = w.texts(w.cfg)
		setup, differs := w.earlierSetup()
		if w.differs = differs; setup != nil {
			w.earlier = w.texts(setup)
		}
	}
	if w.own[digest] {
		return true
	}
	w.tookEarlier = w.tookEarlier || w.earlier[digest]
	return w.earlier[digest]
}

// texts returns the digests of what SquadAI may write as a whole file for
// setup, with every tool and part on and any way of working.
func (w *wholeFiles) texts(setup *domain.MergedConfig) map[string]bool {
	own := map[string]bool{}
	for _, mode := range []string{"warn", "ask", "block"} {
		text := hooks.PiBudgetExtension(domain.UsageConfig{DailyTokenBudget: 1, Enforcement: mode})
		own[w.digest(hooks.PiBudgetExtensionPath(w.projectDir), []byte(text))] = true
	}
	for _, method := range methods {
		w.render(setup, method, func(a domain.PlannedAction, text []byte) {
			own[w.digest(a.TargetPath, text)] = true
			if def, custom := setup.Skills[skills.CustomName(a)]; custom && a.Component == domain.ComponentSkills {
				for _, earlier := range earlierSkills(def.Description, string(text)) {
					own[w.digest(a.TargetPath, earlier)] = true
				}
			}
		})
	}
	return own
}

var methods = []domain.Methodology{domain.MethodologyTDD, domain.MethodologySDD, domain.MethodologyConventional}

// render calls visit with every text that setup makes SquadAI write as a whole
// file for a way of working, with every tool and part on.
func (w *wholeFiles) render(setup *domain.MergedConfig, method domain.Methodology, visit func(a domain.PlannedAction, text []byte)) {
	every := *setup
	if method != setup.Methodology {
		every.Methodology, every.Team = method, domain.DefaultTeam(method)
	}
	every.ActiveContextProfile = &domain.ContextProfile{MemoryScope: memoryScope(setup)}
	every.Usage = domain.UsageConfig{}
	every.Adapters = map[string]domain.AdapterConfig{}
	every.Components = map[string]domain.ComponentConfig{}
	for _, id := range []domain.ComponentID{domain.ComponentAgents, domain.ComponentSkills, domain.ComponentCommands, domain.ComponentWorkflows, domain.ComponentPlugins} {
		every.Components[string(id)] = domain.ComponentConfig{Enabled: true, Settings: setup.Components[string(id)].Settings}
	}
	for _, tool := range scan.AllAdapters() {
		every.Adapters[string(tool.ID())] = domain.AdapterConfig{Enabled: true, Settings: setup.Adapters[string(tool.ID())].Settings}
		p := New()
		actions, err := p.planWanted(&every, tool, w.homeDir, w.projectDir)
		if err != nil {
			continue
		}
		for _, a := range actions {
			if a.Action == domain.ActionDelete || cleanup.WholeFileComponent(w.projectDir, a.TargetPath) == "" {
				continue
			}
			if _, text, err := p.RenderAction(a, w.homeDir, w.projectDir); err == nil {
				visit(a, text)
			}
		}
	}
}

// digest identifies a text whatever version of SquadAI wrote it.
func (w *wholeFiles) digest(path string, data []byte) string {
	return managed.Digest([]byte(w.plainText(path, data)))
}

// plainText returns data in the words of this version, without what may differ
// from one checkout or one /squadai-init to the next.
func (w *wholeFiles) plainText(path string, data []byte) string {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = string(cleanup.SquadAIText(cleanup.WholeFileComponent(w.projectDir, path), []byte(text)))
	return strings.TrimRight(earlierPhrases.Replace(text), "\n")
}
