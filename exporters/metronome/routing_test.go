package metronome_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
)

func TestRoutingErrorsOnlyStopExportsThatUseTheDecision(t *testing.T) {
	const later = "2026-05-01T10:01:00Z"
	l := askedPlanAndQuestion(t)
	l.resolve("2026-05-01T10:00:00Z", "F2", "Yes", map[string]any{"resolved_via": "private-marker", "resolved_by": "person"})
	l.add("workstream_created", later, map[string]any{"workstream": "other"})
	l.add("item_added", later, map[string]any{
		"workstream": "other", "item_id": "I2", "ref": "https://example.com/issues/2",
		"title": "Rename a flag", "intent": "Clearer name.", "owner": planOwner,
	})
	l.add("flag_raised", later, map[string]any{
		"flag_id": "F3", "subject": map[string]any{"kind": "item", "id": "I2"}, "ask": "answer",
		"question": "Keep the old name?", "owner": planOwner,
	})
	l.resolve("2026-05-01T10:02:00Z", "F3", "No", nil)
	for _, tc := range []struct {
		name                        string
		opts                        metronome.Options
		pending, responses, blocked bool
	}{
		{"all decisions", metronome.Options{}, false, false, true},
		{"selected workstream", metronome.Options{Workstream: "acme"}, false, false, true},
		{"other workstream", metronome.Options{Workstream: "other"}, false, true, false},
		{"later asks", metronome.Options{AskedSince: later}, false, false, false},
		{"later decisions", metronome.Options{DecidedSince: later}, false, false, false},
		{"later decisions with full responses", metronome.Options{DecidedSince: later}, false, true, true},
		{"open plan", metronome.Options{Workstream: "acme"}, true, false, false},
		{"open plan with full responses", metronome.Options{Workstream: "acme", AskedSince: later}, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cases, out := filepath.Join(dir, "cases"), filepath.Join(dir, "out.json")
			opts := tc.opts
			if tc.responses {
				opts.ResponsesPath = filepath.Join(dir, "responses.json")
			}
			var summary metronome.Summary
			var err error
			if tc.pending {
				summary, err = metronome.ExportPendingEvents(l.events, metronome.PendingOptions{Options: opts}, cases, out)
			} else {
				summary, err = metronome.ExportEvents(l.events, opts, cases, out)
			}
			if tc.blocked {
				if err == nil || !strings.Contains(err.Error(), "decision at seq 6: inconsistent routing markers") || strings.Contains(err.Error(), "private-marker") {
					t.Fatalf("expected a routing error naming only the decision sequence, got %v", err)
				}
				if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
					t.Fatalf("partial output: %v, %v", files, err)
				}
				return
			}
			if err != nil || summary.CasesWritten != 1 || (summary.Responses != nil) != tc.responses {
				t.Fatalf("wanted the unaffected case, got %+v, %v", summary, err)
			}
		})
	}
}

func TestRoutingKeepsTheRecipientAndAnswererSeparate(t *testing.T) {
	opts := metronome.Options{AdvisorOwnerIDs: true}
	owner, answerer := metronome.AdvisorOwnerID("acme", planOwner), metronome.AdvisorOwnerID("acme", otherViewer)
	var original []byte
	for _, tc := range []struct{ via, by, who, source, asked, answered string }{
		{"", "", "", "human", owner, ""},
		{"local", "person", "", "human", owner, ""},
		{"routed", "person", otherViewer, "human", owner, answerer},
		{"routed", "person", "", "human", owner, ""},
		{"local", "policy", "", "automatic", "", ""},
		{"routed", "policy", "example-policy", "automatic", "", ""},
	} {
		t.Run(tc.via+"_"+tc.by, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			extra := map[string]any{}
			if tc.via != "" {
				extra["resolved_via"], extra["resolved_by"] = tc.via, tc.by
			}
			if tc.who != "" {
				extra["routed_answerer"], extra["route_verification"], extra["route_handoff"] = tc.who, "private evidence", "private ref"
			}
			l.resolve("2026-05-01T10:00:00Z", "F2", "Use five minutes", extra)
			dir := t.TempDir()
			file := filepath.Join(dir, "decisions.json")
			cases := filepath.Join(dir, "cases")
			if _, err := metronome.ExportEvents(l.events, opts, cases, file); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range []string{planOwner, otherViewer, "private evidence", "private ref", "example-policy"} {
				if bytes.Contains(data, []byte(raw)) {
					t.Fatalf("leaked %q", raw)
				}
			}
			var doc struct{ Decisions []map[string]string }
			if err := json.Unmarshal(data, &doc); err != nil || len(doc.Decisions) != 1 {
				t.Fatalf("export: %s %v", data, err)
			}
			d := doc.Decisions[0]
			if d["source"] != tc.source || d["asked_person_id"] != tc.asked || d["answered_person_id"] != tc.answered || d["resolved_via"] != tc.via || d["resolved_by"] != tc.by || d["answer"] != "Use five minutes" || (d["human_wait"] != "") != (tc.source == "human") {
				t.Errorf("wrong attribution: %s", data)
			}
			set, err := decisions.Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			parsed, ok := set.Find(d["scope"], d["case_id"], d["case_revision"])
			encoded, err := json.Marshal(parsed)
			if !ok || err != nil || !json.Valid(encoded) {
				t.Fatal("decision lost on parse")
			}
			var again map[string]string
			if err := json.Unmarshal(encoded, &again); err != nil || again["answered_person_id"] != tc.answered || again["resolved_via"] != tc.via || again["resolved_by"] != tc.by {
				t.Errorf("lost settlement on read: %s", encoded)
			}
			paths, _ := filepath.Glob(filepath.Join(cases, "*.case.json"))
			if len(paths) != 1 {
				t.Fatal(paths)
			}
			b, err := os.ReadFile(paths[0])
			if err != nil {
				t.Fatal(err)
			}
			if original == nil {
				original = b
			}
			if !bytes.Equal(original, b) {
				t.Error("post-decision information changed the prompt")
			}
		})
	}
}

