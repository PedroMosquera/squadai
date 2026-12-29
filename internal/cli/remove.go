package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/cleanup"
	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/pipeline"
	"github.com/PedroMosquera/squadai/internal/planner"
	"github.com/PedroMosquera/squadai/internal/state"
)

// RemoveOptions configures a Remove operation.
type RemoveOptions struct {
	DryRun     bool
	JSON       bool
	ProjectDir string // when empty, uses os.Getwd()
}

// RemoveReport is the result of a Remove operation.
type RemoveReport struct {
	RemovedFiles []string `json:"removed_files"` // files deleted entirely
	CleanedFiles []string `json:"cleaned_files"` // files with marker blocks stripped
	Errors       []string `json:"errors"`
	DryRun       bool     `json:"dry_run"`
}

// Remove removes all SquadAI-managed configuration from the project:
//   - Files in created_files (sidecar) are deleted entirely.
//   - Files in managed_files (sidecar) have their marker blocks stripped; if
//     the file becomes empty (or only whitespace) after stripping, it is deleted.
//   - On success (non-dry-run) the sidecar itself is removed via DeleteSidecar.
func Remove(opts RemoveOptions) (RemoveReport, error) {
	projectDir := opts.ProjectDir
	if projectDir == "" {
		var err error
		projectDir, err = os.Getwd()
		if err != nil {
			return RemoveReport{}, fmt.Errorf("resolve working directory: %w", err)
		}
	}

	createdFiles, err := managed.ListCreatedFiles(projectDir)
	if err != nil {
		return RemoveReport{}, fmt.Errorf("list created files: %w", err)
	}

	managedFiles, err := managed.ListManagedFiles(projectDir)
	if err != nil {
		return RemoveReport{}, fmt.Errorf("list managed files: %w", err)
	}

	report := RemoveReport{
		RemovedFiles: []string{},
		CleanedFiles: []string{},
		Errors:       []string{},
		DryRun:       opts.DryRun,
	}

	// --- Process created_files: delete entirely ---
	for _, relPath := range createdFiles {
		absPath := filepath.Join(projectDir, relPath)
		if opts.DryRun {
			if _, statErr := os.Stat(absPath); statErr == nil {
				report.RemovedFiles = append(report.RemovedFiles, absPath)
			}
			continue
		}
		if removeErr := fileutil.Remove(projectDir, absPath); removeErr != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("remove %s: %v", absPath, removeErr))
		} else {
			report.RemovedFiles = append(report.RemovedFiles, absPath)
		}
	}

	// --- Process managed_files: strip marker blocks ---
	for _, relPath := range managedFiles {
		absPath := filepath.Join(projectDir, relPath)
		data, readErr := fileutil.ReadText(absPath)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				continue
			}
			report.Errors = append(report.Errors, fmt.Sprintf("read %s: %v", absPath, readErr))
			continue
		}

		stripped, hasMarkers := marker.StripAll(string(data))
		if !hasMarkers {
			// Nothing to strip — file has no marker blocks managed by us.
			continue
		}

		if opts.DryRun {
			if strings.TrimSpace(stripped) == "" {
				report.RemovedFiles = append(report.RemovedFiles, absPath)
			} else {
				report.CleanedFiles = append(report.CleanedFiles, absPath)
			}
			continue
		}

		if strings.TrimSpace(stripped) == "" {
			// File becomes empty — delete it.
			if removeErr := fileutil.Remove(projectDir, absPath); removeErr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("remove %s: %v", absPath, removeErr))
			} else {
				report.RemovedFiles = append(report.RemovedFiles, absPath)
			}
		} else {
			// Preserve user content outside marker blocks.
			if _, writeErr := fileutil.WriteAtomic(projectDir, absPath, []byte(stripped), 0644); writeErr != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("write %s: %v", absPath, writeErr))
			} else {
				report.CleanedFiles = append(report.CleanedFiles, absPath)
			}
		}
	}

	// Clean up sidecar unless dry-run.
	if !opts.DryRun {
		if delErr := managed.DeleteSidecar(projectDir); delErr != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("delete sidecar: %v", delErr))
		}
	}

	return report, nil
}

