## Project Memory Protocol

`docs/memory/` is this project's persistent, indexed memory store for
decisions, learnings, and incidents. It is shared by every agent working in
this repository. Use it.

**Search first.** Before any research, planning, or implementation task, run
`squadai memory search "<query>"` and pass the findings as context.
Never skip the search before architecture or API decisions.

**Capture as you go.** After a decision, fix, or discovery, run
`squadai memory add "<note>"`. Notes land in `docs/memory/_inbox/` as drafts
until promoted.

**Housekeeping.** Run `squadai memory promote` periodically to graduate inbox
drafts into permanent topic folders, and `squadai memory reindex` after manual
edits under `docs/memory/` to keep the search index current.