func TestOnlyLocalPeopleCanRespondForTheRecommendationRecipient(t *testing.T) {
	const run = "run-64879f7d6b960a01909762d9"
	for _, pair := range [][2]string{{"local", "policy"}, {"routed", "policy"}, {"routed", "person"}, {"local", "person"}} {
		t.Run(pair[0]+"_"+pair[1], func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			asks := openAsks(t, l.events, metronome.Options{})
			l.recommend("2026-05-01T10:00:00Z", "F2.r1", "F2", integrityFor(t, asks["F2"], run))
			l.display("2026-05-01T10:01:00Z", "F2.r1", "F2", "board", planOwner)
			extra := recorded("F2.r1", "accepted_unchanged")
			extra["resolved_via"], extra["resolved_by"] = pair[0], pair[1]
			if pair[0] == "routed" {
				extra["routed_answerer"] = otherViewer
			}
			l.resolve("2026-05-01T10:02:00Z", "F2", "Yes", extra)
			written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)
			want := pair == [2]string{"local", "person"}
			if len(written.Responses) != 1 || written.Responses[0].ShownAt == "" || written.Responses[0].State != "decided" || (responseOf(written, run) != "") != want || (summary.Responded == 1) != want {
				t.Fatalf("unexpected response: %+v, %+v", written, summary)
			}
		})
	}
}

func TestPlanClosureOnlyAttributesAnUnmarkedOrLocalPersonResponse(t *testing.T) {
	const run = "run-64879f7d6b960a01909762d9"
	for _, tc := range []struct {
		name    string
		markers map[string]any
		accept  bool
	}{
		{"legacy", nil, true},
		{"local person", map[string]any{"resolved_via": "local", "resolved_by": "person"}, true},
		{"unknown route", map[string]any{"resolved_via": "future", "resolved_by": "person"}, false},
		{"unknown authority", map[string]any{"resolved_via": "local", "resolved_by": "future"}, false},
		{"missing route", map[string]any{"resolved_by": "person"}, false},
		{"missing authority", map[string]any{"resolved_via": "local"}, false},
		{"answerer alone", map[string]any{"routed_answerer": otherViewer}, false},
		{"conflicting answerer", map[string]any{"resolved_via": "local", "resolved_by": "person", "routed_answerer": otherViewer}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := askedPlanAndQuestion(t)
			asks := openAsks(t, l.events, metronome.Options{})
			l.recommend("2026-05-01T10:00:00Z", "F1.r1", "F1", integrityFor(t, asks["F1"], run))
			l.display("2026-05-01T10:01:00Z", "F1.r1", "F1", "board", planOwner)
			extra := recorded("F1.r1", "accepted_unchanged")
			extra["resolution"] = "closed_without_answer"
			for key, value := range tc.markers {
				extra[key] = value
			}
			l.approvePlan("2026-05-01T10:02:00Z", extra)

			written, summary, _ := exportResponses(t, l.events, metronome.Options{}, false)
			if len(written.Responses) != 1 || written.Responses[0].State != "decided" || written.Responses[0].ShownAt == "" {
				t.Fatalf("lost the decision or receipt: %+v", written)
			}
			want := metronome.ResponsesSummary{Written: 1, ResponsesExcluded: 1}
			response := ""
			if tc.accept {
				want = metronome.ResponsesSummary{Written: 1, Responded: 1}
				response = "accepted_unchanged 2026-05-01T10:02:00Z"
			}
			if got := responseOf(written, run); got != response || *summary != want {
				t.Errorf("response %q, summary %+v, want %q, %+v", got, *summary, response, want)
			}
		})
	}
}

func TestPolicyMarkerIsEnoughToKeepAnAnswerOutOfHumanWork(t *testing.T) {
	l := askedPlanAndQuestion(t)
	l.resolve("2026-05-01T10:00:00Z", "F2", "Five minutes", map[string]any{"resolved_by": "policy"})
	dir := t.TempDir()
	file := filepath.Join(dir, "decisions.json")
	if _, err := metronome.ExportEvents(l.events, metronome.Options{}, filepath.Join(dir, "cases"), file); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(b, []byte(`"source": "automatic"`)) || !bytes.Contains(b, []byte(`"resolved_by": "policy"`)) {
		t.Fatalf("policy not identified: %s %v", b, err)
	}
}