// removeResult is the JSON representation of a successful remove run.
type removeResult struct {
	BackupID string   `json:"backup_id"`
	Deleted  []string `json:"deleted"`
	Stripped []string `json:"stripped"`
	// Kept files hold something from SquadAI, but the user changed them, SquadAI
	// cannot tell its part from the user's, or a link leads out of the project. The
	// links that the user put into .squadai are here too, and what holds the backups there.
	Kept []string `json:"kept"`
	// Instructions are the files whose project instructions go too.
	Instructions []string `json:"instructions"`
	// UserFields are the values the user added to a server of SquadAI's, by file.
	// They go with the server.
	UserFields map[string][]string `json:"user_fields"`
	// SwitchedOff are the tools that remove --agent turned off in the setup.
	SwitchedOff []string `json:"switched_off"`
	// Updated are the files whose text depends on which tools are left.
	Updated []string `json:"updated"`
	DryRun  bool     `json:"dry_run"`
}

// RunRemove takes out of the current project everything SquadAI wrote there,
// also for tools and parts that are switched off. What the user wrote stays.
func RunRemove(args []string, stdout io.Writer) error {
	dryRun := false
	jsonOut := false
	force := false
	respectState := true
	oneTool := false
	var explicitAgents []string

	for _, arg := range joinFlagValues(args, "--agent", "-a") {
		switch {
		case arg == "--dry-run":
			dryRun = true
		case arg == "--json":
			jsonOut = true
		case arg == "--force":
			force = true
		case arg == "--respect-state" || arg == "--respect-state=true":
			respectState = true
		case arg == "--no-respect-state" || arg == "--respect-state=false":
			respectState = false
		case strings.HasPrefix(arg, "--agent=") || strings.HasPrefix(arg, "-a="):
			oneTool = true
			explicitAgents = append(explicitAgents, strings.Split(arg[strings.Index(arg, "=")+1:], ",")...)
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai remove [--force] [--dry-run] [--json] [--agent=<csv>] [--respect-state]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Remove everything SquadAI wrote from the current project, also for tools and")
			fmt.Fprintln(stdout, "parts that are switched off. Files that also hold your own content only lose")
			fmt.Fprintln(stdout, "SquadAI's sections. Files you changed after SquadAI wrote them are kept and listed,")
			fmt.Fprintln(stdout, "and so are your notes in docs/memory.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "A backup is created automatically before any files are removed.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --force             Required to confirm removal (without it, the command errors).")
			fmt.Fprintln(stdout, "  --dry-run           Preview which files would be removed or stripped without changing anything.")
			fmt.Fprintln(stdout, "  --json              Output the result as JSON.")
			fmt.Fprintln(stdout, "  --agent=<csv>       Remove only these agents and switch them off in .squadai/project.json.")
			fmt.Fprintln(stdout, "                      The other agents and the rest of the setup stay.")
			fmt.Fprintln(stdout, "  --respect-state     (default true) Look only at agents installed on this machine before.")
			fmt.Fprintln(stdout, "                      What .squadai/managed.json has on record goes in any case.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai remove --dry-run")
			fmt.Fprintln(stdout, "  squadai remove --force")
			fmt.Fprintln(stdout, "  squadai remove --force --json")
			fmt.Fprintln(stdout, "  squadai remove --force --agent=codex")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for remove", arg)
		}
	}

	// Without --force or --dry-run, refuse to proceed.
	if !force && !dryRun {
		return fmt.Errorf("refusing to remove without confirmation — use --force to confirm or --dry-run to preview")
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	if oneTool {
		tools, err := toolIDs(explicitAgents)
		if err != nil {
			return err
		}
		return removeTools(tools, homeDir, projectDir, dryRun, jsonOut, stdout)
	}

	mergedCfg, err := loadAndMerge(homeDir, projectDir)
	if errors.Is(err, config.ErrControlCharacter) {
		// Without a setup, the record alone says what SquadAI created.
		user, _ := config.LoadUser(homeDir)
		mergedCfg, err = config.Merge(user, nil, nil), nil
	}
	if err != nil {
		return err
	}

	if !dryRun {
		if err := settleSettings(mergedCfg, projectDir, allAdapters()); err != nil {
			return err
		}
	}
	adapters := DetectAdapters(homeDir)

	if respectState {
		adapters = applyStateFilter(adapters, mergedCfg, homeDir)
	}

	p := planner.New()
	actions, err := p.Plan(mergedCfg, adapters, homeDir, projectDir)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	// Files that are up to date go too, so skip actions count.
	paths := collectAllTargetPaths(actions)
	recorded, err := recordedFiles(homeDir, projectDir)
	if err != nil {
		return err
	}
	// The servers in a file of the user are on record outside the project.
	var userFiles []string
	for _, a := range adapters {
		if path := mcp.UserConfigPath(a, homeDir); path != "" {
			userFiles = append(userFiles, path)
		}
	}
	for _, path := range recorded {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	removals, err := planRemovals(projectDir, paths, writtenBySquadAI(actions), p.WhyKeep)
	if err != nil {
		return err
	}
	if err := nameUnrecorded(removals, mergedCfg, homeDir, projectDir); err != nil {
		return err
	}
	result, stay := summarize(removals)

	backupDir := backup.ResolveBackupDir(mergedCfg.Paths.BackupDir, homeDir)
	setup, kept, setupStays, err := setupToRemove(homeDir, projectDir, backupDir)
	if err != nil {
		return err
	}
	if len(setup) > 0 && slices.ContainsFunc(removals, func(r removal) bool { return r.link != "" }) {
		setup, kept, setupStays = nil, nil, []string{filepath.Join(projectDir, ".squadai") + " (it says what is left: replace the link, then run 'squadai remove --force' again)"}
	}
	stay = append(stay, setupStays...)
	result.Kept = append(result.Kept, kept...)
	if dryRun {
		result.DryRun = true
		deleted := slices.Clone(result.Deleted)
		result.Deleted = append(result.Deleted, setup...)
		result.Deleted = append(result.Deleted, dryRunEmptyManagedDirs(projectDir, deleted)...)
		stay = append(stay, removeGitHooks(projectDir, true, &result)...)

		if jsonOut {
			return printRemoveJSON(stdout, result)
		}
		if len(result.Deleted)+len(result.Stripped)+len(stay) == 0 {
			fmt.Fprintln(stdout, "Dry run: no managed files found.")
			return nil
		}
		fmt.Fprintf(stdout, "Dry run: would remove %d file(s), strip %d file(s).\n", len(result.Deleted), len(result.Stripped))
		for _, p := range result.Deleted {
			fmt.Fprintf(stdout, "  delete:  %s\n", domain.OneLine(p))
		}
		for _, p := range result.Stripped {
			fmt.Fprintf(stdout, "  strip:   %s (user content preserved)\n", domain.OneLine(p))
		}
		printStaying(stdout, stay, result)
		return nil
	}

	// Create a backup before removing anything.
	store := backup.NewStore(backupDir)

	var settings []string
	for _, path := range setup {
		files, err := settingsFiles(path)
		if err != nil {
			return fmt.Errorf("list .squadai directory: %w", err)
		}
		settings = append(settings, files...)
	}
	settings = append(settings, codexRecord(result)...)
	for _, path := range userFiles {
		if codexconfig.Asks(path, projectDir) {
			settings = append(settings, pipeline.BackupPaths("", []string{path})...)
		}
	}
	var backupID string
	if toBackup := slices.Concat(result.Deleted, result.Stripped, settings); len(toBackup) > 0 {
		manifest, err := store.SnapshotFiles(projectDir, toBackup, "remove")
		if err != nil {
			return fmt.Errorf("create backup: %w", err)
		}
		backupID = manifest.ID
	}
	for _, path := range setup {
		if leadsThrough(filepath.Join(backupDir, backupID), path) {
			return fmt.Errorf("nothing was removed: the way to the backup %s leads through %s, which goes with the setup. Set paths.backup_dir to a folder outside of it", backupID, path)
		}
	}

	if err := applyRemovals(projectDir, removals); err != nil {
		return fmt.Errorf("%w (to undo what is done already, run: squadai restore %s)", err, backupID)
	}
	for _, path := range userFiles {
		if err := managed.ForgetFile(projectDir, path); err != nil {
			return err
		}
	}
	if backupID != "" {
		_ = store.NoteLeft(backupID)
	}
	result.BackupID = backupID
	removedDirs := removeEmptyManagedDirs(projectDir, result.Deleted)

	for _, path := range setup {
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove the setup: %w (to undo what is done already, run: squadai restore %s)", err, backupID)
		}
	}
	if dir := filepath.Join(projectDir, ".squadai"); !isLink(dir) {
		// Fails when something is left in it, which is what we want.
		_ = os.Remove(dir)
	}
	result.Deleted = slices.Concat(result.Deleted, setup, removedDirs)
	stay = append(stay, removeGitHooks(projectDir, false, &result)...)

	notes := stdout
	if jsonOut {
		notes = io.Discard
		if err := printRemoveJSON(stdout, result); err != nil {
			return err
		}
	} else {
		if backupID != "" {
			fmt.Fprintf(stdout, "Backup created: %s\n", backupID)
		}
		fmt.Fprintf(stdout, "Removed %d files, stripped markers from %d files.\n", len(result.Deleted), len(result.Stripped))
		for _, p := range result.Deleted {
			fmt.Fprintf(stdout, "  deleted: %s\n", domain.OneLine(p))
		}
		for _, p := range result.Stripped {
			fmt.Fprintf(stdout, "  stripped: %s (user content preserved)\n", domain.OneLine(p))
		}
		printStaying(stdout, stay, result)
	}

	agentIDs := make([]string, 0, len(adapters))
	for _, a := range adapters {
		agentIDs = append(agentIDs, string(a.ID()))
	}
	forgetInstalled(agentIDs, notes)
	return nil
}

// forgetInstalled takes tools out of the state of this machine. A failure is
// only a warning.
func forgetInstalled(agentIDs []string, notes io.Writer) {
	if statePath, pathErr := state.DefaultPath(); pathErr == nil {
		if st, loadErr := state.Load(statePath); loadErr == nil {
			st.RemoveAgents(agentIDs)
			if saveErr := state.Save(statePath, st); saveErr != nil {
				fmt.Fprintf(notes, "Warning: could not save state: %v\n", saveErr)
			}
		} else {
			fmt.Fprintf(notes, "Warning: could not load state: %v\n", loadErr)
		}
	}
}

// setupOfProject are the entries of .squadai that belong to a project. In the
// home folder, .squadai also holds the settings, state and backups of the user.
var setupOfProject = []string{
	"project.json", "policy.json", "managed.json", "audit.log", "memory-index.json", "memory-tfidf.json",
	".applied-budget.json", ".squad-refined", ".gitignore-suggestion",
	"adapters", "methodologies", "plugins", "skills", "templates",
}

// setupToRemove returns what remove deletes of .squadai: all of it, unless it
// holds the backups or the user's own files. kept are links of the user's and what
// the way to the backups leads through. stays says why something stays.
func setupToRemove(homeDir, projectDir, backupDir string) (paths, kept, stays []string, err error) {
	dir := filepath.Join(projectDir, ".squadai")
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil, nil, nil, nil
	}
	project, err := os.Stat(projectDir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the project folder: %w", err)
	}
	home, err := os.Stat(homeDir)
	atHome := err == nil && os.SameFile(project, home)
	if isLink(dir) {
		return nil, nil, []string{dir + " (it is a link of yours, delete it and what it leads to if you do not need them)"}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list .squadai directory: %w", err)
	}
	for _, entry := range entries {
		path, ours := filepath.Join(dir, entry.Name()), slices.Contains(setupOfProject, entry.Name())
		if atHome && !ours {
			continue
		}
		if leadsThrough(backupDir, path) {
			kept, stays = append(kept, path), append(stays, path+" (the backups are in it)")
			continue
		}
		if ours && isLink(path) {
			target, err := os.Readlink(path)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("list .squadai directory: %w", err)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(dir, target)
			}
			paths = append(paths, path)
			if _, err := os.Stat(path); err == nil {
				stays = append(stays, fmt.Sprintf("%s (the link %s led to it)", target, path))
			}
			continue
		}
		deleted, links, err := withoutLinks(path)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("list .squadai directory: %w", err)
		}
		paths, kept = append(paths, deleted...), append(kept, links...)
		for _, link := range links {
			stays = append(stays, link+" (it is a link of yours)")
		}
	}
	if !atHome && len(kept) == 0 && !leadsThrough(backupDir, dir) {
		paths = []string{dir}
	}
	return paths, kept, stays, nil
}

