package permissions

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
)

// ConsentKey is not "permission", which stands for the user's own rules in the same file.
const ConsentKey = "permission rules"

// weakened are examples of what OpenCode would answer less strictly.
type weakened []loss

type loss struct {
	rule    string   // of the user's, with its file and its answer
	answers []answer // of each version that would no longer follow it for everything
	unclear bool     // because of a file with rules that are not known
}

type answer struct {
	version openCodeVersion
	effect  string // empty when that is not certain
}

// comparison finds out what SquadAI's rules in the project's file target would weaken.
type comparison struct {
	*Installer
	target string
	left   int
	also   func(v openCodeVersion) change // what has to be weaker too, or nil
	others map[openCodeVersion][]openCodeFile
}

// withhold returns action, which adds SquadAI's rules to doc, or a skip when OpenCode would then
// answer something less strictly than it does with the files that it reads now.
func (i *Installer) withhold(action domain.PlannedAction, doc map[string]any, order *fileutil.KeyOrder) (domain.PlannedAction, error) {
	if action.Agent != domain.AgentOpenCode || action.Action == domain.ActionSkip {
		return action, nil
	}
	c := comparison{Installer: i, target: action.TargetPath, left: maxWork}
	file := openCodeFile{doc: doc, order: order}
	after, gone, err := c.withOurs(file)
	if err != nil {
		return action, err
	}
	before := file.less(gone) // without SquadAI's rules that go, the user's own files decide
	weaker := c.weakens(before, after)
	if len(weaker) == 0 {
		return action, nil
	}
	instead, err := c.goWithout(file, weaker.unclear())
	if err != nil {
		return action, err
	}
	action.Waits = &domain.Waiting{Action: action, Question: weaker.question(), Instead: toAccept + instead}
	action.Action, action.Mode = domain.ActionSkip, domain.ModeLeftAsIs
	action.Unmet = []string{"SquadAI's permission rules"}
	action.Description = fmt.Sprintf("left SquadAI's permission rules out of %s: with them, %s", action.TargetPath, weaker)
	return action, nil
}

// uncovers returns action, or one that waits with the whole file when the rules of SquadAI's that
// stay in doc, the content without some earlier settings, answer something less strictly than the
// file does now.
func (i *Installer) uncovers(action domain.PlannedAction, doc map[string]any, order *fileutil.KeyOrder) (domain.PlannedAction, error) {
	if action.Agent != domain.AgentOpenCode {
		return action, nil
	}
	now, err := readSettings(i.projectDir, action.TargetPath, action.Agent)
	same := func(key string) bool { return reflect.DeepEqual(now[key], doc[key]) }
	if err != nil || same("permission") && same("tools") && same("permissions") {
		return action, nil // for a file with a problem, Apply says it
	}
	c := comparison{Installer: i, target: action.TargetPath, left: maxWork}
	left, waiting := openCodeFile{doc: doc, order: order}, action
	next := left
	if action.NeedsYes() {
		waiting = action.AfterYes()
	} else if action.Action != domain.ActionSkip {
		_, gone, err := c.withOurs(next)
		if err != nil {
			return action, err
		}
		next = next.less(gone)
	}
	if len(i.oursIn(next)) == 0 {
		return action, nil
	}
	file := openCodeFile{doc: now, order: orderOf(i.projectDir, action.TargetPath)}
	weaker := c.weakensToo(file, next)
	sure := slices.ContainsFunc(weaker, func(l loss) bool { return !l.unclear })
	if len(weaker) == 0 || !sure && !c.loosensAlone(file, next) {
		return action, nil
	}
	if action.NeedsYes() {
		after, _, err := c.withOurs(left)
		if err != nil {
			return action, err
		}
		if all := c.weakensToo(file, after); len(all) > 0 {
			weaker = all // the yes puts the missing rules in as well
		}
	}
	instead, err := c.goWithout(left, weaker.unclear())
	if err != nil {
		return action, err
	}
	instead = "To keep your rules, undo the change to the settings in .squadai/project.json. " + instead
	action.Waits = &domain.Waiting{Action: waiting, Question: weaker.question(), Instead: toAccept + instead, WholeFile: true}
	action.Action, action.Mode = domain.ActionSkip, domain.ModeLeftAsIs
	action.Unmet = []string{"the settings from .squadai/project.json"}
	action.Description = fmt.Sprintf("left the settings and rules in %s as they are: without the settings that went, SquadAI's permission rules decide, and %s", action.TargetPath, weaker)
	return action, nil
}

