package metronome_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/format"
)

type recordedTransport func(*http.Request) (*http.Response, error)

func (f recordedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(t *testing.T, status int, payload any) *http.Response {
	t.Helper()
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(status)
	if payload != nil {
		if err := json.NewEncoder(rec).Encode(payload); err != nil {
			t.Fatal(err)
		}
	}
	return rec.Result()
}

func TestCodeHostEnrichmentIsOffByDefault(t *testing.T) {
	called := false
	client := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			called = true
			return jsonResponse(t, http.StatusInternalServerError, map[string]string{"error": "unexpected call"}), nil
		}),
	}
	events := []metronome.Event{
		{
			Seq: 1, ID: "C1", Type: "item_added", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I80",
				"ref":   "https://github.com/acme/service/issues/80",
				"title": "Off by default", "intent": "Verify no code-host calls unless enabled",
				"owner": "pat@example.com",
			}),
		},
		{
			Seq: 2, ID: "C2", Type: "flag_raised", At: ts("2026-04-10T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F80", "subject": map[string]any{"kind": "item", "id": "I80"},
				"ask": "answer", "question": "Check #80?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "C3", Type: "flag_resolved", At: ts("2026-04-10T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F80", "answer": "Checked", "resolution": "answered"}),
		},
	}

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	decPath := filepath.Join(dir, "decisions.json")
	opts := metronome.Options{
		Workstream: "acme",
		CodeHost:   metronome.CodeHostOptions{Client: client},
	}
	if _, err := metronome.ExportEvents(events, opts, casesDir, decPath); err != nil {
		t.Fatalf("ExportEvents failed: %v", err)
	}
	if called {
		t.Fatal("code host client was called while CodeHost.Enabled was false")
	}
	c, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F80-seq-2.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := evidenceByID(c)[metronome.EvidenceCodeHost]; ok {
		t.Fatalf("unexpected %s role when disabled", metronome.EvidenceCodeHost)
	}
}

