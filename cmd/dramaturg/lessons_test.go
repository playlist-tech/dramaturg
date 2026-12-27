package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/lessons"
)

func recommending(caseID string) *format.Advice {
	return &format.Advice{SchemaVersion: "v1", CaseID: caseID, CaseRevision: "r1", Verdict: "recommend", RecommendedOption: "approve"}
}

func lessonInputs(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	if err := os.Mkdir(results, 0o700); err != nil {
		t.Fatal(err)
	}
	agreed, disagreed, options := true, false, 2
	for _, result := range []backtest.Result{
		{SchemaVersion: "v1", Scope: "acme", CaseID: "plan-101", CaseRevision: "r1", DecisionKind: "plan_approval", Source: "human", ChosenOption: "send_back", Outcome: "unknown", Status: backtest.StatusExact, Agreed: &disagreed, OptionCount: &options, RunID: "run-101", Advice: recommending("plan-101")},
		{SchemaVersion: "v1", Scope: "acme", CaseID: "plan-102", CaseRevision: "r1", DecisionKind: "plan_approval", Source: "human", ChosenOption: "approve", Outcome: "unknown", Status: backtest.StatusExact, Agreed: &agreed, OptionCount: &options, RunID: "run-102", Advice: recommending("plan-102")},
	} {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(results, result.CaseID+".result.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	decided := filepath.Join(dir, "decisions.json")
	body := `{"schema_version":"v1","decisions":[` +
		`{"scope":"acme","case_id":"plan-101","case_revision":"r1","source":"human","decided_at":"2026-03-02T09:00:00Z","asked_person_id":"owner-a","option_id":"send_back"},` +
		`{"scope":"acme","case_id":"plan-102","case_revision":"r1","source":"human","decided_at":"2026-03-03T09:00:00Z","asked_person_id":"owner-a","option_id":"approve"}]}`
	if err := os.WriteFile(decided, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return results, decided
}

func TestLessonsPrintsProposalsForReview(t *testing.T) {
	results, decided := lessonInputs(t)
	var out, errOut bytes.Buffer

	if code := run([]string{"lessons", "--results", results, "--decisions", decided}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}

	file, err := lessons.Parse(out.Bytes())
	if err != nil {
		t.Fatalf("%v\n%s", err, &out)
	}
	if len(file.Proposals) != 1 {
		t.Fatalf("proposals %+v, want one", file.Proposals)
	}
	p := file.Proposals[0]
	if p.Status != "proposed" || p.PersonID != "owner-a" || p.ChosenOption != "send_back" || len(p.Supporting) != 1 || len(p.Counterexamples) != 1 || p.Examined != 2 {
		t.Errorf("proposal %+v", p)
	}
}

func TestLessonsWritesANewFileAndNeverReplacesOne(t *testing.T) {
	results, decided := lessonInputs(t)
	target := filepath.Join(t.TempDir(), "proposals.json")
	var out, errOut bytes.Buffer

	if code := run([]string{"lessons", "--results", results, "--decisions", decided, "--out", target}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	written, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lessons.Parse(written); err != nil || out.Len() != 0 {
		t.Fatalf("written file: %v, stdout %q", err, &out)
	}

	playbookFile := filepath.Join(t.TempDir(), "playbook.json")
	approved := []byte(`{"schema_version":"v1","entries":[]}`)
	if err := os.WriteFile(playbookFile, approved, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"lessons", "--results", results, "--decisions", decided, "--out", playbookFile}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1 when the file exists", code)
	}
	kept, err := os.ReadFile(playbookFile)
	if err != nil || !bytes.Equal(kept, approved) {
		t.Errorf("an existing file was changed: %s (%v)", kept, err)
	}
}

func TestLessonsFailsOnInputsItCannotRead(t *testing.T) {
	results, decided := lessonInputs(t)
	for name, args := range map[string][]string{
		"no results":         {"lessons", "--results", t.TempDir(), "--decisions", decided},
		"missing decisions":  {"lessons", "--results", results, "--decisions", filepath.Join(t.TempDir(), "none.json")},
		"decisions not JSON": {"lessons", "--results", results, "--decisions", filepath.Join(results, "plan-101.result.json")},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 1 || errOut.Len() == 0 || out.Len() != 0 {
				t.Errorf("exit %d, stderr %q, stdout %q", code, &errOut, &out)
			}
		})
	}
}

func TestLessonsUsageErrors(t *testing.T) {
	results, decided := lessonInputs(t)
	for name, args := range map[string][]string{
		"no results flag":   {"lessons", "--decisions", decided},
		"no decisions flag": {"lessons", "--results", results},
		"minimum of zero":   {"lessons", "--results", results, "--decisions", decided, "--min-cases", "0"},
		"extra argument":    {"lessons", "--results", results, "--decisions", decided, "extra"},
		"unknown flag":      {"lessons", "--results", results, "--decisions", decided, "--playbook", "book.json"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			if code := run(args, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "dramaturg lessons") {
				t.Errorf("exit %d, stderr %q", code, &errOut)
			}
		})
	}
}

