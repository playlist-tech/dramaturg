package metronome_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/report"
)

const (
	planOwner   = "pat@example.com"
	otherViewer = "sam@example.com"
)

type eventLog struct {
	t      *testing.T
	events []metronome.Event
}

func (l *eventLog) add(kind, at string, data map[string]any) {
	l.t.Helper()
	seq := int64(len(l.events) + 1)
	l.events = append(l.events, metronome.Event{Seq: seq, ID: "R" + at, Type: kind, At: ts(at), Data: mustRawJSON(l.t, data)})
}

func askedPlanAndQuestion(t *testing.T) *eventLog {
	t.Helper()
	l := &eventLog{t: t}
	l.add("workstream_created", "2026-05-01T09:00:00Z", map[string]any{"workstream": "acme"})
	l.add("item_added", "2026-05-01T09:01:00Z", map[string]any{
		"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
		"title": "Add a timeout", "intent": "Bound the run time.", "owner": planOwner, "predicted_tier": 3,
	})
	l.add("plan_proposed", "2026-05-01T09:02:00Z", map[string]any{
		"item_id": "I1", "approver": planOwner, "slices": []map[string]any{{"title": "Slice one", "repo": "acme/service"}},
	})
	l.add("flag_raised", "2026-05-01T09:02:01Z", map[string]any{
		"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "approve",
		"question": "Approve the plan for I1?", "owner": planOwner,
	})
	l.add("flag_raised", "2026-05-01T09:03:00Z", map[string]any{
		"flag_id": "F2", "subject": map[string]any{"kind": "item", "id": "I1"}, "ask": "answer",
		"question": "Use a five minute default?", "owner": planOwner,
	})
	return l
}

type caseIdentity struct {
	Scope        string `json:"scope"`
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
	FlagID       string `json:"flag_id"`
}