func TestCodeHostEnrichmentFiltersAsOfQuestionChecksCommitContainmentAndRedactsEveryField(t *testing.T) {
	var methods []string
	var paths []string

	transport := recordedTransport(func(r *http.Request) (*http.Response, error) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		if r.Method != http.MethodGet {
			return jsonResponse(t, http.StatusMethodNotAllowed, map[string]string{"error": "write forbidden"}), nil
		}
		if r.Header.Get("Authorization") != "Bearer gh-read-token-secret" {
			return jsonResponse(t, http.StatusUnauthorized, map[string]string{"error": "missing token"}), nil
		}

		switch r.URL.Path {
		case "/repos/acme/service/pulls/80":
			return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil

		case "/repos/acme/service/issues/80/comments":
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{
					"id":         1001,
					"body":       "ISSUE_COMMENT_BEFORE_ASK_CLEAN",
					"created_at": "2026-04-10T09:30:00Z",
					"updated_at": "2026-04-10T09:30:00Z",
					"user":       map[string]any{"login": "reviewer-handle-secret"},
				},
				{
					"id":         1002,
					"body":       "ISSUE_COMMENT_EDITED_AFTER_ASK_LEAK",
					"created_at": "2026-04-10T09:40:00Z",
					"updated_at": "2026-04-10T10:05:01Z",
					"user":       map[string]any{"login": "reviewer-handle-secret"},
				},
				{
					"id":         1003,
					"body":       "ISSUE_COMMENT_CREATED_AFTER_ASK_LEAK",
					"created_at": "2026-04-10T10:06:00Z",
					"updated_at": "2026-04-10T10:06:00Z",
					"user":       map[string]any{"login": "reviewer-handle-secret"},
				},
			}), nil

		case "/repos/acme/service/pulls/81":
			return jsonResponse(t, http.StatusOK, map[string]any{
				"number":           81,
				"merged":           true,
				"merged_at":        "2026-04-10T10:00:00Z",
				"merge_commit_sha": "1111222233334444555566667777888899990000",
			}), nil

		case "/repos/acme/service/issues/81/comments":
			return jsonResponse(t, http.StatusOK, []map[string]any{}), nil

		case "/repos/acme/service/pulls/81/reviews":
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{
					"id":           2001,
					"state":        "APPROVED",
					"body":         "PR81_REVIEW_BEFORE_ASK_OK",
					"commit_id":    "aaaa1111",
					"submitted_at": "2026-04-10T09:50:00Z",
					"user":         map[string]any{"login": "approver-login-secret"},
				},
				{
					"id":           2002,
					"state":        "CHANGES_REQUESTED",
					"body":         "PR81_REVIEW_EDITED_AFTER_ASK_LEAK",
					"commit_id":    "aaaa1111",
					"submitted_at": "2026-04-10T09:52:00Z",
					"updated_at":   "2026-04-10T10:09:00Z",
				},
				{
					"id":           2003,
					"state":        "COMMENTED",
					"body":         "PR81_REVIEW_AFTER_ASK_LEAK",
					"commit_id":    "aaaa1111",
					"submitted_at": "2026-04-10T10:07:00Z",
				},
			}), nil

		case "/repos/acme/service/pulls/81/comments":
			return jsonResponse(t, http.StatusOK, []map[string]any{
				{
					"id":         3001,
					"path":       "internal/handler/limiter.go",
					"line":       42,
					"commit_id":  "aaaa1111",
					"body":       "DIFF_COMMENT_BEFORE_ASK_BOUNDARY_CHECK",
					"created_at": "2026-04-10T09:45:00Z",
					"updated_at": "2026-04-10T09:45:00Z",
				},
				{
					"id":         3002,
					"path":       "internal/handler/limiter.go",
					"line":       55,
					"commit_id":  "aaaa1111",
					"body":       "DIFF_COMMENT_EDITED_AFTER_ASK_LEAK",
					"created_at": "2026-04-10T09:46:00Z",
					"updated_at": "2026-04-10T10:08:00Z",
				},
			}), nil

		case "/repos/acme/service/pulls/82":
			return jsonResponse(t, http.StatusOK, map[string]any{
				"number":           82,
				"merged":           true,
				"merged_at":        "2026-04-10T10:05:00Z",
				"merge_commit_sha": "ffff0000eeee1111dddd2222cccc3333bbbb4444",
			}), nil

		case "/repos/acme/service/issues/82/comments":
			return jsonResponse(t, http.StatusOK, []map[string]any{}), nil

		case "/repos/acme/service/pulls/82/reviews":
			return jsonResponse(t, http.StatusOK, []map[string]any{}), nil

		case "/repos/acme/service/pulls/82/comments":
			return jsonResponse(t, http.StatusOK, []map[string]any{}), nil

		case "/repos/acme/service/compare/1111222233334444555566667777888899990000...abcdef123456":
			return jsonResponse(t, http.StatusOK, map[string]any{
				"status":    "ahead",
				"ahead_by":  3,
				"behind_by": 0,
			}), nil

		case "/repos/acme/service/compare/deadbeef0000...abcdef123456":
			return jsonResponse(t, http.StatusOK, map[string]any{
				"status":    "behind",
				"ahead_by":  0,
				"behind_by": 2,
			}), nil

		default:
			t.Errorf("unexpected code host path %q", r.URL.Path)
			return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
		}
	})

	events := []metronome.Event{
		{
			Seq: 1, ID: "H1", Type: "item_added", At: ts("2026-04-10T09:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I81",
				"ref":            "https://github.com/acme/service/issues/80",
				"prs":            []string{"acme/service#82"},
				"title":          "Verify release containment",
				"intent":         "Ensure code-host evidence stays strictly as-of",
				"owner":          "pat@example.com",
				"predicted_tier": 2,
			}),
		},
		{
			Seq: 2, ID: "H2", Type: "plan_proposed", At: ts("2026-04-10T09:10:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I81",
				"approver": "pat@example.com",
				"slices":   []map[string]any{{"title": "Limiter fix", "repo": "acme/service"}},
			}),
		},
		{
			Seq: 3, ID: "H3", Type: "plan_approved", At: ts("2026-04-10T09:12:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I81", "revision": 2, "confirmed_tier": 2, "slice_ids": []string{"I81.1"},
			}),
		},
		{
			Seq: 4, ID: "H4", Type: "pr_opened", At: ts("2026-04-10T09:20:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I81.1", "repo": "acme/service", "number": 81, "head_sha": "aaaa1111",
			}),
		},
		{
			Seq: 5, ID: "H5", Type: "pr_merged", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{"slice_id": "I81.1", "merge_commit": "1111222233334444555566667777888899990000"}),
		},
		{
			Seq: 6, ID: "H6", Type: "release_reported", At: ts("2026-04-10T10:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I81",
				"outcome":  "released",
				"summary":  "Deployed main-abcdef123456",
				"evidence": "https://github.com/acme/service/compare/deadbeef0000...abcdef123456",
			}),
		},
		{
			Seq: 7, ID: "H7", Type: "flag_raised", At: ts("2026-04-10T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F81",
				"subject":  map[string]any{"kind": "item", "id": "I81"},
				"ask":      "verify",
				"question": "Release reported for I81. Answer Signed off to finish.",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 8, ID: "H8", Type: "flag_resolved", At: ts("2026-04-10T10:15:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F81", "answer": "Signed off", "resolution": "answered"}),
		},
	}

	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	decPath := filepath.Join(dir, "decisions.json")
	opts := metronome.Options{
		Workstream: "acme",
		CodeHost: metronome.CodeHostOptions{
			Enabled: true,
			BaseURL: "https://codehost.example.com",
			Token:   "gh-read-token-secret",
			Client:  client,
		},
	}
	if _, err := metronome.ExportEventsContext(context.Background(), events, opts, casesDir, decPath); err != nil {
		t.Fatalf("ExportEventsContext failed: %v", err)
	}

	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("non-GET method %q issued to code host", m)
		}
	}

	verifyCase, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F81-seq-7.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	chRole, ok := evidenceByID(verifyCase)[metronome.EvidenceCodeHost]
	if !ok {
		t.Fatalf("missing %s evidence role on ask-F81", metronome.EvidenceCodeHost)
	}

	for _, want := range []string{
		"Issue acme/service#80:",
		"Comment [issuecomment-1001 at 2026-04-10T09:30:00Z]: ISSUE_COMMENT_BEFORE_ASK_CLEAN",
		"Pull request acme/service#81:",
		"Merge commit: 1111222233334444555566667777888899990000 (merged_at=2026-04-10T10:00:00Z)",
		"Review [review-2001 state=APPROVED commit=aaaa1111 at 2026-04-10T09:50:00Z]: PR81_REVIEW_BEFORE_ASK_OK",
		"Review comment [discussion_r3001 internal/handler/limiter.go:42 commit=aaaa1111 at 2026-04-10T09:45:00Z]: DIFF_COMMENT_BEFORE_ASK_BOUNDARY_CHECK",
		"Commit check acme/service deadbeef0000...abcdef123456: abcdef123456 does not contain deadbeef0000 (status=behind, ahead_by=0, behind_by=2)",
		"Commit check acme/service 1111222233334444555566667777888899990000...abcdef123456: abcdef123456 contains 1111222233334444555566667777888899990000 (status=ahead, ahead_by=3, behind_by=0)",
	} {
		if !strings.Contains(chRole.Summary, want) {
			t.Errorf("code-host summary missing %q:\n%s", want, chRole.Summary)
		}
	}

	for _, forbidden := range []string{
		"ISSUE_COMMENT_EDITED_AFTER_ASK_LEAK",
		"ISSUE_COMMENT_CREATED_AFTER_ASK_LEAK",
		"PR81_REVIEW_EDITED_AFTER_ASK_LEAK",
		"PR81_REVIEW_AFTER_ASK_LEAK",
		"DIFF_COMMENT_EDITED_AFTER_ASK_LEAK",
		"ffff0000eeee1111dddd2222cccc3333bbbb4444",
		"reviewer-handle-secret",
		"approver-login-secret",
		"gh-read-token-secret",
	} {
		if strings.Contains(chRole.Summary, forbidden) {
			t.Errorf("code-host summary leaked %q:\n%s", forbidden, chRole.Summary)
		}
	}

	redDir := t.TempDir()
	redCases := filepath.Join(redDir, "cases")
	redDec := filepath.Join(redDir, "decisions.json")
	redOpts := opts
	redOpts.Redact = true
	if _, err := metronome.ExportEventsContext(context.Background(), events, redOpts, redCases, redDec); err != nil {
		t.Fatalf("redacted ExportEventsContext failed: %v", err)
	}
	entries, err := os.ReadDir(redCases)
	if err != nil || len(entries) != 2 {
		t.Fatalf("redacted entries=%v err=%v", entries, err)
	}
	sawRedactedCodeHost := false
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(redCases, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, canary := range []string{
			"acme/service",
			"ISSUE_COMMENT_BEFORE_ASK_CLEAN",
			"PR81_REVIEW_BEFORE_ASK_OK",
			"DIFF_COMMENT_BEFORE_ASK_BOUNDARY_CHECK",
			"1111222233334444555566667777888899990000",
			"abcdef123456",
			"deadbeef0000",
			"Code host context",
			"github.com",
		} {
			if strings.Contains(text, canary) {
				t.Errorf("redacted case %s leaked %q:\n%s", entry.Name(), canary, text)
			}
		}
		parsed, err := format.ParseCase(raw)
		if err != nil {
			t.Fatal(err)
		}
		if ev, ok := evidenceByID(parsed)[metronome.EvidenceCodeHost]; ok {
			sawRedactedCodeHost = true
			if !strings.HasPrefix(ev.Label, "[redacted label ") ||
				!strings.HasPrefix(ev.Ref, "https://example.invalid/redacted/") ||
				!strings.HasPrefix(ev.Summary, "[redacted summary ") {
				t.Errorf("expected every added code-host field to be redacted, got %+v", ev)
			}
		}
	}
	if !sawRedactedCodeHost {
		t.Fatal("expected redacted export to still attach redacted code-host evidence")
	}
}