const draftingRunner = `id=$(sed -n 's/^  "id": "\(.*\)",$/\1/p' "$DRAMATURG_CASE_FILE")
revision=$(sed -n 's/^  "revision": "\(.*\)",$/\1/p' "$DRAMATURG_CASE_FILE")
cat >prompt.txt
if grep -q "owner-a" prompt.txt "$DRAMATURG_CASE_FILE"; then exit 9; fi
grep -q "No rollback step was listed." prompt.txt || exit 8
printf '{"schema_version":"v1","case_id":"%s","case_revision":"%s","verdict":"%s","confidence":"medium","reason":"The stated reason names it.",%s}\n' "$id" "$revision" `

func lessonReasons(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reasons.json")
	body := `{"schema_version":"v1","reasons":[{"scope":"acme","case_id":"plan-101","case_revision":"r1","reason":"No rollback step was listed."}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func bindLessonResults(t *testing.T, results, decided string) {
	t.Helper()
	source, err := os.Open(decided)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	set, err := decisions.Read(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"plan-101", "plan-102"} {
		path := filepath.Join(results, id+".result.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var result backtest.Result
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		d, _ := set.Find("acme", id, "r1")
		result.DecisionDigest = backtest.DecisionDigest(d)
		if data, err = json.Marshal(result); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func draftedLesson(t *testing.T, runner string, extra ...string) (lessons.Proposal, string) {
	t.Helper()
	results, decided := lessonInputs(t)
	bindLessonResults(t, results, decided)
	var out, errOut bytes.Buffer
	args := append([]string{"lessons", "--results", results, "--decisions", decided, "--runner", fakeRunner(t, runner), "--reasons", lessonReasons(t)}, extra...)
	if code := run(args, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, &errOut)
	}
	file, err := lessons.Parse(out.Bytes())
	if err != nil || len(file.Proposals) != 1 {
		t.Fatalf("%v\n%s", err, &out)
	}
	return file.Proposals[0], errOut.String()
}

func TestLessonsDraftsThePreferenceWithTheRunnerAndRecordsTheRun(t *testing.T) {
	records := filepath.Join(t.TempDir(), "runs.jsonl")
	runner := draftingRunner + `recommend '"recommended_answer":"Send back plans that list no rollback step.","evidence_ids":["supporting-1"]'`

	p, _ := draftedLesson(t, runner, "--record", records, "--runner-label", "fake")

	if p.Status != "proposed" || p.ProposedText != "Send back plans that list no rollback step." || p.Draft == nil || p.Draft.Status != lessons.DraftDrafted || p.Draft.StatedReasons != 1 {
		t.Fatalf("proposal %+v, draft %+v", p, p.Draft)
	}
	written, err := os.ReadFile(records)
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		RunID, Command, Scope, Outcome string
		DecisionKind                   string `json:"decision_kind"`
		CaseID                         string `json:"case_id"`
		RunnerLabel                    string `json:"runner_label"`
	}
	if err := json.Unmarshal(written, &recorded); err != nil {
		t.Fatalf("%v\n%s", err, written)
	}
	if recorded.Command != "lessons" || recorded.DecisionKind != lessons.DraftKind || recorded.CaseID != p.ID || recorded.Scope != "acme" || recorded.Outcome != "advice" || recorded.RunnerLabel != "fake" {
		t.Errorf("record %+v", recorded)
	}
	for _, private := range []string{"rollback", "owner-a", "stated reason"} {
		if strings.Contains(string(written), private) {
			t.Errorf("the run record holds %q", private)
		}
	}
}

func TestLessonsKeepsAProposalWithoutTextWhenTheRunnerAbstainsOrFails(t *testing.T) {
	t.Setenv("DRAMATURG_TELEMETRY", "off")
	for name, tc := range map[string]struct {
		runner, status, failure string
	}{
		"abstains":       {draftingRunner + `abstain '"missing_facts":["what separates the decisions"]'`, lessons.DraftAbstained, ""},
		"exits non-zero": {"exit 3", lessons.DraftFailed, "runner_failed"},
		"prints nothing": {"cat >/dev/null", lessons.DraftFailed, "no_advice"},
	} {
		t.Run(name, func(t *testing.T) {
			p, warned := draftedLesson(t, tc.runner)

			if p.ProposedText != "" || p.Draft == nil || p.Draft.Status != tc.status || p.Draft.Failure != tc.failure || len(p.Supporting) != 1 {
				t.Errorf("proposal %+v, draft %+v", p, p.Draft)
			}
			if (tc.status == lessons.DraftFailed) != strings.Contains(warned, "not drafted") {
				t.Errorf("stderr %q", warned)
			}
		})
	}
}

func TestLessonsDoesNotCallTheRunnerWhenTheOutFileAlreadyExists(t *testing.T) {
	results, decided := lessonInputs(t)
	dir := t.TempDir()
	target, called, records := filepath.Join(dir, "proposals.json"), filepath.Join(dir, "called"), filepath.Join(dir, "runs.jsonl")
	if err := os.WriteFile(target, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer

	code := run([]string{"lessons", "--results", results, "--decisions", decided, "--out", target,
		"--runner", fakeRunner(t, "touch '"+called+"'"), "--record", records}, &out, &errOut)

	if code != 1 || !strings.Contains(errOut.String(), "already exists") {
		t.Errorf("exit %d, stderr %q", code, &errOut)
	}
	for _, path := range []string{called, records} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s exists: the runner was called for output that could not be written", filepath.Base(path))
		}
	}
	if kept, err := os.ReadFile(target); err != nil || string(kept) != "kept" {
		t.Errorf("the existing file changed: %q (%v)", kept, err)
	}
}

func TestLessonsKeepsRunRecordsApartFromItsInputsAndOutputBeforeCallingTheRunner(t *testing.T) {
	for name, place := range map[string]func(t *testing.T, results, decided, reasons, out string) (flag string){
		"the reasons file":   func(t *testing.T, _, _, reasons, _ string) string { return reasons },
		"the decisions file": func(t *testing.T, _, decided, _, _ string) string { return decided },
		"a result file": func(t *testing.T, results, _, _, _ string) string {
			return filepath.Join(results, "plan-101.result.json")
		},
		"a new file among the results": func(t *testing.T, results, _, _, _ string) string {
			return filepath.Join(results, "late.result.json")
		},
		"the output file": func(t *testing.T, _, _, _, out string) string { return out },
		"a link to the decisions from the environment": func(t *testing.T, _, decided, _, _ string) string {
			link := filepath.Join(t.TempDir(), "runs.jsonl")
			if err := os.Link(decided, link); err != nil {
				t.Skip(err)
			}
			t.Setenv("DRAMATURG_RECORD_FILE", link)
			return ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			results, decided := lessonInputs(t)
			reasons := lessonReasons(t)
			dir := t.TempDir()
			out, called := filepath.Join(dir, "proposals.json"), filepath.Join(dir, "called")
			before := map[string][]byte{}
			for _, path := range []string{decided, reasons, filepath.Join(results, "plan-101.result.json")} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				before[path] = data
			}
			args := []string{"lessons", "--results", results, "--decisions", decided, "--reasons", reasons, "--out", out, "--runner", fakeRunner(t, "touch '"+called+"'")}
			if flag := place(t, results, decided, reasons, out); flag != "" {
				args = append(args, "--record", flag)
			}
			var stdout, errOut bytes.Buffer

			code := run(args, &stdout, &errOut)

			if code != 1 || !strings.Contains(errOut.String(), "kept apart") {
				t.Errorf("exit %d, stderr %q", code, &errOut)
			}
			for _, path := range []string{called, out, filepath.Join(results, "late.result.json")} {
				if _, err := os.Lstat(path); err == nil {
					t.Errorf("%s exists after a refused run", filepath.Base(path))
				}
			}
			for path, want := range before {
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
					t.Errorf("%s changed (%v)", filepath.Base(path), err)
				}
			}
		})
	}
}

func TestLessonsDoesNotSendUnboundResultsToTheRunner(t *testing.T) {
	t.Setenv("DRAMATURG_TELEMETRY", "off")
	results, decided := lessonInputs(t)
	called := filepath.Join(t.TempDir(), "called")
	var out, errOut bytes.Buffer

	code := run([]string{"lessons", "--results", results, "--decisions", decided, "--runner", fakeRunner(t, "touch '"+called+"'")}, &out, &errOut)

	file, err := lessons.Parse(out.Bytes())
	if code != 0 || err != nil || len(file.Proposals) != 1 {
		t.Fatalf("exit %d, %v\n%s%s", code, err, &out, &errOut)
	}
	p := file.Proposals[0]
	if p.Draft == nil || p.Draft.Status != lessons.DraftFailed || p.Draft.Failure != lessons.FailureNotBound || p.ProposedText != "" {
		t.Errorf("draft %+v, text %q", p.Draft, p.ProposedText)
	}
	if _, err := os.Stat(called); err == nil || !strings.Contains(errOut.String(), "--resume") {
		t.Errorf("the runner was called (%v) or the fix was not named: %q", err == nil, &errOut)
	}
}

func TestLessonsChecksEveryProposalBeforeTheFirstRunnerCall(t *testing.T) {
	results, decided := lessonInputs(t)
	bindLessonResults(t, results, decided)
	disagreed := false
	unadvised, err := json.Marshal(backtest.Result{
		SchemaVersion: "v1", Scope: "acme", CaseID: "question-9", CaseRevision: "r1", DecisionKind: "question",
		Source: "human", Outcome: "unknown", Status: backtest.StatusJudged, Agreed: &disagreed,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(results, "question-9.result.json"), unadvised, 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(decided)
	if err != nil {
		t.Fatal(err)
	}
	extra := `,{"scope":"acme","case_id":"question-9","case_revision":"r1","source":"human","decided_at":"2026-03-04T09:00:00Z","asked_person_id":"owner-a","answer":"Wait a week."}]}`
	if err := os.WriteFile(decided, []byte(strings.TrimSuffix(string(body), "]}")+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	called, records := filepath.Join(dir, "called"), filepath.Join(dir, "runs.jsonl")
	var out, errOut bytes.Buffer

	code := run([]string{"lessons", "--results", results, "--decisions", decided, "--runner", fakeRunner(t, "touch '"+called+"'"), "--record", records}, &out, &errOut)

	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), `case "question-9"`) {
		t.Errorf("exit %d, stdout %q, stderr %q", code, &out, &errOut)
	}
	for _, path := range []string{called, records} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s exists: a runner call was made before every proposal was checked", filepath.Base(path))
		}
	}
}

func TestLessonsStillDraftsWhenRunRecordsHaveNowhereToGo(t *testing.T) {
	for _, name := range []string{"HOME", "USERPROFILE", "DRAMATURG_RECORD_FILE", "DRAMATURG_TELEMETRY", "DO_NOT_TRACK"} {
		t.Setenv(name, "")
	}
	runner := draftingRunner + `recommend '"recommended_answer":"Send back plans that list no rollback step.","evidence_ids":["supporting-1"]'`

	p, warned := draftedLesson(t, runner)

	if p.Draft == nil || p.Draft.Status != lessons.DraftDrafted || !strings.Contains(warned, "run record not written") {
		t.Errorf("draft %+v, stderr %q; a missing record location should warn and not stop the draft", p.Draft, warned)
	}
}

func TestLessonsRunnerInputErrors(t *testing.T) {
	t.Setenv("DRAMATURG_TELEMETRY", "off")
	results, decided := lessonInputs(t)
	reasons := lessonReasons(t)
	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"reasons without a runner":             {[]string{"--reasons", reasons}, 2},
		"a label without a runner":             {[]string{"--runner-label", "fake"}, 2},
		"a record without a runner":            {[]string{"--record", filepath.Join(t.TempDir(), "runs.jsonl")}, 2},
		"a timeout without a runner":           {[]string{"--timeout", "10s"}, 2},
		"an environment name without a runner": {[]string{"--runner-env", "TOKEN"}, 2},
		"no time for the runner":               {[]string{"--runner", "true", "--timeout", "0s"}, 2},
		"reasons that are not a reasons file":  {[]string{"--runner", "true", "--reasons", decided}, 1},
		"missing reasons":                      {[]string{"--runner", "true", "--reasons", filepath.Join(t.TempDir(), "none.json")}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			args := append([]string{"lessons", "--results", results, "--decisions", decided}, tc.args...)

			if code := run(args, &out, &errOut); code != tc.code || out.Len() != 0 || errOut.Len() == 0 {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit %d", code, &out, &errOut, tc.code)
			}
		})
	}
}
