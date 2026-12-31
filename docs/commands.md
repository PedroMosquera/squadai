# Commands

Complete reference for all SquadAI commands.

## Global Flags

These flags are accepted by all mutating commands:

| Flag | Description |
|------|-------------|
| `--dry-run` | Preview changes without applying |
| `--json` | Machine-readable JSON output |
| `-h`, `--help` | Show help for any command |

---

## `squadai init`

Initialize a project for SquadAI.

```sh
squadai init [--methodology=<tdd|sdd|conventional>] [--mcp=<csv>] [--plugins=<csv>] [--model-tier=<balanced|performance|starter|manual>] [--agents=<csv>] [--preset=<solo-minimal|solo-power|team-standard|enterprise-locked|full-squad|lean|custom>] [--with-policy] [--force]
```

Creates:
- `.squadai/project.json` — project config with defaults
- `.squadai/templates/team-standards.md` — language-specific team standards
- `.squadai/skills/` — starter skill files (code-review, testing, pr-description, find-skills)
- `~/.squadai/config.json` — user config (if it doesn't already exist)

With `--with-policy`:
- `.squadai/policy.json` — team policy template with locked fields

With `--methodology=<tdd|sdd|conventional>`:
- Sets the development methodology in `project.json`
- Generates team composition (TDD: 6 roles, SDD: 8 roles, Conventional: 4 roles)
- Enables the `agents` and `commands` components

With `--preset=<name>`:
- `solo-minimal` — Conventional workflow, starter models, low-overhead local defaults
- `solo-power` — TDD workflow, balanced models, native memory/context/usage defaults
- `team-standard` — TDD workflow, balanced models, shared governance baseline
- `enterprise-locked` — SDD workflow, performance models, strict-profile baseline
- `full-squad` — compatibility preset for SDD + balanced models
- `lean` — compatibility preset for Conventional + starter models
- `custom` — keep explicit flags or wizard defaults

New configs include these local control-plane blocks:
- `memory` — native backend metadata with `docs/memory` export compatibility
- `context` — built-in profiles: `default`, `debug`, `feature`, `review`, `docs`, `incident`, `cheap`
- `usage` — approximate session/daily token budgets and enforcement mode
- `models` — cheap, balanced, and premium routing labels plus role overrides

With `--mcp=<csv>`:
- Comma-separated list of MCP server IDs to enable (e.g., `context7`)
- Omit for `squadai` and `context7`, which need no token. `github`, `sentry`, `sequential-thinking` and `memory` are there when you name them, and `none` stands for no server
- An existing setup keeps its servers with `--merge`. With `--force` it gets the default or what you name

With `--plugins=<csv>`:
- Comma-separated list of plugin IDs to enable (e.g., `code-review`)
- Omit to skip plugin installation

With `--merge`:
- Keeps the settings in `project.json` and adds what is missing: tools found on this machine, parts, skills and servers, also those that you deleted. It names what it adds. For a tool, part, server or plugin that should stay out, set `"enabled": false` instead of deleting it
- Name, language and commands under `meta` stay as they are. Where the project looks different now, it prints both values, and you change the file if you want the new one. Commands that are missing are filled in when the language is still the same
- `--methodology` with another way of working replaces the team and its commands
- Writes `project.json` only when something changes. A key that this version of SquadAI does not know goes then, and the output names it
- Backs up what it changes first, and says how to undo it. With `--json` the backup is `backup_id`

With `--force`:
- Overwrites existing template and skill files
- Overwrites `project.json` if it already exists
- Backs up what it replaces first, and says how to undo it. With `--json` the backup is `backup_id`. In a project that has backups, `init` does this without `--force` too, so that a restore of an older one knows what came later

Existing files are never overwritten without `--force`. The command reports `exists` for files that are already present.

**Example:**

```sh
$ squadai init --methodology=tdd --with-policy
  created .squadai/project.json
  created .squadai/policy.json
  created .squadai/templates/team-standards.md
  created .squadai/skills/code-review.md
  created .squadai/skills/testing.md
  created .squadai/skills/pr-description.md
  created .squadai/skills/find-skills.md
  created /Users/you/.squadai/config.json

Detected:
  Language: Go
  Project:  my-project
  Agents:   opencode, claude-code, cursor
  Methodology: tdd
  Team roles:  6
  MCP servers: context7

Run 'squadai apply' to configure your environment.
```

---

## `squadai plan`

Compute and display the action plan without making changes.

```sh
squadai plan [--dry-run] [--json]
```

The plan shows what `apply` would do. Each action is one of:
- **create** — file will be created
- **update** — file will be modified
- **skip** — file is already in desired state

If a team policy is active, any overridden user/project values are reported under "Policy overrides".

**Example:**

```sh
$ squadai plan
Mode: team
  create   Install memory protocol for opencode         ~/.opencode/memory/protocol.md
  create   Write copilot instructions                   .github/copilot-instructions.md

Use 'squadai apply' to execute.
```

**JSON output:**

```sh
squadai plan --json
```

Returns an array of `PlannedAction` objects.

---

## `squadai diff`

Preview what `apply` would change, rendered as unified diffs.

```sh
squadai diff [--json] [--exit-code]
```

Computes the same action plan as `plan`, but instead of listing actions, shows the exact content changes for each file. Useful for reviewing what will be written before committing to `apply`.

- **create** actions show the full file content as additions
- **update** actions show a unified diff between current and desired content
- **skip** actions are omitted (no changes)

**Example:**

```sh
$ squadai diff
--- AGENTS.md (current)
+++ AGENTS.md (desired)
@@ -1,3 +1,12 @@
+<!-- squadai:memory-protocol -->
+# Memory Protocol
+...
+<!-- /squadai:memory-protocol -->

--- .github/copilot-instructions.md (new file)
+++ .github/copilot-instructions.md (desired)
@@ -0,0 +1,8 @@
+<!-- squadai:copilot -->
+# Project: my-project
+...
+<!-- /squadai:copilot -->
```

**JSON output:**

```sh
squadai diff --json
```

Returns an array of objects with `path`, `action`, and `diff` fields.

**CI drift check:**

```sh
squadai diff --exit-code
```

Exits 4 when `apply` would change any file and 0 when nothing would change. The diff is still printed, so the CI log shows what drifted. Combines with `--json`. Only agents detected on the machine running the check are compared, and a CI runner usually has none installed besides the always-on OpenCode baseline. For a CI gate use `squadai verify --ci`, which compares every agent the project config enables.

---

## `squadai apply`

Execute the action plan with backup safety.

```sh
squadai apply [--dry-run] [--json]
```

Steps:
1. Loads and merges config (user + project + policy)
2. Detects installed adapters
3. Computes action plan
4. Creates a backup of all target files
5. Executes each action in order
6. On failure: rolls back all changes from backup

**Example:**

```sh
$ squadai apply
Backup: a1b2c3d4-e5f6-...

  [ok] Install memory protocol for opencode
  [ok] Write copilot instructions

Apply complete. Use 'squadai verify' to check.
```

**Dry run:**

```sh
$ squadai apply --dry-run
Dry run: 2 action(s) would be executed.
  create   Install memory protocol for opencode
  create   Write copilot instructions
```

On failure, the output includes the backup ID and instructions for manual restore.

When SquadAI's rules in `opencode.json` would weaken a stricter rule in another OpenCode file, `apply` asks in its review. Without a yes it leaves them out, writes the rest and exits 6 (`E-601`), with `"success": false` in `--json`. See [Troubleshooting](troubleshooting.md).

Ctrl-C (or `SIGTERM`) stops `apply` after the step it is in and puts every file back, as after a failed step, and removes the folders it made. It then exits 2 (`E-304`). A second Ctrl-C ends the program at once and can leave files half updated.

> **`apply` is idempotent** — re-running it is safe and skips up-to-date files automatically.

**Your own roles, skills, commands and workflows.** `apply` never replaces one of these files when it holds something SquadAI did not write: a `.claude/agents/verifier.md` that was there first, or a role of SquadAI's that you changed. It says so in one line per file and goes on with the rest.

- To get SquadAI's version, delete the file and apply again. `squadai apply --overwrite-unmanaged` takes SquadAI's version of all of them at once. It names each file of yours that it replaced and the backup that has them, and with `--dry-run` the files that it would replace
- `verify` passes on such a file, and `remove` leaves it. `verify --ci` passes on one that you wrote, and fails on one of SquadAI's that somebody changed until you undo the change or run [`squadai keep`](#squadai-keep) on it
- What `/squadai-init` wrote into a role is not a change of yours. SquadAI updates the role around it
- Releases up to v0.10.0 did not record what they wrote. A file from v0.9.0 or v0.10.0 is updated when it is exactly what that release wrote, otherwise it stays and is named. One from v0.8.1 or older that differs from what this release writes also stays and is named, and `verify --ci` fails on it until you delete it or run `squadai apply --overwrite-unmanaged`. The language, the commands and other values in `meta`, and the memory scope may have changed since. SquadAI takes an old value from the roles only when every role of every tool shows the same one. `apply` then names the value in one line, and the backup has the old files. When the roles differ, those that do not fit the setup stay and are named. After a change of the model tier or of the `context7` server, that is the orchestrator of each tool
- SquadAI writes none of these files through a link that leads out of the project

**Items that are left out.** A setup can come from a repository you cloned, so SquadAI does not write outside the folder of an item, and does not copy a file from outside the project. It leaves such an item out, says why, and goes on with the rest. What it wrote for the item before stays. `verify` and `verify --ci` fail until the setup is fixed. Items that are switched off are not checked.

- The name of a skill, command, role or plugin with `skill_files` may hold a folder, such as `org/tool`. It must not hold `..` as a folder, a drive letter, a backslash or a control character, or start with a slash
- `content_file`, `prompt_file`, `team_standards_file` and a `file:` path in `instructions_template` are relative to `.squadai/`. Each must lead to a regular file inside the project, also through links, and not into `.git`. `../docs/style.md` works, `../../notes.md` does not. A file that is missing is reported the same way
- `.squadai/models.json` must be a regular file inside the project too

**Leftovers.** `apply` also removes what it wrote earlier and the setup no longer asks for: the files of a tool you switched off, the roles of another way of working, a skill or role you dropped, the last MCP server, and the section of a part you switched off in `AGENTS.md`. `apply --dry-run`, `diff` and the review list each of them first.

- A file you changed after SquadAI wrote it stays, and the output names it. So do project instructions from `/squadai-init` in `AGENTS.md`, a role that holds them, and a JSON file with comments, which SquadAI cannot take its entries out of
- Releases up to v0.10.0 did not record what they wrote. A file from them goes only when it is exactly what that release or this one writes, otherwise it stays and is named
- A file that was there before SquadAI stays for good, even when it is exactly what SquadAI writes. `apply` may update it later, but neither `apply` nor `remove` deletes it
- Files that SquadAI has no record of stay. The record is `.squadai/managed.json`, so commit it with the project and do not delete it. After a merge conflict in it, run `apply`: it keeps what both sides have on record. Do not take one side alone, or SquadAI loses track of what the other one added. `verify` and `remove` name each server that is as the setup wants it but not on record. They leave it, because it may be yours. If it is not, take it out of the file and run `apply`, which writes it again and records it
- Only `project.json` and `policy.json` decide. A tool or part they do not mention stays, even when your personal settings switch it off, because a teammate may use it. To clear the files of a tool nobody uses, set it to `"enabled": false` in `project.json`. SquadAI knows about a teammate's own tool from the first `apply` they run with this version
- Nothing outside the project goes because of a symbolic link in it
- Permission rules stay when you switch the `permissions` part off. To go without them, delete them from the file too

**Files you share with SquadAI.** Your text and settings stay in files such as `AGENTS.md`, `.mcp.json` and `.vscode/settings.json`.

- SquadAI does not change a JSON file with a comment, a trailing comma, a key that is there twice, or a mistake in it. `apply` names the file, the line, the reason and what is missing from the file, and does everything else
- An MCP server of yours with the name of one in `project.json` stays, and SquadAI leaves its own out. A server counts as yours unless `.squadai/managed.json` lists it, or when you made one of SquadAI's start something else. To replace it, choose so in the review or run `apply --overwrite-unmanaged`. Without a record of the file, a server that differs from the setup only in the version of its package is SquadAI's and is updated
- What you add or change in a server that SquadAI wrote, such as a key in `env` or `headers`, stays when SquadAI updates the server. What SquadAI wrote itself goes when the setup drops it. `.squadai/managed.json` has digests of those values for this, never the values. A record of 0.11 or older has none: run `apply` once before you change or take out a variable or header in the setup, or change the file too. Otherwise the earlier value stays, `apply` names it, and `verify --ci` fails until the two are the same or you run `apply --overwrite-unmanaged`. In Codex's `config.toml`, which all projects share, only that first `apply` names it: take the value out by hand, and the next `apply` writes the one from the setup. A server that starts something else than the setup says is replaced in that first `apply`, which says so: the backup has the earlier one. In Codex's file such a server stays, unless only the version of its package differs. Before that first `apply`, SquadAI cannot tell either what you added to a server that goes with its whole file, and names all its variables and headers. Such a record has only the names of servers and settings, too. SquadAI takes out what `project.json` or `policy.json` still has or what is one of its own servers. Anything else stays and is named: delete it by hand if you do not want it. A plugin of Claude Code that the setup dropped is different, because its record never proves who switched it on: the next `apply` takes it out and names it, but it stays and is named when you switch the tool off or run `remove`
- In `opencode.json` the last rule that matches counts. A rule of `project.json` that lost all its effect to a weaker one behind it, for example `git push --force*` to `git *`, gets a place after that one, unless it would then override a stricter rule of yours. An exception that you add behind it, such as `git push --force origin*`, stays
- `chat.tools.autoApprove` in `.vscode/settings.json` keeps the value you set. SquadAI sets it to `false` only when it is missing
- In Markdown, only an opening marker with its closing one, each alone on its line and with no other marker of SquadAI's between them, belongs to SquadAI. Markers with a name that SquadAI does not use are your text

---

## `squadai verify`

Run compliance checks and print a health report. `verify` and `verify --ci` check the integrity of SquadAI-managed agent configuration; they do not build or test your project. Run your own test suite for that.

```sh
squadai verify [--json] [--strict] [--ci]
```

Checks include:
- Memory protocol files exist and contain correct content
- Copilot instructions file exists and contains managed marker blocks
- Policy-required values are in effect
- When Codex is enabled, `AGENTS.md` fits in Codex's `project_doc_max_bytes` budget (`rules-file-size-cap`)

Codex reads at most `project_doc_max_bytes` of `AGENTS.md` (32768 bytes by default) and truncates the rest, so anything past the cap never reaches the model. The budget is shared by the whole chain of `AGENTS.md` files from the repo root down to the working directory, and the root file is read first. Verify compares the root `AGENTS.md` against the cap, using `project_doc_max_bytes` from `.codex/config.toml` in the project, then `~/.codex/config.toml`, then the default. An oversized file is reported as a warning with its size and the cap; it does not fail verify.

**Example:**

```sh
$ squadai verify
  [PASS] memory protocol exists for opencode
  [PASS] memory protocol content is current for opencode
  [PASS] copilot-instructions.md exists
  [PASS] copilot managed section is present

All checks passed.
```

Failed checks include a message explaining what's wrong. A tool that the project uses and this machine does not have is a warning (`agent-<name>-detected`), because a teammate may have it.

`--strict` adds a drift check of the project files that git does not ignore. With `--json` it gives the same result and exit code.

- It exits 4 (`E-401`), also when other checks fail, when a file differs both from what the project's setup gives and from what `apply` would write on this machine. So your own settings in `~/.squadai`, a tool that only a teammate has, and everything outside the project are no drift, and `squadai apply` always clears it
- It exits 2 (`E-301`) when a file on record in `.squadai/managed.json` is damaged or gone and `apply` does not write it here, for example because it belongs to a tool you do not have. Get it back from git
- A missing brand banner is no drift, because `apply --no-brand` leaves it out

**Files that SquadAI leaves as they are.** A JSON file with a comment, a trailing comma, a key that is there twice or text that is not UTF-8 is a warning, because apply can never change that and the tools that allow comments still read the file. The warning names what is not as set up in it, such as a missing deny rule or an MCP server that you took out of the setup. With `--ci` such a file fails until you change that by hand. A JSON file that no tool can read always fails until you fix it.

**Your own values.** An MCP server in the setup that you have in another way is a warning in `verify` and a failure in `verify --ci`, because a server is a program that runs on every machine. The message names the file, the server and the fields, not the values. `chat.tools.autoApprove` with another value than `false` is a warning in both.

**CI gate (`--ci`):**

```sh
squadai verify --ci [--json]
```

Checks that the committed project files match what `apply` would write for every adapter enabled in the project config, whether or not that agent is installed. It is the comparison of `squadai diff --exit-code`, without depending on the machine, and it also fails on changes that `apply` would leave in place:

- Agents come from `.squadai/project.json` (and `policy.json`), not from detection. What `apply` would remove, such as files of a tool that is switched off, fails the check too.
- It plans against an empty scratch home, so `~/.squadai/config.json`, user-level files such as `~/.claude/CLAUDE.md`, agent binaries and environment variables (MCP tokens included) do not affect the result. The same checkout gives the same answer on a laptop and on a runner.
- Files the project gitignores are skipped and named in a `project-content-gitignored` line, separate from the checked files, since a checkout can never contain them. Outside a git work tree, or without `git` on PATH, nothing is skipped.
- MCP servers you added yourself to `.mcp.json` and the other MCP files are not drift, as long as `project.json` has no server of that name. Every server that it does have must be as the setup says (`mcp-server-differs`): put your change into `project.json`, or switch the server off there and keep your own.
- A role, skill, command or workflow that you wrote yourself is not drift, and a `project-content-kept` line names these files. One that SquadAI wrote and somebody changed fails (`project-file-changed`), although `apply` leaves the change in place: undo it, delete the file and run `apply`, or run [`squadai keep`](#squadai-keep) to make the file yours. That includes files that the default profile leaves out. Plain `verify`, `--strict` and with it the commit hook let it pass and name the file.
- What `/squadai-init` wrote into its section of a role is not compared, and a `project-instructions` line names these roles. A rule of SquadAI's that somebody made weaker, such as a `deny` that is an `allow` now, is a warning (`permissions-weaker-rule`), because `project.json` may want it so. In `opencode.json` the last rule that matches counts, so the warning also names a weaker rule after one of SquadAI's that covers it, its plainest form or a part of it, such as `*` after `.env*`. A pattern that overlaps in another way is not named. A `project-files-outdated` line names files that the default profile leaves out and that are not as the setup has them: they pass, but a tool may still read them. A `project-files-unused` line names the files that the setup no longer uses and that may be yours, for example after a change by hand: they pass, but a tool may still read them. Which files are SquadAI's is on record in `.squadai/managed.json`, so review changes to that file like changes to the setup.
- After `apply --profile=<name>` or `--max-tokens=N`, files count as right when they match exactly what that profile gives or the plain setup. `apply` notes the name of the profile and the token cap in `.squadai/managed.json`, so commit it with the files. Hooks, settings and permissions are always compared with the plain setup, because no profile or token cap changes them, and what `policy.json` requires must be there with any profile. For what the profile or the cap leaves out, the check names the component and not each file that is missing. The next plain `apply` goes back to the normal setup, and until then `diff` lists what it would change.

Each drifted file is one failed result with a `path`: `project-file-missing` (apply would create it), `project-file-drift` (content differs, the diff is printed after the summary), `project-file-stale` (apply would remove it) or `project-file-changed` (somebody changed SquadAI's text, and apply would leave it). Policy overrides are reported as warnings. With `GITHUB_ACTIONS=true` each failure is also printed as a `::error file=<path>::` annotation, with paths relative to `GITHUB_WORKSPACE`; annotations are not printed with `--json`.

Exits 4 (`E-401`) on any drifted or missing file, 2 when an item of the setup was left out because it cannot be used, and 0 otherwise. When the policy has an `allowed` block, each declaration outside it is a failing `policy-allow-list` result and the command exits 3 (`E-201`), ahead of drift, because `apply` cannot fix it. `--strict` adds nothing under `--ci`. The repo's [`action.yml`](../action.yml) runs this command followed by `squadai scan`.

---

## `squadai scan`

Read-only security scan of the agent config in the current project, checked against policy. Nothing is written or executed, and the project's own code is not tested.

```sh
squadai scan [--json] [--user] [--fail-on <info|low|medium|high|none>]
```

It reads the project MCP config of every supported harness, whether or not the harness is installed on this machine (`.mcp.json`, `.cursor/mcp.json`, `.devin/mcp_config.json`, `.windsurf/mcp_config.json`, `.pi/mcp.json`, the `mcp` block of `opencode.json`, and `[mcp_servers.*]` tables in `.codex/config.toml`), plus:

- hooks, `env`, `permissions` and `enabledPlugins` in `.claude/settings.json` and `.claude/settings.local.json`,
- hooks in `.codex/hooks.json` (same schema as Claude Code hooks),
- skills: `*/SKILL.md` under `.agents/skills/` and `.claude/skills/`,
- Pi extensions: `.pi/extensions/*.ts` and `.pi/extensions/*/index.ts`.
- Plugin packages: `packages` in `.pi/settings.json` and `plugin` in `opencode.json`. Local paths are skipped.

Skills and Pi extensions are free text, so only `SCAN-001` and `SCAN-002` run over them, line by line. The hook rules (`SCAN-003`, `SCAN-004`) stay on hook commands, where `tool_input` and package runners mean something.

A file behind a link that leads out of the project is read only when it is in the same Git repository, and that is not your home folder itself. Any other one is listed as skipped and does not make `scan` fail, so scan it in its own project.

User-level config under your home directory is scanned only with `--user`. It adds what the adapters know about: `~/.claude/settings.json` (hooks, `env`, plugins), `~/.codex/config.toml` MCP servers and `~/.codex/hooks.json`, the MCP key of each harness's user settings file (the global MCP files of Grok Build (Cursor) and Devin Desktop (Windsurf), OpenCode `opencode.json`, Pi `settings.json`) and the plugin packages in the last two, each harness's user skills directory, and Pi's global extensions. Those findings carry absolute paths. VS Code user settings are skipped: the file is JSONC and squadai writes no MCP servers there. Claude Code's `~/.claude.json` is not read.

| Rule | Severity | Flags |
|------|----------|-------|
| `SCAN-001` | high | Literal secrets in MCP `env`, headers or args, hook commands, the settings `env` block, skills or Pi extensions: `sk-`, `ghp_`/`gho_`/`ghs_`, `github_pat_`, `xoxb-`/`xoxp-`, AWS `AKIA`, and high-entropy values under `*_TOKEN`/`*_KEY`/`*SECRET*`/`*PASSWORD*` names. `${VAR}`, `$VAR` and `{env:VAR}` references are fine. Messages never print the full value. |
| `SCAN-002` | high | Code downloaded and executed at runtime: `curl ... \| sh`, `wget ... \| bash`, `bash -c "$(curl ...)"`, `source <(curl ...)`. |
| `SCAN-003` | medium | `npx -y`, `bunx` or `uvx` running a package without an exact version, including `@latest`, and plugin packages in Pi's `.pi/settings.json` `packages` or OpenCode's `opencode.json` `plugin` without an exact npm version or a git ref. |
| `SCAN-004` | high / medium | Hook commands (Claude Code or Codex) that pass `tool_input` to `eval`, `sh -c` or a pipe into a shell (high), or expand it in an unquoted `$(...)` (medium). |
| `SCAN-005` | low | `permissions.defaultMode: "bypassPermissions"` in project `.claude/settings.json`, which Claude Code has ignored since 2026-09-02. Not reported for `settings.local.json` or user settings. |
| `SCAN-006` | medium | MCP servers reached over plain `http://` on a host other than localhost or a loopback address. |
| `SCAN-007` | high | MCP servers, hook commands, `enabledPlugins` marketplaces or Pi and OpenCode plugin package sources outside the `allowed` lists in `.squadai/policy.json` (see [Allow-lists](policy.md#allow-lists)). Reports nothing when the policy has no `allowed` block. |

Exit codes: `0` when no finding is at or above `--fail-on` (default `high`), `3` (`E-203`) when at least one is, `2` for an invalid flag. `--fail-on none` always exits `0` after a successful scan. A config file that cannot be parsed is listed as skipped and does not stop the scan. A `.squadai/policy.json` that cannot be parsed fails the scan, so the allow-lists are never skipped silently.

`--json` prints `{"scanned": [...], "skipped": [...], "findings": [...]}`. Each finding has `id`, `severity`, `file` (relative to the project, absolute for files `--user` adds), `line` (omitted when unknown), `subject` and `message`, sorted by severity, then file and line.

The MCP servers in SquadAI's curated catalog launch through `npx -y` without a pinned version, so a default `apply` reports `SCAN-003` at medium. It does not fail the default gate.

---

## `squadai status`

Show project health: detected adapters, enabled components, and managed file states.

```sh
squadai status [--json] [--fix] [--daily]
```

Provides an at-a-glance summary of the current project configuration, managed files, compliance health, latest backup, and refinement state.

With `--daily`, prints a compact daily-driver dashboard for the current repo:
- active preset, methodology, mode, and context profile
- detected agents and configured MCP servers
- memory backend/export path and auto-capture flag
- approximate usage budgets and enforcement mode
- health, refinement drift, and latest backup

Use `--json` for the same data in machine-readable form, including `preset`, `context_profile`, `memory`, `usage`, and `model_tier`.

**Example:**

```sh
$ squadai status
Project: my-project
Language: Go
Methodology: tdd
Mode: team
  opencode       enabled   delegation: native
  claude-code    enabled   delegation: prompt
  cursor         enabled   delegation: native

Components (9):
  memory    enabled    rules     enabled    settings  enabled
  mcp       enabled    agents    enabled    skills    enabled
  commands  enabled    plugins   enabled    workflows enabled

Managed files (12):
  AGENTS.md                          current
  CLAUDE.md                          current
  .github/copilot-instructions.md    current
  .cursorrules                       current
  .windsurfrules                     stale
  .opencode/agents/orchestrator.md   current
  ...

MCP servers: context7
Team roles: 6 (orchestrator, brainstormer, planner, implementer, reviewer, debugger)
```

**JSON output:**

```sh
squadai status --json
```

Returns a structured object with `project`, `adapters`, `components`, `files`, and `team` fields.

---

## `squadai validate-policy`

Validate the team policy file for schema correctness and lock/required consistency.

```sh
squadai validate-policy
```

Checks:
- Required `version` field is present and valid
- `locked` array entries reference known fields
- Every locked field has a corresponding entry in `required`
- `required` values are valid types
- `allowed` lists contain no empty patterns
- `.squadai/project.json` declares no MCP server, model, hook command or plugin source outside the `allowed` lists (see [Allow-lists](policy.md#allow-lists))

Exits `2` (`E-202`) when the policy file itself has issues and `3` (`E-201`) when project config is outside the allow-lists.

**Example:**

```sh
$ squadai validate-policy
Policy is valid. No issues found.
```

---

## `squadai backup create`

Manually snapshot all managed files.

```sh
squadai backup create [--json]
```

Creates a backup of every file that the planner identifies as managed, including files in `skip` state, with the setup in `.squadai/project.json` and the record of what SquadAI wrote. Each backup gets a unique ID and timestamp. `squadai restore` brings the project back to that moment.

**Example:**

```sh
$ squadai backup create
Backup created: a1b2c3d4-e5f6-...
  Files: 2
  Time:  2026-04-12 15:30:00 UTC
```

---

## `squadai backup list`

List all available backups. All projects share one backup folder, so the list says which project each backup is from. It says `unknown` for a backup of an older version that does not name its project.

```sh
squadai backup list [--json]
```

**Example:**

```sh
$ squadai backup list
Backups (3, 2 of this project):

  ID                                    COMMAND     FILES  STATUS       PROJECT
  20261228T101500Z-1a2b3c4d             apply       2      complete     this project
  20261227T090000Z-5e6f7a8b             apply       2      complete     /home/me/other
  20261226T080000Z-9c0d1e2f             manual      2      complete     this project
```

---

## `squadai backup delete`

Delete a specific backup snapshot.

```sh
squadai backup delete <backup-id>
```

Permanently removes a single backup by ID. The backup directory and all its stored file snapshots are deleted. This operation is irreversible.

**Example:**

```sh
$ squadai backup delete a1b2c3d4-e5f6-...
Deleted backup: a1b2c3d4-e5f6-...
```

If the backup ID does not exist, the command exits with an error:

```sh
$ squadai backup delete nonexistent
Error E-502: backup "nonexistent" not found
  → Run 'squadai backup list' to see available backup IDs.
```

The ID is a name from `squadai backup list`. A path is not found either.

---

## `squadai backup prune`

Remove old backups of the current project, keeping the N most recent.

```sh
squadai backup prune [--keep=N] [--json]
```

Sorts the backups of the current project by creation time and deletes all but the most recent N. Default retention is 10 backups. The current project is the folder you are in, so run it in the project folder and not in a subfolder. The backups of other folders stay, and so do those of older versions that do not name their project. The output says how many.

Backups of a project that you moved or deleted never go with `prune`. `squadai backup list` shows their folder. Delete them with `squadai backup delete <id>`.

| Flag | Description |
|------|-------------|
| `--keep=N` | Number of backups to retain (default 10) |
| `--json` | Output the result as JSON |

**Example:**

```sh
$ squadai backup prune --keep=3
Pruned 5 backups (kept 3 most recent).
Other backups stay. Of other folders: 2.
```

---

## `squadai restore`

Bring a project back to the moment of a backup.

```sh
squadai restore <backup-id> [--dry-run] [--json]
```

Behavior:
- The files as they are now are backed up first, and the last line of the output says how to undo the restore. With `--json` it is `undo_id`. When that backup cannot be made, nothing is restored. A restore that fails halfway has the status `failed` and no `restored` count, and the error names the files that stay as they are
- The files in the backup get their content back, and so do the files that SquadAI changed in later runs, with the setup and the record of what SquadAI wrote. Files that did not exist at that moment are removed. `apply` goes on from there
- Files that no backup of the project from that moment on has stay as they are, and so do `docs/memory`, the Git hooks and the files of other projects
- In `~/.codex/config.toml`, which all projects share, only the servers of this project go back when something else changed the file since. The output says so and names the copy of the whole file. See [Restore Behavior](recovery.md#restore-behavior)
- `--dry-run` names every file. With `--json`, `"part": true` marks a file of which only the part of this project changes. A backup of an older version that does not name its project restores only its own files
- A link you made or changed since the backup goes too, because the backup is of the file that was there before. The file behind the link stays as it is, and undoing the restore brings the link back
- When a folder has become a link since the backup, or leads elsewhere, the files in it stay as they are. The same goes for a folder in the place of a file. The command names them and exits with 1

**Dry run:**

```sh
$ squadai restore a1b2c3d4 --dry-run
Dry run: would restore 2 file(s) from backup a1b2c3d4
What SquadAI changed in this project since then goes back too (later backups: 1).
  restore ~/.opencode/memory/protocol.md
  restore .github/copilot-instructions.md
```

---

## `squadai remove`

Take out everything SquadAI wrote to the project, also for tools and parts that are switched off.

```sh
squadai remove --force [--dry-run] [--json] [--agent=<csv>]
```

The `--force` flag is required to prevent accidental removal. Without it, the command exits with an error.

Behavior:
- Files that SquadAI wrote as a whole (roles, skills, commands, workflows) are deleted. A file you changed after SquadAI wrote it is kept and named in the output, and with `--json` in `kept`. So is a file from a release up to v0.10.0 that SquadAI does not recognize. A JSON file with comments that still has entries of SquadAI is kept and named too, because SquadAI cannot take them out without deleting the comments
- Project instructions from `/squadai-init`, in roles and in `AGENTS.md`, go too. The output names the files, `--json` lists them in `instructions`, and the backup keeps them
- Files that also hold your own content (e.g., `AGENTS.md` with notes outside the markers) lose only SquadAI's sections or entries
- A Claude Code plugin that `project.json` no longer has stays in `.claude/settings.json`, and the output names it. SquadAI has only its name on record, and you may have turned it on yourself
- What you added to an MCP server of SquadAI goes with the server. The output names it, `--json` lists it by file in `user_fields`, and the backup keeps it
- Of the permission rules in `opencode.json` and `.claude/settings.json`, only those that SquadAI writes or that `project.json` set go. A rule on record that is neither stays, and the output names it
- Your own files stay, also when SquadAI would have written a file of the same name. So do your notes in `docs/memory/` and everything outside the project that a symbolic link in it leads to. Of the files that SquadAI writes as a whole, only those that `.squadai/managed.json` lists as created by SquadAI go
- An MCP server, agent setting, plugin or package you already had stays, even when `project.json` declares it with the same value. An entry that an earlier SquadAI release already recorded as its own in `.squadai/managed.json` is still removed
- If the declared value of such an entry changes later, `apply` asks in its review whether to keep your entry or overwrite it. Without a review (`--no-review`, `--json`, or no terminal) an MCP server of yours stays. For any other entry it reports a conflict and writes nothing. Edit your entry to match, or run `apply --overwrite-unmanaged`, which makes the replaced entry SquadAI's. In a review that flag only sets the answers it starts with. The record of v0.11.0 and older does not tell an OpenCode rule of the setup from one you wrote, so after an upgrade each of them counts as yours: the setup can add rules, but `apply` asks before it changes one. For `env`, `permissions` and `hooks` in `.claude/settings.json` there is no such conflict: your value stays, and `apply` says so
- Of `env`, `permissions` and `hooks` in `.claude/settings.json`, only the variables, rules and hooks that `adapters.claude-code.settings` wrote go, and only while they are as SquadAI wrote them. v0.11.0 and older recorded these keys as a whole. What such a version may have written and the setup no longer asks for stays, and the next `apply` names it once
- Hooks that `project.json` declares stay in `.claude/settings.json`. Take them out by hand
- `CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS`, the switch for Claude Code agent teams in `.claude/settings.json`, goes only when `.squadai/managed.json` has on record that SquadAI set it and it still is `1`. v0.11.0 and older kept no such record, so take out their value by hand. The same holds when you switch agent teams off in the setup
- The `.squadai/` folder is deleted too, after a backup. A symbolic link that you put into it stays and is named. When `project.json` or another part of the setup is itself a link, the link goes and what it leads to stays. In your home folder only the files of the project go, because `~/.squadai` also holds your settings and backups. A backup folder inside a project's `.squadai/` stays, with everything in the same entry of `.squadai/`, and the output names that entry
- SquadAI's part of the Git hooks goes, also for the other worktrees of the repository. The backup does not hold it, `squadai install-hooks` writes it again. With `--agent` the hooks stay

**One tool (`--agent=<csv>`):** takes out only the files, sections and entries of the named tools that no other enabled tool needs, and sets them to `"enabled": false` in `.squadai/project.json`. Everything else in that file and in `.squadai/` stays, also when the last tool goes. The output and `--json` (`switched_off`) name the tools. `updated` lists `AGENTS.md` when its text depends on the tools that are left. A tool that `policy.json` requires, an unknown name or an empty `--agent=` is an error and changes nothing. A `remove` without `--agent` still cleans up everything later.

**Example:**

```sh
$ squadai remove --force
Backup created: 20261225T025417Z-493d74ee
Removed 87 files, stripped markers from 1 files.
  deleted: opencode.json
  deleted: .opencode/agents/orchestrator.md
  ...
  stripped: AGENTS.md (user content preserved)
  kept:    .claude/agents/implementer.md (you changed it after SquadAI wrote it)
```

**Dry run:**

```sh
$ squadai remove --dry-run
Dry run: would remove 87 file(s), strip 1 file(s).
  delete:  opencode.json
  ...
  strip:   AGENTS.md (user content preserved)
  kept:    .claude/agents/implementer.md (you changed it after SquadAI wrote it)
```

---

## `squadai keep`

Keep your own version of a role, skill, command or workflow that SquadAI wrote.

```sh
squadai keep <file>...
```

Run it in the root folder after you changed the file on purpose. From then on the file is yours, as if you had written it yourself:

- `verify --ci` passes and names the file in its `project-content-kept` line, or in `project-files-unused` when the setup no longer uses it. Later edits pass too
- `verify --ci` looks only at the tools and parts that `project.json` mentions. When you delete a tool there, instead of setting it to `"enabled": false`, its files are no longer named
- `apply` no longer updates it, also when the setup changes, and `remove` leaves it
- The file is listed under `kept` in `.squadai/managed.json`. Commit that file together with your change, so a reviewer sees both
- To go back, delete the file and run `squadai apply`. `apply --overwrite-unmanaged` replaces it too
- `squadai restore` with a backup from before your change replaces the file or deletes it. The output names the backup that has yours
- Everybody who runs `apply` in the project, CI included, needs a version of SquadAI with this command. v0.11.0 does not know the list and replaces the file

The command refuses a file without a change of yours and every other kind of file, and then records nothing. For MCP servers, settings and permission rules, put your change into `.squadai/project.json`. The same role of two tools is two files, so name both.

**Example:**

```sh
$ squadai keep .claude/agents/verifier.md
.claude/agents/verifier.md is yours now, SquadAI no longer updates it
Commit .squadai/managed.json together with your change.
To go back to SquadAI's version of a file, delete it and run 'squadai apply'.
```

---

## `squadai install-hooks`

Install Git hooks for the repository. Run it in the root folder.

```sh
squadai install-hooks [--json]
```

| Hook | What it does |
|---|---|
| `pre-commit` | Runs `squadai verify --strict` and refuses the commit on drift (exit code 4) in the project files that git does not ignore. `git commit --no-verify` skips it |
| `post-merge`, `post-checkout` | Print one line when `.squadai/` changed, so you can review the change and run `squadai apply` |

- The hooks change no files. In releases v0.9.0 to v0.11.0 a merge or checkout ran `squadai apply` without a review
- They never block git because of the machine: without `squadai` on PATH, without `.squadai/project.json` in the checkout, when your home folder is not set up as the project says, or when `squadai` itself fails, git goes on
- A declaration outside the policy does not refuse a commit. The hook prints one line about it, and `squadai verify --ci` fails on it
- Your own `sh`, `bash`, `zsh` or `dash` hook keeps its lines. SquadAI's marked part goes in front of them
- Nothing is written to a hook in another language, a hook that is a link, not executable or names its own file (`$0`, `BASH_SOURCE`), or a repository whose `core.hooksPath` leads to another folder (husky, lefthook). The command then prints the line to add by hand, before any `exec` or `exit` in the hook. With `--json` the hook is in `skipped`. It exits 6 only when it could install no hook at all
- Behind the pre-commit framework, whose own script is written anew by `pre-commit install`, SquadAI's part goes into `<name>.legacy`, which the framework runs first. `pre-commit install --overwrite` deletes that file, so run `squadai install-hooks` again after it
- All worktrees of a repository share the hooks
- `squadai remove --force` takes them out again. A line you added by hand stays, and does nothing without `.squadai/project.json`

**Hooks from v0.9.0 to v0.11.0** are replaced by the next `squadai apply` or `squadai install-hooks`, also when the pre-commit framework renamed them to `<name>.legacy`. Until then a newer `squadai` skips the `apply` they start and says so. If somebody changed the old lines, both commands name the file and the lines to delete, and leave them.

---

## Budget enforcement in agent sessions

`squadai token-usage --against-budget` checks budgets after the fact. For Claude Code, Codex and Pi, `squadai apply` also moves the check into the session, using the `usage` block of `.squadai/project.json`. Claude Code gets hooks in the project's `.claude/settings.json`, Codex gets hooks in `.codex/hooks.json`, and Pi gets the extension `.pi/extensions/squadai-budget.ts`:

```json
"usage": {
  "daily_token_budget": 200000,
  "session_token_budget": 50000,
  "enforcement": "block"
}
```

Hooks are installed only when `enforcement` is `warn`, `ask` or `block` and at least one token budget is set, and only for the agents enabled in the project. With `enforcement` unset or `off`, nothing is installed, and an earlier install is removed on the next apply. Your own hooks in the same file are kept as they are, whatever fields and values they have. SquadAI adds its hooks in groups of their own and changes or removes only entries whose command starts with `squadai budget-hook` or `squadai memory-hook`.

When the file has no room for them (it has comments or a key twice, `hooks` is not an object, or an event is not a list), `apply` leaves it as it is, names it in a note, and goes on with the rest. `verify` then shows a warning, and `verify --ci` fails while the hooks are missing. The budget is not enforced in that agent until you fix the file and run `apply` again.

The table below is for Claude Code. Codex and Pi differences follow it.

| `enforcement` | Hook events | Over budget |
|---------------|-------------|-------------|
| `block` | `PreToolUse`, `UserPromptSubmit`, `Stop` | Tool calls and prompts are refused (exit 2) with the exceeded budget as the reason. Entries carry `onFailure: "block"`, so a hook that cannot start or times out also refuses (Claude Code 2.1.295 or later). |
| `ask` | `PreToolUse`, `UserPromptSubmit`, `Stop` | Claude Code asks before each tool call. Prompts get a warning. |
| `warn` | `UserPromptSubmit`, `Stop` | A warning is shown once per session for each budget, on the prompt or at the end of the turn where it is passed first. In a session that stays open for days, the daily budget warns once each day. Nothing is refused. |

`Stop` never blocks: in Claude Code a blocking `Stop` hook keeps Claude working, the opposite of what a budget wants. It only warns.

The daily budget counts the last 24 hours of Claude Code usage for this project. The session budget counts the current session from its start. Both include the sub-agents a session started, and count each response once even when the transcript repeats it.

Each agent's hooks count that agent's own usage. `token-usage --against-budget` checks the project as a whole: the daily figure adds up Claude Code and Pi, and the session figure is the largest session active in the last 24 hours. OpenCode usage is in the `token-usage` report but not in budgets, because OpenCode only reports whole calendar days. Session files left by OpenCode versions that wrote JSON still count in `--against-budget`, whichever project they came from.

#### When the hook itself fails under `block`

Under `block`, every tool call and prompt is also refused while the hook cannot run, in Claude Code and in Codex:

- `squadai` is not on the `PATH` the agent runs hooks with, for example because a teammate has not installed it.
- `.squadai/project.json`, `.squadai/policy.json` or `~/.squadai/config.json` cannot be read. A merge conflict is enough.
- The hook takes longer than 10 seconds.

The agent cannot repair the file, because its own tool calls are refused. Install `squadai`, or fix the file in an editor; `squadai status` names the file it cannot read. To get working before that, delete the `squadai budget-hook` entries from `.claude/settings.json` or `.codex/hooks.json`. The next `squadai apply` adds them back.

Each entry runs `squadai budget-hook --event <name>`, an internal command that reads the hook input on stdin. It needs `squadai` on the `PATH` Claude Code runs hooks with. Under `warn` the entry ends with `; exit 0`, so a teammate without `squadai` works on without an error, and without the warning. Under `ask` they see a failed hook on every tool call, and under `block` every tool call is refused. After you change `enforcement`, run `apply` so that the entries match it. It reads only the project config and local transcripts, remembers in your cache folder (`squadai/budget-hook`) which session it has warned, makes no network calls, and has a 10 second timeout.

### Codex

`apply` merges entries into the project's `.codex/hooks.json`, which uses the Claude Code hooks schema. Each runs `squadai budget-hook --harness codex --event <name>`. Codex project hooks have the same contract as Claude Code for these events: exit 2 refuses a tool call or prompt with stderr as the reason, `systemMessage` shows a warning, and a blocking `Stop` would keep Codex working, so `Stop` only warns here too.

- `block` installs `PreToolUse`, `UserPromptSubmit` and `Stop`. The `PreToolUse` and `UserPromptSubmit` entries carry `onFailure: "block"`, so a hook that cannot start or times out also refuses (Codex 0.173.0 or later; older versions ignore the field and let the action through).
- `apply` says so when it changes these hooks, because Codex then skips them until each teammate trusts them again under `/hooks`.
- `ask` behaves like `warn` (`UserPromptSubmit`, `Stop`), with one warning per session for each budget. Codex rejects `permissionDecision: "ask"` from a hook.
- A teammate who trusts these hooks and has no `squadai` sees them fail. Codex skips hooks that nobody trusted, without a message.
- Codex runs project hooks only after you trust the project and then review and trust each new or changed hook in Codex. squadai does not write that trust for you.
- Usage comes from `ccusage codex session --json --offline` ([ccusage](https://github.com/ccusage/ccusage)), because the Codex session log format is not documented. ccusage reports no project directory, so the daily budget counts every Codex session with activity in the last 24 hours, in full, across all projects. The session budget counts the current session. Without `ccusage` on the `PATH` (or if it fails or exceeds 5 seconds), the hook allows everything and says that the budget is not enforced: once per session under `block`, and once a month under `warn` and `ask`.

### Pi

`apply` writes `.pi/extensions/squadai-budget.ts`, a small extension with no dependencies that runs `squadai budget-hook --harness pi` and maps the result onto Pi's extension events:

| Claude Code event | Pi event | Over budget under `block` |
|-------------------|----------|---------------------------|
| `PreToolUse` | `tool_call` | The tool call is refused with the reason. |
| `UserPromptSubmit` | `input` | The prompt is dropped before any model call and the reason is shown. |
| `Stop` | `agent_before_settle` | A warning only. The extension never asks Pi to continue. |

- Under `block`, a hook that cannot run refuses, like `onFailure: "block"`.
- Under `ask`, Pi asks for confirmation before each tool call, and refuses when there is no UI to ask with (print and JSON modes).
- Under `warn`, the extension skips tool calls and warns once per session for each budget (for the daily one once each day), on a prompt or at the end of a run. In print and JSON modes, warnings and reasons go to stderr.
- Pi loads project extensions only for a trusted project (`/trust`, or `--approve` for one run).
- Usage comes from Pi's own session files. The daily budget counts this project's Pi usage in the last 24 hours, from the directory holding the current session file, so a custom `--session-dir` works. The session budget counts the current session file.
- The file is rewritten when `enforcement` changes and deleted when it is unset. Do not edit it.

Not covered yet: refusing a `/model` switch to a pricier model. Claude Code has a `PreModelSwitch` hook for it, but `usage` has no tier ceiling to compare against. `profile_tiers` maps context profiles to tiers for budget fitting, not to a maximum.

---

## Memory capture at the end of Claude Code and Codex sessions

A hook cannot summarize a session, so this one asks the agent to. Opt in through the `memory` block of `.squadai/project.json`:

```json
"memory": {
  "backend": "native",
  "export_path": "docs/memory",
  "capture_on_stop": true
}
```

With `capture_on_stop` true and the `memory` component enabled, `squadai apply` adds a `Stop` hook running `squadai memory-hook --event Stop` to the project's `.claude/settings.json`. It sits beside any budget `Stop` hook and your own hooks. Set the flag to false (the default) and the next apply removes it.

When Claude finishes a turn, the hook asks it, once per session, to record the session's decisions, non-obvious fixes and dead ends with the `memory_add` MCP tool (or `squadai memory add`), and to stop without writing anything if nothing durable came out of it. Notes land in `docs/memory/_inbox/` like any other. The request arrives as `Stop` hook feedback (`hookSpecificOutput.additionalContext`), which gives Claude one more turn and is not shown as a hook error.

The hook stays silent, and Claude stops normally, when:

- the session has fewer than 10 tool calls in its transcript, so quick questions are never interrupted,
- Claude is already continuing because of a `Stop` hook (`stop_hook_active`),
- the session was already asked. A marker per session id is kept under `~/.squadai/memory-hook/` for 30 days.

Like `budget-hook`, it needs `squadai` on the `PATH` the harness runs hooks with. Without it, Claude Code goes on without a message. It reads only the project config and the session transcript, and has a 10 second timeout.

### Codex

With Codex enabled in the project, the same flag adds `squadai memory-hook --harness codex --event Stop` to the project's `.codex/hooks.json`, beside any budget hooks and your own entries, and the next apply removes only that entry when the flag is off. Codex reads project hooks once the project is trusted.

Codex has no `additionalContext` for `Stop`. The hook answers `{"decision":"block","reason":"..."}` instead, which Codex records as a new prompt and uses to continue the turn, with `stop_hook_active` set on the next `Stop` ([`codex-rs/hooks/src/events/stop.rs`](https://github.com/openai/codex/blob/a07c8ebd57feedc4cf5dfe854c8e9101de54186b/codex-rs/hooks/src/events/stop.rs), [`codex-rs/core/src/session/turn.rs`](https://github.com/openai/codex/blob/a07c8ebd57feedc4cf5dfe854c8e9101de54186b/codex-rs/core/src/session/turn.rs)). The Codex session file format is not a documented contract, so the 10 tool call threshold does not apply: the hook asks on the first `Stop` whose `last_assistant_message` is not empty. The `stop_hook_active` and per-session marker rules above still keep it to once per session.

Pi is not covered yet.

---

## `squadai version`

Print the version.

```sh
$ squadai version
squadai v0.1.0
```

The version is set at build time via Go ldflags.

---

## Terminal UI

Run `squadai` with no arguments. A project without a setup starts with a few questions; any other project opens the home screen.

```text
  ▞▚ SquadAI  demo-app                                                 v0.10.0
  ────────────────────────────────────────────────────────────────────────────

  ! 1 file changed since the last apply
  .mcp.json: file deleted.

  Your setup                                         What next
  ├─ OpenCode             ✓ 10 files               › 1  Apply
  ├─ Claude Code          ! 35 files, 1 missing      2  Check
  ├─ Grok Build (Cursor)  ✓ 7 files                  3  Change setup
  ├─ Codex                ✓ 1 file                   4  Skills
  └─ Shared files         ✓ 13 files                 5  History
                                                     6  Commands
                                                     7  Remove SquadAI

  Put back .mcp.json. You see every change before it is written.
  ────────────────────────────────────────────────────────────────────────────
  ↑↓ move   enter open   1-7 open   q quit   ? help
```

The tree shows your one setup and a branch for every place it is written to. The home screen looks at the files again every five seconds. `Shared files` are the ones several tools read, such as `AGENTS.md` and `.agents/skills/`.

| Action | What it does | Same as |
|---|---|---|
| 1 Apply | Shows every change, writes them after `y`, and makes a backup first | `squadai apply` |
| 2 Check | Lists problems first, from the written files, the machine and the setup | `squadai verify` and `squadai doctor` |
| 3 Change setup | Shows the saved setup and changes it, starting from the current answers | `squadai init --merge`, and it can also switch things off |
| 4 Skills | Adds skills from the community catalog | `npx skills add` |
| 5 History | Restores a backup of this project, and lists recorded events | `squadai restore`, `squadai audit` |
| 6 Commands | Lists the commands for scripts and CI | `squadai --help` |
| 7 Remove SquadAI | Deletes SquadAI's files after you type the folder name, and lists the files that stay because you changed them | `squadai remove --force` |

**Review.** Moving over a tool shows its files. `enter` goes to the files and then to the changes in one file. Settings you changed yourself are kept unless you press `o` on them, and `]` goes from one to the next. The rest of the file is still updated, and the home screen then says that a file keeps something of yours. None of the listed files is written until you press `y`. `squadai apply` in a terminal shows the same review.

**Changing the setup.** Your answers are saved in `.squadai/` when you finish the questions, before the review. A new `docs/memory/` folder is created at the same moment. If you leave the review, the answers stay saved and the home screen shows what is waiting.

**Claude Code's start agent.** The setup asks whether Claude Code opens with the orchestrator role and saves the answer as `claude.start_with_orchestrator` in `.squadai/project.json`. `true` sets `agent` in `.claude/settings.json`, `false` takes that value away again, and without the field SquadAI does not touch it. A start agent of your own always stays.

**Keys.** Arrow keys or `j` and `k` move, `pgup`, `pgdn`, `g` and `G` jump, `esc` goes back, and `?` explains the keys of the current screen. `ctrl+c` quits. While files are being written it waits for the end, and pressing it again stops at once.

The terminal UI needs at least 40 columns. It follows a light or dark terminal and honors `NO_COLOR`.

The terminal UI runs the same code as the commands.
