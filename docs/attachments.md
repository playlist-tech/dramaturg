# Advice for an open question

A runner may finish after a plan changes, new evidence arrives or someone else takes the
question. A host can use an [attachment](../schemas/attachment.schema.json) to check that
the recommendation or abstention still applies. The host owns delivery and the decision.

## Try it offline

From the repository root, use a fixture as the runner. The example disables telemetry.

```sh
go build -o ./dramaturg ./cmd/dramaturg
dir=$(mktemp -d)
DO_NOT_TRACK=1 ./dramaturg assess \
  --case examples/fixed-option-plan.case.json \
  --runner 'cat >/dev/null && cat examples/fixed-option-plan.advice.json' \
  --bind-to slot-a --out "$dir/plan.attachment.json"

./dramaturg validate --attachment "$dir/plan.attachment.json" \
  --case examples/fixed-option-plan.case.json --bind-to slot-a
```

Validation is silent on success. Try `slot-b` on the last line. A mismatch or unreadable
file exits 1. Invalid command usage exits 2. On any failure keep the ordinary human path
open. Discard stale advice and assess again if the question is still open.

## Save one assessment

- Supply an explicit case `scope` and `asked_at`. If `asked_at` is after the assessment
  start, the command rejects the case before calling the runner. Check the clocks and
  retry once the question is current.
- The host supplies a stable, random key
  for the intended person or group, using 1–128 ASCII letters, digits, underscores or
  hyphens. Use a different key on reassignment. Command arguments can be visible to
  other processes, so never pass a secret, email address or personal identifier.
- Pass the current [shared playbook](playbooks.md) with `--playbook FILE` to both commands
  when applicable. Only rules selected for this case affect the check.
- With `--bind-to`, standard output or `--out` contains one v1 attachment. Use a new path
  per attempt in a private directory. File output uses a private temporary file and a
  hard link so a reader sees a complete file and a retry cannot overwrite an earlier
  attempt. Use standard output on filesystems without hard links. Keep runner files,
  records and attachments separate. The entire document must fit in 4 MiB.
- Without `--bind-to` the output remains plain [advice](../schemas/advice.schema.json).
  The runner always produces plain advice. Dramaturg keeps the key out of the prompt,
  case file and run record.

| Attachment field | What it identifies |
| --- | --- |
| `scope`, `decision_kind`, `advice.case_id`, `advice.case_revision` | The pending question. The nested `advice` includes its own `id` and must pass the same option and evidence checks as plain advice. |
| `recipient_digest` | SHA-256 of the JSON array of scope and recipient key. |
| `case_digest`, `input_digest` | SHA-256 of the parsed case before and after applying shared rules. Both use Go `encoding/json.Marshal` on the typed case. JSON spacing and object key order are immaterial. Ordered lists and evidence text matter. |
| `playbook_ids`, `playbook_digest` | The same rule identifiers and digest as [run records](run-records.md), omitted when no rules apply. |
| `assessed_at`, `run_id` | UTC RFC 3339 completion time and the run identifier, available even when telemetry is off. |

## Check before delivery

1. Refresh the case, assignment and rules from trusted sources. Validate against those
   inputs, including new evidence even if the revision stayed the same. Never take the
   intended recipient from the attachment.
2. Have the host conditionally save advice only if the request is still open and the
   checked version, evidence, rules and recipient remain current. Use an atomic host
   check and repeat it before delivery if queued. The CLI cannot detect closure alone.
3. Deduplicate by `(scope, case_id, case_revision, recipient_digest, input_digest)`.
   Retain the accepted run ID for the delivery. A retry can have a fresh run ID and
   different wording without warranting another interruption.
4. Check viewer permissions. Render only authorized advice fields as untrusted text.
   Shared events can carry a private reference. Keep the attachment and snapshot in
   protected storage. Digests detect input drift. Anyone who can replace the file can
   also rewrite the digests. An abstention can surface missing facts. Neither verdict
   grants authority to answer or approve.

## Keep evidence for scoring

Archive the original pending case per `run_id` before applying external rules. Preserve
the rule version used. Record when advice was actually shown, the human decision time
and when work resumed separately. Advice completed before a decision may never have been
seen. Count all eligible questions, including failures, late advice and missing answers.

A historical export may reconstruct only the evidence present when the question opened.
If a review arrived later, score the selected pre-decision run against its saved pending
case. In a copy of the complete cohort, substitute that snapshot for the matching scope,
case ID and revision and verify the case digest. Keep unmatched questions in the cohort.
Checking only the identifiers could attribute a decision to advice based on other evidence.
[`backtest --attachments`](recorded-advice.md) makes that substitution itself when each
pending case is saved beside its attachment under the same name.