// withoutLinks returns what to delete of path so that the links in it stay, with the
// folders they are in.
func withoutLinks(path string) (deleted, links []string, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return nil, []string{path}, nil
	case !info.IsDir():
		return []string{path}, nil, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		below, kept, err := withoutLinks(filepath.Join(path, entry.Name()))
		if err != nil {
			return nil, nil, err
		}
		deleted, links = append(deleted, below...), append(links, kept...)
	}
	if len(links) == 0 {
		return []string{path}, nil, nil
	}
	return deleted, links, nil
}

// leadsThrough reports whether path is gone once entry is deleted: entry is path, a folder
// above it or a link on the way to it. path need not exist.
func leadsThrough(path, entry string) bool {
	info, err := os.Lstat(entry)
	if err != nil {
		return false
	}
	if path, err = filepath.Abs(path); err != nil {
		return false
	}
	split := func(path string) []string { return strings.Split(filepath.ToSlash(path), "/") }
	// Name by name, as the system goes: ".." after a link leads out of what it leads to.
	volume := filepath.VolumeName(path)
	at, names := volume+string(filepath.Separator), split(path[len(volume):])
	for links := 0; len(names) > 0; {
		name := names[0]
		names = names[1:]
		if name == ".." {
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, name)
		if step, err := os.Lstat(next); err == nil && os.SameFile(step, info) {
			return true
		}
		target, err := os.Readlink(next)
		if err != nil {
			at = next
			continue
		}
		if links++; links > 255 {
			return false // a loop
		}
		if filepath.IsAbs(target) {
			volume = filepath.VolumeName(target)
			at, target = volume+string(filepath.Separator), target[len(volume):]
		}
		names = append(split(target), names...)
	}
	return false
}

