package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestVersionPrintsOneVersionToStandardOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	fields := strings.Fields(stdout.String())
	if len(fields) != 2 || fields[0] != "dramaturg" || stdout.String() != "dramaturg "+fields[1]+"\n" {
		t.Errorf("expected dramaturg and a version on one line, got %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("unexpected error output: %q", stderr.String())
	}
}

func TestVersionFailsWhenOutputCannotBeWritten(t *testing.T) {
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	var stderr bytes.Buffer
	if code := run([]string{"version"}, writer, &stderr); code != 1 || stderr.Len() == 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestInvalidArgumentsPrintUsageAndFail(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"version", "extra"}} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "dramaturg version") {
			t.Errorf("args %q: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}
