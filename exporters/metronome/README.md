# Metronome tracker export

`exporters/metronome` and `cmd/dramaturg-metronome-export` turn a Metronome event log into
held-out Dramaturg `case` files and a separate `decisions.json` file for `dramaturg backtest`.

The exporter lives outside Dramaturg's core packages. The core `dramaturg` binary does not
import this package and opens no network connections.

## What it exports

- One `plan_approval` case for each decided plan or plan-amendment proposal: `approve` and
  `send_back` when the tracker allows declining the proposal, or `approve` alone for
  backlog-authored plan proposals that the tracker refuses to send back (`plan_proposed`
  with `source: "backlog"` and no `run_id`, legacy `plan_started` + `plan_proposed`
  auto-proposals of the item's non-imported slices, or any plan proposal — including a hand
  replacement — on an unstarted item whose backlog slices are non-empty and not all imported
  via `source_ref`; plan amendments, started items and imported child-item plans keep both
  options). Because affected cases keep their `seq-<proposal_seq>` `case_revision` while
  changing `options` and `case_digest`, attachments recorded against an older two-option
  export read as stale (`invalid_advice` when scored): reassess open affected cases after
  upgrading, and keep an in-flight pilot pinned to one exporter build across its polls and
  resolved cohort export. When posting advice to a Metronome recommendation endpoint, map
  Dramaturg's `send_back` option ID to the host's `send-back` choice. Automatic approvals
  from a workstream's plan gate are recorded with `source: "automatic"` and no human wait
  time.
- One `ask_<kind>` case for each ask answered by a person or settled by policy,
  including automatic deploy retries and human refine
  confirmations accepted or sent back through the tracker CLI. Timed-out, open and
  superseded asks are skipped.
- As-of isolation: each `*.case.json` snapshot contains only state that existed at the
  sequence number when the question was asked — never later edits, reviews, policy changes,
  deploy reports or answers. The chosen answer, who was asked (recorded as an opaque
  per-export HMAC-SHA256 `person-...` digest), observed gross `human_wait`, documented
  `holds` (`[{"since", "until"}]` from `flow_wait_annotated` / `flow_wait_cleared` clipped
  to `[asked_at, decided_at]`, with no free-text reason or author) and later follow-up
  `outcome` (`clean`, `reopened`, `reverted` or `unknown`) are written only to the separate
  `--decisions-out` file.

## Who settled an ask

When a host records routing, the decision keeps two independent fields from
`flag_resolved`. The host can settle an ask locally or through a router
(`resolved_via`), and a person or a policy can settle it (`resolved_by`).

| Settlement | Decision in the export |
| --- | --- |
| Local person | `source` is `human`. The recipient remains in `asked_person_id`. |
| Routed person | `source` is `human`. The recipient remains in `asked_person_id` for matching advice. The routed answerer gets a separate opaque `answered_person_id` when known. |
| Policy, local or routed | `source` is `automatic` and `resolved_by` is `policy`. The answer is retained without person IDs, human wait or holds. |

The same identifier settings apply to both people. The export omits the raw answerer,
verification text and handoff ID. An unnamed routed answerer stays unknown. Only the
resolution determines attribution. An attempted route can still end in a local answer.
No routing fields enter the case or the prompt.

