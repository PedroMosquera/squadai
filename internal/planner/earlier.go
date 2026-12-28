package planner

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/modelcatalog"
)

// Versions 0.9.0 and 0.10.0 recorded that they created a file, but not what
// they wrote. Later versions do, so an entry for them counts only when that record
// is lost.

// earlierPhrases turns what those versions wrote in a role into the words of
// this version. Change the new side together with a template or a model.
var earlierPhrases = strings.NewReplacer(
	"claude-fable-5-1", "claude-fable-5-2",
	"claude-sonnet-5-5", "claude-sonnet-5-6",
	"gpt-6-astra", "gpt-6.3-astra",
	"gpt-6.1-sol", "gpt-6.2-sol",
	"\neffort: normal\n", "\neffort: medium\n",

	"Use the most capable models available (Claude Sonnet 4.5, GPT-4.1). Prioritize quality over cost.",
	"Use the most capable model available. Prioritize quality over cost.",
	"Use cost-effective models (Claude Haiku 3.5, GPT-4.1-mini). Prioritize budget over capability.",
	"Use the cheapest model that can do the task. Prioritize budget over capability.",
	"Use Claude Sonnet 4 for complex tasks and architecture decisions. Use GPT-4.1-mini for quick edits and simple fixes.",
	"Use a mid-tier model for everyday work. Move up to the most capable model for architecture decisions and hard debugging, and down to the cheapest for quick edits.",

	"search memory: `/memory-search <query>`.\nAfter significant work, capture decisions: `/memory-add <note>`.",
	"search memory: `squadai memory search \"<query>\"`.\nAfter significant work, capture decisions: `squadai memory add \"<note>\"`.",
	"**For deeper research:**\n"+
		"The `@librarian` agent is available for multi-query investigation. Invoke it\n"+
		"with a plain query: `@librarian what do we know about <topic>`.\n"+
		"\n",
	"",
	"and incidents. Sub-agents should use it as follows:\n"+
		"\n"+
		"**Before any research, planning, or implementation task:**\n"+
		"Delegate to @librarian to search memory for relevant prior decisions, ADRs,\n"+
		"runbooks, or context. Pass findings as context to other agents.\n"+
		"\n"+
		"**After any non-trivial task:**\n"+
		"Delegate to @librarian again with a summary of decisions made, asking it to\n"+
		"propose new memory entries. @librarian writes drafts to `docs/memory/_inbox/`;\n"+
		"the user runs `squadai memory promote` to accept them.\n"+
		"\n"+
		"**Available slash commands:**\n"+
		"- `/memory-search <query>`: search and return ranked snippets\n"+
		"- `/memory-add <note>`: add a new entry to the inbox\n"+
		"- `/memory-reindex`: regenerate the index after manual edits\n"+
		"- `/memory-promote`: promote inbox drafts to permanent topic folders",
	"and incidents. Use it as follows:\n"+
		"\n"+
		"**Before any research, planning, or implementation task:**\n"+
		"Run `squadai memory search \"<query>\"` for relevant prior decisions, ADRs,\n"+
		"runbooks, or context. Pass findings as context to other agents.\n"+
		"\n"+
		"**After any non-trivial task:**\n"+
		"Run `squadai memory add \"<note>\"` to capture decisions and learnings. Notes\n"+
		"land in `docs/memory/_inbox/` as drafts; the user runs `squadai memory promote`\n"+
		"to accept them.\n"+
		"\n"+
		"**After manual edits under `docs/memory/`:**\n"+
		"Run `squadai memory reindex` to keep the search index current.",

	"- Search project memory first (`/memory-search`, or ask `@librarian`) before\n  exploring the codebase.",
	"- Search project memory first (`squadai memory search`) before exploring the\n  codebase.",

	// Versions up to 0.11.2 lost the description of Claude Code's orchestrator, so
	// the three that it has now count as none.
	"\ndescription: \"Use this agent when coordinating features, bug fixes, or refactors that benefit from test-driven decomposition. Delegates to specialized sub-agents (Brainstormer, Planner, Implementer, Reviewer, Debugger).\"\n", "\ndescription: |\n",
	"\ndescription: \"Use this agent when coordinating non-trivial features, architectural refactors, or any work that benefits from spec-driven decomposition. Delegates to specialized sub-agents (Explorer, Proposer, Spec Writer, Designer, Task Planner, Implementer, Verifier).\"\n", "\ndescription: |\n",
	"\ndescription: \"Use this agent when coordinating features, bug fixes, or enhancements that benefit from structured delegation but don't require formal spec authoring. Delegates to Implementer, Reviewer, and Tester sub-agents.\"\n", "\ndescription: |\n",

	"SPEC COMPLIANCE VERIFICATION..", "SPEC COMPLIANCE VERIFICATION.",
	"- Do NOT fix code issues yourself; report them as findings\n",
	"- Do NOT fix code or write tests: report them as findings for a permitted writer\n- Never use shell commands (heredoc, redirect) to write or create files\n",
	"implementation matches spec exactly. Any\n   deviation is a bug, not a feature. Output: pass or deviation list.",
	"runs existing checks against the spec; any\n   deviation is a bug. Missing tests go to `@implementer`, then back to\n   `@verifier` to re-verify the updated revision. Output: pass or deviation list.",
)

// newerDefaults are the defaults for OpenCode and Pi that came after the versions
// without a record of contents.
var newerDefaults = []string{"anthropic/claude-fable-5-2", "anthropic/claude-sonnet-5-6"}

var modelLine = regexp.MustCompile(`(?m)^model: (.+)$`)

