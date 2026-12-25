# Dramaturg

Dramaturg helps software teams identify the decisions blocking work and recommend a next
step. The first milestone is a read-only backtest of those recommendations against past
decisions. Dramaturg ships no model. The design calls for a configurable runner to assess
cases that require judgment.

See [the project intent](INTENT.md) for the planned decision loop and how to measure its
impact.

## Build and run

From the repository root with Go 1.26 or later installed, run

```sh
go build -o dramaturg ./cmd/dramaturg
./dramaturg version
```

The `version` command prints `dramaturg` followed by the Go module version, or `dev` if
the build has no version information.

## Validate case and advice files

Versioned JSON Schemas for decision inputs and assessment outputs live under
[`schemas/`](schemas/), with synthetic examples under [`examples/`](examples/). Validate a
case file, an advice file, or a matching pair:

```sh
./dramaturg validate --case examples/fixed-option-plan.case.json
./dramaturg validate --advice examples/fixed-option-plan.advice.json
./dramaturg validate \
  --case examples/fixed-option-plan.case.json \
  --advice examples/fixed-option-plan.advice.json
```

When `--case` and `--advice` are passed together, `validate` also checks that the advice
matches the case identifier, revision, defined option identifiers and evidence references.

## Check a change

With Go and a POSIX shell, run the same checks as CI

```sh
./scripts/check.sh
```

The script checks formatting, runs `go vet` and the tests, then builds a temporary binary
and runs its version command. It leaves source files unchanged.

See [AGENTS.md](AGENTS.md) for the contribution and testing guidelines.
