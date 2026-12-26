package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const person = "person-0123456789abcdef"
const entry = `{"scope":"acme-ledger","case_id":"case-acme-export-101","case_revision":"plan-rev-3","decision_kind":"plan_approval","asked_at":"2026-03-14T16:20:00Z","asked_person_id":"` + person + `","case_file":"plan.case.json"}`
const hold = `,"hold":{"since":"2026-03-14T17:00:00Z","revisit_at":"2026-03-15T12:00:00Z"}`

func manifest(at, entries string) string {
	return `{"schema_version":"dramaturg.metronome.pending.v1","as_of":"` + at + `","pending":[` + entries + `]}`
}

func write(t *testing.T, dir, name, data string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixture(t *testing.T) options {
	t.Helper()
	dir := t.TempDir()
	return options{
		held:     write(t, dir, "held.json", manifest("2026-03-14T18:00:00Z", strings.TrimSuffix(entry, "}")+hold+"}")),
		current:  write(t, dir, "now.json", manifest("2026-03-15T12:00:00Z", entry)),
		casePath: write(t, dir, "plan.case.json", string(read(t, "../fixed-option-plan.case.json"))),
		archive:  dir, runner: "exit 97",
	}
}

func installCLI(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "dramaturg")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/dramaturg").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DO_NOT_TRACK", "1")
}

func TestRecheckKeepsBlindAndFreshScoresIndependent(t *testing.T) {
	cfg := fixture(t)
	installCLI(t, cfg.archive)
	blind := filepath.Join(cfg.archive, "blind")
	if err := os.Mkdir(blind, 0700); err != nil {
		t.Fatal(err)
	}
	original := write(t, blind, "a.case.json", string(read(t, cfg.casePath)))
	first := filepath.Join(blind, "a.attachment.json")
	cmd := exec.Command("dramaturg", "assess", "--case", original, "--runner", "cat >/dev/null; cat ../fixed-option-plan.advice.json", "--bind-to", person, "--out", first)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	before := read(t, first)
	cfg.runner = `cat >/dev/null; sed 's/approve_with_fixtures/send_back/g' ../fixed-option-plan.advice.json`
	if status, err := recheck(cfg); err != nil || status != "reassessed" {
		t.Fatalf("first check: %s, %v", status, err)
	}
	cfg.runner = "exit 97"
	if status, err := recheck(cfg); err != nil || status != "already recorded" {
		t.Fatalf("retry: %s, %v", status, err)
	}
	if !bytes.Equal(before, read(t, first)) {
		t.Fatal("blind attachment changed")
	}
	fresh := filepath.Join(cfg.archive, "refreshed")
	files, _ := filepath.Glob(filepath.Join(fresh, "*.attachment.json"))
	if len(files) != 1 {
		t.Fatalf("refresh files: %v", files)
	}
	a, err := attachment.Read(files[0])
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile(strings.TrimSuffix(files[0], ".attachment.json") + ".case.json")
	if err != nil || a.CheckCase(c) != nil || !attachment.MatchesRecipient(c.Scope, person, a.RecipientDigest) {
		t.Fatal("missing or invalid refreshed snapshot pair")
	}
	decisions := write(t, cfg.archive, "decisions.json", `{"schema_version":"v1","decisions":[{"scope":"acme-ledger","case_id":"case-acme-export-101","case_revision":"plan-rev-3","source":"human","decided_at":"2099-01-01T00:00:00Z","asked_person_id":"`+person+`","option_id":"send_back"}]}`)
	for dir, want := range map[string]bool{blind: false, fresh: true} {
		out := dir + "-results"
		score := exec.Command("dramaturg", "backtest", "--cases", blind, "--decisions", decisions, "--attachments", dir, "--match-asked-person", "--runner", "exit 97", "--out", out)
		if log, err := score.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, log)
		}
		results, _ := filepath.Glob(filepath.Join(out, "*.result.json"))
		if len(results) != 1 {
			t.Fatalf("results: %v", results)
		}
		var result struct {
			Agreed *bool `json:"agreed"`
		}
		if err := json.Unmarshal(read(t, results[0]), &result); err != nil || result.Agreed == nil || *result.Agreed != want {
			t.Fatalf("expected agreed %t from %s", want, dir)
		}
	}
}

