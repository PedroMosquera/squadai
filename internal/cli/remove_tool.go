package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/components/settings"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/planner"
)

// removeTools switches tools off in the setup and takes out what no other tool
// needs. The setup stays, also when the last tool goes: it can hold weeks of
// work, and its owner asked for less than a full remove.
func removeTools(tools []string, homeDir, projectDir string, dryRun, jsonOut bool, stdout io.Writer) error {
	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return err
	}
	if err := refuseRequired(projectDir, tools); err != nil {
		return err
	}
	ofTeammates, err := managed.ListPersonalTools(projectDir)
	if err != nil {
		return fmt.Errorf("read what earlier runs wrote: %w", err)
	}
	var on []string
	for _, id := range tools {
		// A teammate's own settings can have a tool on that the project does not mention.
		_, known := merged.Adapters[id]
		if merged.Adapters[id].Enabled || slices.Contains(ofTeammates, id) && (!known || merged.PersonalAdapters[id]) {
			on = append(on, id)
		}
	}
	setup, err := switchedOff(projectDir, on)
	if err != nil {
		return err
	}
	var comesBack []string
	if setup == nil {
		on, comesBack = nil, on
	}

	if !dryRun {
		if err := settleSettings(merged, projectDir, slices.DeleteFunc(allAdapters(), func(a domain.Adapter) bool { return !slices.Contains(tools, string(a.ID())) })); err != nil {
			return err
		}
	}

	without := *merged
	without.Adapters, without.PersonalAdapters = maps.Clone(merged.Adapters), maps.Clone(merged.PersonalAdapters)
	for _, id := range tools {
		without.Adapters[id] = domain.AdapterConfig{Settings: merged.Adapters[id].Settings}
		delete(without.PersonalAdapters, id)
	}
	p := planner.New(planner.Options{OnlyAgents: tools})
	actions, err := p.Plan(&without, DetectAdapters(homeDir), homeDir, projectDir)
	if err != nil {
		return exitcode.ErrPlanFailed(err)
	}
	was, err := plainForm(merged, allAdapters(), homeDir, projectDir)
	if err != nil {
		return err
	}
	is, err := plainForm(&without, allAdapters(), homeDir, projectDir)
	if err != nil {
		return err
	}
	removals, parts, err := planToolRemovals(projectDir, actions, behindLinks(projectDir, tools, was, is), p.WhyKeep)
	if err != nil {
		return err
	}
	reword, installers := sharedTextChanges(projectDir, was, is), is.planner.ComponentInstallers()
	result, stay := summarize(removals)
	result.SwitchedOff = append(result.SwitchedOff, on...)
	for _, a := range reword {
		if !slices.Contains(result.Updated, a.TargetPath) {
			result.Updated = append(result.Updated, a.TargetPath)
		}
	}
	result.DryRun = dryRun
	leftOn := slices.ContainsFunc(slices.Collect(maps.Values(without.Adapters)), func(a domain.AdapterConfig) bool { return a.Enabled })

	setupPath := config.ProjectConfigPath(projectDir)
	if dryRun {
		result.Deleted = append(result.Deleted, dryRunEmptyManagedDirs(projectDir, slices.Clone(result.Deleted))...)
	} else if toBackup := slices.Concat(result.Deleted, result.Stripped, result.Updated); len(toBackup)+len(on) > 0 {
		store := backup.NewStore(backup.ResolveBackupDir(merged.Paths.BackupDir, homeDir))
		manifest, err := store.SnapshotFiles(projectDir, slices.Concat(toBackup, codexRecord(result), []string{setupPath, managed.SidecarPath(projectDir)}), "remove")
		if err != nil {
			return fmt.Errorf("create backup: %w", err)
		}
		result.BackupID = manifest.ID
		// The setup goes first: an apply can finish a removal that stops halfway.
		err = writeSetup(projectDir, setupPath, setup)
		if err == nil {
			err = applyRemovals(projectDir, removals)
		}
		if err == nil {
			err = forgetRemovals(projectDir, removals, parts)
		}
		for _, a := range reword {
			if err == nil {
				err = installers[a.Component].Apply(a)
			}
		}
		if err != nil {
			return fmt.Errorf("%w (to undo what is done already, run: squadai restore %s)", err, result.BackupID)
		}
		_ = store.NoteLeft(result.BackupID)
		result.Deleted = append(result.Deleted, removeEmptyManagedDirs(projectDir, slices.Clone(result.Deleted))...)
	}

	notes := stdout
	if jsonOut {
		notes = io.Discard
		if err := printRemoveJSON(stdout, result); err != nil {
			return err
		}
	} else {
		printToolRemoval(stdout, result, stay, tools, setupPath, leftOn)
		if len(comesBack) > 0 {
			fmt.Fprintf(stdout, "There is no .squadai/project.json to switch it off in, so the next apply can bring %s back. Run 'squadai init', then this command again.\n", strings.Join(comesBack, ", "))
		}
	}
	if !dryRun {
		forgetInstalled(tools, notes)
	}
	return nil
}

