package agents

import (
	"regexp"
	"strings"
	"testing"

	"github.com/PedroMosquera/squadai/internal/assets"
)

func sddRenderData() TemplateData {
	return TemplateData{
		Methodology:  "sdd",
		Language:     "Go",
		TestCommand:  "go test ./...",
		BuildCommand: "go build ./...",
		SkillsDir:    ".claude/skills",
	}
}

func renderSDDAsset(t *testing.T, path string) string {
	t.Helper()
	out, err := renderTemplate(path, assets.MustRead(path), sddRenderData())
	if err != nil {
		t.Fatalf("render %s: %v", path, err)
	}
	return out
}

var (
	writeTestsInstruction = regexp.MustCompile(`(?i)\b(write|add|create|author|edit|modify)\b[^.\n]{0,40}\b(tests?|test files?|coverage)\b`)
	negation              = regexp.MustCompile(`(?i)\b(do not|don't|never|must not|cannot|can't|without)\b`)
)

// writeInstructionLines returns the lines that tell the reader to write or
// edit tests without a negation on the same line.
func writeInstructionLines(text string) []string {
	var hits []string
	for _, line := range strings.Split(text, "\n") {
		if writeTestsInstruction.MatchString(line) && !negation.MatchString(line) {
			hits = append(hits, strings.TrimSpace(line))
		}
	}
	return hits
}

func TestVerifierSkill_NoWriteInstructions_AC_1(t *testing.T) {
	verifier := renderSDDAsset(t, "teams/sdd/verifier.md")
	skill := renderSDDAsset(t, "skills/sdd/sdd-verify/SKILL.md")

	if !strings.Contains(verifier, "write: false") || !strings.Contains(verifier, "edit: false") {
		t.Fatalf("verifier is expected to stay write-disabled:\n%s", verifier)
	}
	for name, text := range map[string]string{"verifier role": verifier, "sdd-verify skill": skill} {
		for _, line := range writeInstructionLines(text) {
			t.Errorf("%s tells a write-disabled role to write or edit tests: %q", name, line)
		}
	}
}

func TestVerifierSkill_RunReportHandOffReverify_AC_1(t *testing.T) {
	combined := renderSDDAsset(t, "teams/sdd/verifier.md") + "\n" + renderSDDAsset(t, "skills/sdd/sdd-verify/SKILL.md")
	required := map[string]*regexp.Regexp{
		"run existing checks":                 regexp.MustCompile(`(?i)run[^.\n]{0,40}existing (tests?|checks?)`),
		"report missing coverage":             regexp.MustCompile(`(?i)report[^.\n]{0,60}(missing|untested|uncovered)`),
		"hand missing tests to a writer role": regexp.MustCompile(`(?i)(hand|route|send|return)[^.\n]{0,60}(writer|implementer)`),
		"re-verify the updated revision":      regexp.MustCompile(`(?i)re-?verif[^.\n]{0,60}(updated|revision|new)|(updated|revision)[^.\n]{0,60}re-?verif`),
		"no shell workaround for read-only":   regexp.MustCompile(`(?i)(not|never|no)[^.\n]{0,60}(shell|bash|heredoc|redirect)[^.\n]{0,60}(write|edit|create)`),
	}
	for name, re := range required {
		if !re.MatchString(combined) {
			t.Errorf("verifier role + skill do not say: %s (pattern %s)", name, re)
		}
	}
}

// verifyStep returns the "8. **Verify**" list item of an SDD orchestrator,
// up to the next blank line.
func verifyStep(t *testing.T, text string) string {
	t.Helper()
	i := strings.Index(text, "**Verify**")
	if i < 0 {
		t.Fatalf("no **Verify** step in orchestrator:\n%s", text)
	}
	rest := text[i:]
	if j := strings.Index(rest, "\n\n"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func TestSDDOrchestrator_MissingTestsRouteToWriterAndBack_AC_1(t *testing.T) {
	for _, variant := range []string{"native", "prompt"} {
		t.Run(variant, func(t *testing.T) {
			step := verifyStep(t, renderSDDAsset(t, "teams/sdd/orchestrator-"+variant+".md"))
			if !regexp.MustCompile(`(?i)missing (tests?|coverage)`).MatchString(step) {
				t.Errorf("verify step does not mention missing tests/coverage:\n%s", step)
			}
			if !regexp.MustCompile(`(?i)(writer|implementer)`).MatchString(step) {
				t.Errorf("verify step does not route missing tests to a writer role:\n%s", step)
			}
			if !regexp.MustCompile(`(?i)re-?verif|back to (the )?verif|verifier again`).MatchString(step) {
				t.Errorf("verify step does not send the updated revision back to verify:\n%s", step)
			}
		})
	}
}

func TestSDDOrchestratorSolo_AgentWritesMissingTestsAndRunsThem_AC_1(t *testing.T) {
	step := verifyStep(t, renderSDDAsset(t, "teams/sdd/orchestrator-solo.md"))
	if !regexp.MustCompile(`(?i)write[^.\n]{0,40}missing (tests?|coverage)|missing (tests?|coverage)[^.\n]{0,60}write`).MatchString(step) {
		t.Errorf("solo verify step does not make the single agent write the missing tests:\n%s", step)
	}
	if !strings.Contains(step, "go test ./...") && !regexp.MustCompile(`(?i)run (them|the tests?)`).MatchString(step) {
		t.Errorf("solo verify step does not run the written tests:\n%s", step)
	}
	if regexp.MustCompile(`(?i)(hand|route)[^.\n]{0,40}(writer|implementer)`).MatchString(step) {
		t.Errorf("solo has no second role to hand off to:\n%s", step)
	}
}
