package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/format"
)

func examplePath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func fakeRunner(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runner.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return "'" + path + "'"
}

func TestAssessPrintsValidatedAdviceToStandardOutput(t *testing.T) {
	casePath := examplePath(t, "fixed-option-plan.case.json")
	runner := fakeRunner(t, "cat >/dev/null; cat '"+examplePath(t, "fixed-option-plan.advice.json")+"'")

	var stdout, stderr bytes.Buffer
	if code := run([]string{"assess", "--case", casePath, "--runner", runner}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	parsedCase, err := format.ReadCaseFile(casePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.ParseAdviceForCase(parsedCase, stdout.Bytes()); err != nil {
		t.Errorf("standard output is not valid advice for the case: %v", err)
	}
}

func TestAssessWritesAdviceToTheOutFileAndNothingToStandardOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "advice.json")
	runner := fakeRunner(t, "cat >/dev/null; cat '"+examplePath(t, "fixed-option-plan.advice.json")+"'")

	var stdout, stderr bytes.Buffer
	args := []string{"assess", "--case", examplePath(t, "fixed-option-plan.case.json"), "--runner", runner, "--out", out}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("unexpected standard output: %q", stdout.String())
	}
	if _, err := format.ReadAdviceFile(out); err != nil {
		t.Errorf("out file is not valid advice: %v", err)
	}
}

func TestAssessLeavesTheOutFileAbsentAndSaysWhyWhenTheRunnerFails(t *testing.T) {
	runners := map[string]struct{ body, timeout, want string }{
		"no output":      {"cat >/dev/null", "1m", "no advice"},
		"not advice":     {"cat >/dev/null; echo 'I would approve it.'", "1m", "not valid advice"},
		"failure status": {"cat >/dev/null; exit 3", "1m", "status 3"},
		"too slow":       {"sleep 30", "500ms", "timed out"},
	}
	for name, tc := range runners {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "advice.json")
			var stdout, stderr bytes.Buffer
			args := []string{
				"assess", "--case", examplePath(t, "fixed-option-plan.case.json"),
				"--runner", fakeRunner(t, tc.body), "--out", out, "--timeout", tc.timeout,
			}
			if code := run(args, &stdout, &stderr); code != 1 {
				t.Fatalf("exit %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("error output %q lacks %q", stderr.String(), tc.want)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("out file exists after a failed assessment (stat error %v)", err)
			}
			if stdout.Len() != 0 {
				t.Errorf("unexpected standard output: %q", stdout.String())
			}
		})
	}
}

func TestAssessRejectsMissingOrInvalidFlagsWithUsageExitCode(t *testing.T) {
	casePath := examplePath(t, "fixed-option-plan.case.json")
	for _, args := range [][]string{
		{"assess"},
		{"assess", "--case", casePath},
		{"assess", "--runner", "true"},
		{"assess", "--case", casePath, "--runner", "true", "--timeout", "0s"},
		{"assess", "--case", casePath, "--runner", "true", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "dramaturg assess") {
			t.Errorf("args %q: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestAssessReportsACaseFileItCannotUse(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"assess", "--case", filepath.Join(t.TempDir(), "missing.json"), "--runner", "true"}
	if code := run(args, &stdout, &stderr); code != 1 || stderr.Len() == 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
}

func TestProductionCodeImportsNoNetworkPackages(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		inAdviseAdapter := strings.HasPrefix(slashRel, "cmd/dramaturg-metronome-advise/") || slashRel == "exporters/metronome/advise.go"
		inExporter := strings.HasPrefix(slashRel, "exporters/") ||
			strings.HasPrefix(slashRel, "cmd/dramaturg-metronome-export/") ||
			strings.HasPrefix(slashRel, "cmd/dramaturg-metronome-advise/")
		if inExporter && !inAdviseAdapter {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		isTest := strings.HasSuffix(path, "_test.go")
		for _, spec := range file.Imports {
			name, err := strconv.Unquote(spec.Path.Value)
			if err == nil && slashRel == "examples/runners/http.go" && (name == "net/http" || name == "net/netip") {
				continue
			}
			if err != nil {
				return err
			}
			if !inExporter && (name == "github.com/playlist-tech/dramaturg/exporters" ||
				strings.HasPrefix(name, "github.com/playlist-tech/dramaturg/exporters/") ||
				name == "github.com/playlist-tech/dramaturg/cmd/dramaturg-metronome-export" ||
				strings.HasPrefix(name, "github.com/playlist-tech/dramaturg/cmd/dramaturg-metronome-export/") ||
				name == "github.com/playlist-tech/dramaturg/cmd/dramaturg-metronome-advise" ||
				strings.HasPrefix(name, "github.com/playlist-tech/dramaturg/cmd/dramaturg-metronome-advise/")) {
				t.Errorf("core file %s imports exporter package %s", slashRel, name)
			}
			if !isTest && (name == "net" || strings.HasPrefix(name, "net/")) {
				t.Errorf("production file %s imports %s", slashRel, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
