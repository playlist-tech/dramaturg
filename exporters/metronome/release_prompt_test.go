package metronome_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const replayMerge = "1111222233334444555566667777888899990000"
const replayCredential = "synthetic-exporter-only"

type releaseFixture struct {
	longThread bool
	incomplete bool
	denied     bool
	redact     bool
}

func TestReleaseEvidenceAtTheRunner(t *testing.T) {
	for name, fixture := range map[string]releaseFixture{
		"successive builds":     {},
		"long thread":           {longThread: true},
		"incomplete comparison": {incomplete: true},
		"redacted":              {redact: true},
		"redacted error":        {redact: true, denied: true},
	} {
		t.Run(name, func(t *testing.T) {
			var fetched bool
			opts := metronome.Options{
				Workstream: "acme",
				Redact:     fixture.redact,
				CodeHost: metronome.CodeHostOptions{
					Enabled:      true,
					BaseURL:      "https://codehost.example.com",
					AllowedRepos: []string{"acme/service"},
					Token:        replayCredential,
					Client:       fixture.client(t, &fetched),
				},
			}
			dir := t.TempDir()
			cases := filepath.Join(dir, "cases")
			summary, err := metronome.ExportEventsContext(t.Context(), releaseQuestions(), opts, cases, filepath.Join(dir, "decisions.json"))
			if err != nil {
				if fixture.redact {
					rejectReleaseText(t, err.Error(), "acme/service", "81/comments", replayCredential)
				}
				t.Fatal(err)
			}
			if !fetched || summary.CodeHostCasesEnriched != 2 {
				t.Fatalf("expected code host context for both questions, got %+v", summary)
			}
			if fixture.denied && summary.CodeHostUnavailable == 0 {
				t.Error("permission failure was not reported")
			}
			files, err := os.ReadDir(cases)
			if err != nil || len(files) != 2 {
				t.Fatalf("want two cases, got %d: %v", len(files), err)
			}
			seen := make(map[string]bool)
			for _, file := range files {
				c, err := format.ReadCaseFile(filepath.Join(cases, file.Name()))
				if err != nil {
					t.Fatal(err)
				}
				if seen[c.ID] {
					t.Fatalf("duplicate question %s", c.ID)
				}
				seen[c.ID] = true
				fixture.checkPrompt(t, c.ID, captureReleasePrompt(t, c))
			}
		})
	}
}

func rejectReleaseText(t *testing.T, text string, forbidden ...string) {
	t.Helper()
	for _, s := range forbidden {
		if strings.Contains(text, s) {
			t.Errorf("unexpected %q in output", s)
		}
	}
}

func (fixture releaseFixture) checkPrompt(t *testing.T, id, prompt string) {
	t.Helper()
	rejectReleaseText(t, prompt, replayCredential, "edited-after-both", "second-held-answer")
	if fixture.redact {
		rejectReleaseText(t, prompt, "acme/service", "81/comments", replayMerge, "abcdef123456", "fedcba654321", "12121212", "13131313", "comment-before-both", "published-between-asks", "first-held-answer", "pat@example.com")
		return
	}
	if !strings.Contains(prompt, "comment-before-both") {
		t.Error("expected the published comment for both questions")
	}
	switch id {
	case "ask-F1":
		rejectReleaseText(t, prompt, "published-between-asks", "first-held-answer", "fedcba654321")
		if fixture.incomplete {
			rejectReleaseText(t, prompt, "contains "+replayMerge, "does not contain "+replayMerge)
			if !strings.Contains(prompt, "containment unknown") {
				t.Error("missing uncertainty about first build")
			}
		} else if !strings.Contains(prompt, "abcdef123456 does not contain "+replayMerge) {
			t.Error("the first build's missing change never reached the runner")
		}
	case "ask-F2":
		if !strings.Contains(prompt, "fedcba654321 contains "+replayMerge) {
			t.Error("the second build's containment check never reached the runner")
		}
		if !fixture.longThread && !strings.Contains(prompt, "published-between-asks") {
			t.Error("the second question lost a comment published after the first")
		}
	default:
		t.Fatalf("unexpected case %s", id)
	}
}

