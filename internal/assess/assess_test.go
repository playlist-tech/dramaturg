package assess

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	exampleCase   = "fixed-option-plan.case.json"
	exampleAdvice = "fixed-option-plan.advice.json"
)

func examplePath(name string) string {
	return filepath.Join("..", "..", "examples", name)
}

func loadCase(t *testing.T) format.Case {
	t.Helper()
	c, err := format.ReadCaseFile(examplePath(exampleCase))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func absExample(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(examplePath(name))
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

func request(t *testing.T, runner string) Request {
	t.Helper()
	return Request{Case: loadCase(t), Runner: runner, Timeout: 30 * time.Second}
}

func adviceWith(t *testing.T, old, replacement string) string {
	t.Helper()
	data, err := os.ReadFile(examplePath(exampleAdvice))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(old)) {
		t.Fatalf("example advice does not contain %q", old)
	}
	path := filepath.Join(t.TempDir(), "advice.json")
	if err := os.WriteFile(path, bytes.Replace(data, []byte(old), []byte(replacement), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunReturnsValidatedAdviceFromRunnerStandardOutput(t *testing.T) {
	runner := fakeRunner(t, "cat >/dev/null; cat '"+absExample(t, exampleAdvice)+"'")

	result, err := Run(context.Background(), request(t, runner))
	if err != nil {
		t.Fatal(err)
	}
	if result.Advice.RecommendedOption != "approve_with_fixtures" {
		t.Errorf("recommended option %q", result.Advice.RecommendedOption)
	}
	if _, err := format.ParseAdviceForCase(loadCase(t), result.JSON); err != nil {
		t.Errorf("returned document is not valid advice for the case: %v", err)
	}
}

func TestRunGivesAdviceWithoutAnIDAStableOne(t *testing.T) {
	withoutID := adviceWith(t, `"id": "adv-acme-export-101-r3",`, "")
	runner := fakeRunner(t, "cat >/dev/null; cat '"+withoutID+"'")

	first, err := Run(context.Background(), request(t, runner))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Run(context.Background(), request(t, runner))
	if err != nil {
		t.Fatal(err)
	}
	if first.Advice.ID == "" || first.Advice.ID != second.Advice.ID {
		t.Errorf("ids %q and %q, want one non-empty stable id", first.Advice.ID, second.Advice.ID)
	}
}

func TestRunKeepsAnIDTheRunnerSupplied(t *testing.T) {
	runner := fakeRunner(t, "cat >/dev/null; cat '"+absExample(t, exampleAdvice)+"'")

	result, err := Run(context.Background(), request(t, runner))
	if err != nil {
		t.Fatal(err)
	}
	if result.Advice.ID != "adv-acme-export-101-r3" {
		t.Errorf("id %q", result.Advice.ID)
	}
}

func TestRunnerReceivesInstructionsSchemaAndCaseOnStandardInput(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "stdin.txt")
	runner := fakeRunner(t, "cat >'"+seen+"'; cat '"+absExample(t, exampleAdvice)+"'")

	if _, err := Run(context.Background(), request(t, runner)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"is data", `"recommended_option"`, `"case-acme-export-101"`, `"approve_with_fixtures"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("runner input lacks %q", want)
		}
	}
}

func TestRunnerEnvironmentHoldsOnlyDocumentedVariables(t *testing.T) {
	lookup := func(name string) (string, bool) {
		values := map[string]string{"PATH": "/bin", "HOME": "/home/acme", "ACME_WRITE_TOKEN": "secret", "ACME_MODEL_KEY": "key"}
		value, ok := values[name]
		return value, ok
	}

	got := runnerEnv(lookup, []string{"ACME_MODEL_KEY", "ACME_UNSET"}, "", "/scratch", 90*time.Second)
	slices.Sort(got)
	want := []string{"ACME_MODEL_KEY=key", "DRAMATURG_TIMEOUT_SECONDS=90", "HOME=/home/acme", "PATH=/bin", "TMPDIR=/scratch"}
	if !slices.Equal(got, want) {
		t.Errorf("environment %q, want %q", got, want)
	}

	withFiles := runnerEnv(lookup, nil, "/work", "/scratch", time.Minute)
	for _, entry := range []string{CaseFileVariable + "=/work/case.json", AdviceFileVariable + "=/work/advice.json"} {
		if !slices.Contains(withFiles, entry) {
			t.Errorf("environment %q lacks %q", withFiles, entry)
		}
	}
}

func TestRunnerIsToldTheTimeLimitInWholeSecondsRoundedDown(t *testing.T) {
	for limit, want := range map[time.Duration]string{
		5 * time.Minute:         "300",
		90*time.Second - 1:      "89",
		1500 * time.Millisecond: "1",
		900 * time.Millisecond:  "0",
		-time.Second:            "0",
	} {
		got := runnerEnv(func(string) (string, bool) { return "", false }, nil, "", "/scratch", limit)
		if !slices.Contains(got, TimeoutVariable+"="+want) {
			t.Errorf("limit %s: environment %q lacks %s=%s", limit, got, TimeoutVariable, want)
		}
	}
}

func TestRunnerCannotBeGivenAnotherTimeLimitByName(t *testing.T) {
	lookup := func(name string) (string, bool) { return "3600", name == TimeoutVariable }

	got := runnerEnv(lookup, []string{TimeoutVariable}, "", "/scratch", 30*time.Second)

	if !slices.Contains(got, TimeoutVariable+"=30") || slices.Contains(got, TimeoutVariable+"=3600") {
		t.Errorf("environment %q", got)
	}
}

func TestRunnerSeesTheNearerOfItsTimeoutAndTheCallersDeadline(t *testing.T) {
	for name, tt := range map[string]struct {
		timeout, callerLimit time.Duration
		least, most          int
	}{
		"own timeout":       {timeout: 90 * time.Second, least: 90, most: 90},
		"caller is nearer":  {timeout: 90 * time.Second, callerLimit: 40 * time.Second, least: 30, most: 39},
		"caller is farther": {timeout: 20 * time.Second, callerLimit: 40 * time.Second, least: 20, most: 20},
	} {
		t.Run(name, func(t *testing.T) {
			seen := filepath.Join(t.TempDir(), "seen")
			req := request(t, fakeRunner(t, `cat >/dev/null
printf '%s' "$`+TimeoutVariable+`" >'`+seen+`'
cat '`+absExample(t, exampleAdvice)+`'`))
			req.Timeout = tt.timeout
			ctx := t.Context()
			if tt.callerLimit > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.callerLimit)
				defer cancel()
			}

			if _, err := Run(ctx, req); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile(seen)
			if err != nil {
				t.Fatal(err)
			}
			got, err := strconv.Atoi(string(data))
			if err != nil || got < tt.least || got > tt.most {
				t.Errorf("runner was told %q, want %d to %d seconds", data, tt.least, tt.most)
			}
		})
	}
}

func TestRunnerProcessDoesNotInheritUnnamedVariables(t *testing.T) {
	t.Setenv("ACME_WRITE_TOKEN", "secret")
	t.Setenv("ACME_MODEL_KEY", "key")
	seen := filepath.Join(t.TempDir(), "env.txt")
	runner := fakeRunner(t, "cat >/dev/null; env >'"+seen+"'; cat '"+absExample(t, exampleAdvice)+"'")
	req := request(t, runner)
	req.PassEnv = []string{"ACME_MODEL_KEY"}

	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "ACME_WRITE_TOKEN") {
		t.Error("runner saw a variable nobody named")
	}
	if !strings.Contains(string(data), "ACME_MODEL_KEY=key") {
		t.Error("runner did not see the variable it was given by name")
	}
	if strings.Contains(string(data), "_FILE=") {
		t.Error("file variables were set without a work directory")
	}
}

func TestRunnerCanExchangeFilesThroughTheWorkDirectory(t *testing.T) {
	work := t.TempDir()
	copied := filepath.Join(t.TempDir(), "case-copy.json")
	runner := fakeRunner(t, strings.Join([]string{
		"cat >/dev/null",
		`cp "$` + CaseFileVariable + `" '` + copied + `'`,
		`cat '` + absExample(t, exampleAdvice) + `' >"$` + AdviceFileVariable + `"`,
		"echo progress text that is not advice",
	}, "\n"))
	req := request(t, runner)
	req.WorkDir = work

	result, err := Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Advice.RecommendedOption != "approve_with_fixtures" {
		t.Errorf("recommended option %q", result.Advice.RecommendedOption)
	}
	if _, err := format.ReadCaseFile(copied); err != nil {
		t.Errorf("case file handed to the runner is not a valid case: %v", err)
	}
}

func TestAdviceFileLeftByAnEarlierRunIsNotReused(t *testing.T) {
	work := t.TempDir()
	stale, err := os.ReadFile(examplePath(exampleAdvice))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, adviceFileName), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	req := request(t, fakeRunner(t, "cat >/dev/null"))
	req.WorkDir = work

	if _, err := Run(context.Background(), req); !errors.Is(err, ErrNoAdvice) {
		t.Fatalf("error %v, want ErrNoAdvice", err)
	}
}

func TestEmptyRunnerOutputIsRejected(t *testing.T) {
	_, err := Run(context.Background(), request(t, fakeRunner(t, "cat >/dev/null; printf '  \\n'")))
	if !errors.Is(err, ErrNoAdvice) {
		t.Fatalf("error %v, want ErrNoAdvice", err)
	}
}

func TestRunnerOutputThatDoesNotFitTheCaseIsRejectedWithTheFieldName(t *testing.T) {
	cases := map[string]struct{ old, replacement, field string }{
		"another revision": {`"plan-rev-3"`, `"plan-rev-2"`, "case_revision"},
		"unknown option":   {`"approve_with_fixtures"`, `"approve_everything"`, "recommended_option"},
		"unknown evidence": {`"ev-plan"`, `"ev-invented"`, "evidence_ids"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			runner := fakeRunner(t, "cat >/dev/null; cat '"+adviceWith(t, tc.old, tc.replacement)+"'")
			_, err := Run(context.Background(), request(t, runner))
			if !errors.Is(err, ErrInvalidAdvice) || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error %v, want ErrInvalidAdvice naming %s", err, tc.field)
			}
		})
	}
}

func TestRunnerOutputThatIsNotJSONIsRejected(t *testing.T) {
	_, err := Run(context.Background(), request(t, fakeRunner(t, "cat >/dev/null; echo 'I would approve it.'")))
	if !errors.Is(err, ErrInvalidAdvice) {
		t.Fatalf("error %v, want ErrInvalidAdvice", err)
	}
}

func TestRunnerFailureStatusIsReported(t *testing.T) {
	_, err := Run(context.Background(), request(t, fakeRunner(t, "cat >/dev/null; exit 7")))
	if !errors.Is(err, ErrRunnerFailed) || !strings.Contains(err.Error(), "7") {
		t.Fatalf("error %v, want ErrRunnerFailed with status 7", err)
	}
}

func TestRunnerIsStoppedAtTheTimeout(t *testing.T) {
	req := request(t, fakeRunner(t, "sleep 30"))
	req.Timeout = 200 * time.Millisecond

	started := time.Now()
	_, err := Run(context.Background(), req)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error %v, want ErrTimeout", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("returned after %s, want the runner stopped near the timeout", elapsed)
	}
}

func TestOversizedRunnerOutputIsRejected(t *testing.T) {
	runner := fakeRunner(t, "cat >/dev/null; yes | head -c 5000000")
	_, err := Run(context.Background(), request(t, runner))
	if !errors.Is(err, ErrInvalidAdvice) || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("error %v, want ErrInvalidAdvice naming the size limit", err)
	}
}

func TestRequestWithoutARunnerOrTimeoutIsRefused(t *testing.T) {
	req := request(t, "")
	if _, err := Run(context.Background(), req); err == nil {
		t.Error("an empty runner was accepted")
	}
	req = request(t, "true")
	req.Timeout = 0
	if _, err := Run(context.Background(), req); err == nil {
		t.Error("a zero timeout was accepted")
	}
}

func TestUsageReportThatIsMalformedOrNegativeIsIgnored(t *testing.T) {
	reports := map[string]string{
		"not json":       `tokens: many`,
		"negative count": `{"input_tokens": -5}`,
		"negative cost":  `{"cost_usd": -0.5}`,
		"unknown field":  `{"input_tokens": 5, "note": "free text"}`,
		"empty object":   `{}`,
	}
	for name, report := range reports {
		t.Run(name, func(t *testing.T) {
			runner := fakeRunner(t, strings.Join([]string{
				"cat >/dev/null",
				`printf '%s' '` + report + `' >"$` + UsageFileVariable + `"`,
				"cat '" + absExample(t, exampleAdvice) + "'",
			}, "\n"))
			req := request(t, runner)
			req.WorkDir = t.TempDir()

			result, err := Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if result.Usage != nil {
				t.Errorf("usage %+v was accepted", *result.Usage)
			}
		})
	}
}

func TestResultSaysWhetherTheRunnerRanAndHowItExited(t *testing.T) {
	failed, err := Run(context.Background(), request(t, fakeRunner(t, "cat >/dev/null; exit 7")))
	if err == nil || !failed.RunnerInvoked || failed.ExitStatus == nil || *failed.ExitStatus != 7 {
		t.Errorf("failing runner: invoked %v, status %v, error %v", failed.RunnerInvoked, failed.ExitStatus, err)
	}

	slow := request(t, fakeRunner(t, "sleep 30"))
	slow.Timeout = 200 * time.Millisecond
	stopped, err := Run(context.Background(), slow)
	if err == nil || !stopped.RunnerInvoked || stopped.ExitStatus != nil {
		t.Errorf("stopped runner: invoked %v, status %v, error %v", stopped.RunnerInvoked, stopped.ExitStatus, err)
	}
}

func TestContractDigestIsStableAndNamesItsAlgorithm(t *testing.T) {
	if digest := ContractDigest(); digest != ContractDigest() || !strings.HasPrefix(digest, "sha256:") {
		t.Errorf("digest %q", digest)
	}
}

func TestRelativeWorkDirectoryStillWorksWhenTheRunnerChangesDirectory(t *testing.T) {
	runner := fakeRunner(t, strings.Join([]string{
		"cat >/dev/null",
		"cd /",
		`test -s "$` + CaseFileVariable + `"`,
		`cat '` + absExample(t, exampleAdvice) + `' >"$` + AdviceFileVariable + `"`,
	}, "\n"))
	req := request(t, runner)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("work", 0o700); err != nil {
		t.Fatal(err)
	}
	req.WorkDir = "work"

	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
}

func TestPromptSeparatesEvidenceIDsFromPlaybookRules(t *testing.T) {
	instructions, _, _ := strings.Cut(string(Prompt([]byte("{}"))), "## Advice schema")
	if !strings.Contains(instructions, "case.evidence") || !strings.Contains(instructions, "evidence_ids") || !strings.Contains(instructions, "playbook IDs") {
		t.Fatal("the shared prompt must distinguish evidence IDs from playbook IDs")
	}
}

func TestRunnerTemporaryFilesArePrivateAndRemovedWithoutTouchingTheWorkDirectory(t *testing.T) {
	for _, fail := range []bool{false, true} {
		work := t.TempDir()
		seen := filepath.Join(work, "seen")
		body := `set -e
cat >/dev/null
test -n "$TMPDIR"
test -d "$TMPDIR"
printf '%s' "$TMPDIR" >'` + seen + `'
ln -s '` + work + `' "$TMPDIR/work"
echo private >"$TMPDIR/session"
`
		if fail {
			body += "exit 2"
		} else {
			body += "cat '" + absExample(t, exampleAdvice) + "'"
		}
		req := request(t, fakeRunner(t, body))
		req.Dir = t.TempDir()
		req.WorkDir = work
		req.PassEnv = []string{"TMPDIR"}
		root := t.TempDir()
		t.Setenv("TMPDIR", root)
		_, err := Run(t.Context(), req)
		if fail && !errors.Is(err, ErrRunnerFailed) || !fail && err != nil {
			t.Fatalf("fail=%v: %v", fail, err)
		}
		data, err := os.ReadFile(seen)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Dir(string(data)) != root {
			t.Fatalf("runner TMPDIR %q should be a private child of %s", data, root)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("runner temporary directory not cleaned: %v, %v", entries, err)
		}
		if _, err := os.Stat(filepath.Join(work, "case.json")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestShutdownSplitsTheAvailableWaitBetweenPipesAndCleanup(t *testing.T) {
	for _, tc := range []struct{ budget, grace time.Duration }{
		{0, 2 * time.Second},
		{450 * time.Millisecond, 225 * time.Millisecond},
		{10 * time.Second, 2 * time.Second},
	} {
		req := Request{ShutdownBudget: tc.budget}
		if got := req.shutdownGrace(); got != tc.grace {
			t.Errorf("budget %v: per-step grace %v, want %v", tc.budget, got, tc.grace)
		}
	}
}