func openAsks(t *testing.T, events []metronome.Event, opts metronome.Options) map[string]caseIdentity {
	t.Helper()
	dir := t.TempDir()
	manifest := filepath.Join(dir, "pending.json")
	if _, err := metronome.ExportPendingEvents(events, metronome.PendingOptions{Options: opts}, filepath.Join(dir, "cases"), manifest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pending []caseIdentity `json:"pending"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	asks := map[string]caseIdentity{}
	for i, p := range doc.Pending {
		asks[p.FlagID] = p
		asks[fmt.Sprintf("#%d", i+1)] = p
	}
	return asks
}

func integrityFor(t *testing.T, ask caseIdentity, runID string) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{
		"schema_version": "v1", "scope": ask.Scope, "case_id": ask.CaseID, "case_revision": ask.CaseRevision,
		"run_id": runID, "recipient_digest": "sha256:0000",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (l *eventLog) recommend(at, id, flag, integrity string) {
	l.add("recommendation_attached", at, map[string]any{
		"id": id, "flag_id": flag, "owner": planOwner, "choice": "approve", "reason": "Small and reversible.",
		"advisor": "example-advisor", "integrity": integrity,
	})
}

func (l *eventLog) display(at, id, flag, surface, recipient string) {
	l.add("render_receipt", at, map[string]any{"flag_id": flag, "recommendation": id, "surface": surface, "recipient": recipient})
}

type writtenResponses struct {
	Responses []struct {
		caseIdentity
		RecommendationID string  `json:"recommendation_id"`
		State            string  `json:"state"`
		ShownAt          string  `json:"shown_at"`
		Response         *string `json:"response"`
		RespondedAt      *string `json:"responded_at"`
	} `json:"responses"`
	IDSource string `json:"id_source"`
}

func exportResponses(t *testing.T, events []metronome.Event, opts metronome.Options, pending bool) (writtenResponses, *metronome.ResponsesSummary, string) {
	t.Helper()
	dir := t.TempDir()
	opts.ResponsesPath = filepath.Join(dir, "out", "responses.json")
	var summary metronome.Summary
	var err error
	if pending {
		summary, err = metronome.ExportPendingEvents(events, metronome.PendingOptions{Options: opts}, filepath.Join(dir, "cases"), "")
	} else {
		summary, err = metronome.ExportEvents(events, opts, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := report.ReadResponses(opts.ResponsesPath); err != nil {
		t.Fatalf("the written file does not validate: %v", err)
	}
	data, err := os.ReadFile(opts.ResponsesPath)
	if err != nil {
		t.Fatal(err)
	}
	var written writtenResponses
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	return written, summary.Responses, string(data)
}

func TestResponsesAreShownOnlyByADisplayToTheOwnerTheyWerePreparedFor(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], "run-64879f7d6b960a01909762d9"))
	l.recommend("2026-05-01T10:00:01Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.display("2026-05-01T10:05:00Z", "F1.r1", "F1", "board", otherViewer)
	l.display("2026-05-01T10:06:00Z", "F2.r1", "F2", "board", otherViewer)
	l.display("2026-05-01T10:08:00Z", "F1.r1", "F1", "inbox", planOwner)
	l.display("2026-05-01T10:07:00Z", "F1.r1", "F1", "notification", planOwner)

	for name, pending := range map[string]bool{"with open asks": true, "with decisions": false} {
		t.Run(name, func(t *testing.T) {
			written, summary, raw := exportResponses(t, l.events, metronome.Options{}, pending)

			if written.IDSource != "run_id" || len(written.Responses) != 2 {
				t.Fatalf("got %+v", written)
			}
			plan, question := written.Responses[0], written.Responses[1]
			if plan.RecommendationID != "run-64879f7d6b960a01909762d9" || plan.caseIdentity.CaseID != asks["F1"].CaseID || plan.State != "open" || plan.ShownAt != "2026-05-01T10:07:00Z" {
				t.Errorf("plan row %+v; want the earliest display to the owner, on any surface, whatever order the receipts were recorded in", plan)
			}
			if question.RecommendationID != "run-1f5087db919ced5c123c7f50" || question.State != "open" || question.ShownAt != "" {
				t.Errorf("question row %+v; a display to someone else is not a display to the owner", question)
			}
			if plan.Response != nil || plan.RespondedAt != nil {
				t.Errorf("plan row carries a response the host never recorded: %+v", plan)
			}
			if *summary != (metronome.ResponsesSummary{Written: 2, DisplaysToOthers: 2}) {
				t.Errorf("summary %+v", *summary)
			}
			if strings.Contains(raw, "example.com") || strings.Contains(raw, "reversible") {
				t.Errorf("file holds a person or recommendation text:\n%s", raw)
			}
		})
	}
}

func TestAReplacedRecommendationIsSupersededAndTheLatestFollowsTheAsk(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], "run-a7937b64b8caa58f03721bb6"))
	l.display("2026-05-01T10:01:00Z", "F1.r1", "F1", "inbox", planOwner)
	l.recommend("2026-05-01T10:02:00Z", "F1.r2", "F1", integrityFor(t, asks["F1"], "run-16367aacb67a4a017c8da8ab"))
	l.recommend("2026-05-01T10:03:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.add("plan_approved", "2026-05-01T11:00:00Z", map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 3, "slice_ids": []string{"I1.1"}})
	l.add("flag_resolved", "2026-05-01T11:00:01Z", map[string]any{"flag_id": "F1", "owner": planOwner, "answer": "approved", "resolution": "answered"})
	l.add("flag_resolved", "2026-05-01T11:30:00Z", map[string]any{"flag_id": "F2", "resolution": "closed_without_answer"})

	written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)

	got := map[string]string{}
	for _, r := range written.Responses {
		got[r.RecommendationID] = r.State + " " + r.ShownAt
	}
	want := map[string]string{
		"run-a7937b64b8caa58f03721bb6": "superseded 2026-05-01T10:01:00Z",
		"run-16367aacb67a4a017c8da8ab": "decided ",
		"run-1f5087db919ced5c123c7f50": "closed_without_decision ",
	}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("%s is %q, want %q", id, got[id], state)
		}
	}
	if len(written.Responses) != len(want) || summary.Written != 3 {
		t.Errorf("rows %+v, summary %+v", written.Responses, *summary)
	}
}

func TestAnAskThatTimedOutClosedWithoutADecision(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.add("flag_timed_out", "2026-05-02T10:00:00Z", map[string]any{"flag_id": "F2"})

	written, _, _ := exportResponses(t, l.events, metronome.Options{}, true)

	if len(written.Responses) != 1 || written.Responses[0].State != "closed_without_decision" {
		t.Errorf("got %+v", written.Responses)
	}
}

func TestRecommendationsThatCannotBePlacedAreCountedAndLeftOut(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	elsewhere := asks["F1"]
	elsewhere.CaseID = asks["F2"].CaseID
	l.add("recommendation_attached", "2026-05-01T10:00:00Z", map[string]any{
		"id": "F1.r1", "flag_id": "F1", "owner": planOwner, "abstain": true, "reason": "Not enough to go on.",
		"advisor": "example-advisor", "integrity": integrityFor(t, asks["F1"], "run-4c0714964838a2e06429a7ac"),
	})
	l.recommend("2026-05-01T10:01:00Z", "F1.r2", "F1", "")
	l.recommend("2026-05-01T10:02:00Z", "F1.r3", "F1", `{"scope":"acme","case_id":"plan"}`)
	l.recommend("2026-05-01T10:03:00Z", "F1.r4", "F1", integrityFor(t, elsewhere, "run-7b1b763ee8f62eb88e4742a7"))
	l.recommend("2026-05-01T10:03:10Z", "F1.r5", "F1", strings.Replace(integrityFor(t, asks["F1"], "RUNID"), "RUNID", "run-pat@example.com approve it", 1))
	l.add("recommendation_attached", "2026-05-01T10:03:20Z", map[string]any{
		"id": "F1.r6", "flag_id": "F1", "owner": planOwner, "reason": "Nothing recommended.",
		"advisor": "example-advisor", "integrity": integrityFor(t, asks["F1"], "run-5fe15194f78b89a92ed5eadb"),
	})
	l.recommend("2026-05-01T10:04:00Z", "F9.r1", "F9", integrityFor(t, asks["F1"], "run-dcc8c7281ea5be253f88acc5"))
	l.recommend("2026-05-01T10:05:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-0967115f2813a3541eaef77d"))
	l.recommend("2026-05-01T10:06:00Z", "F2.r2", "F2", integrityFor(t, asks["F2"], "run-0967115f2813a3541eaef77d"))
	l.display("2026-05-01T10:07:00Z", "F7.r1", "F7", "inbox", planOwner)
	l.display("2026-05-01T10:08:00Z", "F2.r2", "F1", "inbox", planOwner)

	written, summary, raw := exportResponses(t, l.events, metronome.Options{}, true)

	want := metronome.ResponsesSummary{
		Written: 1, Abstained: 1, NoChoiceOrAnswer: 1, NoIntegrity: 3, IdentityMismatch: 1, AskNotExported: 1, RepeatedRunID: 1, DisplaysUnplaced: 2,
	}
	if strings.Contains(raw, "example.com") {
		t.Errorf("a run id that is not a generated one reached the file:\n%s", raw)
	}
	if *summary != want {
		t.Errorf("summary %+v, want %+v", *summary, want)
	}
	if len(written.Responses) != 1 || written.Responses[0].RecommendationID != "run-0967115f2813a3541eaef77d" || written.Responses[0].State != "open" || written.Responses[0].ShownAt != "" {
		t.Errorf("rows %+v", written.Responses)
	}
}

func TestAnAbstentionThatReplacesARecommendationLeavesNoCurrentRow(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], "run-a7937b64b8caa58f03721bb6"))
	l.add("recommendation_attached", "2026-05-01T10:01:00Z", map[string]any{
		"id": "F1.r2", "flag_id": "F1", "owner": planOwner, "abstain": true, "reason": "The plan changed.",
		"advisor": "example-advisor", "integrity": integrityFor(t, asks["F1"], "run-4c0714964838a2e06429a7ac"),
	})

	written, summary, _ := exportResponses(t, l.events, metronome.Options{}, true)

	if len(written.Responses) != 1 || written.Responses[0].State != "superseded" || summary.Abstained != 1 {
		t.Errorf("rows %+v, summary %+v", written.Responses, *summary)
	}
}

func TestResponsesKeepToOneWorkstreamAndMatchRedactedCases(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("workstream_created", "2026-05-01T09:10:00Z", map[string]any{"workstream": "other"})
	l.add("item_added", "2026-05-01T09:11:00Z", map[string]any{
		"workstream": "other", "item_id": "I2", "ref": "https://example.com/issues/2",
		"title": "Rename a flag", "intent": "Clearer name.", "owner": planOwner,
	})
	l.add("flag_raised", "2026-05-01T09:12:00Z", map[string]any{
		"flag_id": "F3", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "answer",
		"question": "Keep the old name as an alias?", "owner": planOwner,
	})
	opts := metronome.Options{Redact: true, Key: []byte("a-stable-key-for-this-test")}
	asks := openAsks(t, l.events, opts)
	l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["#2"], "run-79f076abdd19a752db7267bf"))
	l.recommend("2026-05-01T10:01:00Z", "F3.r1", "F3", integrityFor(t, asks["#3"], "run-c9db44a210fca90e326642b4"))
	l.recommend("2026-05-01T10:02:00Z", "F8.r1", "F8", integrityFor(t, asks["#3"], "run-aaadfe63a914c7faf5197bd5"))

	opts.Workstream = "acme"
	written, summary, raw := exportResponses(t, l.events, opts, true)

	if len(written.Responses) != 1 || written.Responses[0].RecommendationID != "run-79f076abdd19a752db7267bf" || *summary != (metronome.ResponsesSummary{Written: 1}) {
		t.Errorf("rows %+v, summary %+v", written.Responses, *summary)
	}
	if strings.Contains(raw, "acme") || strings.Contains(raw, "F2") {
		t.Errorf("redacted file names the workstream or the ask:\n%s", raw)
	}
}

func TestResponsesAreNotWrittenOverOrBesideOtherOutputs(t *testing.T) {
	l := askedPlanAndQuestion(t)
	for name, place := range map[string]func(dir string) string{
		"an existing file": func(dir string) string {
			path := filepath.Join(dir, "kept.json")
			if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			return path
		},
		"inside the cases directory":                func(dir string) string { return filepath.Join(dir, "cases", "responses.json") },
		"the cases directory":                       func(dir string) string { return filepath.Join(dir, "cases") },
		"above the cases directory":                 func(dir string) string { return dir },
		"the decisions file":                        func(dir string) string { return filepath.Join(dir, "decisions.json") },
		"the decisions file in another letter case": func(dir string) string { return filepath.Join(dir, "DECISIONS.json") },
		"below the decisions file":                  func(dir string) string { return filepath.Join(dir, "decisions.json", "responses.json") },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			opts := metronome.Options{ResponsesPath: place(dir)}

			_, err := metronome.ExportEvents(l.events, opts, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))

			if err == nil || !strings.Contains(err.Error(), "responses output") {
				t.Fatalf("error %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "cases")); !os.IsNotExist(statErr) {
				t.Errorf("cases were written before the refusal")
			}
			if kept, readErr := os.ReadFile(filepath.Join(dir, "kept.json")); readErr == nil && string(kept) != "keep" {
				t.Errorf("the existing file was changed")
			}
		})
	}
}

func TestResponsesAndTheOtherOutputsCannotContainEachOther(t *testing.T) {
	l := askedPlanAndQuestion(t)
	for name, paths := range map[string]func(dir string) (responses, cases, manifest string){
		"cases below the responses file": func(dir string) (string, string, string) {
			return filepath.Join(dir, "r"), filepath.Join(dir, "r", "cases"), filepath.Join(dir, "pending.json")
		},
		"the manifest below the responses file": func(dir string) (string, string, string) {
			return filepath.Join(dir, "r"), filepath.Join(dir, "cases"), filepath.Join(dir, "r", "pending.json")
		},
		"the responses file below the manifest": func(dir string) (string, string, string) {
			return filepath.Join(dir, "pending.json", "r"), filepath.Join(dir, "cases"), filepath.Join(dir, "pending.json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			responses, cases, manifest := paths(dir)
			opts := metronome.PendingOptions{Options: metronome.Options{ResponsesPath: responses}}

			_, err := metronome.ExportPendingEvents(l.events, opts, cases, manifest)

			if err == nil || !strings.Contains(err.Error(), "responses output") {
				t.Fatalf("error %v", err)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("something was written before the refusal: %v", entries)
			}
		})
	}
}

func TestWithoutAResponsesPathNothingIsWrittenOrReported(t *testing.T) {
	l := askedPlanAndQuestion(t)
	dir := t.TempDir()

	summary, err := metronome.ExportPendingEvents(l.events, metronome.PendingOptions{}, filepath.Join(dir, "cases"), "")

	if err != nil || summary.Responses != nil {
		t.Fatalf("summary %+v, error %v", summary, err)
	}
	encoded, _ := json.Marshal(summary)
	if strings.Contains(string(encoded), "responses") {
		t.Errorf("summary mentions responses: %s", encoded)
	}
}

func (l *eventLog) approvePlan(at string, extra map[string]any) {
	l.add("plan_approved", at, map[string]any{"item_id": "I1", "revision": 3, "confirmed_tier": 3, "slice_ids": []string{"I1.1"}})
	l.resolve(at, "F1", "approved", extra)
}

func (l *eventLog) resolve(at, flag, answer string, extra map[string]any) {
	data := map[string]any{"flag_id": flag, "owner": planOwner, "answer": answer, "resolution": "answered"}
	for key, value := range extra {
		data[key] = value
	}
	l.add("flag_resolved", at, data)
}

func recorded(recommendation, response string) map[string]any {
	return map[string]any{
		"recommendation": recommendation, "recommendation_shown": true,
		"recommendation_response": response, "recommendation_response_reason": "Matches what I would do.",
	}
}

func responseOf(written writtenResponses, runID string) string {
	for _, row := range written.Responses {
		if row.RecommendationID != runID {
			continue
		}
		if row.Response == nil || row.RespondedAt == nil {
			return ""
		}
		return *row.Response + " " + *row.RespondedAt
	}
	return "no row"
}

func TestARecordedResponseIsCarriedForARecommendationShownToItsOwner(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], "run-64879f7d6b960a01909762d9"))
	l.recommend("2026-05-01T10:00:01Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.display("2026-05-01T10:05:00Z", "F1.r1", "F1", "inbox", planOwner)
	l.display("2026-05-01T10:06:00Z", "F2.r1", "F2", "board", otherViewer)
	l.approvePlan("2026-05-01T11:00:00Z", recorded("F1.r1", "accepted_unchanged"))
	l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", recorded("F2.r1", "edited"))

	written, summary, raw := exportResponses(t, l.events, metronome.Options{}, false)

	if got := responseOf(written, "run-64879f7d6b960a01909762d9"); got != "accepted_unchanged 2026-05-01T11:00:00Z" {
		t.Errorf("plan row response is %q, want the recorded response at the resolution time", got)
	}
	if got := responseOf(written, "run-1f5087db919ced5c123c7f50"); got != "" {
		t.Errorf("question row response is %q; its owner was never shown the recommendation", got)
	}
	if want := (metronome.ResponsesSummary{Written: 2, DisplaysToOthers: 1, Responded: 1, ResponsesWithoutDisplay: 1}); *summary != want {
		t.Errorf("summary %+v, want %+v", *summary, want)
	}
	if strings.Contains(raw, "Matches what I would do") {
		t.Errorf("file holds the stated reason:\n%s", raw)
	}

	host, err := report.ParseResponses([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	counts, err := host.Summarize(nil)
	if err != nil {
		t.Fatal(err)
	}
	if counts.AcceptedUnchanged != 1 || counts.Shown != 1 || counts.Unanswered != 0 {
		t.Errorf("report counts %+v, want one shown recommendation accepted unchanged", *counts)
	}
}

func TestEachRecordedResponseValueIsCarriedAndAnyOtherIsCounted(t *testing.T) {
	for value, carried := range map[string]bool{"accepted_unchanged": true, "edited": true, "rejected": true, "approved": false} {
		t.Run(value, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			asks := openAsks(t, l.events, metronome.Options{})
			l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
			l.display("2026-05-01T10:05:00Z", "F2.r1", "F2", "inbox", planOwner)
			l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", recorded("F2.r1", value))

			written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)

			want, wantSummary := "", metronome.ResponsesSummary{Written: 1, ResponsesUnrecognized: 1}
			if carried {
				want, wantSummary = value+" 2026-05-01T11:30:00Z", metronome.ResponsesSummary{Written: 1, Responded: 1}
			}
			if got := responseOf(written, "run-1f5087db919ced5c123c7f50"); got != want {
				t.Errorf("response is %q, want %q", got, want)
			}
			if *summary != wantSummary {
				t.Errorf("summary %+v, want %+v", *summary, wantSummary)
			}
		})
	}
}

func TestAResponseThatCannotBePlacedIsCountedAndLeftOut(t *testing.T) {
	l := askedPlanAndQuestion(t)
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], "run-a7937b64b8caa58f03721bb6"))
	l.display("2026-05-01T10:01:00Z", "F1.r1", "F1", "inbox", planOwner)
	l.recommend("2026-05-01T10:02:00Z", "F1.r2", "F1", integrityFor(t, asks["F1"], "run-16367aacb67a4a017c8da8ab"))
	l.display("2026-05-01T10:03:00Z", "F1.r2", "F1", "inbox", planOwner)
	l.recommend("2026-05-01T10:04:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.approvePlan("2026-05-01T11:00:00Z", recorded("F1.r1", "accepted_unchanged"))
	l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", recorded("F1.r2", "rejected"))
	l.display("2026-05-01T12:00:00Z", "F2.r1", "F2", "inbox", planOwner)

	written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)

	for _, row := range written.Responses {
		if row.Response != nil || row.RespondedAt != nil {
			t.Errorf("row %s carries a response: a replaced recommendation and one from another ask take none", row.RecommendationID)
		}
	}
	if want := (metronome.ResponsesSummary{Written: 3, ResponsesUnplaced: 2}); *summary != want {
		t.Errorf("summary %+v, want %+v", *summary, want)
	}
}

func TestAResponseCountsOnlyADisplayRecordedBeforeTheDecision(t *testing.T) {
	const decidedAt = "2026-05-01T11:30:00Z"
	for name, c := range map[string]struct {
		before, after string
		carried       bool
	}{
		"displayed later":                       {after: "2026-05-01T12:00:00Z"},
		"recorded later with the decision time": {after: decidedAt},
		"recorded later with an earlier time":   {after: "2026-05-01T10:30:00Z"},
		"recorded earlier at the decision time": {before: decidedAt, carried: true},
		"recorded earlier and again much later": {before: "2026-05-01T10:30:00Z", after: "2026-05-01T12:00:00Z", carried: true},
		"recorded earlier with a later time":    {before: "2026-05-01T12:00:00Z"},
		"never displayed to the owner":          {},
	} {
		t.Run(name, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			asks := openAsks(t, l.events, metronome.Options{})
			l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
			if c.before != "" {
				l.display(c.before, "F2.r1", "F2", "inbox", planOwner)
			}
			l.resolve(decidedAt, "F2", "Yes, five minutes.", recorded("F2.r1", "accepted_unchanged"))
			if c.after != "" {
				l.display(c.after, "F2.r1", "F2", "inbox", planOwner)
			}

			written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)

			want, wantSummary := "", metronome.ResponsesSummary{Written: 1, ResponsesWithoutDisplay: 1}
			if c.carried {
				want, wantSummary = "accepted_unchanged "+decidedAt, metronome.ResponsesSummary{Written: 1, Responded: 1}
			}
			if got := responseOf(written, "run-1f5087db919ced5c123c7f50"); got != want {
				t.Errorf("response is %q, want %q", got, want)
			}
			if *summary != wantSummary {
				t.Errorf("summary %+v, want %+v", *summary, wantSummary)
			}
		})
	}
}

func TestOnlyTheFirstResolutionOfAnAskSetsItsResponse(t *testing.T) {
	for name, c := range map[string]struct {
		first, second map[string]any
		want          string
	}{
		"a repeated resolution with another response": {recorded("F2.r1", "accepted_unchanged"), recorded("F2.r1", "rejected"), "accepted_unchanged 2026-05-01T11:30:00Z"},
		"a response only on the repeated resolution":  {nil, recorded("F2.r1", "rejected"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			asks := openAsks(t, l.events, metronome.Options{})
			l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
			l.display("2026-05-01T10:05:00Z", "F2.r1", "F2", "inbox", planOwner)
			l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", c.first)
			l.resolve("2026-05-01T13:00:00Z", "F2", "Yes, five minutes.", c.second)

			written, _, _ := exportResponses(t, l.events, metronome.Options{}, false)

			if got := responseOf(written, "run-1f5087db919ced5c123c7f50"); got != c.want {
				t.Errorf("response is %q, want %q: only the resolution that decided the ask counts", got, c.want)
			}
		})
	}
}

func TestARecordedResponseChangesNoCaseOrDecision(t *testing.T) {
	export := func(extra map[string]any) map[string]string {
		l := askedPlanAndQuestion(t)
		l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", extra)
		dir := t.TempDir()
		opts := metronome.Options{Key: []byte("0123456789abcdef0123456789abcdef")}
		if _, err := metronome.ExportEvents(l.events, opts, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json")); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			files[strings.TrimPrefix(path, dir)] = string(data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}

	without, with := export(nil), export(recorded("F2.r1", "rejected"))

	if len(without) < 2 || fmt.Sprint(without) != fmt.Sprint(with) {
		t.Errorf("the recorded response changed the cases or decisions:\nwithout %v\nwith %v", without, with)
	}
}

func TestUnplacedDisplaysAndResponsesAreCountedForTheChosenWorkstreamOnly(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.add("workstream_created", "2026-05-01T09:10:00Z", map[string]any{"workstream": "other"})
	l.add("item_added", "2026-05-01T09:11:00Z", map[string]any{
		"workstream": "other", "item_id": "I2", "ref": "https://example.com/issues/2",
		"title": "Rename a flag", "intent": "Clearer name.", "owner": planOwner,
	})
	l.add("flag_raised", "2026-05-01T09:12:00Z", map[string]any{
		"flag_id": "F3", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "answer",
		"question": "Keep the old name as an alias?", "owner": planOwner,
	})
	asks := openAsks(t, l.events, metronome.Options{})
	l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], "run-1f5087db919ced5c123c7f50"))
	l.display("2026-05-01T10:05:00Z", "F2.r9", "F2", "inbox", planOwner)
	l.display("2026-05-01T10:06:00Z", "F3.r9", "F3", "inbox", planOwner)
	l.display("2026-05-01T10:07:00Z", "F9.r1", "F9", "inbox", planOwner)
	l.resolve("2026-05-01T11:30:00Z", "F2", "Yes, five minutes.", recorded("F2.r9", "accepted_unchanged"))
	l.resolve("2026-05-01T11:31:00Z", "F3", "Yes, keep it.", recorded("F3.r9", "accepted_unchanged"))
	l.resolve("2026-05-01T11:32:00Z", "F9", "Yes.", recorded("F9.r1", "accepted_unchanged"))

	for workstream, want := range map[string]metronome.ResponsesSummary{
		"":      {Written: 1, DisplaysUnplaced: 3, ResponsesUnplaced: 3},
		"acme":  {Written: 1, DisplaysUnplaced: 2, ResponsesUnplaced: 2},
		"other": {DisplaysUnplaced: 2, ResponsesUnplaced: 2},
	} {
		for mode, pending := range map[string]bool{"with open asks": true, "with decisions": false} {
			t.Run("workstream "+workstream+" "+mode, func(t *testing.T) {
				written, summary, _ := exportResponses(t, l.events, metronome.Options{Workstream: workstream}, pending)

				if *summary != want {
					t.Errorf("summary %+v, want %+v: an ask placed in another workstream is not counted, one that cannot be placed still is", *summary, want)
				}
				if len(written.Responses) != want.Written {
					t.Errorf("rows %+v", written.Responses)
				}
			})
		}
	}
}