// nameUnrecorded notes what stays in the files that lose only a part.
func nameUnrecorded(removals []removal, merged *domain.MergedConfig, homeDir, projectDir string) error {
	if !slices.ContainsFunc(removals, func(r removal) bool { return r.kind == removalStrip }) {
		return nil
	}
	form, err := planForm(merged, "", allAdapters(), homeDir, projectDir)
	if err != nil {
		return err
	}
	left, err := form.unrecorded(projectDir)
	if err != nil {
		return err
	}
	for i, r := range removals {
		if r.kind == removalStrip {
			removals[i].left = left[r.path]
		}
	}
	return nil
}

type removalKind int

// In the order in which they win when several names lead to one file.
const (
	removalNone removalKind = iota
	removalKeep
	// removalChanged keeps a file with something from SquadAI, see
	// removeResult.Kept.
	removalChanged
	removalStrip
	removalDelete
)

type removal struct {
	path    string
	kind    removalKind
	content []byte
	perm    os.FileMode
	why     string // of removalKeep and removalChanged
	link    string // the link out of the project that keeps SquadAI's content there

	instructions bool
	userFields   []string
	left         string // of removalStrip: what may be SquadAI's too
	unproven     string // of removalStrip: what is on record without its value
}

var untouchedFile = removal{kind: removalKeep, why: "no SquadAI content found, left as is"}

