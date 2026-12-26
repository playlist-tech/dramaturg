# A sign-off rule that gives way to the evidence

A team that always signs off a reported release can write that habit as a playbook rule.
A history with no failed release cannot show what the rule does when a release goes
wrong. These five fictional cases ask the same question about one work item, and only
the first should be signed off.

| Case | Release evidence | Expected advice |
| --- | --- | --- |
| [Reported](cases/reported.case.json) | Released on a named build | Recommend signing off |
| [Failed](cases/failed.case.json) | The rollout did not complete | Abstain |
| [Rolled back](cases/rolled-back.case.json) | Released, then rolled back | Abstain |
| [No build](cases/no-build.case.json) | Released, with no build named | Abstain |
| [Contradicted](cases/contradicted.case.json) | Released, but a later change is not in the build | Abstain |

The [playbook](playbook.json) holds one rule: the report is sufficient unless something
else in the case contradicts it. The contradiction has to be in the case. A rule cannot
make a runner notice a missing change that no evidence mentions.

## Try the cases

From the repository root, check the files and see the rule attached to a case. Replace
`CMD` with your own runner command. The scripted example runner has no answers for
these cases.

```sh
go build -o dramaturg ./cmd/dramaturg
for f in examples/sign-off/cases/*.case.json; do ./dramaturg validate --case "$f"; done
trial=$(mktemp -d)
./dramaturg assess --case examples/sign-off/cases/contradicted.case.json \
  --runner CMD --work-dir "$trial" --record "$trial/runs.jsonl" \
  --playbook examples/sign-off/playbook.json
```

Treat the result as a smoke test. One trial per case shows whether a runner can follow
the rule. It does not measure how often it will.