func TestCodeHostRejectsInsecureNonLoopbackURLAndRedirects(t *testing.T) {
	events := []metronome.Event{
		{
			Seq: 1, ID: "E1", Type: "item_added", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme", "item_id": "I1", "ref": "https://github.com/acme/service/issues/1",
				"title": "Security check", "intent": "Reject insecure URL", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 2, ID: "E2", Type: "flag_raised", At: ts("2026-04-10T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
				"ask": "answer", "question": "Proceed?", "owner": "pat@example.com",
			}),
		},
		{
			Seq: 3, ID: "E3", Type: "flag_resolved", At: ts("2026-04-10T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{"flag_id": "F1", "answer": "Yes", "resolution": "answered"}),
		},
	}

	dir := t.TempDir()
	_, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		CodeHost: metronome.CodeHostOptions{
			Enabled: true,
			BaseURL: "http://api.example.com",
			Token:   "secret-token",
		},
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err == nil || !strings.Contains(err.Error(), "cleartext http") {
		t.Fatalf("expected cleartext http error, got %v", err)
	}

	redirectClient := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Location", "https://evil.example.com/steal")
			rec.WriteHeader(http.StatusFound)
			return rec.Result(), nil
		}),
	}
	dir2 := t.TempDir()
	_, err = metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		CodeHost: metronome.CodeHostOptions{
			Enabled: true,
			BaseURL: "https://codehost.example.com",
			Token:   "secret-token",
			Client:  redirectClient,
		},
	}, filepath.Join(dir2, "cases"), filepath.Join(dir2, "decisions.json"))
	if err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("expected redirect rejection error, got %v", err)
	}
}