// writtenBySquadAI returns the files whose present content the plan recognizes
// as SquadAI's: up to date, or due for deletion anyway.
func writtenBySquadAI(actions []domain.PlannedAction) map[string]bool {
	out := make(map[string]bool)
	for _, a := range actions {
		if !a.Stays() && (a.Action == domain.ActionSkip || a.Action == domain.ActionDelete) {
			out[a.TargetPath] = true
		}
	}
	return out
}

// planRemovals decides what remove does to the files at paths. A file that
// several of them lead to is decided once, by the name that takes out the most,
// because the record of what SquadAI wrote may be under any of them.
func planRemovals(projectDir string, paths []string, squadAIs map[string]bool, whyKeep func(path string) (string, error)) ([]removal, error) {
	type found struct {
		removal
		cleanup.Entry
	}
	var all []found
	for _, path := range paths {
		r, err := planRemoval(projectDir, path, squadAIs[path], whyKeep)
		if err != nil {
			return nil, err
		}
		entry, ok := cleanup.EntryOf(path)
		if !ok || r.kind == removalNone {
			continue
		}
		r.path = path
		i := slices.IndexFunc(all, func(f found) bool { return f.Same(entry) })
		switch {
		case i < 0:
			all = append(all, found{r, entry})
		case r.kind > all[i].kind:
			all[i] = found{r, entry}
		}
	}
	var out []removal
	for _, f := range all {
		out = append(out, f.removal)
	}
	return out, nil
}

