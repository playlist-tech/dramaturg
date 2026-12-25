#!/bin/sh
set -eu

cd "$(dirname "$0")/.."

unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
    printf 'Run gofmt on these files:\n%s\n' "$unformatted" >&2
    exit 1
fi

go vet ./...
go test ./...

build_dir=$(mktemp -d)
trap 'rm -f "$build_dir/dramaturg"; rmdir "$build_dir"' EXIT
go build -o "$build_dir/dramaturg" ./cmd/dramaturg
"$build_dir/dramaturg" version