// weakensToo compares next with file, and names what is weaker because of SquadAI's rules in next.
func (c *comparison) weakensToo(file, next openCodeFile) weakened {
	c.also = func(v openCodeVersion) change {
		return change{before: c.answering(v, c.read(v, file)), after: c.answering(v, c.read(v, next))}
	}
	return c.weakens(next.less(c.oursIn(next)), next)
}

// loosensAlone reports whether next lets through what file does not, each without any other file.
func (c *comparison) loosensAlone(file, next openCodeFile) bool {
	return slices.ContainsFunc([]openCodeVersion{1, 2}, func(v openCodeVersion) bool {
		found, proven := loosened(v, &c.left, change{before: c.answering(v, []openCodeFile{file}), after: c.answering(v, []openCodeFile{next})})
		return len(found) > 0 || !proven
	})
}

// AfterSettingsOnly returns an action that waits when content, what settings leave of their file,
// uncovers SquadAI's rules. Those stay in the file when the setup does without the permissions.
func (i *Installer) AfterSettingsOnly(settings domain.PlannedAction, homeDir, projectDir string, content []byte) (domain.PlannedAction, error) {
	i.homeDir, i.projectDir = homeDir, projectDir
	action := domain.PlannedAction{Agent: settings.Agent, Component: domain.ComponentPermissions, Action: domain.ActionSkip, TargetPath: settings.TargetPath}
	doc, err := fileutil.DecodeJSONObject(content)
	if err != nil {
		return action, nil // Apply says what is wrong with the file
	}
	return i.uncovers(action, doc, fileutil.ReadKeyOrder(content))
}

// withOurs returns file with SquadAI's rules in it, and the rules that go.
func (c *comparison) withOurs(file openCodeFile) (after openCodeFile, gone [][]string, err error) {
	order := file.order.Clone()
	_, merged, gone, err := c.withOverlay(c.projectDir, c.target, file.doc, order, domain.AgentOpenCode)
	if err != nil {
		return after, nil, err
	}
	content, err := order.Marshal(merged)
	return openCodeFile{doc: merged, order: fileutil.ReadKeyOrder(content)}, gone, err
}

func (c *comparison) read(v openCodeVersion, own openCodeFile) []openCodeFile {
	if c.others == nil {
		c.others = map[openCodeVersion][]openCodeFile{}
	}
	if c.others[v] == nil {
		c.others[v] = v.files(c.homeDir, c.projectDir, &openCodeFile{})
	}
	if data, err := own.order.Marshal(own.doc); err == nil {
		own = asRead(data)
	}
	files, now := slices.Clone(c.others[v]), own.deciding()
	for i, f := range files {
		if f.own {
			now.path, now.own = f.path, true
			files[i] = now
		}
	}
	return files
}

// weakens compares the answers of OpenCode with before and with after as the project's file.
func (c *comparison) weakens(before, after openCodeFile) (weaker weakened) {
	for _, v := range []openCodeVersion{1, 2} {
		files := c.read(v, before)
		if v == 1 && slices.ContainsFunc(files, func(f openCodeFile) bool { return f.newer && f.bad == "" && !f.own }) {
			continue // the project's own file does not count, its settings can go while SquadAI's rules stay
		}
		if n := slices.IndexFunc(files, func(f openCodeFile) bool { return f.bad != "" }); n >= 0 {
			weaker = weaker.with(loss{rule: c.short(files[n].path) + " may deny (the file " + files[n].bad + ")", unclear: true}, answer{version: v})
			continue
		}
		changes := []change{{before: c.answering(v, files), after: c.answering(v, c.read(v, after))}}
		if c.also != nil {
			changes = append(changes, c.also(v))
		}
		found, proven := loosened(v, &c.left, changes...)
		for _, f := range found {
			rule := "it " + verb(f.was, 1) + " by itself"
			if by, path := c.ruleBehind(v, files, f); path != "" {
				rule = fmt.Sprintf("your files %s, such as %s %s in %s", verb(f.was, 2), strings.Trim(jsonNote(by.section), `"`), jsonNote(by.glob), c.short(path))
			}
			weaker = weaker.with(loss{rule: rule}, answer{v, f.is})
		}
		if !proven {
			weaker = weaker.with(loss{rule: "your files deny, which have too many patterns to be sure"}, answer{version: v})
		}
	}
	return weaker
}