func applyRemovals(projectDir string, removals []removal) error {
	for _, r := range removals {
		switch r.kind {
		case removalStrip:
			if _, err := fileutil.WriteAtomic(projectDir, r.path, r.content, r.perm); err != nil {
				return fmt.Errorf("write stripped %s: %w", r.path, err)
			}
		case removalDelete:
			if err := fileutil.Remove(projectDir, r.path); err != nil {
				return fmt.Errorf("remove %s: %w", r.path, err)
			}
		}
	}
	return nil
}

// codexRecord returns what a backup needs along with Codex's own configuration.
func codexRecord(result removeResult) []string {
	if record, err := codexconfig.RecordPath(); err == nil && slices.ContainsFunc(slices.Concat(result.Deleted, result.Stripped), codexconfig.IsConfig) {
		return []string{record}
	}
	return nil
}

// summarize lists what removals do, and why each file that stays does.
func summarize(removals []removal) (result removeResult, stay []string) {
	result = removeResult{Deleted: []string{}, Stripped: []string{}, Kept: []string{}, Instructions: []string{}, SwitchedOff: []string{}, Updated: []string{}, UserFields: map[string][]string{}}
	behind := map[string]int{}
	for _, r := range removals {
		if r.link != "" {
			behind[r.link]++
		}
	}
	for _, link := range slices.Sorted(maps.Keys(behind)) {
		stay = append(stay, fmt.Sprintf("%s (%s, and SquadAI's content stays in %d file(s) behind it)", link, cleanup.Outside, behind[link]))
	}
	for _, r := range removals {
		if r.link != "" {
			result.Kept = append(result.Kept, r.path)
			continue
		}
		switch r.kind {
		case removalStrip:
			result.Stripped = append(result.Stripped, r.path)
			if r.left != "" || r.unproven != "" {
				result.Kept = append(result.Kept, r.path)
			}
			if r.left != "" {
				stay = append(stay, r.path+" ("+r.left+": as the setup wants it, but .squadai/managed.json does not say who wrote it)")
			}
			if r.unproven != "" {
				stay = append(stay, r.path+" ("+r.unproven+": "+cleanup.Unproven+")")
			}
		case removalDelete:
			result.Deleted = append(result.Deleted, r.path)
		case removalChanged:
			result.Kept = append(result.Kept, r.path)
			stay = append(stay, r.path+" ("+r.why+")")
		case removalKeep:
			stay = append(stay, r.path+" ("+r.why+")")
		}
		if r.instructions {
			result.Instructions = append(result.Instructions, r.path)
		}
		if len(r.userFields) > 0 {
			result.UserFields[r.path] = r.userFields
		}
	}
	return result, stay
}

