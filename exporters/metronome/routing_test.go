package metronome_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/decisions"
)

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