// with returns w with now, the least strict answer of its version when the same rule is there.
func (w weakened) with(l loss, now answer) weakened {
	i := slices.IndexFunc(w, func(other loss) bool { return other.rule == l.rule })
	if i < 0 {
		l.answers = []answer{now}
		return append(w, l)
	}
	n := slices.IndexFunc(w[i].answers, func(a answer) bool { return a.version == now.version })
	if n < 0 {
		w[i].answers = append(w[i].answers, now)
	} else if managed.RuleStrength(now.effect) < managed.RuleStrength(w[i].answers[n].effect) {
		w[i].answers[n] = now
	}
	return w
}

func (w weakened) unclear() bool {
	return slices.ContainsFunc(w, func(l loss) bool { return l.unclear })
}

func (i *Installer) short(path string) string {
	for _, home := range []string{i.homeDir, realPaths()(i.homeDir)} {
		if below, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(below) {
			return filepath.Join("~", below)
		}
	}
	return path
}

// ruleBehind returns the rule in files that gives the answer found.was, and its file: that of
// the project only when no other has one.
func (c *comparison) ruleBehind(v openCodeVersion, files []openCodeFile, found looser) (by rule, path string) {
	for _, file := range slices.Backward(files) {
		for _, r := range slices.Backward(v.rulesFor(found.tool, v.rulesOf([]openCodeFile{file}))) {
			if r.effect == found.was && Covers(slashes(v.inHome(c.homeDir, r)), found.request) {
				if by, path = r, file.path; path != c.target {
					return by, path
				}
				break
			}
		}
	}
	return by, path
}

// answering returns all rules of OpenCode when it reads files, its own first, as it compares them.
func (c *comparison) answering(v openCodeVersion, files []openCodeFile) []rule {
	rules := v.rulesOf(files)
	for i, r := range rules {
		rules[i].glob = v.inHome(c.homeDir, r)
	}
	return append(v.ownRules(), rules...)
}

const toAccept = "To accept SquadAI's rules, run 'squadai apply' in a terminal and choose them in the review. "

// goWithout says how to do without SquadAI's rules when file is the project's.
func (c *comparison) goWithout(file openCodeFile, unclear bool) (string, error) {
	text := "To go without SquadAI's permission rules, in every tool and for everybody on the project, set \"enabled\" to false for \"permissions\" under \"components\" in .squadai/project.json"
	if unclear {
		text = "SquadAI can compare when each file is valid JSON that it can read, without {env:...} and {file:...} in its rules or where they can change them, such as outside quotes. " + text
	}
	_, gone, err := c.withOurs(file)
	if err != nil {
		return "", err
	}
	patterns := map[string][]string{}
	ours := append(c.oursIn(file), gone...)
	for _, rule := range ours {
		for _, pattern := range rule[1:] {
			patterns[rule[0]] = append(patterns[rule[0]], jsonNote(pattern))
		}
	}
	left, _ := file.less(ours).doc["permission"].(map[string]any)
	var parts []string
	for _, section := range slices.Sorted(maps.Keys(patterns)) {
		if left[section] == nil { // OpenCode 1 takes an empty one for a rule
			parts = append(parts, "the whole section "+jsonNote(section))
			continue
		}
		slices.Sort(patterns[section])
		parts = append(parts, strings.Join(slices.Compact(patterns[section]), ", ")+" in "+jsonNote(section))
	}
	if len(parts) > 0 {
		text += ", and delete them from \"permission\" in the project's opencode.json: " + strings.Join(parts, ", and ")
	}
	return text + ".", nil
}

// oursIn returns the paths of the rules in file that are the same as SquadAI's, without those that
// the settings of the setup ask for, because they come back when somebody deletes them.
func (i *Installer) oursIn(file openCodeFile) (own [][]string) {
	rules, _ := file.doc["permission"].(map[string]any)
	asked, _ := i.declared[string(domain.AgentOpenCode)].Settings["permission"].(map[string]any)
	ours, _ := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	for tool, patterns := range ours {
		for _, section := range []string{tool, "shell"} {
			for pattern, effect := range patterns.(map[string]any) {
				rule := []string{section, pattern}
				if (section == tool || SameTool(section, tool)) && valueIn(rules, rule) == effect && valueIn(asked, rule) != effect {
					own = append(own, rule)
				}
			}
		}
	}
	return own
}

