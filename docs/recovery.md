# Recovery

This document covers backup, rollback, and restore procedures in SquadAI.

## How Safety Works

Every `apply` operation follows this sequence:

1. **Plan** — compute which files will be created or modified
2. **Snapshot** — copy all target files to a backup before any mutation
3. **Execute** — apply changes one step at a time
4. **On failure** — automatically roll back all completed steps from the backup

This ensures that a failed apply never leaves the system in a partial state.

## Automatic Rollback

When any step in `apply` fails, the pipeline automatically:

1. Stops executing remaining steps
2. Restores all files from the pre-apply backup
3. Marks remaining steps as `rolled_back` in the report
4. Reports the failure with the backup ID

```sh
$ squadai apply
Backup: a1b2c3d4-e5f6-...

  [ok]   Install memory protocol for opencode
  [FAIL] Write copilot instructions
         error: permission denied: .github/copilot-instructions.md
  [SKIP] Update settings for opencode

Apply failed. All changes rolled back (backup: a1b2c3d4-e5f6-...).
Use 'squadai restore a1b2c3d4-e5f6-...' to manually restore if needed.
```

The `[ok]` step was undone by the automatic rollback. The filesystem is back to its pre-apply state.

## Manual Backup

Create a snapshot at any time:

```sh
squadai backup create
```

This snapshots all files managed by the planner, including those already in desired state, the setup in `.squadai/project.json` and the record of what SquadAI wrote. Use it as a safety checkpoint, for example before you try another way of working: `squadai restore` with its ID brings the project back to that moment.

```sh
$ squadai backup create
Backup created: e7f8a9b0-c1d2-...
  Files: 2
  Time:  2026-04-12 15:30:00 UTC
```

## Listing Backups

```sh
squadai backup list
```

Shows the backups of all projects sorted by time (newest first), with the project of each:

```sh
$ squadai backup list
Backups (3, 2 of this project):

  ID                                    COMMAND     FILES  STATUS       PROJECT
  20261228T101500Z-1a2b3c4d             manual      2      complete     this project
  20261227T090000Z-5e6f7a8b             apply       2      rolled_back  /home/me/other
  20261226T080000Z-9c0d1e2f             apply       2      complete     this project
```

`squadai backup prune --keep=N` deletes the older backups of the project you are in. Run it in the project folder itself. Those of other projects stay. Delete the backups of a project that you moved or deleted with `squadai backup delete <id>`.

### Backup Statuses

| Status | Meaning |
|--------|---------|
| `complete` | Backup created successfully, files are intact |
| `rolled_back` | Backup was used for automatic rollback during a failed apply |
| `restored` | Backup was used for a manual restore |

## Restoring from Backup

Bring the project back to the moment of a backup:

```sh
squadai restore <backup-id>
```

**Preview first with dry run:**

```sh
$ squadai restore a1b2c3d4 --dry-run
Dry run: would restore 2 file(s) from backup a1b2c3d4
What SquadAI changed in this project since then goes back too (later backups: 1).
  restore ~/.opencode/memory/protocol.md
  restore .github/copilot-instructions.md
```

**Execute the restore:**

```sh
$ squadai restore a1b2c3d4
Restored 2 file(s) from backup a1b2c3d4.
What SquadAI changed in this project since then goes back too (later backups: 1).
  restored ~/.opencode/memory/protocol.md
  restored .github/copilot-instructions.md
To undo: squadai restore e5f6a7b8
```

### Restore Behavior

What goes back:

- The files in the backup, and the files that only later backups of the same project have. Each file gets the content from the oldest of these backups, so it is as it was at the moment you restore. That takes back what later runs of `apply`, `init` and `remove` did, together with the setup in `.squadai/project.json` and the record of what SquadAI wrote. `apply` goes on from there
- Files that **did not exist** then are removed, and so are the folders that this leaves empty
- Your own changes since then in these files. The backup that the restore makes first has them

What stays:

- Files that no backup of the project from that moment on has, so your code and your own roles, skills and notes
- `docs/memory` and the Git hooks
- The files of other projects. When the backup is of another project than the one you are in, the first line of the output says which one it changes

Codex has one `~/.codex/config.toml` for all projects, and you and Codex change it too:

- When nothing else changed the file since the backup, it goes back byte for byte, and is removed if it did not exist. A server of SquadAI's that would stop Codex now, because a project has one of that name in its own `.codex/config.toml` since, stays out
- Otherwise only the servers of this project go back to those of that time. Everything else stays as it is now: your settings and servers, the folders you trust and the servers of other projects. The output says so, and names the copy of the whole file from that time
- The output names the servers of this project that stay out, because Codex would not start with them, because you have one of that name now, or because another project set it up differently. It also names the settings that you added to a server that goes
- The file goes back as a whole when it is gone or cannot be read now, or when SquadAI's servers were in it without a record of whose they are. That is so for backups of versions before v0.11.1. A backup that v0.11.1 or v0.11.2 made with `backup create` has no record either. SquadAI then uses the one in the next backup of the project, if it fits the servers in the file. When the whole file takes something away, the output says why, and names the copy of the file as it was before the restore
- When Codex would not start with the file as it is after the restore, the output says that too

More details:

- When a later backup cannot be read, the output names it: SquadAI does not know what that run changed, and it stays
- Of a later backup, only the files inside the project and those for Codex's configuration count
- When you deleted a later backup, or a backup is of an older version that does not name its project, SquadAI does not know what that run changed. Such a file stays as it is now. Backups of older versions often do not have `.squadai/project.json` either. The output says so, because the next `apply` goes by that file. A backup that names no project restores only its own files
- A **link** comes back as a link, and the file behind it gets its original content. When the link would lead to another place now, for example because its folder is gone, the original content comes back as a file instead
- The files as they are now go into a backup of their own first. The last line of the output has its ID, so you can undo the restore
- A file that cannot be changed is named and left as it is, the others are restored, and the command exits non-zero
- When the current files cannot be backed up, nothing is restored
- The backup manifest is updated to status `restored`

## Backup Storage

Backups are stored at:

```
~/.squadai/backups/<id>/manifest.json
~/.squadai/backups/<id>/files/0
~/.squadai/backups/<id>/files/1
...
```

The backup directory is configurable via the `paths.backup_dir` field in user config.

Each manifest contains:
- Backup ID (UUID)
- Timestamp (UTC)
- Command that triggered the backup
- List of affected files with checksums
- For Codex's configuration, a checksum of what the run left there
- Current status

File contents are stored as numbered copies in the `files/` subdirectory. SHA-256 checksums are recorded for integrity verification.

## Critical Failure: Rollback Failed

In rare cases, the rollback itself may fail (e.g., disk full, permission changes during apply). This is reported as a critical error:

```
CRITICAL: rollback failed — manual recovery may be needed.
  Backup ID: a1b2c3d4-e5f6-...
  Try: squadai restore a1b2c3d4-e5f6-...
```

In this situation:

1. Note the backup ID from the error message
2. Fix the underlying issue (permissions, disk space)
3. Run `squadai restore <backup-id>` to manually restore
4. Run `squadai verify` to confirm the system is in a good state

## Troubleshooting

**"No managed files found to back up"**

The planner found no files to manage. This usually means no adapters are enabled or no components are configured. Check your config with `squadai plan`.

**"backup not found"**

The backup ID doesn't match any stored backup. List available backups with `squadai backup list`.

**Backup directory missing or unreadable**

Check that `~/.squadai/backups/` exists and is writable. The directory is created automatically on the first backup, but may need manual creation if the parent directory doesn't exist.

**Files changed between backup and restore**

The restore writes the backed-up content, regardless of what is in the file now. Edits that you made since then in a file that SquadAI writes are overwritten. `squadai restore <backup-id> --dry-run` names every such file. The backup that the restore makes first has your edits: run the `squadai restore` command from the last line of its output.
