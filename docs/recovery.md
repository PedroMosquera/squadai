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

This snapshots all files managed by the planner, including those already in desired state. Useful before manual edits or as a safety checkpoint.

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

`squadai backup prune --keep=N` deletes the older backups of the project you are in. Those of other projects stay.

### Backup Statuses

| Status | Meaning |
|--------|---------|
| `complete` | Backup created successfully, files are intact |
| `rolled_back` | Backup was used for automatic rollback during a failed apply |
| `restored` | Backup was used for a manual restore |

## Restoring from Backup

Restore files to their state at the time of a backup:

```sh
squadai restore <backup-id>
```

**Preview first with dry run:**

```sh
$ squadai restore a1b2c3d4 --dry-run
Dry run: would restore 2 file(s) from backup a1b2c3d4
  restore ~/.opencode/memory/protocol.md
  restore .github/copilot-instructions.md
```

**Execute the restore:**

```sh
$ squadai restore a1b2c3d4
Restored 2 file(s) from backup a1b2c3d4.
  restored ~/.opencode/memory/protocol.md
  restored .github/copilot-instructions.md
To undo: squadai restore e5f6a7b8
```

### Restore Behavior

- Files that **existed before** the backup are restored to their original content
- Files that **did not exist** before (created during the operation) are removed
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

The restore always writes the backed-up content, regardless of what's currently in the file. If you've made manual edits since the backup, those edits will be overwritten. The backup that the restore makes first has them: run the `squadai restore` command from the last line of its output.