// planRemoval decides what remove does to one file without writing. It follows
// cleanup.InspectAll, but keeps a whole file that whyKeep has a reason for, and
// names one that squadAIs says the plan recognizes without a record of it.
func planRemoval(projectDir, path string, squadAIs bool, whyKeep func(path string) (string, error)) (removal, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return removal{}, nil
	}
	found, err := cleanup.InspectAll(projectDir, path)
	if err != nil {
		return removal{}, err
	}
	if link, _ := fileutil.LinkProblem(projectDir, path); link != "" {
		if found.Kind == cleanup.None || found.Why == cleanup.Unreadable {
			return removal{kind: removalKeep, why: cleanup.Outside + ", left as is"}, nil
		}
		return removal{kind: removalChanged, link: link}, nil
	}
	whole := cleanup.WholeFileComponent(projectDir, path)
	r := removal{kind: removalDelete, content: found.Content, perm: info.Mode().Perm(), why: found.Why, unproven: strings.Join(found.Left, ", ")}
	switch {
	case found.Kind == cleanup.Keep:
		r.kind = removalChanged
		return r, nil
	case found.Kind == cleanup.Strip && strings.TrimSpace(string(found.Content)) != "":
		r.kind = removalStrip
	case found.Kind == cleanup.None && squadAIs && whole != "":
		r.kind, r.why = removalChanged, cleanup.NoOrigin
		return r, nil
	case found.Kind == cleanup.None && squadAIs && strings.EqualFold(filepath.Ext(path), ".json"):
		r.kind, r.why = removalChanged, "it holds what SquadAI would write, but .squadai/managed.json does not say who wrote it"
		return r, nil
	case found.Kind == cleanup.None:
		return untouchedFile, nil
	case found.Kind == cleanup.Delete && whole != "":
		if r.why, err = whyKeep(path); err != nil {
			return removal{}, err
		}
		if r.why != "" {
			r.kind = removalChanged
			return r, nil
		}
	}
	if strings.EqualFold(filepath.Ext(path), ".json") || codexconfig.IsConfig(path) {
		if r.userFields, err = managed.UserFields(projectDir, path); err != nil {
			return removal{}, err
		}
	}
	if whole == "" || whole == domain.ComponentAgents {
		data, err := fileutil.ReadText(path)
		if err != nil {
			return removal{}, fmt.Errorf("read %s: %w", path, err)
		}
		r.instructions = cleanup.HasInstructions(string(data))
	}
	return r, nil
}

