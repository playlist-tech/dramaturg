package metronome_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/report"
)

type hostDisplay struct {
	flag      string
	recipient string
}

func withAdviceAttachedByTheHost(t *testing.T, events []metronome.Event, replies []metronome.AdvisorReply, displays []hostDisplay) []metronome.Event {
	t.Helper()
	firstDecision := slices.IndexFunc(events, func(ev metronome.Event) bool { return ev.Seq == 62 })
	if firstDecision < 0 {
		t.Fatal("the fixture no longer has its first decision at seq 62")
	}
	owners := map[string]string{}
	for _, ev := range events {
		if ev.Type != "flag_raised" {
			continue
		}
		var raised struct {
			FlagID string `json:"flag_id"`
			Owner  string `json:"owner"`
		}
		if err := json.Unmarshal(ev.Data, &raised); err != nil {
			t.Fatal(err)
		}
		owners[raised.FlagID] = raised.Owner
	}

	out := slices.Clone(events[:firstDecision])
	seq := events[firstDecision-1].Seq
	add := func(kind, at string, data map[string]any) {
		seq++
		out = append(out, metronome.Event{Seq: seq, ID: fmt.Sprintf("H%d", seq), Type: kind, At: ts(at), Data: mustRawJSON(t, data)})
	}
	for _, reply := range replies {
		data := map[string]any{
			"id": reply.FlagID + ".r1", "flag_id": reply.FlagID, "owner": owners[reply.FlagID],
			"reason": reply.Reason, "advisor": "advice", "integrity": reply.Integrity,
		}
		switch {
		case reply.Abstain:
			data["abstain"] = true
		case reply.Choice != "":
			data["choice"] = reply.Choice
		default:
			data["answer"] = reply.Answer
		}
		add("recommendation_attached", "2026-11-26T09:01:30Z", data)
	}
	for _, display := range displays {
		add("render_receipt", "2026-11-26T09:02:00Z", map[string]any{
			"flag_id": display.flag, "recommendation": display.flag + ".r1", "surface": "inbox", "recipient": display.recipient,
		})
	}
	shift := seq - events[firstDecision-1].Seq
	for _, ev := range events[firstDecision:] {
		ev.Seq += shift
		out = append(out, ev)
	}
	return out
}

func TestAdapterAdviceRecordedByTheHostJoinsTheResponsesFileAndTheReport(t *testing.T) {
	root := t.TempDir()
	attachmentsDir := filepath.Join(root, "attachments")
	replies := adviseGoldenBatch(t, attachmentsDir, filepath.Join(root, "runs.jsonl"))
	recorded, _ := recordedAdvice(t, attachmentsDir)

	events := withAdviceAttachedByTheHost(t, sixAskResolvedEvents(t), replies, []hostDisplay{
		{flag: "F5", recipient: "pat"},
		{flag: "F11", recipient: "pat"},
		{flag: "F9", recipient: "sam"},
	})

	casesDir := filepath.Join(root, "cases")
	decisionsPath := filepath.Join(root, "decisions.json")
	responsesPath := filepath.Join(root, "responses.json")
	summary, err := metronome.ExportEvents(events, metronome.Options{
		Workstream:      "default",
		DecidedSince:    "2026-11-26T09:04:00Z",
		AdvisorOwnerIDs: true,
		ResponsesPath:   responsesPath,
	}, casesDir, decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Responses == nil || *summary.Responses != (metronome.ResponsesSummary{Written: 3, Abstained: 4, DisplaysToOthers: 1}) {
		t.Fatalf("responses summary = %+v, want 3 written, 4 abstained and 1 display to someone else", summary.Responses)
	}

	data, err := os.ReadFile(responsesPath)
	if err != nil {
		t.Fatal(err)
	}
	var written writtenResponses
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	if written.IDSource != "run_id" || len(written.Responses) != 3 {
		t.Fatalf("responses file has id_source %q and %d rows, want run_id and 3", written.IDSource, len(written.Responses))
	}
	shown := map[string]bool{}
	for _, row := range written.Responses {
		advice, ok := recorded[row.CaseID+"@"+row.CaseRevision]
		if !ok {
			t.Fatalf("row %s@%s matches no advice the adapter recorded", row.CaseID, row.CaseRevision)
		}
		if row.RecommendationID != advice.RunID {
			t.Errorf("row %s carries %q, the adapter recorded run %q", row.CaseID, row.RecommendationID, advice.RunID)
		}
		if row.State != "decided" || row.Response != nil {
			t.Errorf("row %s has state %q and response %v, want decided with no response inferred", row.CaseID, row.State, row.Response)
		}
		shown[row.CaseID] = row.ShownAt != ""
	}
	if want := map[string]bool{"ask-F5": true, "amend-I5": true, "plan-I4": false}; fmt.Sprint(shown) != fmt.Sprint(want) {
		t.Errorf("shown = %v, want %v: only a display to the owner counts", shown, want)
	}

	results := scoreRecordedAdvice(t, casesDir, decisionsPath, filepath.Join(root, "results"), recorded)
	host, err := report.ReadResponses(responsesPath)
	if err != nil {
		t.Fatal(err)
	}
	counts, err := host.Summarize(results)
	if err != nil {
		t.Fatal(err)
	}
	want := report.Responses{Current: 3, Decided: 3, Linked: 3, Shown: 2, NoReceipt: 1, Unanswered: 2, Matched: 3, MatchedWithoutResponse: 3}
	if *counts != want {
		t.Fatalf("report responses = %+v, want %+v", *counts, want)
	}
}
