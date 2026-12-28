# Try a model with Dramaturg

Dramaturg ships no model. A runner is a separate executable that connects one. These
examples cover four sources, in the order to try them:

1. [A signed-in command-line client](#signed-in-command-line-client) on a subscription you
   already have. This is the default. It needs no endpoint and no key.
2. [An HTTPS endpoint with a key](#https-endpoint-with-a-key).
3. [A keyless local model](#keyless-local-model).
4. [Your own platform](#your-own-platform): any agent service, job runner or gateway you
   already operate.

Start with the fictional case below. Inspect the case and make sure its evidence and any
playbook may go to that source before using your own data.

Build from the repository root in a private directory. Keep this shell open for the
remaining examples.

```sh
trial=$(mktemp -d)
go build -o "$trial/dramaturg" ./cmd/dramaturg
go build -o "$trial/model-runner" ./examples/runners
export PATH="$trial:$PATH"
case_file=examples/fixed-option-plan.case.json
```

Set and export `MODEL_NAME` for your source. All modes take a model name explicitly.
`assess` passes the prompt, schema and case on standard input. With `--work-dir`,
[the runner](main.go) rebuilds that prompt from `DRAMATURG_CASE_FILE`. Only the
answer text goes to standard output. Dramaturg checks the JSON, revision, options
and evidence references. A malformed reply fails the assessment.

Use a dedicated account with a private home directory. Give the runner **no credential
that can write, publish or approve**. Dramaturg passes its [base environment](../../README.md#assess-a-case)
and the variables named by `--runner-env`. It forwards no other credential variables.
A program can still read its own configuration and saved credentials through `HOME`.
Only use trusted executables and operator-controlled arguments.

## Signed-in command-line client

This is the default. You sign in to the client once, as you do for your own work, and the
runner starts it for each case. No endpoint or key is needed.

It suits a machine a person signs in on. An unattended server has nobody to sign in or to
renew the sign-in. Use a key, a local model or your own platform there.

Name the client, then give its executable and a model. Set and export `AGENT_CLI` to the
executable name on your path or its absolute path.

Each client runs in a private directory inside the [temporary directory owned by
`assess`](../../README.md#assess-a-case). Dramaturg removes it even when a timeout
kills the wrapper. This cleanup does not cover files a client saves elsewhere, such as
in its account home, or files you keep in `--work-dir`.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner agent claude "$AGENT_CLI" "$MODEL_NAME"' \
  --runner-env AGENT_CLI --runner-env MODEL_NAME
```

For a signed-in Antigravity CLI, set `AGENT_CLI` to `agy` or its absolute path and
`MODEL_NAME` to an available model from `agy models`. Use a dedicated home directory.
Antigravity CLI 1.6.4 has no switch to omit built-in tool declarations, turn off
conversation saving, or ignore user rules, hooks and plugins under `~/.gemini/config/`
in `HOME`. Every case sent to `agy` is saved in a conversation directory under
`~/.gemini/antigravity-cli/brain/` in `HOME` and stays there until you remove it. The
wrapper installs a workspace `PreToolUse` hook in its private directory that denies
every tool and subagent call (including `search_web` and `invoke_subagent`) before it
runs.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner agent agy "$AGENT_CLI" "$MODEL_NAME"' \
  --runner-env AGENT_CLI --runner-env MODEL_NAME
```

For a signed-in Codex CLI, set `AGENT_CLI` to `codex` or its absolute path and
`MODEL_NAME` to an available model. Use a dedicated home directory. Codex can read
a global `~/.codex/AGENTS.md` even when user configuration and project instructions
are disabled. Check that file and any managed settings before sending a case.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner agent codex "$AGENT_CLI" "$MODEL_NAME"' \
  --runner-env AGENT_CLI --runner-env MODEL_NAME
```

For a signed-in Copilot CLI, set `AGENT_CLI` to `copilot` or its absolute path and
`MODEL_NAME` to an available model. The wrapper points `COPILOT_HOME` at its private
directory, so the client loads none of your tool servers, plugins, hooks or instructions
and its saved session is removed with that directory. The sign-in was still found on
macOS. Check that it is on your system before relying on it.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner agent copilot "$AGENT_CLI" "$MODEL_NAME"' \
  --runner-env AGENT_CLI --runner-env MODEL_NAME
```

| Client | Checked with | What the runner asks of it |
| --- | --- | --- |
| `agy` | Antigravity CLI 1.6.4 | [A standalone `stream-json` turn](agent_agy.go) (`--no-server`, `--disable-slash-commands`, `--sandbox`) with session-only `--settings` in `strict` permission mode denying `command(*)`, `read_file(*)`, `write_file(*)`, `read_url(*)`, `execute_url(*)` and `mcp(*)`, plus a workspace `PreToolUse` hook in the private directory that denies every tool and subagent call (including `search_web` and `invoke_subagent`) before execution and a stream check that rejects any tool or subagent step. Built-in tool declarations remain visible, `~/.gemini/config/` user rules, hooks and plugins still load, and every conversation is saved under `~/.gemini/antigravity-cli/brain/` in `HOME` until removed. |
| `claude` | A client with the print-mode interface in [agent_claude.go](agent_claude.go) | `--print --output-format json`, an empty tool set, no external tool servers, no slash commands and no saved session. It reads the `result` string. |
| `codex` | Codex CLI 0.180.0 | [An ephemeral, read-only turn](agent_codex.go) with shell, app, plugin, hook, subagent, image, search and update features disabled. Requests no tools and an empty MCP server list. The runner rejects tool events and requires one final answer and a completed turn. |
| `copilot` | Copilot CLI 1.0.122 | [A non-interactive run](agent_copilot.go) with the prompt on standard input, JSON events, an empty tool list, no built-in tool servers, no custom instructions, no questions, no update and no session sync. The runner rejects tool requests and tool events and requires one final answer and a result with exit code 0. The client still adds its own system prompt and writes a session, which stays in the private directory. |

Any other client name is refused before anything starts. For every client the wrapper
starts a fresh process in an empty directory with the [base environment](../../README.md#assess-a-case)
only. Check the flags with your own client version before using real cases. Use a dedicated
signed-in profile and keep hooks, plugins and external tools out of it. An agent may send
the prompt to its service.

## HTTPS endpoint with a key

Export `MODEL_ENDPOINT` with the complete HTTPS chat completions URL. Set
`MODEL_KEY` through your secret manager. The last argument is the variable's name.
Keep the value out of the command, history and run records.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner chat "$MODEL_ENDPOINT" "$MODEL_NAME" MODEL_KEY' \
  --runner-env MODEL_ENDPOINT --runner-env MODEL_NAME --runner-env MODEL_KEY
```

[Chat](http.go) sends one user message with bearer authentication and reads
`choices[0].message.content`. It expects one complete response. Both HTTP modes
connect directly, refuse redirects and reject credentials or query strings in the URL.

## Keyless local model

Set and export `MODEL_ENDPOINT` to a generation route on a numeric loopback address,
for example `http://127.0.0.1:11434/api/generate`. Select an installed model with
`MODEL_NAME`. Check that the server itself keeps requests on the machine.

```sh
dramaturg assess --case "$case_file" --work-dir "$trial" \
  --runner 'model-runner local "$MODEL_ENDPOINT" "$MODEL_NAME"' \
  --runner-env MODEL_ENDPOINT --runner-env MODEL_NAME
```

[Local](http.go) sends `model`, `prompt`, `stream=false` and `format=json` over
HTTP with no authorization header. It reads `response` from a completed generation.

## Your own platform

A runner is any command. If you already operate an agent service, a job runner or a model
gateway, write a small wrapper that hands the prompt to it and prints the answer. Nothing
in Dramaturg changes. This is the whole contract for `dramaturg assess`.
[The backtest guide](../backtest/README.md) says what differs there.

| Part | What the wrapper gets or must do |
| --- | --- |
| Start | Dramaturg runs the command through `sh -c`, once for each case. |
| Standard input | One prompt as text: the instructions, the advice schema and the case as JSON. |
| Case file | With `--work-dir`, `DRAMATURG_CASE_FILE` holds the absolute path of the case alone, as JSON. Use it when the wrapper builds its own request. |
| Answer | One advice JSON object on standard output and nothing else, at most 4 MiB. With `--work-dir` the wrapper can write it to the path in `DRAMATURG_ADVICE_FILE`. A file there that is not blank is used in place of standard output. It must be a regular file of at most 4 MiB. |
| Usage | Optional. With `--work-dir`, write `{"input_tokens": 0, "output_tokens": 0, "cost_usd": 0}` with your own figures to the path in `DRAMATURG_USAGE_FILE`. Leave out a figure the platform does not report. It must be a regular file of at most 4 MiB. |
| Environment | `PATH`, `HOME`, `LANG`, `LC_ALL`, `LC_CTYPE`, `USER`, `LOGNAME` and `SHELL` from your own. Name each further variable with `--runner-env NAME`. |
| Temporary files | `TMPDIR` is a private directory for this call. Keep scratch files there. Dramaturg removes it afterwards, also after a failure or a timeout. If removal fails or takes too long, the call gives no advice and files may remain. |
| Time limit | `--timeout` applies to each call. `assess` allows five minutes unless you set it. `DRAMATURG_TIMEOUT_SECONDS` holds the limit for this call in whole seconds, rounded down. It can be shorter than `--timeout` when the caller has less time left. `0` means under one second is left, so stop at once and do not pass it on as a limit. Dramaturg sets the value itself and ignores `--runner-env DRAMATURG_TIMEOUT_SECONDS`. At the limit, on Unix, Dramaturg kills the command's process group, and the call gives no advice. Allow up to four more seconds for open pipes and cleanup. |
| Failure | A non-zero exit, empty output or an answer that is not valid advice for the case gives no advice. Standard error goes to the operator, so keep case text out of it. |
| Credentials | Give the wrapper only what it needs to ask for an answer. It must hold no credential that can write, publish or approve. |

Dramaturg checks the answer against the case, so the wrapper does not have to: the JSON,
the case revision, the option and the evidence references.

Killing the wrapper does not stop work it started somewhere else. If the wrapper starts a
job on your platform and waits for it, read `DRAMATURG_TIMEOUT_SECONDS` and cancel the job
a few seconds before that limit. Otherwise the job keeps running after the call has timed
out.

In this wrapper `ask_platform` stands in for the call to your platform. It receives the
prompt on standard input and must print the answer. Here it prints a stored answer, so the
command runs as written.

```sh
cat > "$trial/platform-runner" <<'RUNNER'
#!/bin/sh
set -eu
ask_platform() {
  cat >/dev/null
  cat examples/fixed-option-plan.advice.json
}
ask_platform
RUNNER
chmod +x "$trial/platform-runner"

dramaturg assess --case "$case_file" --runner platform-runner
```

## Measure the runner

With a work directory each mode writes only reported figures to `DRAMATURG_USAGE_FILE`.
Backtest supplies a private directory for each call. Missing figures stay absent.
An explicit zero is preserved. No reported usage means no usage file.

| Source | Input and output counts | Cost in USD |
| --- | --- | --- |
| Antigravity | Total input (`usage.input_tokens` plus `usage.cache_read_tokens`), `usage.output_tokens` (thinking tokens are already included) | Not reported by the checked client |
| Chat | `usage.prompt_tokens`, `usage.completion_tokens` | `usage.cost_usd` |
| Claude | Total input including cache reads and writes, `usage.output_tokens` | `total_cost_usd` or `usage.cost_usd` |
| Codex | `usage.input_tokens` and `usage.output_tokens` from [the completed turn](https://developers.openai.com/codex/noninteractive/). Cached and reasoning tokens are already included. | Not reported by the checked client |
| Copilot | From the file named by `--usage-output-file`: `tokenDetails.input`, `cache_read` and `cache_write` added for input, `tokenDetails.output` for output | Not reported. The client reports credits, which the runner does not convert. |
| Local | `prompt_eval_count`, `eval_count` | `cost_usd` |

The Claude profile follows [the print client's cache accounting](https://platform.claude.com/docs/en/build-with-claude/prompt-caching).
It adds `input_tokens`, `cache_creation_input_tokens` and `cache_read_input_tokens`
from `usage`. Check that your client reports separate counts before using this mapping.
The cost comes directly from the client.

Start with [preflight](../../docs/preflight.md), which makes no model calls. Then
replay the same cases with the runner and read the report. This example uses local
generation. For another mode copy its `--runner` and `--runner-env` flags together.
The backtest can incur charges, including a separate comparison call for free text.

```sh
cases=examples/backtest/cases
decisions=examples/backtest/decisions.json
dramaturg preflight --cases "$cases" --decisions "$decisions"
results=$(mktemp -d)
dramaturg backtest --cases "$cases" --decisions "$decisions" \
  --runner 'model-runner local "$MODEL_ENDPOINT" "$MODEL_NAME"' \
  --runner-env MODEL_ENDPOINT --runner-env MODEL_NAME --timeout 90s \
  --record "$results/runs.jsonl" --out "$results"
dramaturg report --results "$results" --records "$results/runs.jsonl"
```

Repeat on a private sample of past decisions. Give each case only the evidence available
when it was asked. Keep the decisions file separate. Compare agreement to the preflight
baseline and inspect missed send-backs, abstentions, failures, duration and reported cost.
Keep the work directory and results private.

`--timeout` limits each call, including time to start a client or load a local model.
The default is five minutes. Raising the limit can reduce timeout failures while making
advice less timely. In [recorded scoring](../../docs/recorded-advice.md), advice must
be ready strictly before the decision. Advice at or after that point is late.
