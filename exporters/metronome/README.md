# Metronome tracker export

`exporters/metronome` and `cmd/dramaturg-metronome-export` turn a Metronome event log into
held-out Dramaturg `case` files and a separate `decisions.json` file for `dramaturg backtest`.

The exporter lives outside Dramaturg's core packages. The core `dramaturg` binary does not
import this package and opens no network connections.

## What it exports

- One `plan_approval` case (`approve` or `send_back`) for each decided plan or plan-amendment
  proposal. Automatic approvals from a workstream's plan gate are recorded with
  `source: "automatic"` and no human wait time.
- One `ask_<kind>` case for each ask answered by a person (or automatically accepted for
  deploy retry with `source: "automatic"` and no human wait time), including human refine
  confirmations accepted or sent back through the tracker CLI. Timed-out, open and
  superseded asks are skipped.
- As-of isolation: each `*.case.json` snapshot contains only state that existed at the
  sequence number when the question was asked — never later edits, reviews, policy changes,
  deploy reports or answers. The chosen answer, who was asked (recorded as an opaque
  per-export HMAC-SHA256 `person-...` digest), observed `human_wait` and later follow-up
  `outcome` (`clean`, `reopened`, `reverted` or `unknown`) are written only to the separate
  `--decisions-out` file.

## Stable evidence roles

Each exported case populates `evidence` using stable `id` values per role (present with a
non-empty `summary` whenever that role exists as of the ask; roles with no as-of material
are omitted, unset workstream settings that can inherit from static server configuration
(`plan_gate`, `merge.auto_tiers`, `release.claim_tiers`, `release.deploy`) are marked
`unknown (inherited from instance defaults)` when they govern the question's stage and left
out when unset on unrelated stages, built-in-only settings such as `stages` report their
built-in default when unoverridden, and oversized summaries end with an explicit
`[shortened: ...]` notice):

| `evidence[].id` | As-of contents |
| --- | --- |
| `item` | Item title, intent, details, acceptance criteria, labels, dependencies, rollout plan and latest item-stage run note |
| `tier-policy` | Workstream stages, stage skip rules, plan gate, refine/rank confirmation tiers, auto-merge tiers, release/deploy settings and item tier state |
| `refinement` | Latest refine verdict (`go`, `no_go`, `not_yet`), reported tier, reason, proposed criteria and evidence links |
| `proposal` | Pending plan or plan-amendment slices, dependencies and assumed planning decisions |
| `plan` | Active approved plan slices, slice statuses, confirmed tier and answered or overridden decisions |
| `slice` | Target slice specification, status, branch and latest execution run heartbeat or give-up note |
| `review` | Pull request state, green or failing required checks, approval state, review comments and reviewer summary notes |
| `deploy` | Latest deploy verdict, build, summary, adapter ask, failure repeat count, evidence links and suggested follow-ups |
| `release` | Latest release report outcome, summary, failure reason, evidence link and planned-release status |
| `history` | Prior plan/amend/refine send-backs and prior answered asks recorded strictly before the ask |
| `code-host` | Opt-in (`--github` / `--github-api`): referenced issue/PR comments and reviews created and unedited as of `asked_at`, pre-question PR merge commits, and commit-containment (`compare`) results |

## Opt-in as-of code-host evidence

Pass `--github` (or `--github-api URL`) and set `GITHUB_TOKEN` (or `--github-token-env NAME`)
to enrich exported cases with read-only `GET` responses from the code host as of each
question's `asked_at` timestamp:

- Issue comments, pull request reviews and pull request diff comments created after `asked_at`
  or edited after `asked_at` (`updated_at > asked_at`) are omitted.
- Pull request merge commits are included only when `merged_at < asked_at`.
- Immutable hex commit comparisons (`compare/<base>...<head>`) report whether `<head>`
  contains `<base>`.
- `--redact` replaces `Label`, `Ref` and `Summary` on `code-host` with HMAC-SHA256
  placeholders.

## Export from a Metronome event API

Provide a read-only bearer token through `METRONOME_TOKEN` (or name another variable with
`--token-env`). The exporter issues `GET /v1/events` requests only, refuses HTTP redirects,
and refuses to send a bearer token over cleartext `http://` to non-loopback hosts.

```sh
export METRONOME_TOKEN="..."
go run ./cmd/dramaturg-metronome-export \
  --url https://metronome.example.com \
  --workstream acme \
  --cases-dir /tmp/acme-backtest/cases \
  --decisions-out /tmp/acme-backtest/decisions.json
```

## Export from a saved event file or redact for sharing

You can also export from a saved `/v1/events` JSON file without network access. Pass
`--redact` to replace free-text fields, references, workstream names and identifiers with
HMAC-SHA256 placeholders. By default each export generates a fresh random 32-byte HMAC key,
so case-to-decision links and per-person digests match within that export while differing on
every run. Pass `--key-env NAME` to supply a secret HMAC key from an environment variable when
you want repeatable digests across re-exports:

```sh
go run ./cmd/dramaturg-metronome-export \
  --events events.json \
  --workstream acme \
  --redact \
  --cases-dir /tmp/acme-shared/cases \
  --decisions-out /tmp/acme-shared/decisions.json
```

Keep unredacted exports and `--decisions-out` outside source control and outside any
assessment runner's working directory.