func (fixture releaseFixture) client(t *testing.T, fetched *bool) *http.Client {
	t.Helper()
	const before = "2026-04-10T10:01:00Z"
	const submitted = "2026-04-10T10:06:00Z"
	const later = "2026-04-10T11:00:00Z"
	discussion := []map[string]any{
		{"id": 1, "created_at": before, "updated_at": before, "body": "comment-before-both"},
		{"id": 2, "created_at": before, "updated_at": later, "body": "edited-after-both"},
	}
	if fixture.longThread {
		for i := range 20 {
			discussion = append(discussion, map[string]any{
				"id": i + 3, "created_at": before, "updated_at": before, "body": strings.Repeat("x", 4000),
			})
		}
	}
	return inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("unexpected method %s", r.Method)
		}

		var payload any
		switch r.URL.Path {
		case "/repos/acme/service/pulls/81":
			payload = map[string]any{"number": 81, "merged": true, "merged_at": before, "merge_commit_sha": replayMerge}
		case "/repos/acme/service/issues/81/comments":
			*fetched = true
			if fixture.denied {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			payload = discussion
		case "/repos/acme/service/pulls/81/reviews":
			payload = []map[string]any{{"id": 901, "state": "COMMENTED", "submitted_at": submitted, "commit_id": replayMerge}}
		case "/repos/acme/service/pulls/81/comments":
			payload = []map[string]any{{"id": 902, "pull_request_review_id": 901, "path": "main.go", "created_at": before, "updated_at": before, "body": "published-between-asks"}}
		case "/repos/acme/service/compare/" + replayMerge + "...abcdef123456":
			payload = map[string]any{"status": "behind", "ahead_by": 0, "behind_by": 1}
			if fixture.incomplete {
				payload = map[string]any{"status": "ahead", "ahead_by": 1}
			}
		case "/repos/acme/service/compare/" + replayMerge + "...fedcba654321":
			payload = map[string]any{"status": "ahead", "ahead_by": 1, "behind_by": 0}
		case "/repos/acme/service/compare/12121212...13131313":
			payload = map[string]any{"status": "behind", "ahead_by": 0, "behind_by": 1}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Fatal(err)
		}
	})
}

func releaseQuestions() []metronome.Event {
	var events []metronome.Event
	add := func(kind, when, body string) {
		n := len(events) + 1
		events = append(events, metronome.Event{Seq: int64(n), ID: fmt.Sprint("R", n), Type: kind, At: ts(when), Data: json.RawMessage(body)})
	}
	add("item_added", "2026-04-10T10:02:00Z", `{"item_id":"I1","workstream":"acme","prs":["acme/service#81"],"owner":"pat@example.com","title":"Previous investigation at https://github.com/acme/service/compare/12121212...13131313"}`)
	add("release_reported", "2026-04-10T10:03:00Z", `{"item_id":"I1","outcome":"released","summary":"Released main-abcdef123456"}`)
	add("flag_raised", "2026-04-10T10:04:00Z", `{"flag_id":"F1","subject":{"kind":"item","id":"I1"},"ask":"verify","question":"Verify first build?","owner":"pat@example.com"}`)
	add("flag_resolved", "2026-04-10T10:07:00Z", `{"flag_id":"F1","answer":"first-held-answer","resolution":"answered"}`)
	add("release_reported", "2026-04-10T10:08:00Z", `{"item_id":"I1","outcome":"released","summary":"Released main-fedcba654321"}`)
	add("flag_raised", "2026-04-10T10:09:00Z", `{"flag_id":"F2","subject":{"kind":"item","id":"I1"},"ask":"verify","question":"Verify second build?","owner":"pat@example.com"}`)
	add("flag_resolved", "2026-04-10T10:10:00Z", `{"flag_id":"F2","answer":"second-held-answer","resolution":"answered"}`)
	return events
}

func captureReleasePrompt(t *testing.T, c format.Case) string {
	t.Helper()
	dir := t.TempDir()
	answer := mustRawJSON(t, map[string]string{
		"schema_version": "v1", "case_id": c.ID, "case_revision": c.Revision,
		"verdict": "abstain", "reason": "Fixture only", "confidence": "low",
	})
	if err := os.WriteFile(filepath.Join(dir, "reply.json"), answer, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := assess.Run(t.Context(), assess.Request{
		Case: c, Dir: dir, Runner: "cat > prompt && cat reply.json", Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "prompt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
