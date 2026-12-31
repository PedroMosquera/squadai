# Troubleshooting

Common problems and solutions for SquadAI.

---

<!-- squadai:section:toc -->
## Contents

- [Installation](#installation)
- [Init and Configuration](#init-and-configuration)
- [Apply Failures](#apply-failures)
- [Verify Failures](#verify-failures)
- [Backup and Restore](#backup-and-restore)
- [Adapters Not Detected](#adapters-not-detected)
- [MCP Servers](#mcp-servers)
- [Policy Issues](#policy-issues)
- [Doctor Command](#doctor-command)
- [Plugins](#plugins)
- [Skills](#skills)
- [Remove / Uninstall](#remove--uninstall)
<!-- /squadai:section:toc -->

---

## Installation

**`squadai: command not found` after install**

The install script places the binary in `~/.local/bin` (or another directory on your `PATH`). If the shell does not find it, add the directory to `PATH`:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

Add this line to your shell profile (`~/.zshrc`, `~/.bashrc`, etc.) to make it permanent.

**Permission denied when running the install script**

The install script requires write permission to the target directory. Run the curl command as a regular user (not root). If you need a system-wide install, install manually to `/usr/local/bin`.

**`squadai update` fails**

Make sure the binary is writable by your user. If `squadai` was installed to a root-owned path, re-install to a user-writable path.

---

## Init and Configuration

**`squadai init` exits with "project.json already exists"**

A `.squadai/project.json` is already present. To overwrite it:

```sh
squadai init --force
```

Without `--force`, `init` reports `exists` for pre-existing files and skips them.

**Init does not detect my language**

SquadAI detects the project language by looking for well-known files (`go.mod`, `package.json`, `Cargo.toml`, `requirements.txt`, etc.). If your project has an unusual structure, set the language manually after init:

```json
{
  "meta": {
    "language": "Go"
  }
}
```

**Config changes are not taking effect after editing `project.json`**

Run `squadai apply` after every config change. The planner re-reads all config layers on each invocation. Files that are already up to date are skipped automatically (idempotent).

**"Unknown field" error when loading config**

Config files are validated against a JSON schema. Run `squadai schema` to print the current schema for `project.json`, `policy.json`, and `config.json`. Remove or correct any unrecognized fields.

---

## Apply Failures

**Apply fails with "permission denied"**

The process lacks write permission for a target file or its parent directory. Common causes:

- Files owned by root (e.g., if SquadAI was previously run with `sudo`)
- `.git/`-adjacent paths with restricted permissions
- Agent config files locked by another process

Fix permissions and re-run `squadai apply`. SquadAI will roll back any partial changes automatically.

**Apply fails partway through and leaves partial changes**

SquadAI creates a backup before touching any file. If a step fails, all completed steps are rolled back automatically. The backup ID is printed in the error output:

```
Apply failed. All changes rolled back (backup: a1b2c3d4-...).
```

If the automatic rollback also fails (e.g., disk full), run:

```sh
squadai restore <backup-id>
```

**"No adapters detected" during apply**

SquadAI detects adapters by looking for agent binaries or config directories on your system. If no agents are found:

- Confirm at least one supported agent is installed (opencode, claude-code, cursor, vscode-copilot, windsurf, pi, codex).
- If an agent is installed but not detected, explicitly enable it in `.squadai/project.json`:

```json
{
  "adapters": {
    "claude-code": { "enabled": true }
  }
}
```

**Apply is slow**

SquadAI skips files whose content is already correct (byte-level comparison). On a large project with many managed files, the first apply may take a moment. Subsequent runs are faster because most files are skipped.

---

## Verify Failures

**`squadai verify` reports stale content**

A managed file exists but its content does not match what SquadAI would write today (e.g., a template was updated). Re-run apply to bring it up to date:

```sh
squadai apply
```

**`squadai verify --ci` fails after a SquadAI upgrade**

A new release can write a managed file differently, so files applied by the old one no longer match. It can also find leftovers that the old one did not remove, such as roles of a tool that is switched off. Run `squadai apply` with the new version and commit the result. Until everyone on the team and the CI job use the same version, the older one reports the new files as stale. The GitHub Action installs the latest release unless you set its `version` input.

**`squadai verify` reports missing marker blocks**

The marker block was removed from a file that SquadAI shares with user content (e.g., `CLAUDE.md`, `AGENTS.md`). SquadAI only touches content inside `<!-- squadai:... -->` blocks — content outside is never modified. Re-run apply to re-inject the marker block.

**`squadai verify --strict` fails but `verify` passes**

`--strict` also looks for project files that differ from what `apply` would write, or that SquadAI wrote and are gone. The output names each one. Run `squadai apply` when it exits 4, or get the file back from git when it belongs to a tool you do not have.

**`git commit` is refused by SquadAI**

The hook from `squadai install-hooks` found project files that are out of date and names them. If you did not change them, they were probably written by someone with other settings in `~/.squadai` or another version of SquadAI. Look at the change in `.squadai/` if it is not yours, run `squadai apply`, add what it changed and commit again, or skip the check with `git commit --no-verify`. If the output is a long list of checks, or says that an agent is configured but not detected, the hook or your `squadai` is from v0.11.0 or older: update `squadai` and run `squadai install-hooks`.

---

## Backup and Restore

**"backup not found" when running restore**

The backup ID does not match any stored backup. List available backups:

```sh
squadai backup list
```

Backups are stored at `~/.squadai/backups/`. If the directory was manually deleted or the backup was pruned, it cannot be recovered.

**Backup directory missing**

The backup directory is created automatically on the first backup. If `~/.squadai/backups/` is missing, create it:

```sh
mkdir -p ~/.squadai/backups
```

**Restore overwrote content I wanted to keep**

Restore brings the files that SquadAI writes back to the moment of the backup, and your edits in these files since then go too. Before it changes anything it backs up the files as they are. The last line of its output says how to get them back:

```sh
squadai restore <id from the last line>
```

`squadai restore <backup-id> --dry-run` names every file first. See [Restore Behavior](recovery.md#restore-behavior) for what goes back and what stays.

**Too many backups accumulating**

Prune the old backups of the project you are in, keeping only the most recent N:

```sh
squadai backup prune --keep=10
```

---

## Adapters Not Detected

SquadAI detects each agent by looking for its binary on `PATH` or its config directory in well-known locations. Detection rules:

| Adapter | Detected when |
|---------|---------------|
| `opencode` | `opencode` binary on PATH, or `opencode.json` / `.opencode/` present |
| `claude-code` | `claude` binary on PATH, or `~/.claude/` present |
| `cursor` | `cursor` or `cursor-agent` binary on PATH, or `~/.cursor/` present |
| `vscode-copilot` | `code` binary on PATH, or `.vscode/` present |
| `windsurf` | `windsurf`, `devin-desktop` or `devin` binary on PATH, or `~/.codeium/windsurf/` or `~/.config/devin/` present (`%APPDATA%\devin\` on Windows) |
| `pi` | `pi` binary on PATH, or `~/.pi/agent/` present |
| `codex` | `codex` binary on PATH, or `~/.codex/` present |

If an agent is installed but not detected, explicitly enable it in `.squadai/project.json` under `"adapters"`.

---

## MCP Servers

**MCP server is not appearing in my agent's config**

1. Confirm the server is listed in `.squadai/project.json` under `"mcp"` and `"enabled": true`.
2. Confirm the `mcp` component is enabled: `"components": { "mcp": { "enabled": true } }`.
3. Run `squadai apply` to propagate the config.
4. Run `squadai verify` to confirm the server was written correctly.

**Context7 is not working**

Context7 requires Node.js. Verify Node.js is installed:

```sh
node --version
npx --version
```

If Node.js is missing, install it and re-run `squadai apply`.

**GitHub MCP server is not working**

The `github` server is GitHub's official server, run as the pinned Docker image `ghcr.io/github/github-mcp-server`. It needs Docker running and `GITHUB_PERSONAL_ACCESS_TOKEN` set in the environment your agent starts from. The config passes the variable by name (`-e GITHUB_PERSONAL_ACCESS_TOKEN`), so the token is never written to a config file.

```sh
docker version
echo "${GITHUB_PERSONAL_ACCESS_TOKEN:+set}"
```

Older versions of squadai wrote `npx -y @modelcontextprotocol/server-github`, which npm no longer supports. Re-run `squadai apply` and the `github` entry squadai manages is replaced; servers you added yourself are left alone.

**A server that you do not use fails in every session**

Setups made with 0.11.1 or earlier switched on all six servers of the catalog unless `--mcp` said otherwise. `github` and `sentry` fail until they have a token. Switch off the ones you do not use in `.squadai/project.json`:

```json
{
  "mcp": {
    "sentry": { "enabled": false }
  }
}
```

Keep the other keys of the entry as they are, and run `squadai apply`. It takes the server out of every agent's config.

**Adding a custom MCP server**

Add the server to `.squadai/project.json`:

```json
{
  "mcp": {
    "my-server": {
      "type": "local",
      "command": ["node", "path/to/server.js"],
      "enabled": true
    }
  }
}
```

Then run `squadai apply` to write it to all detected agents.

---

## Policy Issues

**"Policy violation" appears in plan output**

A user or project config value conflicts with a locked policy field. The policy value wins. No action is required unless the policy itself needs updating. To inspect which fields are locked, view `.squadai/policy.json`.

**`squadai validate-policy` reports lock consistency errors**

Every field in the `"locked"` array must have a matching value in `"required"`. Add the missing required entry or remove the lock:

```sh
$ squadai validate-policy
Policy validation found 1 issue:
  1. locked field "adapters.cursor.enabled" has no corresponding required value
```

Fix by adding `"adapters": { "cursor": { "enabled": true } }` to the `"required"` block, or by removing `"adapters.cursor.enabled"` from `"locked"`.

**Policy file in the wrong location**

Policy must be at `.squadai/policy.json` (project root, relative to where you run `squadai`). It is not read from the user config directory.

---

## Doctor Command

`squadai doctor` runs a comprehensive set of checks and is the fastest way to diagnose most problems:

```sh
squadai doctor
```

Useful flags:

| Flag | Description |
|------|-------------|
| `--fix` | Attempt to auto-repair detected issues |
| `--json` | Machine-readable output |
| `--verbose` | Show details for passing checks too |
| `--category=<name>` | Run only checks in a specific category |
| `--check=<name>` | Run only a specific named check |

If `doctor --fix` cannot resolve an issue, it prints the manual steps needed.

---

## Plugins

**A plugin is not being installed**

SquadAI declares Claude Code plugins in the project's `.claude/settings.json` (`enabledPlugins`, plus `extraKnownMarketplaces` for a declared `marketplace`). Claude Code installs them. A declaration is skipped when:

1. **Supported agents:** `claude-code` is not in its `supported_agents`.
2. **Methodology exclusion:** the `superpowers` plugin is excluded when methodology is `tdd`.
3. **Component disabled:** `"components": { "plugins": { "enabled": true } }` is not set.

Run `squadai plan` to see the settings change apply would make. If the entry is in `.claude/settings.json` but Claude Code does not load the plugin, accept the folder trust prompt (Claude Code ignores project marketplaces in untrusted folders) and run `claude plugin install <plugin>@<marketplace> --scope project`. See [How apply writes plugins](v2-guide.md#how-apply-writes-plugins).

**apply reports a conflict on `enabledPlugins.<id>`**

You already set that plugin to a different value (usually `false`) by hand. SquadAI does not overwrite entries it did not write. Remove your entry, or drop the declaration from `project.json`.

---

## Skills

**Skills are missing after apply**

Confirm the `skills` component is enabled in `project.json` and re-run apply:

```sh
squadai apply
```

Skills are written to `.agents/skills/`, plus `.claude/skills/` when Claude Code is enabled. Check that the target agent is detected.

**Installing community skills**

The `find-skills` skill (installed during `init`) enables your agent to discover and install skills from the community registry:

```sh
# Ask your agent to run:
npx skills find <topic>
npx skills install <skill-name>
```

Node.js is required.

---

## Remove / Uninstall

**`squadai remove` exits with an error without `--force`**

The `--force` flag is required to prevent accidental removal:

```sh
squadai remove --force
```

Use `--dry-run` first to preview what will be removed:

```sh
squadai remove --force --dry-run
```

**Shared files (e.g., `CLAUDE.md`) still contain SquadAI content after remove**

`remove` strips `<!-- squadai:... -->` marker blocks from shared files. If a marker block was manually malformed or the closing tag is missing, the stripping may not work correctly. Edit the file manually to remove the block, or restore to a pre-apply backup:

```sh
squadai backup list
squadai restore <backup-id>
```

**`apply` says "leave ... alone: it is a link that leads out of the project"**

SquadAI writes through a symbolic link when the link is in your home folder, or when it leads to a place in the same project. A link in the project that leads out of it is left alone, because a cloned repository could use one to change files in your home. `verify` fails until you replace the link with a real file or folder, or switch off the tool that needs it.

The same happens with a link that leads in a circle, into a folder that does not exist, or into a read-only folder such as a Nix store. `restore` follows the same rule. A backup from an older version that does not say which project it is from is restored without following any link.

If an older version wrote through such a link, `remove` lists what stays behind it and keeps `.squadai`. Replace the link with the folder it leads to, then run `squadai remove --force` again.

**My OpenCode permission rules stopped working after apply**

OpenCode applies the last rule that matches, so the order of the rules in `opencode.json` decides. Older SquadAI releases sorted them alphabetically. SquadAI now keeps your order, but it cannot tell how an already sorted file looked before. Move your rules back by hand, or copy them from an old backup (`squadai backup list`).

SquadAI also adds its own rules to `bash` and `read`. Each goes right after your last rule there that covers the same commands or paths, so it applies after a broad `"*": "allow"`, while a narrower rule of yours further down still wins. SquadAI leaves a rule out if that section already has it, if a `deny` of yours already covers it, or if it would weaken a `deny` in the file. Where rules are added, a single word such as `"bash": "ask"` becomes `"bash": {"*": "ask"}`, which means the same. SquadAI adds no rule that would turn on a tool you switch off under `tools`, such as `"bash": false`, and takes out those it added before once everything they cover is forbidden without them. When you also have rules of your own for that tool, SquadAI's earlier ones usually stay, because OpenCode 1 does not read the switch then.

The rules of a role come after the ones for all roles. SquadAI's own roles in `.opencode/agents` only name the tools they do without, so your rules for all roles hold in them too.

OpenCode 2 calls `bash` `shell` and reads both names. OpenCode 1 reads only `bash`. If your file has a `shell` section, SquadAI adds its rules to both, so they work in either version. If you add `shell` after the first `apply`, delete the `_squadai_permissions` line (and the comma before it, if it was the last one) and run `apply` again. SquadAI does not add rules to a file that still has that line. OpenCode 2 also reads `write`, `patch` and `apply_patch` as `edit`, and `task` as `subagent`. If your team renames a tool under `permission` in `project.json` after an upgrade from v0.11.0 or older, `apply` cannot tell whether the rules under the old name are yours and asks first. Inside a role it can keep both without a question and name the old rules. Those still count in OpenCode 2 until you delete them.

Your order can still switch SquadAI's rules off, or the other way round:

- A `"*": "allow"` further down than SquadAI's rules overrides them. This happens when `"*"` sits directly under `permission`, after `bash` or `read`, or when one of these rules was already in your file above it. Write it first.
- Put an exception such as `"*.env.example": "allow"` inside `read`, below SquadAI's rules. Above them it has no effect, and `apply` does not move it. Under a top-level `"*"` that comes before `read`, SquadAI's `deny` for `.env*` applies later and wins.
- OpenCode compares a rule under `read` with the path from the project folder on, such as `.env.example` or `api/.env.example`. A rule that starts with `./` matches no file, and `**/` needs a folder in front. That is why SquadAI has each of its rules twice: `.env*` and `**/.env*`, `secrets/**` and `**/secrets/**`, `.aws/credentials` and `**/.aws/credentials`, `.ssh/id_*` and `**/.ssh/id_*`. An exception that starts with `*`, such as `"*.env.example": "allow"`, holds in every folder. Write it without `./`, also when an older SquadAI release had `./.env*` there: `apply` replaces that rule. It leaves rules of yours under `read` that start with `./` as they are, and says that they match no file.
- The rules under `read` are for OpenCode's `read` tool. Its `grep` tool and commands in the shell can still print lines of the same files.
- With both `bash` and `shell` in the file, put your exceptions in the one that comes last. OpenCode 2 reads SquadAI's rules there after everything in the first one.
- OpenCode reads your global `opencode.json`, and those in the folders above, before the project's. `apply` asks in its review before SquadAI's rules take the place of a stricter one there, as in the next entry. It does not ask about rules that `project.json` sets, so repeat a `deny` that has to hold in the project file.

**apply left SquadAI's permission rules out of opencode.json (E-601)**

One of your other OpenCode files, mostly `~/.config/opencode/opencode.json`, has a stricter rule than SquadAI, such as `"bash": "deny"`. With SquadAI's rules in the project, which OpenCode reads later, it would no longer follow yours for everything. `apply` writes everything else, names an example for each way in which OpenCode would be less strict, with its file, and exits 6 until you decide:

- To let SquadAI's rules in, run `squadai apply` in a terminal, open `opencode.json` in the review, press `o` and confirm. The rules are then in the file, and `apply` does not ask again as long as they stay there. No flag says yes for you, not even `--overwrite-unmanaged`.
- To go without SquadAI's permission rules, set `"enabled": false` for `permissions` under `components` in `.squadai/project.json`. This holds for everybody on the project and for every tool, so Claude Code no longer gets SquadAI's rules either. SquadAI leaves the rules that are already in `opencode.json`, so delete the ones that the message lists there as well. The list can have a rule that you wrote yourself, when it is the same as one of SquadAI's. Keep it if you want it. Take a section such as `bash` out as a whole when none of its rules is yours: OpenCode 1 allows every command with an empty `"bash": {}`.
- To make your rule one of the project, open the project's `opencode.json`. First delete each of SquadAI's rules that yours covers, such as `"rm -rf /*"` for `"rm *": "deny"`, because one below yours still counts. Then put your rule under `permission` and run `squadai apply` again. SquadAI does not add what a `deny` of the project covers. Like every rule there, it holds for everybody on the project, and can take the place of a stricter one in their own files. In OpenCode 1 this does not help for a rule that meets one of SquadAI's without covering all of it, such as `"git rebase -i*"` or `"*sudo*"`, because a pattern keeps the place that it has in your global file. `apply` then asks again.

Do one of these before you commit. Until then the project's `opencode.json` lacks SquadAI's rules. `squadai verify` then exits 2 for you, and `squadai verify --ci` fails for everybody.

A global `"bash": "ask"` or `"read": "ask"` is a special case. OpenCode 1 drops such a single word, also `"deny"`, as soon as the project has any rules for the same tool, and then allows almost everything that they do not name. Written as a list in your global file, such as `"bash": {"*": "ask"}`, it stays, and SquadAI's rules can go in without a question. For `"deny"` the question stays, because SquadAI's rules ask. The list counts in all your projects. In OpenCode 1 its `"*"` comes before every other rule of a project, so where a project has `"ls *": "allow"` above its own `"*": "deny"`, `ls` is allowed from then on. Delete such a rule there if you do not want it.

When a file is not valid JSON, cannot be read, is larger than 1 MB, or has `{env:NAME}` or `{file:path}` in its rules or where they can change them, such as outside quotes, SquadAI cannot compare. It then names that file instead of a rule, and asks to be safe.

When you take a setting such as `"bash": {"*": "ask"}` for OpenCode out of `project.json`, SquadAI's rules can be what is left in the project's `opencode.json`, and be looser than your own file. `apply` then leaves the settings and rules in that file as they are and exits 6 until you confirm in the review, put the setting back or go without SquadAI's rules.

When the project already has all of SquadAI's rules, for example because a teammate let them in, `apply` does not ask you. `squadai verify` then warns (`permissions-weaken-another-file`), names examples of your rules and lists what to delete if the project should go without SquadAI's. When one of SquadAI's rules is missing from the project and would weaken yours, `apply` asks before it adds it.

SquadAI looks at `opencode.json` and `opencode.jsonc` in OpenCode's config folder, `~/.opencode`, the project, the folders above it and their `.opencode` folders, and at `config.json` in the config folder. An old file there that is only called `config` counts as one that it cannot compare, until OpenCode 1 has started once and turned it into `config.json`. Delete it if you no longer use OpenCode 1. OpenCode 1 stops at the root of the Git repository, so SquadAI asks Git for it when there is such a file further up. It does not see rules that OpenCode gets from `OPENCODE_CONFIG`, `OPENCODE_CONFIG_DIR`, `OPENCODE_CONFIG_CONTENT`, `OPENCODE_PERMISSION`, a managed configuration or a server, and it asks even when `OPENCODE_DISABLE_PROJECT_CONFIG` is set.

It does not look into folders below the project either. When such a folder has an `opencode.json` with exactly one of SquadAI's patterns below its own `"*"`, such as `"*": "allow"` and then `"rm -rf /*": "deny"`, OpenCode 1 lets the `"*"` decide there, because the pattern keeps the earlier place that it has in the project's file. Use another pattern in that folder, such as `"rm *": "deny"`.

**OpenCode ends a session with "Unexpected server error"**

Roles made with 0.11.1 or earlier name a Claude model from Anthropic, and OpenCode 1 cannot start such a role without an Anthropic account. Update SquadAI and run `squadai apply`. The roles then use the model of your session, and `apply` lists each one with the model it had.

If the output says that a role stays as you have it, the role still names its old model. This happens after 0.9.0 and 0.10.0 when you named a model of another provider in `project.json` or `models.json` before the update. If you changed nothing else in that file, delete it and run `squadai apply` again.

**A permission rule of mine is gone after remove**

`remove` takes out only the entries SquadAI added to `permissions` (`.claude/settings.json`), `permission` (`opencode.json`) and `files.readonlyInclude` (`.vscode/settings.json`), and keeps your own. A project applied with an older SquadAI release has no record of which entries SquadAI added (its `.squadai/managed.json` has no `managed_paths` for the file). For those projects, `remove` strips every entry that matches one of SquadAI's exactly, same rule and same value, and keeps the rest. A rule you wrote that is identical to one of SquadAI's is removed with it, and re-running apply first does not change that. Restore it from the backup `remove` reports:

```sh
squadai restore <backup-id>
```

**The `.squadai/` directory was not removed**

`remove` intentionally leaves the `.squadai/` config directory in place. It only removes generated output files. To fully clean up, delete the config directory manually:

```sh
rm -rf .squadai/
```

---

## Still stuck?

Run `squadai doctor --verbose` for a full diagnostic report. For architecture details, see [`docs/architecture.md`](architecture.md). For backup and recovery procedures, see [`docs/recovery.md`](recovery.md).
