# How people responded to advice

A person can make the same decision as the advisor without seeing its recommendation.
Use a [host responses file](../schemas/responses.schema.json) alongside [recorded advice](recorded-advice.md)
to compare what the host observed with what the advisor predicted.

```sh
dramaturg validate --responses examples/responses.json
dramaturg report --results recorded --responses responses.json --format json
```

The [example](../examples/responses.json) is fictional. Use a private file for the same cohort
as the results. An empty results directory is fine while all the questions are open.
Replay and simulation results cannot provide evidence of a person's response.

## What to export

Write one snapshot row per recommendation. Collapse repeated deliveries and receipts across
surfaces. For a decision holding back several changes, write the shared decision once.
The key is `scope`, `case_id`, `case_revision` and `recommendation_id`. Use the recorded
`advice.id` by default. If the host stores the assessment run ID instead, set the file's
`id_source` to `run_id` and use that ID throughout. Choose IDs that distinguish attempts.
Keep personal information and response text out of this file.
The Metronome exporter [writes this file](../exporters/metronome/README.md#write-the-host-responses-file-with---responses-out)
from an event log.

- Mark earlier recommendations for a question as `superseded`. At most one can be current
  per scope, case and revision. Its state is `open`, `closed_without_decision` or `decided`.
- Set `shown_at` to the first recorded display time. Omit it when no receipt exists.
  Sending a message, preparing advice or enabling a display setting cannot establish display.
- Set `response` and `responded_at` together for an explicit action. Choose
  `accepted_unchanged`, `edited` or `rejected`. A response can be recorded even when
  the display receipt is missing. Use RFC 3339 times. A response cannot precede a known display.

## Reading the counts

Display, response and question state each describe the current recommendations in the host file.
Superseded rows are counted separately. The report shows raw counts over the current total,
except that unanswered counts only those shown with no explicit response, out of all shown.
A question can be both open and unanswered.

Only the last two rows use the results. A decided recommendation links to a recorded human
decision when all four key fields match. The final row counts matching decisions with no
explicit response out of all linked decisions that agreed. An unlinked row contributes
no evidence about agreement. The JSON section is `responses`. It contains counts only.