// roleModel returns the model in the front matter of a role for OpenCode or Pi, or
// "". In other tools it does not matter: the role keeps a model line.
func roleModel(path, text string) string {
	head, _, _ := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if found := modelLine.FindStringSubmatch(head); found != nil && openCodeOrPi(path) != "" {
		return found[1]
	}
	return ""
}

// ModelsTakenOut returns the roles for OpenCode and Pi that actions leave without the
// model they name, by model. Call it after Plan and before the actions run.
func (p *Planner) ModelsTakenOut(actions []domain.PlannedAction) map[string][]string {
	taken := map[string][]string{}
	for _, a := range actions {
		if a.Component != domain.ComponentAgents || openCodeOrPi(a.TargetPath) == "" {
			continue
		}
		before, after, err := p.RenderAction(a, p.whole.homeDir, p.whole.projectDir)
		if err != nil || roleModel(a.TargetPath, string(after)) != "" {
			continue
		}
		if model := roleModel(a.TargetPath, string(before)); model != "" {
			taken[model] = append(taken[model], a.TargetPath)
		}
	}
	return taken
}

// openCodeOrPi returns the tool that a role is for, or "" when it is another one.
func openCodeOrPi(path string) domain.AgentID {
	switch filepath.Base(filepath.Dir(filepath.Dir(path))) {
	case ".opencode":
		return domain.AgentOpenCode
	case ".pi":
		return domain.AgentPi
	}
	return ""
}

// modelsFromCatalog reports whether a models.json gave roles, those without a
// record, the newer models that they name. An apply of those versions wrote every
// role, so each has to name what a models.json or project.json gives it, and most
// a newer model from a models.json. An agent of the user's says nothing.
func (w *wholeFiles) modelsFromCatalog(roles map[string]string) bool {
	catalog, err := modelcatalog.Load(w.homeDir, w.projectDir)
	if err != nil {
		return false
	}
	newer, other := 0, 1
	for path, text := range roles {
		tool := openCodeOrPi(path)
		if _, agent := w.cfg.Agents[strings.TrimSuffix(filepath.Base(path), ".md")]; tool == "" || agent {
			continue
		}
		model := roleModel(path, text)
		listed := catalog.Overrides(string(tool), model)
		switch {
		case listed && slices.Contains(newerDefaults, model):
			newer++
		case listed || model != "" && w.gives[w.digest(path, []byte(text))] != "":
			other++
		default:
			return false
		}
	}
	return newer > other
}

// earlierTexts holds the digests of the skills, commands and workflows that
// versions up to 0.11.1 shipped with other words than this one.
var earlierTexts = map[string]bool{
	"8b0f90c4344f7447c2d861a509d21d80": true, // agents/squadai-manager
	"583897f3ddde16a7f6938ba507d78e7c": true, // commands/memory-promote
	"af46e459893fde97236ece6d3bed6876": true, // commands/memory-search
	"a3ef58fb9bdf44f212fdb9d009976431": true, // commands/squadai-init
	"37f1215261b34f08e006a9c6cb60acaa": true, // commands/squadai-init
	"1e1bdc3c16c5482b405fb8ec6e3a7944": true, // commands/squadai-status
	"aa349d5b1d96a6ca9e6e95f8c00ee4a9": true, // skills/sdd-apply
	"e17719d5169e5126472ea6e4911d4c20": true, // skills/sdd-explore
	"3c08cf1aa8caf52f87a6b7524e1a48ba": true, // skills/sdd-propose
	"d217d6d050b27eda5f258dda73ef3a2a": true, // skills/sdd-spec
	"5dda3cd76219f8477f5d4aea60075961": true, // skills/sdd-tasks
	"7d8f53d1c772943749376eb2bccaf01f": true, // skills/sdd-verify
	"447a193fe938ae08d720e697787a8595": true, // skills/sdd-verify
	"3fdc41987b60ff08ca6c0c2fce304858": true, // skills/context-discipline
	"7fc513c4750e482465a99b1442951c66": true, // skills/find-skills
	"1056e9ad2ba9601299049186a6c9390c": true, // skills/squadai-init-playbook
	"3d92909761046f79d2e44d2d77d97fca": true, // skills/squadai-init-playbook
	"a640d46ce31c41df7307890b0b159542": true, // skills/squadai-init-playbook
	"06635cd8ad4f4e84bd16eea833f6999d": true, // skills/squadai-init-playbook
	"164604472177894f5618b93f08f244cb": true, // skills/testing
	"9afbeecff1ed07dcb7f91f3def95765e": true, // skills/subagent-driven-development
	"4c5009da27b95d87144c4baf097a998c": true, // skills/systematic-debugging
	"6dcdd8ce3aa3de65bd8cda1d3942ccff": true, // skills/test-driven-development
	"53cb717ba27b7e101adac173c14c251d": true, // skills/writing-plans
	"0567d9a138eb3614c981d1235d22799d": true, // workflows/conventional-pipeline
	"e0dca0f42b4345a02f33add82e8af42f": true, // workflows/sdd-pipeline
	"3c68af440bff33db60c9a1b5bc5065df": true, // workflows/tdd-pipeline
}

// earlierSkills returns how versions up to 0.9.0 may have written a skill of the
// setup that is written as text now: without its name, or with a second header
// when the content brings its own.
func earlierSkills(description, text string) [][]byte {
	text = fileutil.PlainText(text)
	head := "---\ndescription: " + description + "\n---\n"
	out := [][]byte{[]byte(head + "\n" + text)}
	if _, body, ok := strings.Cut(text, "\n---\n"); ok {
		out = append(out, []byte(head+body))
	}
	return out
}
