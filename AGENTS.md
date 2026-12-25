# Working on Dramaturg

Read [INTENT.md](INTENT.md) for the problem, the boundaries of the tool and how we measure
progress. Tests specify behavior. Keep design discussion in the issue or pull request.
Update the intent when the purpose or a boundary changes.

## Keep the project public and reusable

- Treat everything you publish as permanent. Check code, fixtures, snapshots, generated
  files, logs, branch names, commits, issues, pull requests and review replies.
- Use fictional data such as `acme`, `example.com` and synthetic work items. Never copy real
  tickets, prompts, private playbooks, customer data, internal URLs, credentials or details
  of a private deployment. Check the full outgoing history before the first push.
- Describe integrations by their role. Keep organization-specific adapters, account mappings,
  deployment configuration and policy in their own private repositories. A public integration
  must be optional. A local example must work without access to a particular organization.

## Protect the decision boundary

- Make the inputs to an assessment explicit and replayable. Keep durable scheduling,
  identity, delivery, permissions and execution in the host. Prefer simple functions and
  concrete data. Extract a shared interface when a second implementation needs it.
- Treat work items, retrieved text and model output as untrusted data. Validate the shape,
  scope and references of a result. Separate supported facts from inferences. Surface gaps,
  timeouts and partial results explicitly. Never interpret them as approval. Do not pass
  credentials for writes, publishing or approval to an assessment runner.
- Bind advice to the request and revision it assessed. A changed target or recipient needs
  a fresh check. Replaying a result must not cause duplicate actions or notifications.
- Keep advice independent of its delivery channel. Expose only what the intended audience
  may see. A shared event can reference private advice without including its contents.
  A delivery receipt is never a decision.
- Keep personal preferences separate from team policy. Never infer a grant from feedback
  or expose a private playbook to a shared run. Use the least access needed for a task.

## Develop from tests

For a work item, state the observable behavior under an exact `## Acceptance criteria`
heading in the issue. Use those criteria to choose tests.

1. Start a behavior change with a failing test named for the expected behavior. Run it and
   confirm it fails for the right reason. Reproduce a reported bug before fixing it.
2. Make the smallest change that passes. Never weaken a test to get a green run. If behavior
   intentionally changes, update the expectation and explain why.
3. Use synthetic fixtures, a controlled clock and a fake model or provider for routine tests.
   Assert the decision, evidence and failure behavior without depending on exact generated
   wording. Keep live calls opt-in, isolated and out of the default test path. Test that
   historical answers and later evidence cannot leak into a backtest's assessment.
4. Cover relevant failure cases such as stale input, duplicate delivery, missing evidence,
   invalid output and access crossing a user or workstream boundary.
5. Update examples and user guidance in the same change. When a public input, output or
   event changes, test compatibility and explain how existing consumers are affected.

Use names, types and tests to explain the code. Add comments only for an essential constraint
the code cannot express or when a tool or public API requires them. Describe current behavior.
Keep change history, implementation narratives and future work out of code comments.
Track follow-up work in issues. Apply the same rule to docstrings.

## Make the benefit measurable

For a change that could affect a decision, identify the expected improvement and the failure
signal in the pull request. Use the measures in [INTENT.md](INTENT.md#how-we-will-know-it-helps).

- Make it possible to link an assessment to a decision and follow-up outcome. Distinguish
  the time work happened from the time it was observed. Separate a retry from a new decision.
- Keep telemetry local by default and allow users to turn it off. Require explicit
  configuration for export. Use scoped, opaque correlation IDs and bounded categories.
  Keep unique IDs out of metric labels.
  Exclude prompts, answers, free text, secrets and personal identifiers from telemetry.
- Test counts on replay, missing outcomes and redaction. A disabled or failing telemetry
  exporter must not block an assessment. The host's required audit record is separate.

## Work safely and ship through a pull request

- Use a fresh detached worktree in the system temporary directory, based on the fetched
  remote target. Leave the user's checkout and shared branches alone. Keep parallel tasks
  on distinct remote branches and coordinate through the remote.
- Run `./scripts/check.sh` from the repository root for the same checks as CI.
  It checks formatting, runs vet and tests, builds the CLI and runs its version command.
- Inspect the staged diff and run `git diff --cached --check`. Run tests for changed code
  and its direct callers and build affected consumers. Run the full suite for shared build,
  dependency or test infrastructure changes, when requested or when CI will not run it.
  After a failure, rerun the failed tests. For documentation, check rendering, links and
  examples. Report the checks actually run and what remains for CI.
- Push by explicit refspec, for example `git push origin HEAD:refs/heads/agent/session/topic`.
  Never force-push or rewrite published commits. Fetch and merge remote advances, then retest.
  Stop and report conflicts that require a design decision.
- Use the [PR template](.github/PULL_REQUEST_TEMPLATE.md) and tick exactly one security
  option. Explain the motivation, behavior, checks and security or privacy impact. Disclose
  AI assistance in every AI-generated PR description, review, comment and reply. Use a new
  task-specific temporary file for each body and verify the published text.
- Check CI and reviews on the latest commit. Address findings, verify the fixes and account
  for each thread. Follow the maintainer's merge policy. This guide grants no permission to
  bypass repository protections. Remove your temporary worktree when finished.