// settleSettings prepares the records of older versions for a removal of what the
// settings of tools wrote.
func settleSettings(cfg *domain.MergedConfig, projectDir string, tools []domain.Adapter) error {
	for _, tool := range tools {
		if err := settings.SettleRecord(cfg.Adapters, tool, projectDir); err != nil {
			return fmt.Errorf("read the settings of %s: %w", tool.ID(), err)
		}
	}
	return nil
}

// toolIDs checks the names given with --agent. A name that is missing or wrong
// must not turn into a removal of something else.
func toolIDs(names []string) ([]string, error) {
	var known, out []string
	for _, tool := range allAdapters() {
		known = append(known, string(tool.ID()))
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		switch {
		case name == "" || slices.Contains(out, name):
		case !slices.Contains(known, name):
			return nil, exitcode.ErrUnknownValue("--agent", name, strings.Join(known, ", "))
		default:
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, exitcode.ErrMissingArg("a tool after --agent=", "squadai remove --force --agent=<csv>, or without --agent to remove everything")
	}
	return out, nil
}

func refuseRequired(projectDir string, tools []string) error {
	policy, err := config.LoadPolicy(projectDir)
	if errors.Is(err, domain.ErrConfigNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load policy: %w", err)
	}
	for _, id := range tools {
		if policy.Required.Adapters[id].Enabled {
			return exitcode.ErrPolicyViolation("the team policy requires "+id,
				"The next apply would bring it back. Take it out of .squadai/policy.json first.")
		}
	}
	return nil
}

// switchedOff returns the setup of the project with tools off and everything
// else as it is, or nil when there is nothing to change.
func switchedOff(projectDir string, tools []string) ([]byte, error) {
	path := config.ProjectConfigPath(projectDir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || len(tools) == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the setup: %w", err)
	}
	if cleanup.LeadsOutside(projectDir, path) {
		return nil, exitcode.ErrPrecondition("a link leads from .squadai/project.json out of the project, so SquadAI does not change it",
			fmt.Sprintf("Set \"enabled\" to false for %s there yourself, then run 'squadai apply'.", strings.Join(tools, ", ")))
	}
	var setup map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&setup); err != nil {
		return nil, fmt.Errorf("read the setup: %w", err)
	}
	adapters, _ := setup["adapters"].(map[string]any)
	if adapters == nil {
		adapters = make(map[string]any)
		setup["adapters"] = adapters
	}
	for _, id := range tools {
		tool, _ := adapters[id].(map[string]any)
		if tool == nil {
			tool = make(map[string]any)
			adapters[id] = tool
		}
		tool["enabled"] = false
	}
	return fileutil.ReadKeyOrder(data).Marshal(setup)
}

func writeSetup(projectDir, path string, setup []byte) error {
	if setup == nil {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("switch off in the setup: %w", err)
	}
	if _, err := fileutil.WriteAtomic(projectDir, path, setup, info.Mode().Perm()); err != nil {
		return fmt.Errorf("switch off in the setup: %w", err)
	}
	return nil
}

// planToolRemovals turns what apply would clean up into removals. parts holds,
// by file, the sections or keys that go while other tools use the rest.
func planToolRemovals(projectDir string, actions []domain.PlannedAction, whole []string, whyKeep func(path string) (string, error)) (removals []removal, parts map[string][]string, err error) {
	actions = slices.DeleteFunc(slices.Clone(actions), func(a domain.PlannedAction) bool { return a.Component != domain.ComponentCleanup })
	parts = make(map[string][]string)
	for _, a := range actions {
		if link, _ := fileutil.LinkProblem(projectDir, a.TargetPath); link != "" || len(a.Parts) == 0 {
			whole = append(whole, a.TargetPath)
			continue
		}
		found, err := cleanup.Inspect(projectDir, a.TargetPath, a.Parts...)
		if err != nil {
			return nil, nil, err
		}
		info, err := os.Stat(a.TargetPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", a.TargetPath, err)
		}
		r := removal{path: a.TargetPath, kind: removalStrip, content: found.Content, perm: info.Mode().Perm(), why: found.Why}
		switch found.Kind {
		case cleanup.None:
			continue
		case cleanup.Keep, cleanup.Unsure:
			r.kind = removalChanged
		default:
			parts[a.TargetPath] = a.Parts
		}
		removals = append(removals, r)
	}
	files, err := planRemovals(projectDir, whole, writtenBySquadAI(actions), whyKeep)
	return append(files, removals...), parts, err
}

