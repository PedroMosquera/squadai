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
		data, readErr := os.ReadFile(absPath)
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
	// Kept files hold something from SquadAI, but the user changed them,
	// SquadAI cannot read them, or a link leads out of the project to them.
	Kept []string `json:"kept"`
	// Instructions are the files whose project instructions go too.
	Instructions []string `json:"instructions"`
	DryRun       bool     `json:"dry_run"`
}

// RunRemove takes out of the current project everything SquadAI wrote there,
// also for tools and parts that are switched off. What the user wrote stays.
func RunRemove(args []string, stdout io.Writer) error {
	dryRun := false
	jsonOut := false
	force := false
	respectState := true
	var explicitAgents []string

	for _, arg := range args {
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
			val := arg[strings.Index(arg, "=")+1:]
			if val != "" {
				explicitAgents = append(explicitAgents, strings.Split(val, ",")...)
			}
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai remove [--force] [--dry-run] [--json] [--respect-state]")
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
			fmt.Fprintln(stdout, "  --agent=<csv>       Explicitly select agents to remove (bypasses state filter).")
			fmt.Fprintln(stdout, "  --respect-state     (default true) Look only at agents installed on this machine before.")
			fmt.Fprintln(stdout, "                      What .squadai/managed.json has on record goes in any case, use --agent to limit that.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai remove --dry-run")
			fmt.Fprintln(stdout, "  squadai remove --force")
			fmt.Fprintln(stdout, "  squadai remove --force --json")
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

	mergedCfg, err := loadAndMerge(homeDir, projectDir)
	if errors.Is(err, config.ErrControlCharacter) {
		// Without a setup, the record alone says what SquadAI created.
		user, _ := config.LoadUser(homeDir)
		mergedCfg, err = config.Merge(user, nil, nil), nil
	}
	if err != nil {
		return err
	}

	adapters := DetectAdapters(homeDir)

	// Apply state-based filtering when --respect-state is active (default) and
	// the user did not explicitly pass --agent flags.
	if respectState && len(explicitAgents) == 0 {
		adapters = applyStateFilter(adapters, mergedCfg, homeDir)
	} else if len(explicitAgents) > 0 {
		adapters = filterAdapters(adapters, explicitAgents)
	}

	p := planner.New(planner.Options{OnlyAgents: explicitAgents})
	actions, err := p.Plan(mergedCfg, adapters, homeDir, projectDir)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	// Files that are up to date go too, so skip actions count.
	paths := collectAllTargetPaths(actions)
	var userFiles []string
	if len(explicitAgents) == 0 {
		recorded, err := recordedFiles(homeDir, projectDir)
		if err != nil {
			return err
		}
		// The servers in a file of the user are on record outside the project.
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
	}
	removals, err := planRemovals(projectDir, paths, writtenBySquadAI(actions), p.WhyKeep)
	if err != nil {
		return err
	}
	result, stay := summarize(removals)

	squadaiDir := filepath.Join(projectDir, ".squadai")
	keepsDir := true
	switch {
	case slices.ContainsFunc(removals, func(r removal) bool { return r.link != "" }):
		stay = append(stay, squadaiDir+" (it says what is left: replace the link, then run 'squadai remove --force' again)")
	case isLink(squadaiDir):
		stay = append(stay, squadaiDir+" (it is a link of yours, delete it and what it leads to if you do not need them)")
	default:
		keepsDir = false
	}
	if dryRun {
		result.DryRun = true
		deleted := slices.Clone(result.Deleted)
		if info, err := os.Stat(squadaiDir); err == nil && info.IsDir() && !keepsDir {
			result.Deleted = append(result.Deleted, squadaiDir)
		}
		result.Deleted = append(result.Deleted, dryRunEmptyManagedDirs(projectDir, deleted)...)

		if jsonOut {
			return printRemoveJSON(stdout, result)
		}
		if len(result.Deleted)+len(result.Stripped)+len(stay) == 0 {
			fmt.Fprintln(stdout, "Dry run: no managed files found.")
			return nil
		}
		fmt.Fprintf(stdout, "Dry run: would remove %d file(s), strip %d file(s).\n", len(result.Deleted), len(result.Stripped))
		for _, p := range result.Deleted {
			fmt.Fprintf(stdout, "  delete:  %s\n", p)
		}
		for _, p := range result.Stripped {
			fmt.Fprintf(stdout, "  strip:   %s (user content preserved)\n", p)
		}
		printStaying(stdout, stay, result.Instructions)
		return nil
	}

	// Create a backup before removing anything.
	backupDir := backup.ResolveBackupDir(mergedCfg.Paths.BackupDir, homeDir)
	store := backup.NewStore(backupDir)

	settings, err := settingsFiles(filepath.Join(projectDir, ".squadai"))
	if err != nil {
		return fmt.Errorf("list .squadai directory: %w", err)
	}
	if record, err := codexconfig.RecordPath(); err == nil && slices.ContainsFunc(slices.Concat(result.Deleted, result.Stripped), codexconfig.IsConfig) {
		if _, err := os.Stat(record); err == nil {
			settings = append(settings, record)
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

	if err := applyRemovals(projectDir, removals); err != nil {
		return fmt.Errorf("%w (to undo what is done already, run: squadai restore %s)", err, backupID)
	}
	for _, path := range userFiles {
		if err := managed.ForgetFile(projectDir, path); err != nil {
			return err
		}
	}
	result.BackupID = backupID
	removedDirs := removeEmptyManagedDirs(projectDir, result.Deleted)

	if !keepsDir {
		if err := os.RemoveAll(squadaiDir); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove .squadai directory: %w", err)
		}
		result.Deleted = append(result.Deleted, squadaiDir)
	}
	result.Deleted = append(result.Deleted, removedDirs...)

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
			fmt.Fprintf(stdout, "  deleted: %s\n", p)
		}
		for _, p := range result.Stripped {
			fmt.Fprintf(stdout, "  stripped: %s (user content preserved)\n", p)
		}
		printStaying(stdout, stay, result.Instructions)
	}

	// Update state: remove agents that were just removed (warning-only on failure).
	agentIDs := make([]string, 0, len(adapters))
	for _, a := range adapters {
		agentIDs = append(agentIDs, string(a.ID()))
	}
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

	return nil
}

