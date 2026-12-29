package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/codexconfig"
	"github.com/PedroMosquera/squadai/internal/components/mcp"
	"github.com/PedroMosquera/squadai/internal/config"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/exitcode"
	"github.com/PedroMosquera/squadai/internal/fileutil"
	"github.com/PedroMosquera/squadai/internal/pipeline"
	"github.com/PedroMosquera/squadai/internal/planner"
)

// RunBackupDelete removes a backup by ID.
func RunBackupDelete(args []string, stdout io.Writer) error {
	jsonOut := false
	var id string

	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai backup delete <id> [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Delete a backup snapshot by its ID. The backup and all its files are permanently")
			fmt.Fprintln(stdout, "removed. Use 'squadai backup list' to see available backup IDs.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --json  Output the result as JSON.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai backup delete 20240115T103000Z-abc123")
			fmt.Fprintln(stdout, "  squadai backup delete <id> --json")
			return nil
		default:
			if id == "" {
				id = arg
			} else {
				return fmt.Errorf("unexpected argument %q", arg)
			}
		}
	}

	if id == "" {
		return exitcode.ErrMissingArg("backup-id", "squadai backup delete <id>")
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		merged = &domain.MergedConfig{
			Paths: domain.PathsConfig{BackupDir: "~/.squadai/backups"},
		}
	}

	backupDir := backup.ResolveBackupDir(merged.Paths.BackupDir, homeDir)
	store := backup.NewStore(backupDir)

	manifest, err := store.Get(id)
	if err != nil {
		return exitcode.ErrBackupNotFound(id)
	}

	fileCount := len(manifest.AffectedFiles)

	if err := store.Delete(id); err != nil {
		return fmt.Errorf("delete backup: %w", err)
	}

	if jsonOut {
		result := map[string]interface{}{
			"backup_id": id,
			"status":    "deleted",
			"files":     fileCount,
		}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal delete result: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	fmt.Fprintf(stdout, "Deleted backup %s (%d files).\n", id, fileCount)
	return nil
}

// RunBackupPrune removes all but the N most recent backups of the current project.
func RunBackupPrune(args []string, stdout io.Writer) error {
	keep := 10
	jsonOut := false

	for _, arg := range args {
		switch {
		case arg == "--json":
			jsonOut = true
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(stdout, "Usage: squadai backup prune [--keep=N] [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Remove all but the N most recent backup snapshots of the current project, and")
			fmt.Fprintln(stdout, "permanently delete the rest of them. Run it in the project folder itself. The")
			fmt.Fprintln(stdout, "backups of other folders stay, and so do those that do not name their project.")
			fmt.Fprintln(stdout, "When you moved or deleted a project, find its backups with 'squadai backup list'")
			fmt.Fprintln(stdout, "and delete each one with 'squadai backup delete <id>'.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --keep=N   Number of recent backups to keep (default 10).")
			fmt.Fprintln(stdout, "  --json     Output the result as JSON.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai backup prune")
			fmt.Fprintln(stdout, "  squadai backup prune --keep=5")
			fmt.Fprintln(stdout, "  squadai backup prune --keep=3 --json")
			return nil
		case strings.HasPrefix(arg, "--keep="):
			val := strings.TrimPrefix(arg, "--keep=")
			n, err := strconv.Atoi(val)
			if err != nil {
				return fmt.Errorf("invalid --keep value %q: %w", val, err)
			}
			keep = n
		default:
			return fmt.Errorf("unknown flag %q for backup prune", arg)
		}
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		merged = &domain.MergedConfig{
			Paths: domain.PathsConfig{BackupDir: "~/.squadai/backups"},
		}
	}

	backupDir := backup.ResolveBackupDir(merged.Paths.BackupDir, homeDir)
	store := backup.NewStore(backupDir)

	// Count current backups before pruning to report accurate "kept" count.
	manifests, err := store.List()
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}
	total := len(backup.Of(manifests, projectDir))
	stays := staysNote(manifests, total)

	deleted, err := store.Prune(projectDir, keep)
	if err != nil {
		return fmt.Errorf("prune backups: %w", err)
	}

	kept := total - deleted

	if jsonOut {
		result := map[string]interface{}{
			"deleted": deleted,
			"kept":    keep,
		}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal prune result: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	if deleted == 0 {
		fmt.Fprintf(stdout, "Nothing to prune (%d backups, keeping %d).\n%s", kept, keep, stays)
		return nil
	}

	fmt.Fprintf(stdout, "Pruned %d backups (kept %d most recent).\n%s", deleted, kept, stays)
	return nil
}

