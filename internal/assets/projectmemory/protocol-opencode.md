## Project Memory Protocol

`docs/memory/` is this project's indexed memory store for decisions, learnings,
and incidents. Use it as follows:

**Before any research, planning, or implementation task:**
Run `squadai memory search "<query>"` for relevant prior decisions, ADRs,
runbooks, or context. Pass findings as context to other agents.

**After any non-trivial task:**
Run `squadai memory add "<note>"` to capture decisions and learnings. Notes
land in `docs/memory/_inbox/` as drafts; the user runs `squadai memory promote`
to accept them.

**After manual edits under `docs/memory/`:**
Run `squadai memory reindex` to keep the search index current.