type removalKind int

// In the order in which they win when several names lead to one file.
const (
	removalNone removalKind = iota
	removalKeep
	// removalChanged keeps a file SquadAI wrote and the user changed since.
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

// summarize lists what removals do, and why each file that stays does.
func summarize(removals []removal) (result removeResult, stay []string) {
	result = removeResult{Deleted: []string{}, Stripped: []string{}, Kept: []string{}, Instructions: []string{}}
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
	r := removal{kind: removalDelete, content: found.Content, perm: info.Mode().Perm(), why: found.Why}
	switch {
	case found.Kind == cleanup.Keep:
		r.kind = removalChanged
		return r, nil
	case found.Kind == cleanup.Strip && strings.TrimSpace(string(found.Content)) != "":
		r.kind = removalStrip
	case found.Kind == cleanup.None && whole != "" && squadAIs:
		r.kind, r.why = removalChanged, cleanup.NoOrigin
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
	if whole == "" || whole == domain.ComponentAgents {
		data, err := os.ReadFile(path)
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

func printStaying(w io.Writer, stay, instructions []string) {
	for _, line := range stay {
		fmt.Fprintf(w, "  kept:    %s\n", line)
	}
	if len(instructions) > 0 {
		fmt.Fprintln(w, "Note: these files hold project instructions from /squadai-init, which go too. The backup keeps them.")
		for _, path := range instructions {
			fmt.Fprintf(w, "  %s\n", path)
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
		for dir != projectDir && dir != "/" && dir != "." && len(dir) > len(projectDir) {
			candidates[dir] = true
			dir = filepath.Dir(dir)
		}
	}

	// Sort deepest-first.
	sorted := make([]string, 0, len(candidates))
	for d := range candidates {
		sorted = append(sorted, d)
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })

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
		for dir != projectDir && dir != "/" && dir != "." && len(dir) > len(projectDir) {
			candidates[dir] = true
			dir = filepath.Dir(dir)
		}
	}

	// Sort deepest-first (longest path first) to handle nested dirs correctly.
	sorted := make([]string, 0, len(candidates))
	for d := range candidates {
		sorted = append(sorted, d)
	}
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })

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

// settingsFiles lists the regular files under dir, or none when dir is missing.
func settingsFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}
