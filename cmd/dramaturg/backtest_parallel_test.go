package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/record"
)

func TestBacktestRejectsNonpositiveJobs(t *testing.T) {
	for _, jobs := range []string{"0", "-1", "many"} {
		if code, msg := replayFixtures(t, t.TempDir(), "exit 1", "--jobs", jobs); code != 2 || !strings.Contains(msg, "--jobs") {
			t.Errorf("jobs=%s exit %d: %s", jobs, code, msg)
		}
	}
}

func TestBacktestParallelRunKeepsEveryRecordAndResumesAtADifferentLimit(t *testing.T) {
	dir := t.TempDir()
	runner := fakeRunner(t, `echo private-success >&2
sh '`+fixturePath(t, "runner.sh")+`'`)
	if code, msg := replayFixtures(t, dir, runner, "--jobs", "3"); code != 0 || msg != "" {
		t.Fatalf("parallel exit %d: %s", code, msg)
	}
	log := filepath.Join(dir, "runs.jsonl")
	before := readBacktestFile(t, log)
	if strings.Contains(before, "private-success") {
		t.Fatal("runner stderr entered telemetry")
	}
	runs, err := record.Read(log)
	if err != nil || len(runs) != 4 {
		t.Fatalf("records %d: %v", len(runs), err)
	}
	ids := map[string]bool{}
	for _, run := range runs {
		ids[run.RunID] = true
	}
	if len(ids) != 4 {
		t.Fatal("duplicate run ids")
	}
	for _, id := range []string{"export", "retention", "rollout"} {
		r := backtestResult(t, dir, id)
		if r["agreed"] != (id != "rollout") {
			t.Fatalf("case %s agreement %v", id, r["agreed"])
		}
		for _, key := range []string{"run_id", "judge_run_id"} {
			if key == "judge_run_id" && id != "retention" {
				continue
			}
			value, _ := r[key].(string)
			if !ids[value] {
				t.Fatalf("missing run record %q", value)
			}
			delete(ids, value)
		}
	}
	if code, msg := replayFixtures(t, dir, runner, "--resume", "--jobs", "1"); code != 0 || msg != "" || readBacktestFile(t, log) != before {
		t.Fatalf("resume exit %d: %s", code, msg)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "results")); err != nil || len(entries) != 3 {
		t.Fatalf("extra files after success %v: %v", entries, err)
	}
}

func TestBacktestKeepsOnlyThePrivateTailOfFailedCalls(t *testing.T) {
	dir := t.TempDir()
	runner := fakeRunner(t, `echo secret-prefix >&2
if grep -q '"decision_kind": "answer_comparison"' "$DRAMATURG_CASE_FILE"; then
  echo private-judge >&2
  exit 1
elif grep -q '"id": "export"' "$DRAMATURG_CASE_FILE"; then
  awk 'BEGIN {for(i=0;i<20000;i++) printf "x"}' >&2
  echo private-assess >&2
  exit 2
fi
sh '`+fixturePath(t, "runner.sh")+`'`)
	code, msg := replayFixtures(t, dir, runner, "--jobs", "2")
	if code != 1 || strings.Contains(msg, "private-") || strings.Contains(msg, "secret-prefix") {
		t.Fatalf("exit %d: %q", code, msg)
	}
	for _, spec := range []struct{ id, key, marker string }{{"export", "run_id", "private-assess"}, {"retention", "judge_run_id", "private-judge"}} {
		r := backtestResult(t, dir, spec.id)
		id, ok := r[spec.key].(string)
		if !ok || r["status"] != "failed" || r["failure"] != "runner_failed" {
			t.Fatalf("%s: %v", spec.id, r)
		}
		paths, err := filepath.Glob(filepath.Join(dir, "results", id+"-*.stderr"))
		if err != nil || len(paths) != 1 || !strings.Contains(msg, filepath.Base(paths[0])) {
			t.Fatalf("diagnostics: %v %v %q", paths, err, msg)
		}
		info, err := os.Stat(paths[0])
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("permissions: %v %v", info, err)
		}
		tail := readBacktestFile(t, paths[0])
		if !strings.HasSuffix(tail, spec.marker+"\n") || len(tail) > 8192 || spec.id == "export" && len(tail) != 8192 {
			t.Fatalf("wrong tail for %s: size %d", spec.id, len(tail))
		}
		encoded, _ := json.Marshal(r)
		if bytes.Contains(encoded, []byte("private-")) {
			t.Fatal("runner output entered a result")
		}
	}
	log := readBacktestFile(t, filepath.Join(dir, "runs.jsonl"))
	if strings.Contains(log, "private-") || strings.Contains(log, "secret-prefix") || strings.Contains(log, ".stderr") {
		t.Fatal("private diagnostics entered telemetry")
	}
}

func TestStderrTailKeepsTheLastBytesAcrossArbitraryWriteBoundaries(t *testing.T) {
	var tail stderrTail
	var all []byte
	for _, n := range []int{0, 1, 8191, 13, 4096, 10240, 1024, 3073, 8192, 1} {
		chunk := bytes.Repeat([]byte{byte(n % 251)}, n)
		count, err := tail.Write(chunk)
		if err != nil || count != n {
			t.Fatalf("write %d: %d %v", n, count, err)
		}
		all = append(all, chunk...)
		clear(chunk)
		if !bytes.Equal(tail, all[max(0, len(all)-8192):]) {
			t.Fatalf("wrong tail after %d bytes", len(all))
		}
	}
}

func TestBacktestSimultaneousFailuresKeepSeparateDiagnosticsWithoutTelemetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DO_NOT_TRACK", "1")
	runner := fakeRunner(t, `echo private-failure >&2
exit 1`)
	code, msg := replayFixtures(t, dir, runner, "--jobs", "3")
	if code != 1 || strings.Contains(msg, "private-failure") {
		t.Fatalf("exit %d stderr %s", code, msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "runs.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("unexpected telemetry: %v", err)
	}
	for _, id := range []string{"export", "retention", "rollout"} {
		r := backtestResult(t, dir, id)
		runID, _ := r["run_id"].(string)
		if runID == "" || !strings.Contains(msg, runID) {
			t.Fatalf("missing diagnostic for %q: %s", id, msg)
		}
	}
}