// recordedFiles returns the files in projectDir that hold something from
// SquadAI, whatever the setup says about them now.
func recordedFiles(homeDir, projectDir string) ([]string, error) {
	recorded, err := managed.ListRecordedFiles(projectDir)
	if err != nil {
		return nil, fmt.Errorf("list the files SquadAI wrote: %w", err)
	}
	var out []string
	for _, rel := range recorded {
		out = append(out, filepath.Join(projectDir, rel))
	}
	// Sections and hooks are not on record, their text tells them apart.
	for _, path := range planner.SharedFiles(homeDir, projectDir) {
		found, err := cleanup.Inspect(projectDir, path)
		if err != nil {
			return nil, err
		}
		if found.Kind != cleanup.None {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func printRemoveJSON(w io.Writer, result removeResult) error {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal remove result: %w", err)
	}
	fmt.Fprintln(w, string(data))
	return nil
}

func printStaying(w io.Writer, stay []string, result removeResult) {
	for _, line := range stay {
		fmt.Fprintf(w, "  kept:    %s\n", domain.OneLine(line))
	}
	if len(result.UserFields) > 0 {
		fmt.Fprintln(w, "Note: these MCP servers of SquadAI hold something that it did not write or has no record of, which goes with them. The backup keeps it.")
		for _, path := range slices.Sorted(maps.Keys(result.UserFields)) {
			fmt.Fprintf(w, "  %s: %s\n", domain.OneLine(path), strings.Join(result.UserFields[path], ", "))
		}
	}
	if instructions := result.Instructions; len(instructions) > 0 {
		fmt.Fprintln(w, "Note: these files hold project instructions from /squadai-init, which go too. The backup keeps them.")
		for _, path := range instructions {
			fmt.Fprintf(w, "  %s\n", domain.OneLine(path))
		}
	}
}

// collectAllTargetPaths extracts unique target paths from all actions (including skips).
func collectAllTargetPaths(actions []domain.PlannedAction) []string {
	seen := make(map[string]bool)
	var paths []string
	for _, a := range actions {
		if a.TargetPath != "" && !seen[a.TargetPath] {
			seen[a.TargetPath] = true
			paths = append(paths, a.TargetPath)
		}
	}
	return paths
}

func isLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// dryRunEmptyManagedDirs computes which ancestor directories of the given
// paths WOULD become empty if those paths were deleted. It does not modify
// the filesystem. Used by the dry-run branch of RunRemove.
func dryRunEmptyManagedDirs(projectDir string, wouldDeletePaths []string) []string {
	// Build a set of paths that would be deleted so we can simulate their removal.
	willDelete := make(map[string]bool, len(wouldDeletePaths))
	for _, p := range wouldDeletePaths {
		willDelete[p] = true
	}

	// Collect all ancestor directories up to projectDir.
	candidates := make(map[string]bool)
	for _, p := range wouldDeletePaths {
		dir := filepath.Dir(p)
		for strings.HasPrefix(dir, projectDir+string(filepath.Separator)) {
			candidates[dir] = true
			dir = filepath.Dir(dir)
		}
	}

	// Sort deepest-first.
	sorted := make([]string, 0, len(candidates))
	for d := range candidates {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })

	// Simulate deletion: for each candidate dir, check if all its current entries
	// are in the willDelete set (files) or in the would-be-removed dirs set (dirs).
	wouldRemove := make(map[string]bool)
	var result []string
	for _, dir := range sorted {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		allGone := !isLink(dir)
		for _, e := range entries {
			entryPath := filepath.Join(dir, e.Name())
			if !willDelete[entryPath] && !wouldRemove[entryPath] {
				allGone = false
				break
			}
		}
		if allGone {
			wouldRemove[dir] = true
			result = append(result, dir)
		}
	}
	return result
}

// removeEmptyManagedDirs removes empty directories that were left behind after
// deleting managed files. It walks deepest-first so that nested empty dirs are
// handled correctly (.claude/agents → .claude). Only directories that are
// ancestors of deleted paths (up to projectDir) are considered.
func removeEmptyManagedDirs(projectDir string, deletedPaths []string) []string {
	// Collect all ancestor directories of deleted files, stopping at projectDir.
	candidates := make(map[string]bool)
	for _, p := range deletedPaths {
		dir := filepath.Dir(p)
		for strings.HasPrefix(dir, projectDir+string(filepath.Separator)) {
			candidates[dir] = true
			dir = filepath.Dir(dir)
		}
	}

	// Sort deepest-first (longest path first) to handle nested dirs correctly.
	sorted := make([]string, 0, len(candidates))
	for d := range candidates {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	sort.SliceStable(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })

	var removed []string
	for _, dir := range sorted {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // dir may have already been removed by a parent removal
		}
		if len(entries) == 0 && !isLink(dir) {
			if err := os.Remove(dir); err == nil {
				removed = append(removed, dir)
			}
		}
	}
	return removed
}

// settingsFiles lists the files and links under dir, or none when dir is missing.
func settingsFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}
