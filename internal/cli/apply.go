package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/hooks"
	"github.com/PedroMosquera/squadai/internal/components/legacyinstructions"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/components/permissions"
	"github.com/PedroMosquera/squadai/internal/components/plugins"
	"github.com/PedroMosquera/squadai/internal/components/settings"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/pipeline"
	"github.com/PedroMosquera/squadai/internal/planner"
	"github.com/PedroMosquera/squadai/internal/planner/budget"
	"github.com/PedroMosquera/squadai/internal/state"
)

// RunPlan computes and displays the action plan.
func RunPlan(args []string, stdout io.Writer) error {
	dryRun := false
	jsonOut := false
	verbose := false
	for _, arg := range withoutEmpty(args) {
		switch arg {
		case "--dry-run":
			dryRun = true
		case "--json":
			jsonOut = true
		case "--verbose", "-v":
			verbose = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai plan [--dry-run] [--json] [--verbose]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Compute the set of actions needed to bring all detected agents into the desired")
			fmt.Fprintln(stdout, "state described by .squadai/project.json. Covers all 9 components (memory,")
			fmt.Fprintln(stdout, "rules, settings, MCP, agents, skills, commands, plugins, workflows) across all 5")
			fmt.Fprintln(stdout, "supported agents. No files are written — this is always a read-only preview.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --dry-run  Accepted for consistency with apply; plan is inherently read-only.")
			fmt.Fprintln(stdout, "  --json     Output the planned actions as a JSON array.")
			fmt.Fprintln(stdout, "  --verbose  Show each action individually with its target path.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai plan")
			fmt.Fprintln(stdout, "  squadai plan --json")
			fmt.Fprintln(stdout, "  squadai plan --verbose")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for plan", arg)
		}
	}

	_ = dryRun // plan is inherently dry-run; flag accepted for consistency

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return err
	}

	form, err := plainForm(merged, DetectAdapters(homeDir), homeDir, projectDir)
	if err != nil {
		return err
	}
	actions := form.actions

	if jsonOut {
		data, err := json.MarshalIndent(actions, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal plan actions: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	// Report violations first.
	if len(merged.Violations) > 0 {
		fmt.Fprintln(stdout, "Policy overrides:")
		for _, v := range merged.Violations {
			fmt.Fprintf(stdout, "  - %s\n", v)
		}
		fmt.Fprintln(stdout)
	}

	fmt.Fprintf(stdout, "Mode: %s\n\n", merged.Mode)

	if note := leftOutNote(merged); note != "" {
		fmt.Fprintf(stdout, "%s\n\n", note)
	}
	if len(actions) == 0 {
		fmt.Fprintln(stdout, "No actions needed. Everything is up to date.")
		return nil
	}

	fmt.Fprintf(stdout, "Planned actions (%d):\n", len(actions))
	writePlannedActions(stdout, actions, verbose)

	fmt.Fprintln(stdout, "\nUse 'squadai apply' to execute.")
	return nil
}

// RunApply executes the plan with backup safety and step-level reporting.
func RunApply(args []string, stdout io.Writer) error {
	err := runApplyImpl(args, stdout, nil)
	if errors.Is(err, ErrApplyCanceled) {
		return nil
	}
	return err
}

// ErrApplyCanceled reports that the user declined the review, so none of the
// listed changes was written.
var ErrApplyCanceled = errors.New("apply canceled")

// RunApplyWithProgress is like RunApply but forwards pipeline events to sink,
// which may be nil, and returns ErrApplyCanceled when the review is declined.
func RunApplyWithProgress(args []string, stdout io.Writer, sink pipeline.EventSink) error {
	return runApplyImpl(args, stdout, sink)
}

// runApplyImpl is the shared implementation for RunApply and RunApplyWithProgress.
// externalSink is used when non-nil; the --verbose flag creates its own internal sink.
func runApplyImpl(args []string, stdout io.Writer, externalSink pipeline.EventSink) error {
	dryRun := false
	jsonOut := false
	force := false
	verbose := false
	noReview := false
	overwriteUnmanaged := false
	setClaudeDefaultAgent := false
	respectState := true
	noBrand := false
	maxTokens := 0
	fitModel := ""
	flagProfile := ""
	var explicitAgents []string
	var modelOverrides []string // raw "role=tier" pairs from --model flag
	for _, arg := range joinFlagValues(withoutEmpty(args), "--max-tokens", "--fit-model", "--profile", "--agent", "-a", "--model") {
		switch {
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOut = true
		case arg == "--force":
			force = true
		case arg == "--verbose":
			verbose = true
		case arg == "--no-review":
			noReview = true
		case arg == "--no-brand":
			noBrand = true
		case strings.HasPrefix(arg, "--max-tokens="):
			v, err := strconv.Atoi(arg[len("--max-tokens="):])
			if err != nil {
				return exitcode.ErrUnknownValue("--max-tokens", arg[len("--max-tokens="):], "a whole number")
			}
			maxTokens = v
		case strings.HasPrefix(arg, "--fit-model="):
			fitModel = arg[len("--fit-model="):]
		case strings.HasPrefix(arg, "--profile="):
			flagProfile = arg[len("--profile="):]
		case arg == "--overwrite-unmanaged":
			overwriteUnmanaged = true
		case arg == "--set-claude-default-agent":
			setClaudeDefaultAgent = true
		case arg == "--respect-state" || arg == "--respect-state=true":
			respectState = true
		case arg == "--no-respect-state" || arg == "--respect-state=false":
			respectState = false
		case strings.HasPrefix(arg, "--agent=") || strings.HasPrefix(arg, "-a="):
			val := arg[strings.Index(arg, "=")+1:]
			if val != "" {
				explicitAgents = append(explicitAgents, strings.Split(val, ",")...)
			}
		case strings.HasPrefix(arg, "--model="):
			val := strings.TrimPrefix(arg, "--model=")
			if val != "" {
				for _, pair := range strings.Split(val, ",") {
					pair = strings.TrimSpace(pair)
					if pair != "" {
						modelOverrides = append(modelOverrides, pair)
					}
				}
			}
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai apply [--dry-run] [--json] [--force] [--respect-state] [--verbose] [--model=role=tier,...] [--no-brand] [--profile=<name>] [--max-tokens=N] [--fit-model=<name>]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Apply the planned configuration changes to your project. Creates or updates agent")
			fmt.Fprintln(stdout, "config files, MCP server settings, skill files, and team definitions for all")
			fmt.Fprintln(stdout, "detected agents (Claude Code, Grok Build (Cursor), VS Code Copilot,")
			fmt.Fprintln(stdout, "Devin Desktop (Windsurf), OpenCode).")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "All managed files are backed up automatically before any changes are written.")
			fmt.Fprintln(stdout, "If any step fails or you press Ctrl-C, all completed changes are rolled back using the backup.")
			fmt.Fprintln(stdout, "The backup ID is printed so you can restore manually if needed.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --dry-run           Preview the actions that would be executed without writing any files.")
			fmt.Fprintln(stdout, "  --json              Output the execution report as JSON (includes backup ID and step results).")
			fmt.Fprintln(stdout, "  --force             Apply with default config even when no project.json is found.")
			fmt.Fprintln(stdout, "  --verbose           Stream per-step progress to stderr as each action executes.")
			fmt.Fprintln(stdout, "  --no-review         Skip the pre-apply review screen (non-interactive / CI).")
			fmt.Fprintln(stdout, "  --no-brand          Skip the brand banner component for this apply (useful in CI).")
			fmt.Fprintln(stdout, "  --profile=<name>    Context profile for this run (overrides context.default_profile).")
			fmt.Fprintln(stdout, "                      Profiles filter MCP servers and skills, set the memory scope, and")
			fmt.Fprintln(stdout, "                      cap tokens. include/exclude/adapter_overrides are not enforced yet.")
			fmt.Fprintln(stdout, "  --max-tokens=N      Budget cap: fit components within N tokens (drops lowest priority first).")
			fmt.Fprintln(stdout, "                      Defaults to the active profile's max_approx_tokens.")
			fmt.Fprintln(stdout, "  --fit-model=<name>  Model to use for budget fitting (e.g. claude-sonnet-5-6, gpt-6.2-sol).")
			fmt.Fprintln(stdout, "                      Defaults to the profile's usage tier, then the standard-tier model.")
			fmt.Fprintln(stdout, "  --overwrite-unmanaged  Grant blanket consent to overwrite any user-owned key")
			fmt.Fprintln(stdout, "                         SquadAI would write. Complements --no-review / CI flows;")
			fmt.Fprintln(stdout, "                         without this flag MCP servers of yours stay and")
			fmt.Fprintln(stdout, "                         non-TTY applies halt on other merge conflicts.")
			fmt.Fprintln(stdout, "                         The review starts with these keys on overwrite; its answers count.")
			fmt.Fprintln(stdout, "                         Also replaces roles, skills, commands and workflows of yours that")
			fmt.Fprintln(stdout, "                         have the name of one of SquadAI's, or that you changed.")
			fmt.Fprintln(stdout, "                         OpenCode rules that would weaken yours still need a yes in the review.")
			fmt.Fprintln(stdout, "  --agent=<csv>       Explicitly select agents to apply (e.g. opencode,cursor). Bypasses state filter.")
			fmt.Fprintln(stdout, "  --model=role=tier,... Override model tier per role for this run (in-memory only).")
			fmt.Fprintln(stdout, "                      Tiers: premium, standard, cheap. Example: --model=orchestrator=premium,implementer=cheap")
			fmt.Fprintln(stdout, "                      For permanent changes, edit agentmgr.yaml and re-run apply.")
			fmt.Fprintln(stdout, "  --respect-state     (default true) When state exists, restrict apply to previously-installed")
			fmt.Fprintln(stdout, "                      agents union current config. Use --no-respect-state to apply to all detected.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai apply")
			fmt.Fprintln(stdout, "  squadai apply --dry-run")
			fmt.Fprintln(stdout, "  squadai apply --json")
			fmt.Fprintln(stdout, "  squadai apply --force")
			fmt.Fprintln(stdout, "  squadai apply --verbose")
			fmt.Fprintln(stdout, "  squadai apply --no-respect-state")
			fmt.Fprintln(stdout, "  squadai apply --model=orchestrator=premium,implementer=cheap")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for apply", arg)
		}
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	if noReview && !dryRun {
		if hook := startedByOldGitHook(projectDir, jsonOut); hook != "" {
			fmt.Fprintf(os.Stderr, "squadai: skipped an apply that git started, because the old hook %s applies any branch unasked. Run 'squadai install-hooks' to replace it, then 'squadai apply'.\n", hook)
			return nil
		}
	}

	// Guard: require project.json to exist unless --force is given.
	projectConfigPath := config.ProjectConfigPath(projectDir)
	if _, statErr := os.Stat(projectConfigPath); os.IsNotExist(statErr) {
		if !force {
			return exitcode.ErrPrecondition(
				"no project.json found in current directory",
				"Run 'squadai init' to create one, or use --force to apply with defaults.")
		}
		fmt.Fprintln(stdout, "Warning: No project.json found. Running with default config (--force).")
	}

	if err := recordInTheWay(projectDir); err != nil {
		return err
	}

	plan, err := planApply(homeDir, projectDir, applyOptions{
		agents: explicitAgents, models: modelOverrides, profile: flagProfile, fitModel: fitModel, maxTokens: maxTokens,
		allDetected: !respectState, noBrand: noBrand, claudeStartAgent: setClaudeDefaultAgent, overwriteUserFiles: overwriteUnmanaged, settle: !dryRun,
	})
	if err != nil {
		return err
	}
	merged, adapters, selection, p, actions := plan.merged, plan.adapters, plan.selection, plan.planner, plan.actions
	var warnings io.Writer = os.Stderr
	if externalSink != nil {
		warnings = stdout // the caller draws on the terminal itself
	}
	if plan.fit != nil && !plan.fit.FitAchieved {
		fmt.Fprintf(warnings, "warning: could not fit within %d tokens even with all truncation. Proceeding with minimal set.\n", plan.tokenCap)
	}

	applyPolicy := domain.ApplyPolicy{OverwriteAll: overwriteUnmanaged}
	if dryRun {
		if actions, err = plan.withConsent(applyPolicy); err != nil {
			return err
		}
		if jsonOut {
			data, err := json.MarshalIndent(actions, "", "  ")
			if err != nil {
				return fmt.Errorf("marshal apply actions: %w", err)
			}
			fmt.Fprintln(stdout, string(data))
			return nil
		}
		writeSelection(stdout, selection)
		fmt.Fprintf(stdout, "Dry run: %d action(s) would be executed.\n", len(actions))
		for _, a := range actions {
			if a.Mode != domain.ModeLeftAlone {
				fmt.Fprintf(stdout, "  %-8s %s\n", a.Action, a.Description)
			}
		}
		writeLeftAlone(stdout, actions)
		for _, note := range []string{replacedNote(actions, ""), sessionModelNote(p.ModelsTakenOut(actions), projectDir, ""), earlierValuesNote(p), leftOutNote(merged)} {
			if note != "" {
				fmt.Fprintln(stdout, note)
			}
		}
		writeServerNotes(stdout, p)
		return writeGoneNotes(stdout, projectDir, actions)
	}

	if !jsonOut {
		writeSelection(stdout, selection)
	}

	// Pre-apply review: show the user every file change before touching disk.
	// Skipped when --no-review, --json, or stdout is not a TTY (CI, pipes).
	if shouldRunReview(noReview, jsonOut) {
		planned := wholeFiles(projectDir, actions)
		entries, err := reviewEntries(p, actions, adapters, homeDir, projectDir)
		if err != nil {
			return fmt.Errorf("build review preview: %w", err)
		}
		for _, e := range entries {
			for i := range e.Conflicts {
				e.Conflicts[i].Overwrite = overwriteUnmanaged && e.Conflicts[i].Key != permissions.ConsentKey
			}
		}
		if len(entries) > 0 || len(selection) > 0 {
			decision, err := ReviewPromptHook(entries, selection)
			if err != nil {
				return fmt.Errorf("review prompt: %w", err)
			}
			if !decision.Confirmed {
				fmt.Fprintln(stdout, "Apply canceled.")
				return ErrApplyCanceled
			}
			if changed := changedFrom(planned, wholeFiles(projectDir, actions)); len(changed) > 0 {
				return exitcode.ErrPrecondition(
					fmt.Sprintf("%s changed while the review was open, so nothing was written", strings.Join(changed, ", ")),
					"Run 'squadai apply' again to see what it does with the files as they are now.")
			}
			applyPolicy = decision.Policy
			applyPolicy.KeepUserValues = true
		}
	}
	if actions, err = plan.withConsent(applyPolicy); err != nil {
		return err
	}
	if applyPolicy.OverwriteAll {
		actions = settings.WithConsent(actions)
	}
	if err := plan.rulesAfterConsent(actions, applyPolicy); err != nil {
		return err
	}

	before, err := p.WrittenBefore(actions)
	if err != nil {
		return err
	}
	var gone strings.Builder
	if err := writeGoneNotes(&gone, projectDir, actions); err != nil {
		return err
	}

	modelsTakenOut := p.ModelsTakenOut(actions)

	// Create backup store for apply safety.
	backupDir := backup.ResolveBackupDir(merged.Paths.BackupDir, homeDir)
	store := backup.NewStore(backupDir)

	exec := pipeline.New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		projectDir,
		merged.Copilot,
		store,
	)
	exec.WithPolicy(applyPolicy)
	if plan.fit != nil {
		exec.WithAlsoWritten(budget.Path(projectDir))
	}

	// Determine the effective event sink.
	// --verbose takes precedence and creates its own channel sink.
	// If externalSink was provided (e.g. from TUI), use it when not verbose.
	var effectiveSink pipeline.EventSink
	var verboseCh chan pipeline.Event
	var verboseDone chan struct{}
	if verbose {
		verboseCh = make(chan pipeline.Event, len(actions)+4)
		effectiveSink = pipeline.NewChannelSink(verboseCh, true)
		verboseDone = make(chan struct{})
		go func() {
			defer close(verboseDone)
			for ev := range verboseCh {
				fmt.Fprintln(os.Stderr, ev.String())
			}
		}()
	} else if externalSink != nil {
		effectiveSink = externalSink
	} else {
		effectiveSink = pipeline.NopSink{}
	}

	exec.WithSink(effectiveSink)
	ctx := context.Background()
	if externalSink == nil { // the terminal UI handles signals itself
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		// The first signal is taken, the next one ends the program at once.
		context.AfterFunc(ctx, stop)
	}
	report, execErr := exec.WithContext(ctx).Execute(actions)
	interrupted := ctx.Err() != nil

	if verbose {
		// Close the channel so the drainer goroutine exits, then wait for it.
		close(verboseCh)
		<-verboseDone
	}

	if execErr != nil {
		if errors.Is(execErr, domain.ErrBackupFailed) {
			return fmt.Errorf("backup failed before apply: %w", execErr)
		}
		if errors.Is(execErr, domain.ErrRollbackFailed) {
			// Critical: rollback itself failed. Report what we can.
			fmt.Fprintln(stdout, "CRITICAL: rollback failed — manual recovery may be needed.")
			if report != nil && report.BackupID != "" {
				fmt.Fprintf(stdout, "  Backup ID: %s\n", report.BackupID)
				fmt.Fprintf(stdout, "  Try: squadai restore %s\n", report.BackupID)
			}
			return execErr
		}
		return fmt.Errorf("apply: %w", execErr)
	}

	// Persist installed agent IDs to state (warning-only on failure).
	if report.Success {
		if plan.fit != nil {
			if err := budget.Persist(projectDir, plan.fit); err != nil {
				fmt.Fprintf(warnings, "warning: could not persist budget: %v\n", err)
			}
		}
		if err := managed.RecordContents(projectDir, before); err != nil {
			fmt.Fprintf(warnings, "warning: could not record what an older version wrote: %v\n", err)
		}
		if err := managed.SettleConflict(projectDir); err != nil {
			fmt.Fprintf(warnings, "warning: could not settle the merge conflict in .squadai/managed.json: %v\n", err)
		}
		// Applied to some tools only, the others keep what the last apply left.
		if applied := departure(plan); applied != nil || len(explicitAgents) == 0 {
			if err := managed.RecordApplied(projectDir, applied); err != nil {
				fmt.Fprintf(warnings, "warning: could not record the profile of this run: %v\n", err)
			}
		}
		agentIDs := make([]string, 0, len(adapters))
		var personal []string
		for _, a := range adapters {
			id := string(a.ID())
			agentIDs = append(agentIDs, id)
			if merged.PersonalAdapters[id] && merged.Adapters[id].Enabled {
				personal = append(personal, id)
			}
		}
		if err := managed.RememberPersonalTools(projectDir, personal); err != nil {
			fmt.Fprintf(warnings, "Warning: could not record the tools of this run: %v\n", err)
		}
		if servers, ok := p.ComponentInstallers()[domain.ComponentMCP].(*mcp.Installer); ok {
			if err := servers.Remember(actions); err != nil {
				fmt.Fprintf(warnings, "Warning: could not record the MCP servers: %v\n", err)
			}
		}
		if statePath, pathErr := state.DefaultPath(); pathErr == nil {
			if st, loadErr := state.Load(statePath); loadErr == nil {
				st.AddAgents(agentIDs)
				st.LastApply = timeNowUTC()
				if saveErr := state.Save(statePath, st); saveErr != nil {
					fmt.Fprintf(stdout, "Warning: could not save state: %v\n", saveErr)
				}
			} else {
				fmt.Fprintf(stdout, "Warning: could not load state: %v\n", loadErr)
			}
		}
	}

	var hookNotes []string
	hooksMissing := false
	if report.Success {
		hookNotes, hooksMissing = refreshGitHooks(projectDir)
	}

	if jsonOut {
		printed := *report
		printed.Success = report.Success && withheldError(actions) == nil
		data, err := json.MarshalIndent(printed, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal apply report: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		for _, note := range append([]string{replacedNote(actions, report.BackupID), sessionModelNote(modelsTakenOut, projectDir, report.BackupID), earlierValuesNote(p), leftOutNote(merged)}, hookNotes...) {
			if note != "" && report.Success {
				fmt.Fprintln(warnings, note)
			}
		}
		if report.Success {
			writeServerNotes(warnings, p)
			fmt.Fprint(warnings, gone.String())
		}
		if !report.Success && interrupted {
			return exitcode.ErrApplyInterrupted("Run 'squadai apply' again when you are ready.")
		}
		if !report.Success {
			return exitcode.ErrApplyFailed(fmt.Sprintf("rolled back, backup: %s — run 'squadai restore %s' if needed", report.BackupID, report.BackupID))
		}
		return withheldError(actions)
	}

	if report.BackupID != "" {
		fmt.Fprintf(stdout, "Backup: %s\n\n", report.BackupID)
	}

	for _, s := range report.Steps {
		if s.Action.Mode == domain.ModeLeftAlone {
			continue
		}
		icon := "ok"
		switch s.Status {
		case domain.StepFailed:
			icon = "FAIL"
		case domain.StepRolledBack:
			icon = "SKIP"
		}
		fmt.Fprintf(stdout, "  [%s] %s\n", icon, s.Action.Description)
		if s.Error != "" {
			fmt.Fprintf(stdout, "        error: %s\n", s.Error)
		}
	}

	// Print summary line.
	printApplySummary(stdout, report.Steps)

	if !report.Success && interrupted {
		fmt.Fprintf(stdout, "\nApply interrupted. All changes rolled back (backup: %s).\n", report.BackupID)
		return exitcode.ErrApplyInterrupted("Run 'squadai apply' again when you are ready.")
	}
	if !report.Success {
		fmt.Fprintf(stdout, "\nApply failed. All changes rolled back (backup: %s).\n", report.BackupID)
		fmt.Fprintf(stdout, "Use 'squadai restore %s' to manually restore if needed.\n", report.BackupID)
		return exitcode.ErrApplyFailed(fmt.Sprintf("run 'squadai restore %s' to manually restore if needed", report.BackupID))
	}

	fmt.Fprintln(stdout, "\nApply complete. Use 'squadai verify' to check.")
	writeLeftAlone(stdout, actions)
	for _, note := range []string{replacedNote(actions, report.BackupID), keptNote(report)} {
		if note != "" {
			fmt.Fprintln(stdout, note)
		}
	}
	for _, a := range managed.LeftAsIs(actions) {
		if !a.NeedsYes() { // the error says it
			fmt.Fprintln(stdout, "Note: "+a.Description+".")
		}
	}
	said := map[string]bool{}
	for _, a := range serversNotAsSetUp(actions) {
		for _, server := range a.Unmet {
			if note := mcp.KeepsYours(a.TargetPath, server); !said[note] {
				said[note] = true
				fmt.Fprintln(stdout, "Note: "+note+".")
			}
		}
	}
	if note := sessionModelNote(modelsTakenOut, projectDir, report.BackupID); note != "" {
		fmt.Fprintln(stdout, note)
	}
	if note := earlierValuesNote(p); note != "" {
		fmt.Fprintln(stdout, note)
	}
	if note := leftOutNote(merged); note != "" {
		fmt.Fprintln(stdout, note)
	}
	if note := agentsMDMigrationNote(report); note != "" {
		fmt.Fprintln(stdout, note)
	}
	if note := codexHookTrustNote(report, projectDir); note != "" {
		fmt.Fprintln(stdout, note)
	}
	if note := claudePluginInstallNote(p.ComponentInstallers()); note != "" {
		fmt.Fprintln(stdout, note)
	}
	writeServerNotes(stdout, p)
	fmt.Fprint(stdout, gone.String())

	for _, note := range hookNotes {
		fmt.Fprintln(stdout, note)
	}
	if hooksMissing {
		fmt.Fprintln(stdout, "Tip: run 'squadai install-hooks' to check every commit, and to hear when a merge or checkout changed .squadai.")
	}

	return withheldError(actions)
}

// ErrRulesLeftOut is behind the error of an apply that wrote everything but the
// rules that the user has not agreed to.
var ErrRulesLeftOut = errors.New("SquadAI's permission rules are left out")

func withheldError(actions []domain.PlannedAction) error {
	for _, a := range actions {
		if a.NeedsYes() {
			return exitcode.Wrap(exitcode.Precondition, "E-601", a.Description,
				"Everything else is written. "+a.Waits.Instead+"\n  More ways: https://github.com/PedroMosquera/squadai/blob/main/docs/troubleshooting.md", ErrRulesLeftOut)
		}
	}
	return nil
}

// writeLeftAlone says which links keep apply from writing, one line for each.
func writeLeftAlone(stdout io.Writer, actions []domain.PlannedAction) {
	for _, line := range cleanup.LeftAlone(actions) {
		fmt.Fprintf(stdout, "Note: %s\n", line)
	}
}

func writeServerNotes(stdout io.Writer, p *planner.Planner) {
	if servers, ok := p.ComponentInstallers()[domain.ComponentMCP].(*mcp.Installer); ok {
		for _, note := range servers.Notes() {
			fmt.Fprintln(stdout, "Note: "+note)
		}
	}
	if installer, ok := p.ComponentInstallers()[domain.ComponentPlugins].(*plugins.Installer); ok && installer.ClaudeNote() != "" {
		fmt.Fprintln(stdout, "Note: "+installer.ClaudeNote())
	}
}

// writeGoneNotes names what the user added to servers whose file, or part of it,
// goes in actions. It reads the files, so it has to run before the actions do.
func writeGoneNotes(w io.Writer, projectDir string, actions []domain.PlannedAction) error {
	for _, a := range actions {
		if a.Component != domain.ComponentCleanup || a.Action != domain.ActionDelete && a.Action != domain.ActionUpdate {
			continue
		}
		servers, err := managed.UserFields(projectDir, a.TargetPath, a.Parts...)
		if err != nil {
			return err
		}
		if len(servers) > 0 {
			fmt.Fprintf(w, "Note: What you added to the MCP servers in %s goes with them: %s. The backup that apply makes has it.\n", a.TargetPath, strings.Join(servers, ", "))
		}
	}
	return nil
}

// replacedNote names the files of the user that actions write over, or returns "".
// Without a backupID they are only planned.
func replacedNote(actions []domain.PlannedAction, backupID string) string {
	var files []string
	for _, a := range actions {
		if line := fmt.Sprintf("\n  %s (%s)", a.TargetPath, a.Replaces); a.Replaces != "" && !slices.Contains(files, line) {
			files = append(files, line)
		}
	}
	switch {
	case len(files) == 0:
		return ""
	case backupID == "":
		return "Note: --overwrite-unmanaged would replace these files of yours. The backup that apply makes has them:" + strings.Join(files, "")
	}
	return "Note: --overwrite-unmanaged replaced these files of yours. To get them back: squadai restore " + backupID + strings.Join(files, "")
}

// keptNote names the files that apply left to the user and why, or returns "".
func keptNote(report *domain.ApplyReport) string {
	var unused, own, changed string
	for _, s := range report.Steps {
		switch {
		case s.Action.Mode != domain.ModeKeptForUser:
		case s.Action.Component == domain.ComponentCleanup:
			unused += "\n  " + s.Action.Description
		case len(s.Action.Unmet) > 0:
			changed += "\n  " + s.Action.Description
		default:
			own += "\n  " + s.Action.Description
		}
	}
	var notes []string
	if own != "" {
		notes = append(notes, "Note: some files stay as you have them:"+own)
	}
	if changed != "" {
		notes = append(notes, "Note: some files of SquadAI's hold something else now. They stay as you have them, and 'squadai verify --ci' fails on them:"+changed)
	}
	if unused != "" {
		notes = append(notes, "Note: some files stay although the setup no longer uses them. "+
			"Delete one yourself only if you need nothing in it:"+unused)
	}
	return strings.Join(notes, "\n")
}

// earlierValuesNote says which values the plan read back from the roles of a
// release that kept no record, or returns "".
func earlierValuesNote(p *planner.Planner) string {
	values := p.EarlierValues()
	if len(values) == 0 {
		return ""
	}
	return fmt.Sprintf("Note: the roles show %s, so SquadAI takes it for an earlier setting and updates the roles. "+
		"If you changed it yourself, your roles are in the backup that apply makes before it updates them.", strings.Join(values, ", "))
}

// sessionModelNote names the roles whose model apply takes out, or returns "".
// backupID is empty for a dry run.
func sessionModelNote(taken map[string][]string, projectDir, backupID string) string {
	if len(taken) == 0 {
		return ""
	}
	note := "Note: these roles for OpenCode and Pi use the model of your session from now on, not one of their own:"
	for _, model := range slices.Sorted(maps.Keys(taken)) {
		files := make([]string, 0, len(taken[model]))
		for _, path := range taken[model] {
			if rel, err := filepath.Rel(projectDir, path); err == nil {
				path = filepath.ToSlash(rel)
			}
			files = append(files, path)
		}
		slices.Sort(files)
		note += "\n  " + model + ": " + strings.Join(files, ", ")
	}
	note += "\n  To give a role a model again, name it in project.json: https://github.com/PedroMosquera/squadai/blob/main/docs/v2-guide.md#models-of-the-roles"
	if backupID != "" {
		note += "\n  Backup " + backupID + " has the files as they were."
	}
	return note
}

// leftOutNote names the items of the setup that are not used and why, or
// returns "".
func leftOutNote(cfg *domain.MergedConfig) string {
	if len(cfg.LeftOut) == 0 {
		return ""
	}
	note := "Note: some items of the setup are left out."
	if slices.ContainsFunc(cfg.LeftOut, func(item domain.LeftOutItem) bool { return item.Component != domain.ComponentMCP }) {
		note += " Files that SquadAI wrote for them before stay."
	}
	for _, item := range cfg.LeftOut {
		note += "\n  " + item.Why
	}
	return note
}

// agentsMDMigrationNote returns the one-time notice for an apply that moved
// squadai blocks out of per-harness instruction files, or "". It repeats only
// if old blocks reappear, because a migrated file plans no further action.
func agentsMDMigrationNote(report *domain.ApplyReport) string {
	for _, s := range report.Steps {
		if s.Status == domain.StepSuccess && s.Action.Action != domain.ActionSkip && legacyinstructions.IsMigration(s.Action) {
			return "Note: squadai now writes shared instructions to AGENTS.md; CLAUDE.md imports it. " +
				"Old squadai blocks were removed from per-harness instruction files; your own content was kept."
		}
	}
	return ""
}

// codexHookTrustNote returns the notice for an apply that changed SquadAI's
// Codex hooks, or "".
func codexHookTrustNote(report *domain.ApplyReport, projectDir string) string {
	path := hooks.CodexHooksPath(projectDir)
	for _, s := range report.Steps {
		if s.Status != domain.StepSuccess || s.Action.Action == domain.ActionSkip || s.Action.TargetPath != path {
			continue
		}
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte(`"squadai `)) {
			return "Note: Codex skips new and changed hooks until you trust them. Open /hooks in Codex to review them; each teammate does this once."
		}
	}
	return ""
}

// claudePluginInstallNote returns the install commands to pass on to teammates
// for the Claude plugins this apply newly declared, or "".
func claudePluginInstallNote(installers map[domain.ComponentID]domain.ComponentInstaller) string {
	installer, ok := installers[domain.ComponentPlugins].(*plugins.Installer)
	if !ok || len(installer.AddedClaudePlugins()) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Note: declaring a Claude Code plugin does not install it. You and each teammate must run:")
	for _, id := range installer.AddedClaudePlugins() {
		fmt.Fprintf(&b, "\n  claude plugin install %s --scope project", id)
	}
	return b.String()
}
