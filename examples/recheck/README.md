# Recheck a pending question after a hold

An owner may clear a wait when another team lands a change. A wait can also lapse at
its revisit time. Either event is a reason to check the evidence again. Neither proves
that the change landed. Missing proof can still call for abstention.

This example runs one local assessment for a selected question. The host supplies
two consecutive trusted snapshots and runs the example. It owns scheduling, permissions,
any delivery and the final decision. The example has no tracker client.

## Try it offline

From the repository root, run `go test ./examples/recheck -v`. The test builds the CLI
and uses an offline runner. For the same synthetic plan revision, the original advice
favours approval and the refreshed advice favours sending it back. The example scores
both against the same recorded send-back. Only the refreshed advice matches.

## Use two private exports

Both polls require a [Metronome exporter](../../exporters/metronome/README.md)
with [pending hold support](https://github.com/playlist-tech/dramaturg/pull/71).
Verify the earlier manifest contains `hold.since` and `hold.revisit_at` on the
selected entry. Older versions omit these fields and always produce `skipped`
when used for the first poll. Mixing in an older version for the second poll
could look like a cleared hold.

Keep the same exporter version, scope, stable `--key-env` key and redaction
settings for both polls. Take the first poll while the wait is active.
Use a fresh private directory per poll, placing the
`--pending-out` manifest beside the case files in `--cases-dir`. Set `--as-of`
to each observation time so a revisit can lapse even if no new event arrived.

The host selects the same case filename from the earlier and current manifests.
Run from the repository root with the matching `dramaturg` executable on a trusted
`PATH`. Set `PILOT` to the private archive root, `CASE_FILE` to the selected basename
and `RUNNER` to a trusted command. Keep tracker credentials out of the runner environment.

```sh
go run ./examples/recheck \
  --held "$PILOT/held/pending.json" \
  --current "$PILOT/current/pending.json" \
  --case "$PILOT/current/$CASE_FILE" \
  --archive "$PILOT" --runner "$RUNNER"
```

Supply `--playbook FILE` when rules apply. The example requires a strictly newer poll
and the same scope, case, revision, kind, ask time, opaque recipient and tracker IDs
when present. It reads only the selected case path. The manifest never supplies a
command or a path to open. Keep the case and its manifest together as one immutable
export. A case alone cannot establish when evidence was observed.

- `skipped` means no matching held-to-open transition. This includes an extended wait,
  changed recipient or revision, or a question that left the pending list.
- `reassessed` saves a private snapshot and bound attachment under `refreshed/`, even
  for unchanged case text. The usual telemetry switches apply to `refresh-runs.jsonl`.
- `already recorded` means this earlier held entry has a validated pair for the
  same inputs. A retry makes no runner call. Use the same earlier manifest for retries.
- An error leaves the human path open. A failed runner allows a retry. If a crash
  leaves a lone snapshot, reconcile it with the run log before retrying. If inputs
  change again after a completed recheck, use the ordinary fresh-assessment path.

A pair of polls can miss a hold that started and ended between them. Keep the host's
event history for timing. Before delivery, check the live question, hold, recipient,
evidence and rules again as described in [attachments](../../docs/attachments.md).

## Preserve the blind comparison

Freeze the original pairs under `blind/`. Keep each arm in its own directory because
[recorded scoring](../../docs/recorded-advice.md) takes the latest eligible attachment
before the decision within that directory. Use the same eligible cohort and stable
recipient key for both arms. Set `JUDGE` to the comparison command for free-text answers.

```sh
for arm in blind refreshed
do
  dramaturg backtest --cases "$PILOT/cohort" --decisions "$PILOT/decisions.json" \
    --attachments "$PILOT/$arm" --match-asked-person --runner "$JUDGE" \
    --out "$PILOT/$arm-results" || exit 1
  dramaturg report --results "$PILOT/$arm-results" || exit 1
done
```

Keep missing assessments in the cohort. If an entire arm has no attachments, report
zero coverage for it separately. The two reports describe the same decisions.
Keep their denominators separate. Agreement alone cannot establish exposure or time saved.