// less returns file without the permission rules at paths.
func (file openCodeFile) less(paths [][]string) openCodeFile {
	rules, isMap := file.doc["permission"].(map[string]any)
	if !isMap || len(paths) == 0 {
		return file
	}
	file.doc, file.order = maps.Clone(file.doc), file.order.Clone()
	left, places := withoutRules(rules, file.order.Child("permission"), paths)
	file.doc["permission"], *file.order.Child("permission") = left, *places
	return file
}

// weakenedByOurs warns when rules of SquadAI's in the project's file doc weaken another file.
func (i *Installer) weakenedByOurs(target string, doc map[string]any) ([]domain.VerifyResult, error) {
	file := openCodeFile{doc: doc, order: orderOf(i.projectDir, target)}
	ours := i.oursIn(file)
	if len(ours) == 0 {
		return nil, nil
	}
	c, none := comparison{Installer: i, target: target, left: maxWork}, openCodeFile{order: &fileutil.KeyOrder{}}
	c.also = func(v openCodeVersion) change {
		return change{before: c.answering(v, c.read(v, none)), after: c.answering(v, c.read(v, file))}
	}
	weaker := c.weakens(file.less(ours), file)
	if !slices.ContainsFunc(weaker, func(l loss) bool { return l.unclear || l.answers[0].effect != "" }) {
		return nil, nil
	}
	instead, err := c.goWithout(file, weaker.unclear())
	if err != nil {
		return nil, err
	}
	return []domain.VerifyResult{{
		Check: "permissions-weaken-another-file", Passed: true, Severity: domain.SeverityWarning, Component: string(domain.ComponentPermissions),
		Message: fmt.Sprintf("%s has rules of SquadAI's with which %s. %s", target, weaker, instead),
	}}, nil
}

// ownRules are the rules of OpenCode's own for what SquadAI has rules for.
func (v openCodeVersion) ownRules() []rule {
	return []rule{{"*", "*", "allow"}, {"read", "*.env", "ask"}, {"read", "*.env.*", "ask"}, {"read", "*.env.example", "allow"}}
}

// verb returns the word for what as many versions do.
func verb(effect string, versions int) string {
	words := map[string][2]string{"allow": {"allows", "allow"}, "ask": {"asks about", "ask about"}, "deny": {"denies", "deny"}, "": {"may allow", "may allow"}}
	return words[effect][versions-1]
}

func (l loss) String() string {
	now := fmt.Sprintf("OpenCode %d %s", l.answers[0].version, verb(l.answers[0].effect, 1))
	if len(l.answers) == 2 && l.answers[0].effect == l.answers[1].effect {
		now = "OpenCode 1 and OpenCode 2 " + verb(l.answers[0].effect, 2)
	} else if len(l.answers) == 2 {
		now += fmt.Sprintf(" and OpenCode %d %s", l.answers[1].version, verb(l.answers[1].effect, 1))
	}
	return now + " some of what " + l.rule
}

func (w weakened) String() string {
	var all []string
	for _, l := range w {
		all = append(all, l.String())
	}
	return strings.Join(all, ", and ")
}

func (w weakened) question() domain.Conflict {
	ours := overlayForAgent(domain.AgentOpenCode)["permission"].(map[string]any)
	commands := slices.Sorted(maps.Keys(ours["bash"].(map[string]any)))
	var rules []string
	for _, l := range w {
		rules = append(rules, "what "+l.rule)
	}
	return domain.Conflict{Key: ConsentKey, UserValue: strings.Join(rules, ", and "), IncomingValue: fmt.Sprintf(
		"ask before %s, and never read files with secrets. With these rules, %s", strings.Join(commands, ", "), w)}
}

// HoldSettings lets the settings in actions wait with rules, when that waits with the whole file.
func HoldSettings(actions []domain.PlannedAction, rules domain.PlannedAction) {
	for i, a := range actions {
		if rules.NeedsYes() && rules.Waits.WholeFile && a.Component == domain.ComponentSettings && a.TargetPath == rules.TargetPath && !a.Stays() {
			actions[i] = rules.WaitWith(a)
		}
	}
}
