# A backtest with the answers held out

These three fictional cases exercise the input boundary for a backtest. They need no
network, model or tracker. The files under [cases](cases/) are snapshots of what was
known when each question was asked. Only the scorer reads [decisions.json](decisions.json).

| Case | What it tests |
| --- | --- |
| [Export](cases/export.case.json) | A fixed choice about work that can proceed with local fixtures. |
| [Rollout](cases/rollout.case.json) | The same blocker, with a different revision and evidence requirement. |
| [Retention](cases/retention.case.json) | A free-text answer followed by reopened work. |

From the repository root, run the fixture check with `go test ./internal/decisions`.
This tests the data and matching rules. It makes no runner calls.

## Reading a recorded decision

Pass the scorer's input to `decisions.Read` or `decisions.Parse`. After assessing a
`format.Case`, call `set.Lookup(c)` with that same snapshot. The key is the exact
combination of scope, case ID and revision. An omitted scope matches only an omitted
scope. Order, file names and shared blocker keys never select an answer.

A missing match returns `decisions.ErrNotFound`. Count that case as unscored. A bad
option, mismatched answer type or impossible timing is a case error. A duplicate key
makes the entire file ambiguous, so parsing fails.

## Decisions v1

The [schema](../../schemas/decisions.schema.json) describes one JSON object with
`schema_version` set to `v1` and a `decisions` array. The file limit is 4 MiB.

- Each entry names `case_id`, `case_revision`, optional `scope`, `source` (`human` or
  `automatic`) and an RFC 3339 `decided_at`. A decision cannot predate the case's `asked_at`.
- Supply exactly one of `option_id` for a fixed choice or `answer` for free text.
  The option ID must be present on the matching revision.
- A human decision may include an opaque `asked_person_id` and an observed `human_wait`
  as a nonnegative Go duration such as `3m`. When both timestamps are known, the wait must
  fit between them. Use `0s` only for a measured zero. Omit unknown waits. Automatic
  decisions omit both fields and have no applicable human wait.
- The optional `outcome` is `clean`, `reopened`, `reverted`, `rolled_back` or `unknown`.
  An omitted outcome means `unknown`.

Keep the decision file, scorer and later evidence outside the runner's working directory
and access scope. A directory layout alone cannot restrict a process. Real decisions
may contain private text. Keep them out of source control, prompts and telemetry.