// staysNote says how many of manifests a prune leaves alone, when ours are those of
// this project.
func staysNote(manifests []backup.Manifest, ours int) string {
	unknown := 0
	for _, m := range manifests {
		if m.ProjectDir() == "" {
			unknown++
		}
	}
	others := len(manifests) - ours - unknown
	if others+unknown == 0 {
		return ""
	}
	note := "Other backups stay."
	if others > 0 {
		note += fmt.Sprintf(" Of other folders: %d.", others)
	}
	if unknown > 0 {
		note += fmt.Sprintf(" Without a known project: %d.", unknown)
	}
	return note + "\n"
}

// RunBackupCreate creates a manual backup snapshot of all managed files.
func RunBackupCreate(args []string, stdout io.Writer) error {
	jsonOut := false
	for _, arg := range withoutEmpty(args) {
		switch arg {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai backup create [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Create a manual snapshot of all files that SquadAI manages. The backup")
			fmt.Fprintln(stdout, "includes every file that would be written by apply, even those that are already")
			fmt.Fprintln(stdout, "up to date, and the setup. Backups are stored under ~/.squadai/backups by default.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --json  Output the backup manifest as JSON (includes ID, timestamp, and file list).")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai backup create")
			fmt.Fprintln(stdout, "  squadai backup create --json")
			return nil
		default:
			return fmt.Errorf("unknown flag %q for backup create", arg)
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

	merged, err := loadAndMerge(homeDir, projectDir)
	if err != nil {
		return err
	}

	// Plan to discover which files would be affected.
	adapters := DetectAdapters(homeDir)
	p := planner.New()
	actions, err := p.Plan(merged, adapters, homeDir, projectDir)
	if err != nil {
		return fmt.Errorf("plan: %w", err)
	}

	// Collect all target paths (including skip — we want a full snapshot).
	paths := collectAllTargetPaths(actions)
	if len(paths) == 0 {
		fmt.Fprintln(stdout, "No managed files found to back up.")
		return nil
	}

	backupDir := backup.ResolveBackupDir(merged.Paths.BackupDir, homeDir)
	store := backup.NewStore(backupDir)
	manifest, err := store.SnapshotFiles(projectDir, pipeline.BackupPaths(projectDir, paths), "manual")
	if err != nil {
		return fmt.Errorf("create backup: %w", err)
	}
	_ = store.NoteLeft(manifest.ID)

	if jsonOut {
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal backup manifest: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	fmt.Fprintf(stdout, "Backup created: %s\n", manifest.ID)
	fmt.Fprintf(stdout, "  Files: %d\n", len(manifest.AffectedFiles))
	fmt.Fprintf(stdout, "  Time:  %s\n", manifest.Timestamp.Format("2006-01-02 15:04:05 UTC"))
	return nil
}

// RunBackupList lists available backups.
func RunBackupList(args []string, stdout io.Writer) error {
	jsonOut := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOut = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai backup list [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "List all available backup snapshots. Shows the backup ID, the command that created")
			fmt.Fprintln(stdout, "the backup (apply, remove, restore, init or manual), the number of files")
			fmt.Fprintln(stdout, "captured, the status and the project.")
			fmt.Fprintln(stdout, "Use the ID with 'squadai restore <id>' to roll back to a specific snapshot.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --json  Output the backup list as a JSON array.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai backup list")
			fmt.Fprintln(stdout, "  squadai backup list --json")
			return nil
		}
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	store := backupStore(homeDir)
	manifests, err := store.List()
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}

	if len(manifests) == 0 {
		fmt.Fprintln(stdout, "No backups found.")
		return nil
	}

	if jsonOut {
		data, err := json.MarshalIndent(manifests, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal backup list: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	}

	fmt.Fprintf(stdout, "Backups (%d, %d of this project):\n\n", len(manifests), len(backup.Of(manifests, projectDir)))
	fmt.Fprintf(stdout, "  %-36s  %-10s  %-5s  %-11s  %s\n", "ID", "COMMAND", "FILES", "STATUS", "PROJECT")
	for _, m := range manifests {
		project := domain.OneLine(m.ProjectDir())
		switch {
		case project == "":
			project = "unknown"
		case fileutil.SameFile(project, projectDir):
			project = "this project"
		}
		fmt.Fprintf(stdout, "  %-36s  %-10s  %-5d  %-11s  %s\n",
			m.ID, m.Command, len(m.AffectedFiles), m.Status, project)
	}
	return nil
}

// backupStore returns the backups of this machine, also when the settings of the user
// cannot be read.
func backupStore(homeDir string) *backup.Store {
	dir := "~/.squadai/backups"
	if merged, err := loadAndMerge(homeDir, ""); err == nil {
		dir = merged.Paths.BackupDir
	}
	return backup.NewStore(backup.ResolveBackupDir(dir, homeDir))
}

// sharedNotes says how the restore of m treated the config that all projects share.
func sharedNotes(store *backup.Store, m, undo backup.Manifest) string {
	copyIn := func(b backup.Manifest, path string) string {
		for _, f := range b.AffectedFiles {
			if f.Path == path && f.ExistedBefore {
				return store.CopyOf(b, f)
			}
		}
		return ""
	}
	var notes strings.Builder
	for _, f := range m.AffectedFiles {
		switch {
		case f.Plan != nil:
			without := ","
			out := slices.Sorted(slices.Values(slices.Concat(f.Plan.Kept, slices.Collect(maps.Keys(f.Plan.Clashes)), slices.Collect(maps.Keys(f.Plan.Shared)))))
			if len(out) > 0 {
				without = ", without " + strings.Join(out, ", ") + ", and"
			}
			fmt.Fprintf(&notes, "Note: %s is for all projects, and something else changed it since the backup. Only the servers of this project went back%s the rest stays as it was.", f.Path, without)
			if then := copyIn(m, f.Path); then != "" {
				fmt.Fprintf(&notes, " The whole file at the time of the backup is in %s.", then)
			}
			fmt.Fprintln(&notes)
		case f.Whole != "":
			fmt.Fprintf(&notes, "Note: %s went back as a whole, because %s. What you, Codex or other projects changed there since is in %s.\n", f.Path, domain.OneLine(f.Whole), copyIn(undo, f.Path))
		}
	}
	return notes.String()
}

// RestoreNotes says what a restore of m cannot bring back as it was, and when Codex would
// not start after it.
func RestoreNotes(store *backup.Store, m backup.Manifest) (notes []string) {
	config, _ := codexconfig.ConfigPath()
	for _, f := range m.AffectedFiles {
		if f.Plan != nil {
			for _, note := range mcp.RestoreNotes(*f.Plan) {
				notes = append(notes, domain.OneLine(note))
			}
		} else if f.Path == config && f.ExistedBefore {
			data, err := fileutil.ReadText(store.CopyOf(m, f))
			if err == nil {
				err = codexconfig.CheckText(string(data), config, m.ProjectDir())
			}
			if err != nil {
				notes = append(notes, fmt.Sprintf("%s of that time needs a look before you start Codex: %s. 'squadai apply' repairs what is SquadAI's in it.", config, domain.OneLine(err.Error())))
			}
		}
	}
	for _, id := range store.Unreadable(m) {
		notes = append(notes, "Backup "+id+" was made after this one and cannot be read. If it is of this project, what SquadAI changed in that run stays as it is now.")
	}
	return notes
}

// gone returns the files that were there when backup m was made and are not now.
func gone(m *backup.Manifest) []string {
	var paths []string
	for _, f := range m.AffectedFiles {
		if _, err := os.Lstat(f.Path); f.ExistedBefore && os.IsNotExist(err) {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// RunRestore restores files from a backup.
func RunRestore(args []string, stdout io.Writer) error {
	jsonOut := false
	dryRun := false
	var backupID string

	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOut = true
		case "--dry-run":
			dryRun = true
		case "-h", "--help":
			fmt.Fprintln(stdout, "Usage: squadai restore <backup-id> [--dry-run] [--json]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Bring a project back to the moment of a backup. Files that existed then get their")
			fmt.Fprintln(stdout, "content back; files that did not exist are removed. That includes the setup and what")
			fmt.Fprintln(stdout, "SquadAI changed in the project after the backup. Files that no backup from then on")
			fmt.Fprintln(stdout, "has stay as they are, and so does what others changed in ~/.codex/config.toml.")
			fmt.Fprintln(stdout, "The backup ID is printed after every apply and can be listed with")
			fmt.Fprintln(stdout, "'squadai backup list'. The current files are backed up first, and the output")
			fmt.Fprintln(stdout, "says how to undo the restore.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Flags:")
			fmt.Fprintln(stdout, "  --dry-run  Show which files would be restored or removed without changing anything.")
			fmt.Fprintln(stdout, "  --json     Output the restore result as JSON.")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Examples:")
			fmt.Fprintln(stdout, "  squadai restore 2024-01-15T10-30-00Z-abc123")
			fmt.Fprintln(stdout, "  squadai restore <id> --dry-run")
			return nil
		default:
			if backupID == "" {
				backupID = arg
			} else {
				return fmt.Errorf("unexpected argument %q", arg)
			}
		}
	}

	if backupID == "" {
		return exitcode.ErrMissingArg("backup-id", "squadai restore <backup-id>")
	}

	projectDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve home directory: %w", err)
	}

	store := backupStore(homeDir)

	manifest, err := store.Get(backupID)
	if err != nil {
		return exitcode.ErrBackupNotFound(backupID)
	}
	if project := manifest.ProjectDir(); project != "" && !fileutil.SameFile(project, projectDir) {
		out := stdout
		if jsonOut {
			out = os.Stderr
		}
		fmt.Fprintf(out, "This backup is of another project: %s\n", domain.OneLine(project))
	}

	all, err := store.List()
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}
	setup := config.ProjectConfigPath(manifest.ProjectDir())
	hasSetup := slices.ContainsFunc(manifest.AffectedFiles, func(f backup.FileSnapshot) bool { return f.Path == setup })
	later := backup.Since(*manifest, backup.Of(all, manifest.ProjectDir()))
	*manifest = store.AsOf(*manifest, later)
	notesFor := func(m backup.Manifest) (notes string) {
		for _, note := range RestoreNotes(store, m) {
			notes += "Note: " + note + "\n"
		}
		return notes
	}
	since := ""
	if len(later) > 0 {
		since = fmt.Sprintf("What SquadAI changed in this project since then goes back too (later backups: %d).\n", len(later))
	}

	if dryRun {
		if jsonOut {
			data, err := json.MarshalIndent(manifest, "", "  ")
			if err != nil {
				return fmt.Errorf("marshal restore manifest: %w", err)
			}
			fmt.Fprintln(stdout, string(data))
			fmt.Fprint(os.Stderr, notesFor(*manifest))
			return nil
		}
		fmt.Fprintf(stdout, "Dry run: would restore %d file(s) from backup %s\n%s", len(manifest.AffectedFiles), backupID, since)
		for _, f := range manifest.AffectedFiles {
			if f.Plan != nil && f.Plan.Problem != nil {
				fmt.Fprintf(stdout, "  keep    %s: %s\n", f.Path, domain.OneLine(f.Plan.Problem.Error()))
			} else if f.Part {
				fmt.Fprintf(stdout, "  change  %s, only what is of this project\n", f.Path)
			} else if f.Link != "" {
				fmt.Fprintf(stdout, "  restore %s, a link to %s in the backup\n", f.Path, f.Link)
			} else if f.ExistedBefore {
				fmt.Fprintf(stdout, "  restore %s\n", f.Path)
			} else {
				fmt.Fprintf(stdout, "  remove  %s\n", f.Path)
			}
			if f.Whole != "" {
				fmt.Fprintf(stdout, "    all of it, because %s\n", domain.OneLine(f.Whole))
			}
		}
		fmt.Fprint(stdout, notesFor(*manifest))
		return nil
	}

	undo, err := store.SnapshotCurrent(*manifest, "restore")
	if err != nil {
		return fmt.Errorf("nothing was restored, because the current files cannot be backed up first: %w", err)
	}
	status := "restored"
	failed := store.Restore(*manifest)
	_ = store.NoteLeft(undo.ID)
	if failed != nil {
		status = "failed"
		failed = fmt.Errorf("restore: %w (to undo what is done already, run: squadai restore %s)", failed, undo.ID)
	}

	if project := manifest.ProjectDir(); project != "" {
		removeEmptyManagedDirs(project, gone(undo))
	}

	if jsonOut {
		result := map[string]interface{}{
			"backup_id": backupID,
			"undo_id":   undo.ID,
			"status":    status,
		}
		if failed == nil {
			result["restored"] = len(manifest.AffectedFiles)
		}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal restore result: %w", err)
		}
		fmt.Fprintln(stdout, string(data))
	}
	done := *manifest
	if failed != nil {
		done.AffectedFiles = slices.DeleteFunc(slices.Clone(done.AffectedFiles), func(f backup.FileSnapshot) bool {
			return strings.Contains(failed.Error(), "restore "+f.Path+": ")
		})
	}
	notes := sharedNotes(store, done, *undo) + notesFor(done)
	if _, err := os.Stat(setup); err == nil && manifest.ProjectDir() != "" && !hasSetup {
		notes += fmt.Sprintf("Note: this backup does not have the setup of that time. Look at %s before the next apply.\n", setup)
	}
	if jsonOut {
		fmt.Fprint(os.Stderr, notes)
		return failed
	}
	if failed != nil {
		fmt.Fprint(stdout, notes)
		return failed
	}

	fmt.Fprintf(stdout, "Restored %d file(s) from backup %s.\n%s", len(manifest.AffectedFiles), backupID, since)
	for _, f := range manifest.AffectedFiles {
		if f.Part {
			fmt.Fprintf(stdout, "  changed  %s, only what is of this project\n", f.Path)
		} else if target, err := os.Readlink(f.Path); err == nil {
			fmt.Fprintf(stdout, "  restored %s, a link to %s\n", f.Path, target)
		} else if f.ExistedBefore {
			fmt.Fprintf(stdout, "  restored %s\n", f.Path)
		} else {
			fmt.Fprintf(stdout, "  removed  %s\n", f.Path)
		}
	}
	fmt.Fprint(stdout, notes)
	fmt.Fprintf(stdout, "To undo: squadai restore %s\n", undo.ID)
	return nil
}