func TestSkipUnlessTheSameQuestionAndRecipientLeaveAHold(t *testing.T) {
	for name, now := range map[string]string{
		"gone":           "",
		"revised":        strings.Replace(entry, "rev-3", "rev-4", 1),
		"other scope":    strings.Replace(entry, "acme-ledger", "acme-other", 1),
		"other kind":     strings.Replace(entry, "plan_approval", "other", 1),
		"new question":   strings.Replace(entry, "16:20", "16:21", 1),
		"no known owner": strings.Replace(entry, `"asked_person_id":"`+person+`",`, "", 1),
		"reassigned":     strings.Replace(entry, person, "person-abcdef0123456789", 1),
		"extended":       strings.TrimSuffix(entry, "}") + strings.Replace(hold, "03-15", "03-16", 1) + "}",
	} {
		t.Run(name, func(t *testing.T) {
			o := fixture(t)
			write(t, o.archive, "now.json", manifest("2026-03-15T12:00:00Z", now))
			if got, err := recheck(o); got != "skipped" || err != nil {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	o := fixture(t)
	write(t, o.archive, "held.json", manifest("2026-03-14T18:00:00Z", entry))
	if got, err := recheck(o); got != "skipped" || err != nil {
		t.Fatalf("never held: %q, %v", got, err)
	}
}

func TestRefuseAmbiguousPollsAndMismatchedCaseBeforeCallingRunner(t *testing.T) {
	for name, now := range map[string]string{
		"backwards":     manifest("2026-03-14T17:59:59Z", entry),
		"same instant":  manifest("2026-03-14T20:00:00+02:00", entry),
		"duplicates":    manifest("2026-03-15T12:00:00Z", entry+","+entry),
		"expired hold":  manifest("2026-03-15T12:00:00Z", strings.TrimSuffix(entry, "}")+hold+"}"),
		"duplicate key": manifest("2026-03-15T12:00:00Z", strings.Replace(entry, `"scope"`, `"scope":"other","scope"`, 1)),
		"wrong case":    manifest("2026-03-15T12:00:00Z", entry),
	} {
		t.Run(name, func(t *testing.T) {
			o := fixture(t)
			write(t, o.archive, "now.json", now)
			if name == "wrong case" {
				write(t, o.archive, "plan.case.json", strings.Replace(string(read(t, o.casePath)), "rev-3", "rev-4", 1))
			}
			if _, err := recheck(o); err == nil {
				t.Fatal("accepted invalid input")
			}
			if _, err := os.Stat(filepath.Join(o.archive, "refreshed")); !os.IsNotExist(err) {
				t.Fatal("started a refresh")
			}
		})
	}
}

func TestEarlyClearRetriesFromFreshEvidenceAndRejectsStaleReplay(t *testing.T) {
	cfg := fixture(t)
	write(t, cfg.archive, "now.json", manifest("2026-03-14T20:00:00Z", entry))
	installCLI(t, cfg.archive)
	if _, err := recheck(cfg); err == nil {
		t.Fatal("accepted runner failure")
	}
	files, err := os.ReadDir(filepath.Join(cfg.archive, "refreshed"))
	if err != nil || len(files) != 0 {
		t.Fatalf("failed attempt left files: %v, %v", files, err)
	}
	fresh := strings.Replace(string(read(t, cfg.casePath)), "Touches formatter", "Updated evidence touches formatter", 1)
	write(t, cfg.archive, "plan.case.json", fresh)
	cfg.runner = "grep -q 'Updated evidence' && cat ../fixed-option-plan.advice.json"
	if got, err := recheck(cfg); err != nil || got != "reassessed" {
		t.Fatalf("fresh attempt: %s, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.archive, "refresh-runs.jsonl")); !os.IsNotExist(err) {
		t.Fatal("telemetry disabled but record exists")
	}
	write(t, cfg.archive, "plan.case.json", string(read(t, "../fixed-option-plan.case.json")))
	if _, err := recheck(cfg); err == nil {
		t.Fatal("treated archived advice as current after evidence changed")
	}
}

func TestRecheckConsumesTwoPollsFromTheBundledExporter(t *testing.T) {
	dir := t.TempDir()
	installCLI(t, dir)
	bin := filepath.Join(dir, "dramaturg-metronome-export")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/dramaturg-metronome-export").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	events := write(t, dir, "events.json", `[
 {"seq":1,"id":"a","at":"2026-04-01T00:00:00Z","type":"workstream_created","data":{"workstream":"acme"}},
 {"seq":2,"id":"b","at":"2026-04-01T01:00:00Z","type":"item_added","data":{"workstream":"acme","item_id":"I1","title":"Export","owner":"pat@example.com"}},
 {"seq":3,"id":"c","at":"2026-04-01T02:00:00Z","type":"plan_proposed","data":{"item_id":"I1","approver":"pat@example.com","slices":[{"title":"Export","repo":"acme/file"}]}},
 {"seq":4,"id":"d","at":"2026-04-01T03:00:00Z","type":"flow_wait_annotated","data":{"subject":{"kind":"item","id":"I1"},"wait":{"at":"2026-04-01T03:00:00Z","revisit_at":"2026-04-02T00:00:00Z","by":"pat@example.com","reason":"Wait for review"}}}
]`)
	t.Setenv("EXAMPLE_KEY", strings.Repeat("a", 32))
	export := func(name, at string) string {
		t.Helper()
		cases := filepath.Join(dir, name)
		manifest := filepath.Join(cases, "pending.json")
		cmd := exec.Command(bin, "--pending", "--events", events, "--as-of", at, "--key-env", "EXAMPLE_KEY", "--cases-dir", cases, "--pending-out", manifest)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return manifest
	}
	o := options{
		archive:  dir,
		held:     export("held", "2026-04-01T04:00:00Z"),
		current:  export("current", "2026-04-02T00:00:00Z"),
		casePath: filepath.Join(dir, "current", "plan-I1-seq-3.case.json"),
		runner:   `cat >/dev/null; echo '{"schema_version":"v1","case_id":"plan-I1","case_revision":"seq-3","verdict":"abstain","confidence":"low","reason":"Check the review verdict.","missing_facts":["review: pending"]}'`,
	}
	if status, err := recheck(o); err != nil || status != "reassessed" {
		t.Fatalf("expected reassessment at revisit time, got %s, %v", status, err)
	}
}