// sharedTextChanges returns the sections of the shared instructions file that
// were right and are not any more without the tools: some text depends on what
// the tools that read it can do.
func sharedTextChanges(projectDir string, was, is setupForm) []domain.PlannedAction {
	return slices.DeleteFunc(slices.Clone(is.actions), func(a domain.PlannedAction) bool {
		return a.Action != domain.ActionUpdate || a.Component == domain.ComponentCleanup ||
			!domain.IsSharedInstructionsFile(projectDir, a.TargetPath) || cleanup.LeadsOutside(projectDir, a.TargetPath) ||
			was.pending(func(b domain.PlannedAction) bool { return b.Component == a.Component && b.TargetPath == a.TargetPath })
	})
}

// behindLinks returns the files that only the tools need and that a link leads
// out of the project.
func behindLinks(projectDir string, tools []string, was, is setupForm) []string {
	needed := make(map[string]bool)
	for _, a := range is.actions {
		needed[a.TargetPath] = a.Component != domain.ComponentCleanup || needed[a.TargetPath]
	}
	var out []string
	for _, a := range was.actions {
		if slices.Contains(tools, string(a.Agent)) && !needed[a.TargetPath] && !slices.Contains(out, a.TargetPath) && cleanup.LeadsOutside(projectDir, a.TargetPath) {
			out = append(out, a.TargetPath)
		}
	}
	return out
}

func forgetRemovals(projectDir string, removals []removal, parts map[string][]string) error {
	for _, r := range removals {
		if r.kind != removalStrip && r.kind != removalDelete {
			continue
		}
		names := parts[r.path]
		var err error
		switch {
		case len(names) > 0 && strings.EqualFold(filepath.Ext(r.path), ".json"):
			err = managed.ForgetKeys(projectDir, r.path, names...)
		case len(names) == 0 || len(marker.SectionIDs(string(r.content))) == 0:
			err = managed.ForgetFile(projectDir, r.path)
		}
		if err != nil {
			return fmt.Errorf("update the record of what SquadAI wrote: %w", err)
		}
	}
	return nil
}

func printToolRemoval(w io.Writer, result removeResult, stay, tools []string, setupPath string, leftOn bool) {
	names := strings.Join(tools, ", ")
	if len(result.Deleted)+len(result.Stripped)+len(result.Updated)+len(result.SwitchedOff)+len(stay) == 0 {
		fmt.Fprintf(w, "Nothing to remove: %s is not on, and nothing of it is left.\n", names)
		return
	}
	deleted, stripped, updated, switched := "deleted:", "stripped:", "updated:", "is now off"
	if result.DryRun {
		fmt.Fprintf(w, "Dry run: would remove %d file(s), strip %d file(s) for %s.\n", len(result.Deleted), len(result.Stripped), names)
		deleted, stripped, updated, switched = "delete: ", "strip:  ", "update: ", "would be off"
	} else {
		if result.BackupID != "" {
			fmt.Fprintf(w, "Backup created: %s\n", result.BackupID)
		}
		fmt.Fprintf(w, "Removed %d files, stripped markers from %d files for %s.\n", len(result.Deleted), len(result.Stripped), names)
	}
	for _, id := range result.SwitchedOff {
		fmt.Fprintf(w, "  setup:   %s (%s %s, the rest stays)\n", setupPath, id, switched)
	}
	for _, p := range result.Deleted {
		fmt.Fprintf(w, "  %s %s\n", deleted, domain.OneLine(p))
	}
	for _, p := range result.Stripped {
		fmt.Fprintf(w, "  %s %s (content of others preserved)\n", stripped, p)
	}
	for _, p := range result.Updated {
		fmt.Fprintf(w, "  %s %s (worded for the tools that are left)\n", updated, p)
	}
	printStaying(w, stay, result)
	if !leftOn {
		fmt.Fprintln(w, "No tool is on after this. The setup stays in .squadai. To take that out too, run: squadai remove --force")
	}
}
