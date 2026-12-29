# SquadAI — 5-Minute User Guide

SquadAI is a local-first control plane for AI coding agents. It manages system prompts, sub-agent teams, MCP servers, skills, permissions, memory metadata, context profiles, model routing, usage budgets, and settings for OpenCode, Claude Code, Grok Build (Cursor), VS Code Copilot, Devin Desktop (Windsurf), Pi, and Codex from a single source of truth in `.squadai/`.

---

## Install

```sh
curl -sSL https://raw.githubusercontent.com/PedroMosquera/squadai/main/scripts/install.sh | sh
```

After installation, verify it works:

```sh
squadai version
```

---

## Terminal UI

Run `squadai` with no arguments. In a new project it asks which tools you use, how you like to work and which extras you want. In any other project it opens a home screen that shows whether your tools match your setup, with seven actions: Apply, Check, Change setup, Skills, History, Commands and Remove SquadAI. The [terminal UI guide](commands.md#terminal-ui) describes them.

### Ways of working

| Methodology | Team size | Best for |
|-------------|-----------|----------|
| TDD | 6 roles | Projects that enforce red-green-refactor discipline |
| SDD | 8 roles | Complex systems that need formal spec before code |
| Conventional | 4 roles | Lightweight structure without a formal pipeline |

### Daily status

Use `squadai status --daily` for a compact daily-driver view: active repo, preset, context profile, memory backend, usage budgets, MCP servers, drift/refinement state, backup state, and health summary.

---

## Quick Cheat Sheet

| Task | Command |
|------|---------|
| First-time setup (with wizard) | `squadai` |
| First-time setup (CLI) | `squadai init --methodology=tdd && squadai apply` |
| Solo power preset | `squadai init --preset=solo-power && squadai apply` |
| Re-apply after editing config | `squadai apply` |
| Health check | `squadai status` |
| Daily control-plane summary | `squadai status --daily` |
| Full compliance check | `squadai verify` |
| Preview changes before applying | `squadai plan` or `squadai diff` |
| Dry-run (no writes) | `squadai apply --dry-run` |
| Update SquadAI itself | `squadai update` |
| Clean uninstall (remove managed files) | `squadai remove --force` |

---

## Recovery

### Diagnose issues

```sh
squadai doctor
```

Runs a set of checks across config, adapters, and managed files. Use `--fix` to auto-repair common problems, `--json` for machine-readable output.

### Rollback via backup restore

Every `apply` creates a backup before touching any file. If something goes wrong, restore the previous state:

```sh
# List available backups
squadai backup list

# Preview what a restore would do
squadai restore <backup-id> --dry-run

# Execute the restore
squadai restore <backup-id>
```

Backups are stored at `~/.squadai/backups/`. To keep only the newest ones of the project you are in:

```sh
squadai backup prune --keep=5
```

### Clean uninstall

To remove all files managed by SquadAI from a project (preserving any content you wrote outside SquadAI marker blocks):

```sh
squadai remove --force
```

This deletes managed-only files and strips `<!-- squadai:... -->` marker blocks from shared files. Your own content outside the markers is never touched. The `.squadai/` config directory itself is not removed.

---

## What's next

Full command reference: [`docs/commands.md`](commands.md)  
Backup and rollback details: [`docs/recovery.md`](recovery.md)  
Troubleshooting guide: [`docs/troubleshooting.md`](troubleshooting.md)  
Architecture internals: [`docs/architecture.md`](architecture.md)

Project Memory and Squad Refinement are active features. Memory commands manage the indexed `docs/memory/` exchange format, while new project configs also include native local memory metadata for the daily-driver roadmap.