A receipt can still show that the original recipient saw the advice. For an explicit
response to count as theirs, the event carrying it must have no routing markers or say
`resolved_via: local` and `resolved_by: person` with no `routed_answerer`. This check
also applies when a separate event records a plan decision and the flag simply closes.
See [reporting](../../docs/report.md#routed-decisions).

Events without the markers retain their existing format. Upgrade the reader before
exporting routed work, since older strict readers reject the additional fields.
Re-export and score into a fresh results directory if an older exporter read routed events.

If you see `inconsistent routing markers on flag resolution`, check the decision sequence
in the error against the host log. A new `resolved_via` or `resolved_by` value requires
a Dramaturg update that understands it. If the markers contradict each other, check the
host that produced them. Keep the markers intact when retrying. Removing them can give
the original recipient credit for someone else's decision.

The exporter stops before writing results if an affected decision passes the workstream
and date filters. Other workstreams, unaffected date ranges and `--pending` snapshots
can still export. Adding `--responses-out` in either mode checks the selected workstream's
entire decision history because the response file ignores the date filters.

## Refresh after a refinement is sent back

`refine_sent_back` clears the refinement and leaves the item in `refining`. Once there
is no active refinement run, pending refinement or open item flag, intake can refresh the
title, intent, details, source criteria and labels. The next question sees the refreshed
text and keeps the existing dependencies (`after`) and linked pull requests (`prs`).

Metronome [omits both lists from this refresh](https://github.com/playlist-tech/metronome/blob/52689d212135b96014c244379c6fb5c88a1df1d6/internal/flow/commands.go#L534-L543).
Even if a recorded `item_updated` supplies them, [replay stops before applying either list](https://github.com/playlist-tech/metronome/blob/52689d212135b96014c244379c6fb5c88a1df1d6/internal/flow/events.go#L861-L886).
For a ready item, an update replaces both lists and omission clears them.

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
| `related-items` | Opt-in (`--related-items`): bounded same-workstream sibling items linked by explicit structured edges (`after`, `slice_after`, `depended_on_by`, `shared_pr`, `shared_ref`, `shared_label`, `shared_repo`) as of the question cutoff, with link-source attribution and explicit gaps |
| `code-host` | Opt-in (`--github` / `--github-api`): referenced issue/PR comments and reviews created and unedited as of `asked_at`, pre-question PR merge commits, and commit-containment (`compare`) results |

## Opt-in as-of code-host evidence

Pass `--github-repo OWNER/REPO` (repeatable; implies `--github`; optionally combine with
`--github-api URL`, `--github-timeout DURATION` default `15s` per request, and
`--github-total-timeout DURATION` default `2m` overall enrichment budget) and set
`GITHUB_TOKEN` (or `--github-token-env NAME`) to enrich exported cases with read-only `GET`
responses from the code host as of each question's `asked_at` timestamp:

- Lookups are strictly restricted to the operator-supplied `--github-repo OWNER/REPO`
  allow-list (`CodeHostOptions.AllowedRepos`). Event payload fields (`item.ref`, `item.prs`,
  `slice.repo`, `title`, `question`, etc.) can never widen repository scope; references outside
  `AllowedRepos` are never queried and are counted in `code_host_out_of_scope`.
- When a repository was renamed or transferred after historical questions were recorded, pass
  repeatable `--github-repo-alias OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO` alongside
  `--github-repo NEW_OWNER/NEW_REPO`. Mappings resolve historical code-host lookups and commit
  comparisons against `NEW_OWNER/NEW_REPO` before scope checks, deduplication and caching while
  leaving the exported case ID, revision, question text, tracker evidence roles and decision
  untouched. Aliases are explicit operator assertions rather than inferred from HTTP `3xx`
  redirects (which remain refused, including on mapped destinations); do not alias an old name
  that was later reused by a different repository.
- Issue comments and pull request diff comments created after `asked_at` or lacking a verified
  `updated_at <= asked_at` are omitted. Inline diff comments attached to a parent review whose
  `submitted_at` is missing, `PENDING` or after `asked_at` are omitted. Pull request review
  summary prose is included only when a verified `updated_at <= asked_at` is present; when the
  code host omits review `updated_at`, review summary text is suppressed and marked omitted.
- Pull request merge commits are included only when `merged_at < asked_at`.
- When the question has fractional seconds, a code-host timestamp recorded only to
  the second must be in an earlier UTC second. For a question at `10:04:00.5Z`,
  `10:04:00Z` is ambiguous and omitted. A timestamp of `10:04:00.4Z` is precise enough
  to include. Each later question evaluates the same evidence against its own time.
- Immutable hex commit comparisons (`compare/<base>...<head>`) report whether `<head>`
  contains `<base>` at the top of the `code-host` role ahead of comment prose, and report
  `containment unknown` if the compare payload is incomplete or inconsistent.
- Non-401 per-target errors (refused redirects, per-request timeouts, rate limits, 404s, 5xx),
  paginated thread caps (marked only when `Link` `rel="next"` remains after 10 pages), and
  per-case 16-reference/comparison caps record explicit `Code host gap:` lines on the affected
  case and report counts in `Summary` (`code_host_not_found`, `code_host_unavailable`,
  `code_host_out_of_scope`, `code_host_capped`) without aborting the export.
- `--redact` replaces `Label`, `Ref` and `Summary` on `code-host` with HMAC-SHA256
  placeholders, and fatal error diagnostics omit repository and URL identifiers.

## Export from a Metronome event API

Provide a read-only bearer token through `METRONOME_TOKEN` (or name another variable with
`--token-env`). The exporter issues `GET /v1/events` requests only, refuses HTTP redirects,
and refuses to send a bearer token over cleartext `http://` to non-loopback hosts.

```sh
export METRONOME_TOKEN="..."
go run ./cmd/dramaturg-metronome-export \
  --url https://metronome.example.com \
  --events-cache /tmp/acme-private/events-cache.json \
  --workstream acme \
  --cases-dir /tmp/acme-backtest/cases \
  --decisions-out /tmp/acme-backtest/decisions.json
```

### Incremental HTTP fetches with `--events-cache`

Pass `--events-cache FILE` (`HTTPRequest.EventsCachePath` /
`PendingHTTPRequest.EventsCachePath`, valid only with `--url`) on repeated `--pending` polls
or incremental `--decisions-out` exports to avoid re-downloading the entire `/v1/events`
stream from `seq 1` on every run while still replaying full `1..latest_seq` history:

- When `FILE` does not yet exist, the exporter fetches all pages from the start of the
  stream and atomically writes the validated JSON array via a same-directory temporary file
  and rename with `0600` owner-only permissions (bounded by `MaxTotalEvents` and
  `MaxEventsFileBytes`).
- `FILE` stores a **raw, unredacted local copy of the host `/v1/events` log** (even when
  `--redact` is enabled for the exported cases and decisions). Keep it in a private local
  directory outside source control, outside shared folders and outside any assessment
  runner's working directory, and keep separate cache files per Metronome endpoint and
  credential or access scope (never reuse a cache across tokens whose event payload
  visibility differs). The exporter refuses `--events-cache` paths inside `--cases-dir` (or
  colliding with `--cases-dir`, `--decisions-out` or `--pending-out`) as well as directories
  and symbolic links.
- When `FILE` already exists and ends at `last_seq`, the exporter validates that the cached
  array contains contiguous sequences `1..last_seq` starting at `seq 1` (rejecting partial
  `--after` extracts or sequence holes before making network calls), queries
  `GET /v1/events?after=<last_seq - 1>`, and verifies that the first returned event matches
  the cached anchor at `last_seq` on `(seq, id, type, at, actor, data)`. It appends only
  contiguous new events (`seq == prev_seq + 1`), leaves `FILE` untouched when no new events
  arrived, and produces `*.case.json`, `decisions.json` and `--pending-out` outputs that are
  byte-identical to a fresh uncached `--url` export.
- If a multi-page initial fill or delta download hits a transport timeout or transient HTTP
  `408` / `429` / `5xx` error after verifying earlier contiguous pages, the exporter
  atomically checkpoints the verified contiguous prefix to `FILE` (`0600`) before returning
  the error (writing no export outputs) so retrying resumes from the last saved sequence
  rather than restarting at `seq 1`.
- If the remote stream ended before `last_seq`, skips a sequence number, or its event or
  payload at `last_seq` differs from the cached anchor (for example after a local server
  reset, rewritten history, credential-visibility change or pointing at a different `--url`),
  the exporter fails closed without refetching, rewriting `FILE` or writing output files.
  Delete or rotate `FILE` explicitly when intentionally switching credentials or resetting a
  server.

## Keep output paths separate

Give the event cache, responses, stated reasons and follow-up outcomes their own paths,
outside the cases directory. Each of these files must also be separate from the decisions
file or pending manifest. The exporter checks for identical and nested paths before
fetching events or writing outputs. It resolves symbolic links and ignores letter case
during comparison.

For example, `--decisions-out " decisions.json"` and `--responses-out "./ decisions.json"`
refer to the same file. The leading space belongs to the decisions filename. Use distinct
names such as `--decisions-out decisions.json --responses-out responses.json`.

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

## How long did approved plans wait for a runner?

When a resolved export includes plan approvals, the JSON summary on stdout includes
`plan_claims`. The same workstream, ask and decision cutoffs apply. For example, to
inspect the wait after human approvals in one workstream, run

```sh
go run ./cmd/dramaturg-metronome-export \
  --events events.json --workstream acme --cases-dir cases --decisions-out decisions.json \
  | jq '.plan_claims.human'
```

Each of `human` and `automatic` counts one `approved` per approved plan revision.
Amendments and declines are excluded. The following counts sum to `approved`.

- `claimed` counts plans with a `slice_claimed` event for an original slice. The first
  matching event in sequence wins, even when several slices run or a runner retries.
- `no_claim_observed` means the log shows no pickup during that revision. A plan can
  still be waiting, or it may have been sent back, amended or closed before pickup.
- `unknown` covers missing or inconsistent approval links (one numbered slice ID per
  proposed slice, such as `I1.1` and `I1.2`) and first claims dated before approval.

Only `claimed` plans contribute to `proposal_to_claim` and `approval_to_claim`.
Both give `median_seconds` and nearest-rank `p90_seconds`, including measured zeros.
Both are absent when there are no observations. A claim records pickup. The elapsed
time includes queueing and dependencies, and cannot establish completion or time
saved by advice. Check the unobserved count before comparing recent cohorts.

Case and decision files and pending exports are unchanged. Consumers that validate
every summary field should allow the optional `plan_claims` object.

## Write the host responses file with `--responses-out`

`dramaturg report --responses` needs a [host responses file](../../docs/responses.md): which
recommendations the host displayed to the person they were prepared for. Add
`--responses-out FILE` to either export to write it from the same event log. Without the
flag nothing changes. The file must not exist. It cannot be, contain or sit inside the cases
directory, another output of the same run or the events cache; the check ignores letter
case and runs before any event is fetched.

```sh
go run ./cmd/dramaturg-metronome-export \
  --events events.json --cases-dir cases --decisions-out decisions.json \
  --responses-out responses.json
dramaturg validate --responses responses.json
```

The file has one row for each `recommendation_attached` event that carries a choice or an
answer. It covers every recommendation in the `--workstream` filter. `--asked-since`,
`--decided-since` and `--as-of` do not narrow it.

- The scope, case and revision are the ones this exporter gives the ask the recommendation
  was attached to. The recommendation's `integrity` document must name the same three and a
  `run_id`, as an assessment attachment does. The `run_id` becomes the row's
  `recommendation_id`, and the file sets `id_source` to `run_id`. The host stores the
  integrity document as given, so only a `run_id` in the shape Dramaturg generates
  (`run-` and 24 to 64 lowercase hexadecimal characters) is accepted. Use the same `--redact`
  setting and the same `--key-env` key as the export the advice was prepared from. `--redact`
  without `--key-env` makes a new key on every run, so every row is counted as
  `identity_mismatch` and none is written. Without a stable key the asked person's
  identifier also changes between exports, so recorded advice cannot be matched to the
  original recipient.
- `shown_at` is the earliest `render_receipt` time for that recommendation, on any
  surface, whose recipient is the owner the recommendation was prepared for. A display to
  anyone else is counted and never sets it. Neither does the workstream's recommendation
  mode or a delivered message.
- Earlier recommendations for an ask are `superseded`. The latest is `decided` when this
  exporter writes a decision for the ask, `open` when the ask is still pending, and
  `closed_without_decision` when the ask timed out or was closed without an answer.
  A decision that happens to match the recommendation is not a response.
- `response` and `responded_at` are written only when the ask's first `flag_resolved`
  event carries a `recommendation_response` of `accepted_unchanged`, `edited` or `rejected`
  for the ask's latest recommendation, the ask was decided, and an earlier event in the log
  displayed that recommendation to its owner at or before the resolution time.
  `responded_at` is the resolution time. A later resolution event for the same ask, or a
  display recorded after the resolution, changes nothing. A log from a Metronome version
  that does not record responses has none, and none is inferred. The stated reason for a
  response is not copied.
- The file holds no person identifiers, recommendation text or reasons.

The run's summary gains a `responses` object. `written` counts the rows and `responded`
counts the rows that carry a response. The other counts are recommendations, displays and
recorded responses the file leaves out:

| Count | Left out because |
| --- | --- |
| `abstained` | the recommendation is an abstention |
| `no_choice_or_answer` | the event carries no choice, no answer and no abstention |
| `no_integrity` | the integrity document is missing, unreadable, lacks one of the four fields or carries a `run_id` in another shape |
| `identity_mismatch` | the integrity document names a different scope, case or revision |
| `ask_not_exported` | this exporter builds no case for the ask, such as a plan dropped before a decision |
| `repeated_run_id` | a later recommendation for the same ask carries the same `run_id` |
| `displays_to_others` | the display went to someone other than the owner |
| `displays_unplaced` | the display names a recommendation that is not in the event log for that ask |
| `responses_unrecognized` | the recorded response is not one of the three values |
| `responses_excluded` | the response carries routing markers that do not identify a local person |
| `responses_unplaced` | the recorded response names a recommendation that is replaced, unknown or attached to another ask, or the ask has no decision |
| `responses_without_display` | no earlier event displayed the recommendation to its owner at or before the resolution |

With `--workstream`, `displays_unplaced` and `responses_unplaced` leave out events whose ask
belongs to another workstream. An event whose ask is in no workstream this exporter can
place is still counted.

## Write the stated reasons file with `--reasons-out`

`dramaturg lessons --runner ... --reasons` accepts a
[stated reasons file](../../docs/lessons.md#draft-the-preference-with-a-runner) explaining why
a person chose differently from the advice on fixed-option decisions. Add `--reasons-out FILE`
(`Options.ReasonsPath`) to a resolved export to write it from the same event log alongside
`--decisions-out`:

```sh
go run ./cmd/dramaturg-metronome-export \
  --events events.json --cases-dir cases --decisions-out decisions.json \
  --reasons-out reasons.json
```

- Writes one `{scope, case_id, case_revision, reason}` row for each in-cohort human proposal
  decline (`plan_declined` and `amend_declined`) carrying a non-blank `reason`, matching the
  exported cohort filtered by `--workstream`, `--asked-since` and `--decided-since`.
- Free-text ask answers are already stored in `decisions.json` (`answer`) and automatic
  decisions are not human rationales, so neither is duplicated into `reasons.json`.
- Control characters are sanitized and reasons exceeding the 4,000-rune schema limit are
  shortened on a UTF-8 rune boundary with a trailing `…`.
- Because decline reasons are raw human prose intended for private lesson drafting, the file
  is created with `0600` owner-only permissions, must not already exist or overlap any other
  output or cache path, and is refused when `--redact` or `--pending` is set. Keep
  `reasons.json` private and outside public repositories.
- When `--reasons-out` is set, the export summary includes `reasons` with `written` plus
  optional `declines_without_reason` and `shortened` counts.

## Write the follow-up outcomes file with `--outcomes-out`

`dramaturg report --outcomes` and `dramaturg delegation --outcomes` read a
[decision follow-up file](../../docs/outcomes.md) carrying an explicit `observed_through`
cutoff, a positive `horizon` window and timestamped adverse signals per decision. Add
`--outcomes-out FILE --outcomes-horizon DURATION` (with optional
`--observed-through RFC3339`) to a resolved export to write it from the same event log:

```sh
go run ./cmd/dramaturg-metronome-export \
  --events events.json --cases-dir cases --decisions-out decisions.json \
  --outcomes-out outcomes.json --outcomes-horizon 168h
dramaturg validate --outcomes outcomes.json
```

- `observed_through` defaults to the latest replayed event timestamp for `--events` and
  `max(fetch_completed_utc, latest_event_utc)` for `--url`. An explicit `--observed-through`
  earlier than the latest replayed event or any exported `decided_at` is refused. Because
  complete observation through the cutoff is required, `--outcomes-out` also requires a
  contiguous `1..N` event sequence history and refuses partial extracts or sequence gaps
  before writing any files.
- Writes one `{scope, case_id, case_revision, decided_at, signals}` row for each in-cohort
  item or slice decision that either reached a settled tracker completion event
  (`item_done`, `release_done`, `deploy_recorded` or `planned_release_signed_off`) or
  recorded at least one adverse signal inside `[decided_at, decided_at + horizon]`
  (inclusive), working in both plain and `--redact` modes. Workstream-subject asks without
  item linkage (`unlinked`), unfinished items without an in-window adverse signal
  (`unsettled` — including unfinished items whose only adverse signal occurred after the
  horizon, so a late signal never makes an unsettled window read `clean`) and decisions with
  non-monotonic pre-decision signal timestamps (`timestamp_skew`) are omitted and counted in
  the `outcomes` summary so downstream commands classify them as `unknown` rather than
  `mature and clean` by inactivity.
- When an event carries an additive `outcome_link` (`{kind, source, decision: {ask_id,
  revision, resolution_seq}}`) or is a hand-recorded `outcome_link_recorded` event, the
  exporter attributes the follow-up directly to the named exported decision (matching
  proposal approvals by paired approval `ask_id`, proposal `revision` `seq` and positive
  `resolution_seq`, and ask/sign-off resolutions by `ask_id`,
  `flag_raised.criteria_revision` and positive `resolution_seq`) with the event timestamp
  as `observed_at`, and skips
  item-based signal inference for that event across all decisions. Link kinds `reopened`
  and `fixed_forward` map to `reopened`, `reverted` to `reverted` and `rolled_back` to
  `rolled_back`; each linked event emits its own signal row without deduplicating across
  distinct link events (downstream reports and delegation checks count a decision with one
  or more in-window signals once as adverse). A `reversed` link (such as an amendment
  approval or plan-answer edit superseding an earlier approval) is counted in
  `reversed_links` and never written as an adverse signal; a decision named by an in-window
  `reversed` link that has no in-window adverse signal is omitted from `outcomes.json` and
  counted in `reversed_decisions` so downstream commands read it as `unknown` rather than
  `mature and clean`, whereas a decision with an in-window adverse signal is still written
  as adverse and a `reversed` link after the horizon leaves the window unchanged. Links
  naming a decision outside the exported cohort (or an unexported step such as a
  `plan_decided` edit) are counted in `links_not_exported` (scoped to `--workstream`),
  unrecognized link kinds or sources are counted in `links_unrecognized`, and neither the
  recorder (`by`) nor the `reason` of a hand-recorded link is ever written to the file or
  summary.
- Events without an `outcome_link` (including logs recorded before tracker outcome links
  existed) continue to emit item-based `{kind, observed_at}` signals:
  `plan_sent_back` (on the item's last approved plan), `pr_reopened` (matching host
  `{pr: "owner/repo#number"}` events against explicit `pr_opened` and `pr_adopted`
  references across `repo_renamed`, as well as legacy `{slice_id}` events, without altering
  `*.case.json` or `decisions.json`), `deploy_fix_forward` and `release_fix_forward` as
  `reopened`; `deploy_revert` as `reverted` (excluding the flag that raised the revert or
  fix-forward decision itself). Pre-merge review fix rounds (`rework_*`) are not treated as
  adverse outcomes, and decisions with no adverse events emit `signals: []`. Note that
  `clean` (`signals: []` through the follow-up window) only indicates that none of these
  tracked host events or outcome links was recorded in the log — on workstreams that rarely
  record reopen, revert, rollback or fix-forward events, it reflects the absence of those
  signals rather than independent proof that the decision was right.
- The file is created with `0600` permissions, must not already exist or overlap any other
  output or cache path, and is refused with `--pending`. When `--outcomes-out` is set, the
  export summary includes `outcomes` (`observed_through`, `horizon`, `written`, plus
  optional `signals`, `host_link_signals`, `hand_link_signals`, `inferred_signals`,
  `reversed_links`, `reversed_decisions`, `links_not_exported`, `links_unrecognized`,
  `unlinked`, `unsettled` and `timestamp_skew`).

## Snapshot currently open pending asks for live advice

Pass `--pending` (with `--cases-dir DIR`, optional `--pending-out FILE` and optional
`--as-of RFC3339`, omitting `--decisions-out`) to export only currently open, undecided human
asks (`plan_approval` for open plan or amendment proposals, and `ask_<kind>` for open flags,
excluding auto-approved notices, resolved or timed-out flags, and dropped, shelved or finished
items):

```sh
export METRONOME_TOKEN="..."
export EXPORT_HMAC_KEY="..."
go run ./cmd/dramaturg-metronome-export \
  --url https://metronome.example.com \
  --pending \
  --workstream acme \
  --key-env EXPORT_HMAC_KEY \
  --cases-dir /tmp/acme-live/pending-cases \
  --pending-out /tmp/acme-live/pending.json
```

- Each pending `*.case.json` uses the exact same `(scope, case_id, case_revision,
  decision_kind, options)`, original `asked_at` timestamp and deterministic filename that a
  later resolved export (`--decisions-out`) produces after the person decides, so recorded
  advice attachments join cleanly with resolved decisions during live pilot scoring.
- Unlike historical replay (which freezes state at `asked_at`), `--pending` builds each open
  case's evidence from the latest replayed tracker state and evaluates opt-in `--github`
  code-host lookups as of the snapshot's `as_of` cutoff (`--as-of`, defaulting to the current
  UTC timestamp for `--url --pending` and the latest event timestamp for `--events --pending`,
  rejecting `--as-of` values earlier than the latest replayed event). New review comments,
  check completions, criteria edits or owner reassignments on a still-open ask change the
  pending snapshot or `asked_person_id` so `dramaturg validate --attachment` detects stale
  advice before display. When running an assessment attempt `NAME`, save the assessed pending
  snapshot as `NAME.case.json` beside `NAME.attachment.json` in the attachments directory so
  `dramaturg backtest --attachments` validates the exact snapshot that was assessed while
  joining to the resolved cohort by `(scope, case_id, case_revision, decision_kind, options)`.
  `as_of` itself is written only to `--pending-out`, so repeated polls without a material
  tracker or code-host change produce identical `*.case.json` digests.
- `--pending-out FILE` writes a `dramaturg.metronome.pending.v1` JSON manifest containing
  `as_of` and `seq`-ordered `pending` entries (`scope`, `case_id`, `case_revision`,
  `decision_kind`, `asked_at`, `asked_person_id` as an opaque `person-...` HMAC digest suitable
  for `dramaturg assess --bind-to` and repeatable across polls when `--key-env` is set,
  `case_file`, optional `blocker_key` when the event log links questions to the same shared
  decision — multi-item deploy report or multi-item active deploy flag batches,
  `base_red_raised` base-branch failures, multi-member active `planned_release` `verify`
  sign-offs or an explicit `flag_raised.blocker_key`, emitted as an opaque HMAC digest whenever
  `--redact` is enabled or a key component is not a plain token and omitted otherwise — optional
  `blocked_items` counting active same-workstream items held up by the question or shared
  blocker within the same hold state (including the question's own item when active plus active
  items transitively waiting on it, resolving item `ref` ahead of `item_id`) and omitted on
  workstream-level asks without item context, optional `hold: {"since", "revisit_at"}`
  when a `flow_wait_annotated` hold is in force on the question's slice or parent item at
  `as_of`, optional `holds: [{"since", "until"}]` recording the replayed union of documented
  hold intervals clipped to `[asked_at, as_of]` without altering `*.case.json`, plus `item_id`
  and `flag_id` when `--redact` is off).
- When binding to the pending `asked_person_id`, use the same `--key-env` secret for the
  pending and resolved exports. Pass the opaque ID to `--bind-to`. Keep the secret with
  the exporter. Score with [`backtest --attachments DIR --match-asked-person`](../../docs/recorded-advice.md#check-the-recipient-after-reassignment)
  to catch a change of owner even if no second assessment ran.
- Pass `--asked-since RFC3339` (`Options.AskedSince`) on both `--pending` polls and later
  resolved (`--decisions-out`) exports to bound the cohort to questions asked at or after the
  pilot start timestamp (`asked_at >= asked_since`), or pass `--decided-since RFC3339`
  (`Options.DecidedSince`) on resolved (`--decisions-out`) exports when a pilot begins with
  already-open questions so the scored cohort includes every decision made at or after the pilot
  start (`decided_at >= decided_since`). Both flags compose when set together, and both still
  replay full tracker history from `seq 1` so pre-pilot item context, workstream settings,
  approved plans, prior history and post-decision outcomes remain intact on in-cohort cases while
  excluding pre-pilot decisions from the scoring denominator and skipping pre-pilot code-host
  HTTP requests.
- Pass `--related-items` (`Options.RelatedItems`, default off so existing exports and recorded
  attachment `case_digest` values remain unchanged unless enabled) to include a bounded
  `related-items` evidence role summarizing up to 5 same-workstream sibling items connected via
  explicit structured links (`after`, `slice_after`, `depended_on_by`, `shared_pr`,
  `shared_ref`, `shared_label`, `shared_repo`) as of the question's cutoff — never from fuzzy
  title/text similarity, later events or other workstreams — along with each link's source and
  any gaps (unresolved or cross-workstream dependencies, omitted lower-ranked candidates,
  truncated summaries, or siblings without an approved plan yet).

## Credential-free stored advisor batch adapter (`dramaturg-metronome-advise`)

Metronome's stored advisor loop (`kind: advise`) invokes a registered command with no
Metronome token, server URL or GitHub credential, passes a v1 JSON batch of open human asks on
standard input, and reads `{"recommendations":[...]}` from standard output before rechecking
each echoed revision token and attaching current recommendations itself.

`cmd/dramaturg-metronome-advise` (`metronome.AdviseBatch`) adapts that batch directly to
Dramaturg's assessment runner with zero network calls:

```sh
go build -o /usr/local/bin/dramaturg-metronome-advise ./cmd/dramaturg-metronome-advise

dramaturg-metronome-advise \
  --runner 'model-runner agent claude claude MODEL' \
  --playbook /etc/dramaturg/playbook.json \
  --attachments-dir /var/lib/dramaturg/attachments \
  --record /var/lib/dramaturg/runs.jsonl \
  --jobs 2 \
  --timeout 2m
```

The runner shown is the default: a [signed-in command-line client](../../examples/runners/README.md#signed-in-command-line-client),
which needs no endpoint or key. Replace `MODEL` with a model your client offers, and build
`model-runner` as that guide shows. Where the loop runs
unattended, use [an HTTPS endpoint with a key](../../examples/runners/README.md#https-endpoint-with-a-key),
[a local model](../../examples/runners/README.md#keyless-local-model) or
[your own platform](../../examples/runners/README.md#your-own-platform).

- **Join parity with resolved exports**: plan approvals (`proposal_seq > 0`, context part
  `"proposal"` / `proposal_kind: "plan"`) map to `plan-<item_id>@seq-<proposal_seq>` with
  `asked_at = proposal_at` and host `send-back` <-> Dramaturg `send_back` (including
  `approve`-only backlog plans); amendment approvals (`proposal_seq > 0`, context part
  `"amendment"` / `proposal_kind: "amendment"`) map to `amend-<item_id>@seq-<proposal_seq>`;
  free-text item and slice asks (`proposal_seq == 0`, `choices: []`) map to
  `ask-<flag_id>@seq-<raised_seq>` with `asked_at = raised_at`. Asks with incompatible host
  choices (such as non-proposal fixed-choice asks) or non-item/slice subjects are omitted from
  `recommendations` without failing sibling asks or turning free-text prose into a choice,
  while proposals with missing or ambiguous plan-vs-amend identity fail closed.
- **Decision evidence**. When a v1 batch supplies PR checks, the runner sees their
  result alongside the PR state. Related slices keep their own IDs and statuses.
  A target slice includes its plan position, cross-item dependencies and recorded
  decisions. Each proposed slice or amendment patch keeps its planner assumptions
  and options. Only a recorded decision can supply an answer and its timestamp.
  Older batches that omit these fields produce the same cases as before.
- **Incomplete evidence**. When `related_truncated` is true, the runner sees every
  supplied relation and a notice that the host omitted dependents or siblings.
  A truncated `answered_asks` list in `data` keeps the newest answers in host order
  and marks older answers as omitted. A cut UTF-8 prefix in `text` carries the
  8 KiB notice instead. List length alone never signals an omission.
- **Reply bounds**. Reply entries enforce
  `batch.limits` (`max_reason_runes`, `max_answer_runes`, `max_missing_facts`,
  `max_missing_fact_runes`, `max_integrity_bytes`, `max_reply_bytes`),
  preserve categorical `confidence` (`low` | `medium` | `high`), reject run credentials and
  control characters, and attach a compact digest-only `integrity` JSON document.
- **Missing facts and owner questions**. When the batch states `max_questions`,
  `max_question_runes` and `max_question_key_runes`, the reply carries the advice's
  `missing_facts` on any verdict and its `owner_questions` as `questions`, each with
  `owner`, `question` and, from `blocker_key`, `blocker`. At most `max_questions` are sent
  and question text is cut to `max_question_runes`. A question is left out when it or its
  owner is blank, or when its owner is longer than `max_question_key_runes`. A blocker
  longer than that limit is omitted and its question is kept. If the reply would exceed
  `max_reply_bytes`, questions are dropped first, then missing facts, and the
  recommendations are kept.
  Metronome shows the missing facts to the owner with the recommendation. It stores the
  questions on the recommendation for a router to read and does not show them to the owner.
  A batch that does not state all three limits comes from a host that does not accept
  these fields. Its reply has no `questions`, carries `missing_facts` only on
  `abstain: true`, and folds noted gaps into `reason` on a `choice` or `answer`.
- **Batch budgets**. The clock starts when the adapter enters `AdviseBatch`, before
  reading the batch and preparing cases. For a positive `batch.limits.deadline_seconds`,
  the adapter reserves 10% of the time (up to two seconds) for the reply. It sets aside
  half the remaining time (up to four seconds) for runner shutdown, split equally
  between open pipes and temporary directory cleanup. Concurrent workers share one
  cutoff. A 120-second deadline gives the batch 114 seconds for preparation and
  assessment, four for shutdown and two for the reply. With one second, the split is
  450, 450 and 100 milliseconds. With no batch deadline, the per-ask timeout and
  normal shutdown limits apply. Allow for process startup and slow storage when
  configuring the host. The adapter cannot bound those delays.
  A runner reads the limit that applies to its own call, after any shortening by the
  batch deadline, from `DRAMATURG_TIMEOUT_SECONDS`.
- **Batch failures**. The adapter runs up to `--jobs N` assessments concurrently and
  returns replies in batch order. Metronome advances the cursor for every ask on exit
  `0`, including omitted asks. If an eligible ask fails or times out, the adapter exits
  with an error and empty standard output. This lets Metronome retry smaller groups
  to isolate the failed ask. If another group succeeds, the host retries a lone
  failed ask once before skipping it. A host timeout prevents splitting on that attempt.
  Keep batches small (for example, two to four asks) so retries finish quickly.
- **End-to-end live cohort scoring**: when `--attachments-dir DIR` is set, each assessed ask
  atomically saves its pre-playbook `NAME.case.json` and `NAME.attachment.json` bound to
  Metronome's pseudonymous `o_<24hex>` owner digest (`ask.owner`), requiring no secret key in
  the advisor process. When exporting the private local resolved cohort later, pass
  `--advisor-owner-ids` (`Options.AdvisorOwnerIDs`, refused with `--redact` and `--key-env`
  because the host digest is unkeyed SHA-256) so `decisions.json` emits matching `o_<24hex>`
  `asked_person_id` values for `dramaturg backtest --attachments DIR --match-asked-person`.
