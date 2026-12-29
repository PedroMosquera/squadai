package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/PedroMosquera/squadai/internal/components/brand"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/governance"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/verify"
)

// RunVerify runs compliance checks and prints the report.
func RunVerify(args []string, stdout io.Writer) error {
	jsonOut := false
	strict := false
	ci := false
	for _, arg := range withoutEmpty(args) {
		switch arg {
		case "--json":
			jsonOut = true
		case "--strict":
			strict = true
		case "--ci":
			ci = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai verify [--json] [--strict] [--ci]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Run compliance and health checks against the current project configuration.")
			fmt.Fprintln(stdout, "Verifies that all enabled components are correctly installed for each detected")
			fmt.Fprintln(stdout, "agent: expected files exist, marker blocks are present, and settings are valid.")
			fmt.Fprintln(stdout, "Exits non-zero if any check fails. It checks agent configuration integrity, not")
			fmt.Fprintln(stdout, "the project's own build or tests.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Each check is reported as PASS, FAIL, or WARN. Warnings do not cause a non-zero")
			fmt.Fprintln(stdout, "exit. Results are grouped by component when there are more than 5 checks.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --json    Output the full verification report as JSON.")
			fmt.Fprintln(stdout, "  --strict  Also run a drift check on the project files that git does not ignore. Exits 4,")
			fmt.Fprintln(stdout, "            whatever else fails, when a file differs both from the project's setup and")
			fmt.Fprintln(stdout, "            from what apply would write here. Other files that are gone exit 2.")
			fmt.Fprintln(stdout, "  --ci      Check committed project files against what apply would write for every")
			fmt.Fprintln(stdout, "            agent enabled in project config, installed or not. Skips machine checks")
			fmt.Fprintln(stdout, "            (agent binaries, user config, home files) and gitignored files. Exits 4")
			fmt.Fprintln(stdout, "            on drift or missing files, and 3 when project config declares something")
			fmt.Fprintln(stdout, "            outside the policy allow-lists. Prints GitHub annotations when")
			fmt.Fprintln(stdout, "            GITHUB_ACTIONS=true (not with --json).")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai verify")
			fmt.Fprintln(stdout, "  squadai verify --json")
			fmt.Fprintln(stdout, "  squadai verify --strict")
			fmt.Fprintln(stdout, "  squadai verify --ci")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for verify", arg)
		}
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	if ci {
		return runVerifyCI(stdout, projectDir, jsonOut)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	report, machineErr := verifyMachine(homeDir, projectDir)
	drift := &strictDrift{}
	if strict {
		if drift, err = checkStrictDrift(homeDir, projectDir); err != nil {
			drift = &strictDrift{}
			if machineErr == nil {
				machineErr = fmt.Errorf("the drift check did not run: %w", err)
			}
		}
	}

	if jsonOut {
		if report == nil && drift.pending == 0 {
			return machineErr
		}
		if report == nil {
			report = &domain.VerifyReport{}
		}
		if machineErr != nil {
			report.Results = append(report.Results, domain.VerifyResult{
				Check: "verify", Severity: domain.SeverityError, Component: "health", Message: machineErr.Error(),
			})
			report.AllPass = false
		}
		report.Results = append(report.Results, drift.results...)
		report.AllPass = report.AllPass && !slices.ContainsFunc(drift.results, func(r domain.VerifyResult) bool { return !r.Passed })
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal verify report: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
	} else {
		if report != nil {
			printVerifyReport(stdout, report)
		}
		printStrictDrift(stdout, drift)
	}

	// Drift wins over what is wrong on the machine: the pre-commit hook goes by
	// the exit code, and only drift may refuse a commit.
	switch {
	case drift.pending > 0:
		if machineErr != nil && !jsonOut {
			fmt.Fprintf(stdout, "\n%s\n", printable(machineErr.Error()))
		}
		return exitcode.New(exitcode.Drift, "E-401",
			fmt.Sprintf("drift check failed: %d file(s) have drifted", drift.pending),
			"If you did not change them, they were probably written with other personal settings or another version of SquadAI, and 'squadai apply' brings them in line with the project.")
	case machineErr != nil:
		return machineErr
	case !report.AllPass:
		hint := "Run 'squadai diff' to see what's out of sync, then 'squadai apply' to fix."
		if !slices.ContainsFunc(report.Results, func(r domain.VerifyResult) bool { return !r.Passed && r.Check != verify.CheckLeftOut }) {
			hint = fixSetupHint
		}
		return exitcode.New(exitcode.Config, "E-301", "verification failed", hint)
	case drift.gone > 0:
		return exitcode.New(exitcode.Config, "E-301",
			fmt.Sprintf("verification failed: %d file(s) that apply does not write here are damaged or gone", drift.gone),
			"Get them back from git, or run 'squadai apply' on a machine that has their tools.")
	}
	return nil
}

// verifyMachine checks the project and what SquadAI wrote to the home folder.
func verifyMachine(homeDir, projectDir string) (*domain.VerifyReport, error) {
	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	return verifyProject(merged, DetectAdapters(homeDir), homeDir, projectDir)
}

func printVerifyReport(stdout io.Writer, report *domain.VerifyReport) {
	if len(report.Results) == 0 {
		fmt.Fprintln(stdout, "No checks to run (no components or adapters enabled).")
		return
	}

	// Group results by component if there are enough.
	if len(report.Results) > 5 {
		printGroupedResults(stdout, report.Results)
	} else {
		for _, r := range report.Results {
			printVerifyResult(stdout, r)
		}
	}
	printVerifySummary(stdout, report.Results)
}

// verifyProject checks the files against the setup. A part that is as the
// default profile, or the one of the last apply, gives it passes too.
func verifyProject(base *domain.MergedConfig, adapters []domain.Adapter, homeDir, projectDir string) (*domain.VerifyReport, error) {
	merged := *base
	applyDefaultProfile(&merged)
	report, err := verify.New().Verify(&merged, adapters, homeDir, projectDir)
	if err != nil {
		return nil, fmt.Errorf("verify: %w", err)
	}
	files, err := compareWithSetup(base, adapters, homeDir, projectDir)
	if err != nil {
		return nil, err
	}
	report.Results = slices.DeleteFunc(report.Results, func(r domain.VerifyResult) bool {
		return !r.Passed && files.follows(domain.ComponentID(r.Component))
	})
	for _, a := range files.differ {
		for _, server := range a.Unmet {
			r := mcp.Differs(a.TargetPath, server)
			if !slices.ContainsFunc(report.Results, func(other domain.VerifyResult) bool { return other.Message == r.Message }) {
				report.Results = append(report.Results, r)
			}
		}
	}
	for _, a := range files.kept {
		path := domain.ProjectPath(projectDir, a.TargetPath)
		if !slices.ContainsFunc(report.Results, func(r domain.VerifyResult) bool { return r.Path == path }) {
			report.Results = append(report.Results, domain.VerifyResult{
				Check: "kept-file", Passed: true, Severity: domain.SeverityInfo, Component: string(a.Component), Path: path, Message: a.Description,
			})
		}
	}
	if len(report.Results) > 0 {
		record, err := files.recordResults(projectDir)
		if err != nil {
			return nil, err
		}
		report.Results = slices.Concat(report.Results, files.results(), record)
	}
	report.AllPass = !slices.ContainsFunc(report.Results, func(r domain.VerifyResult) bool { return !r.Passed })
	return report, nil
}

func printStrictDrift(stdout io.Writer, drift *strictDrift) {
	if len(drift.results) == 1 && drift.results[0].Passed {
		fmt.Fprintf(stdout, "  [PASS] drift check: %s\n", drift.results[0].Message)
		return
	}
	for i, r := range drift.results {
		if i == 0 {
			fmt.Fprintln(stdout, "\nDrift detected (--strict):")
		}
		fmt.Fprintf(stdout, "  [FAIL] %s\n", printable(r.Message))
	}
}

type strictDrift struct {
	results []domain.VerifyResult
	pending int // files that apply would bring up to date here
	gone    int // files on record that it would not
}

func driftResult(passed bool, path, message string) domain.VerifyResult {
	severity := domain.SeverityError
	if passed {
		severity = domain.SeverityInfo
	}
	return domain.VerifyResult{Check: "strict-drift", Passed: passed, Severity: severity, Component: "drift", Path: path, Message: message}
}

// checkStrictDrift compares with two plans, because the user's own settings and
// a teammate's tools each make a file differ from one of them without drift.
func checkStrictDrift(homeDir, projectDir string) (*strictDrift, error) {
	bareHome, err := os.MkdirTemp("", "squadai-strict-home-")
	if err != nil {
		return nil, fmt.Errorf("create scratch home: %w", err)
	}
	defer os.RemoveAll(bareHome)

	shared, err := planCheckout(bareHome, projectDir, DetectAdapters(homeDir))
	if err != nil {
		return nil, err
	}
	recorded, err := governance.CheckDrift(projectDir)
	if err != nil {
		return nil, fmt.Errorf("strict drift check: %w", err)
	}

	drift := &strictDrift{}
	seen := make(map[string]bool)
	if len(shared.drifted) > 0 {
		plan, err := planApply(homeDir, projectDir, applyOptions{})
		if err != nil {
			return nil, err
		}
		here, _, err := pendingActions(plan, projectDir)
		if err != nil {
			return nil, err
		}
		here = slices.DeleteFunc(here, onlyBannerMissing)
		for _, a := range shared.drifted {
			rel := filepath.ToSlash(relPath(projectDir, a.TargetPath))
			if slices.ContainsFunc(here, func(b domain.PlannedAction) bool { return b.TargetPath == a.TargetPath }) {
				seen[rel] = true
				drift.pending++
				drift.results = append(drift.results, driftResult(false, rel, ciMessage(a, rel)))
			}
		}
	}
	recorded = slices.DeleteFunc(recorded, func(r governance.DriftResult) bool {
		return !r.Drifted() || seen[filepath.ToSlash(r.Path)] || !insideDir(projectDir, filepath.Join(projectDir, r.Path))
	})
	for _, r := range inCommits(projectDir, recorded) {
		drift.gone++
		drift.results = append(drift.results, driftResult(false, filepath.ToSlash(r.Path), fmt.Sprintf("%s: %s (%s)", r.Path, r.Detail, r.Kind)))
	}
	if drift.pending > 0 {
		if err := recordInTheWay(projectDir); err != nil {
			return nil, err
		}
	}
	if len(drift.results) == 0 {
		drift.results = append(drift.results, driftResult(true, "", "no managed files have drifted"))
	}
	return drift, nil
}

// onlyBannerMissing reports whether a would add the brand banner to a file that
// has none, as `apply --no-brand` leaves it.
func onlyBannerMissing(a domain.PlannedAction) bool {
	if a.Component != domain.ComponentBrand || a.Action == domain.ActionDelete {
		return false
	}
	data, err := os.ReadFile(a.TargetPath)
	if err != nil {
		return os.IsNotExist(err)
	}
	return !marker.HasSection(string(data), brand.SectionIDForAgentID(a.Agent)) && !marker.HasSection(string(data), brand.SectionID)
}

// inCommits returns the drift of files that the last commit or the index has.
// A clone cannot have the others, such as those of a teammate's own tool.
func inCommits(projectDir string, drift []governance.DriftResult) []governance.DriftResult {
	if len(drift) == 0 {
		return nil
	}
	args := []string{"--literal-pathspecs", "ls-files", "-z", "--with-tree=HEAD", "--"}
	for _, r := range drift {
		args = append(args, filepath.ToSlash(r.Path))
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = projectDir
	out, err := cmd.Output()
	if err != nil {
		return drift // not a repository, or nothing committed yet
	}
	known := strings.Split(string(out), "\x00")
	return slices.DeleteFunc(drift, func(r governance.DriftResult) bool {
		return !slices.Contains(known, filepath.ToSlash(r.Path))
	})
}

// printable replaces what could send commands to a terminal: names of files
// come with a cloned repository.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, text)
}

// printVerifyResult prints a single verification result line.
func printVerifyResult(stdout io.Writer, r domain.VerifyResult) {
	icon := "PASS"
	if !r.Passed {
		icon = "FAIL"
	}
	if r.Severity == domain.SeverityWarning {
		icon = "WARN"
	}
	line := fmt.Sprintf("  [%s] %s", icon, r.Check)
	if r.Message != "" {
		line += " — " + r.Message
	}
	fmt.Fprintln(stdout, printable(line))
}

// printGroupedResults groups verification results by Component field and prints them.
func printGroupedResults(stdout io.Writer, results []domain.VerifyResult) {
	// Collect groups in order of first appearance.
	type group struct {
		name    string
		results []domain.VerifyResult
	}
	var groups []group
	seen := make(map[string]int)

	for _, r := range results {
		comp := r.Component
		if comp == "" {
			comp = "General"
		}
		if idx, ok := seen[comp]; ok {
			groups[idx].results = append(groups[idx].results, r)
		} else {
			seen[comp] = len(groups)
			groups = append(groups, group{name: comp, results: []domain.VerifyResult{r}})
		}
	}

	for i, g := range groups {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "%s:\n", g.name)
		for _, r := range g.results {
			printVerifyResult(stdout, r)
		}
	}
}

// printApplySummary counts written/skipped/failed steps and prints a one-line summary.
func printApplySummary(stdout io.Writer, steps []domain.StepResult) {
	var written, skipped, failed int
	for _, s := range steps {
		switch {
		case s.Status == domain.StepSuccess:
			if s.Action.Action == domain.ActionSkip {
				skipped++
			} else {
				written++
			}
		case s.Status == domain.StepFailed:
			failed++
		case s.Status == domain.StepRolledBack:
			failed++
		default:
			written++
		}
	}
	fmt.Fprintf(stdout, "\nApplied %d action(s): %d written, %d skipped, %d failed\n", len(steps), written, skipped, failed)
}

// printVerifySummary counts passed/failed/warning results and prints a one-line summary.
func printVerifySummary(stdout io.Writer, results []domain.VerifyResult) {
	var passed, failedCount, warnings int
	for _, r := range results {
		if r.Severity == domain.SeverityWarning {
			warnings++
		} else if r.Passed {
			passed++
		} else {
			failedCount++
		}
	}
	fmt.Fprintf(stdout, "\n%d checks: %d passed, %d failed, %d warnings\n", len(results), passed, failedCount, warnings)
}
