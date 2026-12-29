# Architecture

This document describes the internal architecture of SquadAI.

## Layers

The system is organized into six layers, each with a clear responsibility:

```
1. Domain contracts     (types, interfaces, errors — no side effects)
2. Config merge/validate (three-layer precedence resolution)
3. Planner              (compute intended actions from merged config)
4. Pipeline executor    (apply actions with backup/rollback safety)
5. Verifier             (post-apply compliance assertions)
6. Interfaces           (CLI commands, TUI)
```

## Data Flow

```
User Config (~/.squadai/config.json)
Project Config (.squadai/project.json)
Policy Config (.squadai/policy.json)
              |
        config.Merge()
  (policy locked > project > user)
              |
        planner.Plan()
  (iterates enabled adapters x components + copilot + methodology team)
              |
        backup.SnapshotFiles()
  (copies all target files before mutation)
              |
        pipeline.Execute()
  (runs each PlannedAction, records StepResults)
  (on failure: rollback from backup)
              |
        verify.Verify()
  (checks files exist, markers present, content current)
```

## Package Map

### `internal/domain`

Core types and interfaces with no filesystem dependencies. Defines:

- **AgentID**: `opencode`, `claude-code`, `vscode-copilot`, `cursor`, `windsurf`, `pi`, `codex`
- **AdapterLane** — `team` (required) or `personal` (optional)
- **Methodology** — `tdd`, `sdd`, `conventional`
- **DelegationStrategy**: `native` (OpenCode, Claude Code, Grok Build (Cursor), Pi), `solo` (VS Code, Devin Desktop (Windsurf), Codex); `prompt` is defined but no shipped adapter uses it
- **ComponentID** — `memory`, `rules`, `settings`, `mcp`, `agents`, `skills`, `commands`, `plugins`, `workflows`
- **OperationalMode** — `team`, `personal` (`hybrid` is a deprecated alias, resolved at load time)
- **PlannedAction** — a single step the planner produces
- **StepResult** — outcome of executing one action
- **ApplyReport** — full result of a plan execution
- **VerifyResult / VerifyReport** — compliance check results

Key interfaces:

- **Adapter** — agent detection, path resolution, component support
- **ComponentInstaller** — plan/apply/verify for a single component
- **ConfigLoader** — load and merge the three config layers
- **Planner** — compute action plan from merged config
- **Executor** — run plan with backup/rollback
- **Verifier** — post-apply state checks

### `internal/config`

Three-layer configuration loading and merging.

- `loader.go` — reads JSON files from well-known paths
- `merger.go` — applies precedence: policy locked > project > user
- `validator.go` — schema validation for each config type

### `internal/adapters`

Each adapter is isolated in its own package and implements `domain.Adapter`. No path logic exists outside adapter packages.

- `opencode/` — team baseline adapter (always included), native delegation
- `claude/`: personal-lane adapter, native delegation
- `vscode/` — personal-lane adapter (VS Code Copilot), solo delegation
- `cursor/` — personal-lane adapter, native delegation
- `windsurf/` — personal-lane adapter, solo delegation
- `pi/`: personal-lane adapter, native delegation
- `codex/`: personal-lane adapter, solo delegation

### `internal/components`

Component installers implement `domain.ComponentInstaller`.

- `memory/` — installs memory protocol files for supported adapters
- `copilot/` — manages `.github/copilot-instructions.md` with marker blocks
- `rules/` — writes agent-specific rule/instruction files with team standards
- `settings/` — manages agent-specific settings and preferences
- `mcp/` — installs MCP server configurations for agents that support them
- `agents/` — installs sub-agent definitions from methodology team composition
- `skills/` — installs methodology-specific skill files
- `commands/` — installs custom slash commands for agents that support them
- `plugins/` — installs optional plugin configurations
- `workflows/` — installs workflow definitions

### `internal/fileutil`

Atomic file operations:

- `WriteAtomic` — writes via temp file + rename for crash safety, skips if content unchanged (idempotent)
- `ReadFileOrEmpty` — returns empty string if file doesn't exist

### `internal/marker`

HTML comment-based marker block system for managing content in shared files:

- `InjectSection(document, sectionID, content)` — inserts or replaces a managed section
- `ExtractSection(document, sectionID)` — reads content between markers
- `HasSection(document, sectionID)`: checks that the section is there exactly once

Marker format:
```
<!-- squadai:SECTION_ID -->
managed content here
<!-- /squadai:SECTION_ID -->
```

Content outside markers is never modified. A marker counts only when it is alone on its line and the next marker is its other half. Any other marker is text of the user.

### `internal/planner`

Computes a list of `PlannedAction` values from merged config and detected adapters. Returns `ActionSkip` for items already in desired state (idempotency).

### `internal/pipeline`

Executes planned actions in order. Actions whose target a symbolic link forbids to change are skipped here, so no installer has to look for links. Before mutating any files, it creates a backup snapshot via the backup store. On failure, it rolls back all completed steps and marks remaining steps as `rolled_back`.

### `internal/backup`

Manages backup manifests and file snapshots on disk.

Storage layout:
```
~/.squadai/backups/<id>/manifest.json
~/.squadai/backups/<id>/files/0
~/.squadai/backups/<id>/files/1
```

The folders have mode 0700 and the files 0600, because settings files may hold tokens.

Manifest fields: `id`, `timestamp`, `command`, `project`, `affected_files`, `status`.

Each `FileSnapshot` records: `path`, `existed_before`, `checksum_before`, `backup_file`, `mode`. For the files that all projects share, `~/.codex/config.toml` and the records about it, `left` says what the run left there. With it, `restore` can tell whether something else changed the file.

A restore uses more than one backup. `AsOf` adds the files that later backups of the same project have, each from the oldest one, and decides what happens to the shared files.

### `internal/verify`

Aggregates verification checks from all component installers, plus policy compliance. Returns a `VerifyReport` with individual check results grouped by component.

### `internal/cli`

Command implementations. Each command function accepts `args` and `stdout`, loads config, and delegates to the appropriate subsystem.

### `internal/tui`

Bubbletea terminal UI. Every screen returns a `page` (title, body, keys), and the frame in `frame.go` draws it, scrolls it and keeps the title and the keys in view. `tree.go` draws the tree of tools that the home, review, apply and remove screens share. The review runs inside the same program: `apply` asks for it through `cli.ReviewPromptHook` and waits for the answer.

Delegates to the same command handlers used by CLI.

## Key Design Principles

1. **Adapters own all paths** — no hardcoded agent paths outside adapter packages
2. **Marker blocks for managed content** — user content outside markers is never touched
3. **Atomic writes everywhere** — temp file + rename via `fileutil.WriteAtomic`
4. **Idempotency by default** — planner returns `ActionSkip` when state matches; writer skips when bytes match
5. **Fail loudly** — errors and warnings are always surfaced, never silently ignored

---

## Shipped subsystems

### Squad Refinement (`/squadai-init`)
A Claude Code slash command that reads the repository and refines installed agent/skill/command
templates per-codebase. State is tracked in `.squadai/.squad-refined` (JSON) by the
`internal/squadrefine/` package, which handles drift detection and nudge throttling.

### Project Memory (`internal/memory/`)
An indexed `docs/memory/` tree with `_inbox/`, `decisions/`, `learnings/`, and `incidents/`
buckets. CLI: `squadai memory add|search|promote|reindex|status`. Per-adapter protocol injection (`<!-- squadai:memory-protocol -->` marker blocks).
