# Dramaturg

Dramaturg helps software teams identify the decisions blocking work and recommend a next
step. The first milestone is a read-only backtest of those recommendations against past
decisions. Dramaturg ships no model. The design calls for a configurable runner to assess
cases that require judgment.

This scaffold supports the `version` command. See [the project intent](INTENT.md) for
the planned decision loop and how to measure its impact.

## Build and run

From the repository root with Go 1.26 or later installed, run

```sh
go build -o dramaturg ./cmd/dramaturg
./dramaturg version
```

The command prints `dramaturg` followed by the Go module version, or `dev` if the build
has no version information.

## Check a change

With Go and a POSIX shell, run the same checks as CI

```sh
./scripts/check.sh
```

The script checks formatting, runs `go vet` and the tests, then builds a temporary binary
and runs its version command. It leaves source files unchanged.

See [AGENTS.md](AGENTS.md) for the contribution and testing guidelines.
