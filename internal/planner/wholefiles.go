package planner

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/agents"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/skills"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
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
	// gives holds the model that this version writes for those of them that are roles
	// for OpenCode or Pi. It writes one only when the setup names it.
	gives map[string]string
	// differs lists the values that only the earlier setup has. tookEarlier says
	// that they decided about a file, and tookModels that newerModels did.
	differs                 []string
	newerModels             bool // see modelsFromCatalog
	tookEarlier, tookModels bool
}

// EarlierValues returns the values that Plan took for the setup's own earlier
// ones to tell SquadAI's roles from the user's, or nil when it needed none.
func (p *Planner) EarlierValues() []string {
	var values []string
	if p.whole != nil && p.whole.tookEarlier {
		values = slices.Clone(p.whole.differs)
	}
	if p.whole != nil && p.whole.tookModels {
		values = append(values, "a newer model than the version that wrote it had")
	}
	return values
}

// WhyKeep returns why the file at path, which SquadAI writes as a whole, must
// not be deleted, or "". Call it after Plan.
func (p *Planner) WhyKeep(path string) (string, error) {
	return p.whole.whyKeep(path, true, false)
}

// WrittenBefore returns SquadAI's text in each file that an older version wrote
// as a whole and left without a record, and that actions do not mention, such as
// a role for a tool that this machine does not have. Call it after Plan.
func (p *Planner) WrittenBefore(actions []domain.PlannedAction) (map[string][]byte, error) {
	w := p.whole
	recorded, err := managed.ListRecordedFiles(w.projectDir)
	if err != nil {
		return nil, fmt.Errorf("read what earlier runs wrote: %w", err)
	}
	var mentioned []os.FileInfo // one file can have two names
	for _, a := range actions {
		if info, err := os.Stat(a.TargetPath); err == nil {
			mentioned = append(mentioned, info)
		}
	}
	texts := map[string][]byte{}
	for _, rel := range recorded {
		path := filepath.Join(w.projectDir, filepath.FromSlash(rel))
		component := cleanup.WholeFileComponent(w.projectDir, path)
		if component == "" || fileutil.LeadsOutside(w.projectDir, path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || slices.ContainsFunc(mentioned, func(m os.FileInfo) bool { return os.SameFile(m, info) }) {
			continue
		}
		data, err := fileutil.ReadText(path)
		if err != nil {
			continue
		}
		record, err := cleanup.Lookup(w.projectDir, path, data)
		if err != nil {
			return nil, fmt.Errorf("read what earlier runs wrote: %w", err)
		}
		if !record.Known && !record.Kept && w.recognizes(path, data, record.Created) {
			texts[path] = cleanup.SquadAIText(component, data)
		}
	}
	return texts, nil
}

// keepUserFiles returns actions without changes to a whole file that holds
// something SquadAI did not write. One skipped action per file says why.
func (w *wholeFiles) keepUserFiles(actions []domain.PlannedAction, overwrite bool) ([]domain.PlannedAction, error) {
	own, err := managed.ListKept(w.projectDir)
	if err != nil {
		return nil, fmt.Errorf("read which files the user keeps: %w", err)
	}
	var out []domain.PlannedAction
	kept := map[string]bool{}
	for _, a := range actions {
		if a.Action == domain.ActionSkip && a.Mode == "" && !overwrite && managed.IsKept(w.projectDir, own, a.TargetPath) {
			if kept[a.TargetPath] {
				continue
			}
			kept[a.TargetPath] = true
			a.Mode = domain.ModeKeptForUser
			a.Description = fmt.Sprintf("keep %s: %s", a.TargetPath, cleanup.KeptByUser)
		}
		if a.Action == domain.ActionSkip || a.Component == domain.ComponentCleanup {
			out = append(out, a)
			continue
		}
		if link, _ := fileutil.LinkProblem(w.projectDir, a.TargetPath); link != "" {
			out = append(out, a) // cleanup.LeaveLinks says why it stays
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
		default:
			a.Description = fmt.Sprintf("keep %s: %s. SquadAI's version was not written; to get it, delete the file and apply again", a.TargetPath, why)
			if why != cleanup.NotWritten && why != cleanup.KeptByUser {
				a.Unmet = []string{"SquadAI's version"}
				if cleanup.CanKeep(w.projectDir, a.TargetPath) {
					a.Description += ". To keep yours for good, run 'squadai keep' with the file"
				}
			}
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
	if overwrite && !toDelete {
		return "", nil
	}
	data, err := fileutil.ReadText(path)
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
	case record.Kept:
		return cleanup.KeptByUser, nil
	case toDelete && !record.Created:
		return cleanup.ThereBefore, nil
	case overwrite, record.Same:
		return "", nil
	case record.Known:
		return cleanup.Changed, nil
	case len(data) == 0 && !record.Created || w.recognizes(path, data, record.Created):
		return "", nil
	case record.Created:
		return cleanup.NoRecord, nil
	}
	return cleanup.NotWritten, nil
}

// recognizes reports whether data, the content of the file at path, is exactly
// what SquadAI writes for the setup, or what an earlier version wrote. Do not
// ask it about a file that the record calls changed: a change of the user's may
// look like another version. created says that the record has the file without its
// content, as versions up to 0.10.0 left it.
func (w *wholeFiles) recognizes(path string, data []byte, created bool) bool {
	digest := w.digest(path, data)
	if earlierTexts[digest] {
		return true
	}
	if w.own == nil {
		w.gives = map[string]string{}
		w.own = w.texts(w.cfg)
		roles := w.rolesWithoutRecord()
		w.newerModels = w.modelsFromCatalog(roles)
		setup, differs := w.earlierSetup(roles)
		if w.differs = differs; setup != nil {
			w.earlier = w.texts(setup)
		}
	}
	if !w.own[digest] && !w.earlier[digest] {
		return false
	}
	if created && slices.Contains(newerDefaults, roleModel(path, string(data))) && !slices.Contains(newerDefaults, w.gives[digest]) {
		if w.gives[digest] != "" || !w.newerModels {
			return false
		}
		w.tookModels = true
	}
	w.tookEarlier = w.tookEarlier || !w.own[digest]
	return true
}

// texts returns the digests of what SquadAI may write as a whole file for
// setup, with every tool and part on and any way of working.
func (w *wholeFiles) texts(setup *domain.MergedConfig) map[string]bool {
	own := map[string]bool{}
	for _, mode := range []string{"warn", "ask", "block"} {
		text := hooks.PiBudgetExtension(domain.UsageConfig{DailyTokenBudget: 1, Enforcement: mode})
		own[w.digest(hooks.PiBudgetExtensionPath(w.projectDir), []byte(text))] = true
	}
	// A role that names Context7 is from before the setup or a profile dropped it.
	// One that lacks it although the setup has it may be a change of the user's.
	more := *setup
	more.MCP = maps.Clone(setup.MCP)
	if more.MCP == nil {
		more.MCP = map[string]domain.MCPServerDef{}
	}
	more.MCP["context7"] = domain.MCPServerDef{Enabled: true}
	setups := []*domain.MergedConfig{setup, &more}
	for _, setup := range setups {
		for _, method := range methods {
			w.render(setup, method, func(a domain.PlannedAction, text []byte, model string) {
				digest := w.digest(a.TargetPath, text)
				own[digest] = true
				if !slices.Contains(newerDefaults, w.gives[digest]) {
					w.gives[digest] = model
				}
				if def, custom := setup.Skills[skills.CustomName(a)]; custom && a.Component == domain.ComponentSkills {
					for _, earlier := range earlierSkills(def.Description, string(text)) {
						own[w.digest(a.TargetPath, earlier)] = true
					}
				}
			})
		}
	}
	return own
}

var methods = []domain.Methodology{domain.MethodologyTDD, domain.MethodologySDD, domain.MethodologyConventional}

// render calls visit with every text that setup makes SquadAI write as a whole
// file for a way of working, with every tool and part on, and with what earlier
// versions made of the roles for OpenCode and Pi. model is the one that this version
// writes for such a role, or "".
func (w *wholeFiles) render(setup *domain.MergedConfig, method domain.Methodology, visit func(a domain.PlannedAction, text []byte, model string)) {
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
			model := ""
			if _, text, err := p.RenderAction(a, w.homeDir, w.projectDir); err == nil {
				model = roleModel(a.TargetPath, string(text))
				visit(a, text, model)
			}
			if a.Component == domain.ComponentAgents && (a.Agent == domain.AgentOpenCode || a.Agent == domain.AgentPi) {
				if texts, err := p.agentsInstaller.RenderEarlier(a); err == nil {
					for _, text := range texts {
						visit(a, []byte(text), model)
					}
				}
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
	text := fileutil.PlainText(string(data))
	text = string(cleanup.SquadAIText(cleanup.WholeFileComponent(w.projectDir, path), []byte(text)))
	return strings.TrimRight(earlierPhrases.Replace(text), "\n")
}
