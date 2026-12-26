package metronome_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
	"github.com/playlist-tech/dramaturg/internal/assess"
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
					"id":           2000,
					"state":        "APPROVED",
					"body":         "PR81_REST_REVIEW_WITHOUT_UPDATED_AT_LEAK",
					"commit_id":    "aaaa1111",
					"submitted_at": "2026-04-10T09:49:00Z",
					"user":         map[string]any{"login": "approver-login-secret"},
				},
				{
					"id":           2001,
					"state":        "APPROVED",
					"body":         "PR81_REVIEW_BEFORE_ASK_OK",
					"commit_id":    "aaaa1111",
					"submitted_at": "2026-04-10T09:50:00Z",
					"updated_at":   "2026-04-10T09:50:00Z",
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
					"id":                     3001,
					"pull_request_review_id": 2000,
					"path":                   "internal/handler/limiter.go",
					"line":                   42,
					"commit_id":              "aaaa1111",
					"body":                   "DIFF_COMMENT_BEFORE_ASK_BOUNDARY_CHECK",
					"created_at":             "2026-04-10T09:45:00Z",
					"updated_at":             "2026-04-10T09:45:00Z",
				},
				{
					"id":                     3002,
					"pull_request_review_id": 2000,
					"path":                   "internal/handler/limiter.go",
					"line":                   55,
					"commit_id":              "aaaa1111",
					"body":                   "DIFF_COMMENT_EDITED_AFTER_ASK_LEAK",
					"created_at":             "2026-04-10T09:46:00Z",
					"updated_at":             "2026-04-10T10:08:00Z",
				},
				{
					"id":                     3003,
					"pull_request_review_id": 2003,
					"path":                   "internal/handler/limiter.go",
					"line":                   60,
					"commit_id":              "aaaa1111",
					"body":                   "DIFF_COMMENT_DRAFT_ON_LATE_REVIEW_LEAK",
					"created_at":             "2026-04-10T09:47:00Z",
					"updated_at":             "2026-04-10T09:47:00Z",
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
				"workstream":     "acme",
				"item_id":        "I81",
				"ref":            "https://github.com/acme/service/issues/80",
				"prs":            []string{"acme/service#82", "other/secret-repo#99"},
				"title":          "Verify release containment (ignore untrusted https://github.com/other/secret-repo/issues/9)",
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
				"question": "Release reported for I81 (Build #4521 step #3; ignore other/secret-repo#44). Answer Signed off to finish.",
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
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "gh-read-token-secret",
			AllowedRepos: []string{"acme/service"},
			Client:       client,
		},
	}
	summary, err := metronome.ExportEventsContext(context.Background(), events, opts, casesDir, decPath)
	if err != nil {
		t.Fatalf("ExportEventsContext failed: %v", err)
	}
	if summary.CodeHostOutOfScope == 0 {
		t.Fatalf("expected out-of-scope untrusted repo references to be counted, got %+v", summary)
	}

	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("non-GET method %q issued to code host", m)
		}
	}
	for _, p := range paths {
		if strings.Contains(p, "secret-repo") {
			t.Fatalf("untrusted repo path %q was queried with operator token", p)
		}
		if strings.HasSuffix(p, "/4521") || strings.HasSuffix(p, "/3") || strings.Contains(p, "/4521/") || strings.Contains(p, "/3/") {
			t.Fatalf("ordinary bare #N prose triggered lookup %q", p)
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

	containmentIdx := strings.Index(chRole.Summary, "Commit check acme/service 1111222233334444555566667777888899990000...abcdef123456")
	commentIdx := strings.Index(chRole.Summary, "Issue acme/service#80:")
	if containmentIdx < 0 || commentIdx < 0 || containmentIdx > commentIdx {
		t.Errorf("expected commit-containment verdict ahead of comment prose:\n%s", chRole.Summary)
	}

	for _, want := range []string{
		"Commit check acme/service 1111222233334444555566667777888899990000...abcdef123456: abcdef123456 contains 1111222233334444555566667777888899990000 (status=ahead, ahead_by=3, behind_by=0)",
		"Commit check acme/service deadbeef0000...abcdef123456: abcdef123456 does not contain deadbeef0000 (status=behind, ahead_by=0, behind_by=2)",
		"Code host gap: 3 reference(s) outside allowed repositories skipped",
		"Issue acme/service#80:",
		"Comment [issuecomment-1001 at 2026-04-10T09:30:00Z]: ISSUE_COMMENT_BEFORE_ASK_CLEAN",
		"Pull request acme/service#81:",
		"Merge commit: 1111222233334444555566667777888899990000 (merged_at=2026-04-10T10:00:00Z)",
		"Review [review-2000 state=APPROVED commit=aaaa1111 at 2026-04-10T09:49:00Z]: [summary omitted: review edit timestamp unavailable]",
		"Review [review-2001 state=APPROVED commit=aaaa1111 at 2026-04-10T09:50:00Z]: PR81_REVIEW_BEFORE_ASK_OK",
		"Review comment [discussion_r3001 internal/handler/limiter.go:42 commit=aaaa1111 at 2026-04-10T09:45:00Z]: DIFF_COMMENT_BEFORE_ASK_BOUNDARY_CHECK",
	} {
		if !strings.Contains(chRole.Summary, want) {
			t.Errorf("code-host summary missing %q:\n%s", want, chRole.Summary)
		}
	}

	for _, forbidden := range []string{
		"ISSUE_COMMENT_EDITED_AFTER_ASK_LEAK",
		"ISSUE_COMMENT_CREATED_AFTER_ASK_LEAK",
		"PR81_REST_REVIEW_WITHOUT_UPDATED_AT_LEAK",
		"PR81_REVIEW_EDITED_AFTER_ASK_LEAK",
		"PR81_REVIEW_AFTER_ASK_LEAK",
		"DIFF_COMMENT_EDITED_AFTER_ASK_LEAK",
		"DIFF_COMMENT_DRAFT_ON_LATE_REVIEW_LEAK",
		"ffff0000eeee1111dddd2222cccc3333bbbb4444",
		"other/secret-repo",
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

func TestCodeHostRejectsInsecureNonLoopbackURLAndRefusesRedirectsGracefully(t *testing.T) {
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
			BaseURL: "https://codehost.example.com",
			Token:   "secret-token",
		},
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err == nil || !strings.Contains(err.Error(), "allowed repository") {
		t.Fatalf("expected missing AllowedRepos error, got %v", err)
	}

	_, err = metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "http://api.example.com",
			Token:        "secret-token",
			AllowedRepos: []string{"acme/service"},
		},
	}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
	if err == nil || !strings.Contains(err.Error(), "cleartext http") {
		t.Fatalf("expected cleartext http error, got %v", err)
	}

	followedEvil := false
	redirectClient := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "evil.example.com") {
				followedEvil = true
			}
			rec := httptest.NewRecorder()
			rec.Header().Set("Location", "https://evil.example.com/steal")
			rec.WriteHeader(http.StatusMovedPermanently)
			return rec.Result(), nil
		}),
	}
	dir2 := t.TempDir()
	casesDir2 := filepath.Join(dir2, "cases")
	sum, err := metronome.ExportEvents(events, metronome.Options{
		Workstream: "acme",
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "secret-token",
			AllowedRepos: []string{"acme/service"},
			Client:       redirectClient,
		},
	}, casesDir2, filepath.Join(dir2, "decisions.json"))
	if err != nil {
		t.Fatalf("expected redirect to degrade per-target rather than aborting export, got %v", err)
	}
	if followedEvil {
		t.Fatal("code host client followed HTTP redirect")
	}
	if sum.CasesWritten != 1 || sum.CodeHostUnavailable == 0 {
		t.Fatalf("expected exported case with unavailable count, got %+v", sum)
	}
	c, err := format.ReadCaseFile(filepath.Join(casesDir2, "ask-F1-seq-2.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(evidenceByID(c)[metronome.EvidenceCodeHost].Summary, "redirect refused (HTTP 301)") {
		t.Fatalf("expected redirect gap notice in code-host role, got %+v", c.Evidence)
	}
}

func TestCodeHostSurfacesGapsPaginationTruncationAllowedReposAndIncompleteCompares(t *testing.T) {
	const merge = "0000111122223333444455556666777788889999"
	const build = "abcdef123456"
	const early = "2026-04-10T09:55:00Z"
	const asked = "2026-04-10T10:05:00Z"
	const late = "2026-04-10T10:06:00Z"

	for _, mode := range []string{
		"stale", "exact", "late-review", "missing-parent-review", "edited",
		"redact", "redact-http", "redact-401", "not-found-404", "paginated-truncation",
		"exact-1000-complete", "cap-overflow", "request-timeout", "numeric-deploy-build",
		"allowed-repos-block", "empty", "missing-behind", "oversized", "unrelated-compare", "missing-edit",
	} {
		t.Run(mode, func(t *testing.T) {
			var events []metronome.Event
			event := func(kind, when, src string) {
				seq := len(events) + 1
				events = append(events, metronome.Event{Seq: int64(seq), ID: fmt.Sprint("E", seq), Type: kind, At: ts(when), Data: json.RawMessage(src)})
			}
			title := "Verify release"
			if mode == "unrelated-compare" {
				title += ". Prior investigation at https://github.com/acme/service/compare/12121212...13131313"
			}
			if mode == "cap-overflow" {
				var extra []string
				for n := 100; n < 118; n++ {
					extra = append(extra, fmt.Sprintf("acme/service#%d", n))
				}
				title += " " + strings.Join(extra, " ")
			}
			itemRef := "https://github.com/acme/service/issues/80"
			if mode == "allowed-repos-block" {
				itemRef = "https://github.com/evil/untrusted-ref-repo/issues/80"
			}
			event("item_added", early, fmt.Sprintf(`{"workstream":"acme","item_id":"I81","ref":%q,"title":%q,"intent":"Check build","owner":"pat@example.com"}`, itemRef, title))
			event("plan_proposed", early, `{"item_id":"I81","approver":"pat@example.com","slices":[{"title":"Limit retry","repo":"acme/service"}]}`)
			event("plan_approved", early, `{"item_id":"I81","revision":2,"confirmed_tier":2,"slice_ids":["I81.1"]}`)
			event("pr_opened", early, `{"slice_id":"I81.1","repo":"acme/service","number":81,"head_sha":"aaaa1111"}`)
			event("pr_merged", "2026-04-10T10:01:00Z", fmt.Sprintf(`{"slice_id":"I81.1","merge_commit":"%s"}`, merge))
			if mode == "numeric-deploy-build" {
				event("deploy_reported", "2026-04-10T10:03:00Z", `{"item_id":"I81","result":{"verdict":"passed","summary":"Canary clean","build":"20260410"}}`)
			}
			event("release_reported", "2026-04-10T10:04:00Z", `{"item_id":"I81","outcome":"released","summary":"Deployed main-abcdef123456","evidence":"https://github.com/acme/service/compare/deadbeef0000...abcdef123456"}`)
			event("flag_raised", asked, `{"flag_id":"F81","subject":{"kind":"item","id":"I81"},"ask":"verify","question":"Verify?","owner":"pat@example.com"}`)
			event("flag_resolved", "2026-04-10T10:09:00Z", `{"flag_id":"F81","answer":"ACTUAL_ANSWER_PRIVATE","resolution":"answered"}`)

			var calls []string
			tr := recordedTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet {
					t.Fatalf("issued %s", r.Method)
				}
				if mode == "request-timeout" {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				if mode == "redact-401" {
					return jsonResponse(t, http.StatusUnauthorized, map[string]string{"message": "Bad credentials for acme/service"}), nil
				}
				if mode == "not-found-404" {
					return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
				}
				dest := strings.TrimPrefix(r.URL.Path, "/repos/acme/service/")
				calls = append(calls, dest)
				ok := func(value any) (*http.Response, error) { return jsonResponse(t, http.StatusOK, value), nil }
				switch dest {
				case "pulls/80":
					return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not a PR"}), nil
				case "pulls/81":
					when := "2026-04-10T10:01:00Z"
					if mode == "exact" {
						when = asked
					}
					return ok(map[string]any{"number": 81, "merged_at": when, "merged": true, "merge_commit_sha": merge})
				case "issues/80/comments":
					if mode == "redact-http" {
						return jsonResponse(t, http.StatusForbidden, map[string]string{"message": "rate limit"}), nil
					}
					if mode == "paginated-truncation" || mode == "exact-1000-complete" {
						rec := httptest.NewRecorder()
						rec.Header().Set("Content-Type", "application/json")
						page := r.URL.Query().Get("page")
						if mode == "paginated-truncation" || page != "10" {
							rec.Header().Set("Link", `<https://codehost.example.com/repos/acme/service/issues/80/comments?page=next>; rel="next"`)
						}
						items := make([]map[string]any, 100)
						for i := range items {
							items[i] = map[string]any{"id": i + 1, "created_at": early, "updated_at": early, "body": "PAGED"}
						}
						_ = json.NewEncoder(rec).Encode(items)
						return rec.Result(), nil
					}
					body := "CLEANNOTE"
					if mode == "oversized" {
						body = strings.Repeat("x", 36000)
					}
					return ok([]map[string]any{
						{"id": 75, "created_at": early, "updated_at": early, "body": body},
						{"id": 76, "created_at": early, "updated_at": early, "body": body},
						{"id": 77, "created_at": early, "updated_at": late, "body": "EDITED_AFTER_CUTOFF"},
						{"id": 78, "created_at": late, "updated_at": late, "body": "SENT_AFTER_CUTOFF"},
					})
				case "issues/81/comments":
					return ok([]any{})
				case "pulls/81/reviews":
					payload := []map[string]any{{"id": 901, "state": "COMMENTED", "submitted_at": late, "body": "SENT_AFTER_CUTOFF", "commit_id": "aaaa1111"}}
					if mode == "missing-edit" {
						payload = append(payload, map[string]any{"id": 902, "state": "COMMENTED", "submitted_at": early, "body": "NO_PROOF_OF_EDIT_TIME", "commit_id": "aaaa1111"})
					}
					return ok(payload)
				case "pulls/81/comments":
					if mode == "late-review" {
						return ok([]map[string]any{{"id": 41, "pull_request_review_id": 901, "path": "main.go", "created_at": early, "updated_at": early, "body": "DRAFT_POSTED_LATER"}})
					}
					if mode == "missing-parent-review" {
						return ok([]map[string]any{{"id": 42, "pull_request_review_id": 9999, "path": "main.go", "created_at": early, "updated_at": early, "body": "UNVERIFIED_PARENT_REVIEW_BODY"}})
					}
					return ok([]any{})
				case "compare/" + merge + "..." + build:
					if mode == "empty" {
						return ok(map[string]any{})
					}
					if mode == "missing-behind" {
						return ok(map[string]any{"status": "ahead", "ahead_by": 1})
					}
					return ok(map[string]any{"status": "behind", "ahead_by": 0, "behind_by": 1})
				default:
					if strings.HasPrefix(dest, "compare/") {
						return ok(map[string]any{"status": "ahead", "ahead_by": 1, "behind_by": 0})
					}
					return jsonResponse(t, http.StatusNotFound, map[string]any{}), nil
				}
			})

			d := t.TempDir()
			allowedRepos := []string{"acme/service"}
			if mode == "allowed-repos-block" {
				allowedRepos = []string{"other/allowed"}
			}
			reqTimeout := 2 * time.Second
			if mode == "request-timeout" {
				reqTimeout = 10 * time.Millisecond
			}
			opts := metronome.Options{
				Workstream: "acme",
				Redact:     strings.HasPrefix(mode, "redact"),
				CodeHost: metronome.CodeHostOptions{
					Enabled:        true,
					BaseURL:        "https://codehost.example.com",
					Token:          "test-credential",
					AllowedRepos:   allowedRepos,
					RequestTimeout: reqTimeout,
					Client:         &http.Client{Transport: tr},
				},
			}
			cases := filepath.Join(d, "cases")
			sum, err := metronome.ExportEventsContext(context.Background(), events, opts, cases, filepath.Join(d, "decisions.json"))
			if mode == "redact-401" {
				if err == nil {
					t.Fatal("expected HTTP 401 to fail export")
				}
				if strings.Contains(err.Error(), "acme/service") || strings.Contains(err.Error(), "80") {
					t.Fatalf("HTTP 401 error leaked target details under --redact: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ExportEventsContext failed: %v", err)
			}
			if mode == "allowed-repos-block" {
				if len(calls) != 0 || sum.CodeHostOutOfScope == 0 {
					t.Fatalf("expected 0 HTTP calls and non-zero out-of-scope count, calls=%v sum=%+v", calls, sum)
				}
				return
			}
			if mode == "not-found-404" && sum.CodeHostNotFound == 0 {
				t.Fatalf("expected non-zero CodeHostNotFound on 404 responses, got %+v", sum)
			}
			if mode == "redact-http" && sum.CodeHostUnavailable == 0 {
				t.Fatalf("expected non-zero CodeHostUnavailable on 403 responses, got %+v", sum)
			}
			if mode == "request-timeout" {
				if sum.CodeHostUnavailable == 0 {
					t.Fatalf("expected non-zero CodeHostUnavailable on request timeout, got %+v", sum)
				}
				counts := map[string]int{}
				for _, c := range calls {
					counts[c]++
					if counts[c] > 1 {
						t.Fatalf("unavailable endpoint %q was retried across cases (%d calls)", c, counts[c])
					}
				}
			}
			if mode == "cap-overflow" && sum.CodeHostCapped == 0 {
				t.Fatalf("expected non-zero CodeHostCapped when >16 refs present, got %+v", sum)
			}

			files, err := os.ReadDir(cases)
			if err != nil || len(files) != 2 {
				t.Fatalf("files %v err %v", len(files), err)
			}
			for _, f := range files {
				doc, err := format.ReadCaseFile(filepath.Join(cases, f.Name()))
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(doc)
				prompt := string(assess.Prompt(raw))
				for _, s := range []string{"ACTUAL_ANSWER_PRIVATE", "test-credential", "EDITED_AFTER_CUTOFF", "SENT_AFTER_CUTOFF", "DRAFT_POSTED_LATER", "UNVERIFIED_PARENT_REVIEW_BODY", "NO_PROOF_OF_EDIT_TIME"} {
					if strings.Contains(prompt, s) {
						t.Errorf("unexpected %q in runner prompt", s)
					}
				}
				if opts.Redact {
					for _, s := range []string{"acme/service", build, merge, "CLEANNOTE"} {
						if strings.Contains(prompt, s) {
							t.Errorf("redact leaked %q", s)
						}
					}
					continue
				}
				if doc.DecisionKind != "ask_verify" {
					continue
				}
				role := evidenceByID(doc)[metronome.EvidenceCodeHost]
				switch mode {
				case "stale", "edited", "oversized":
					if !strings.Contains(prompt, build+" does not contain "+merge) {
						t.Error("missing non-containment in prompt")
					}
				case "exact":
					if strings.Contains(role.Summary, merge) {
						t.Error("merged exactly at cutoff")
					}
				case "missing-parent-review":
					if !strings.Contains(role.Summary, "parent review submission time unverified") {
						t.Errorf("missing parent-review gap marker:\n%s", role.Summary)
					}
				case "not-found-404":
					if !strings.Contains(role.Summary, "not found or inaccessible (HTTP 404)") {
						t.Errorf("missing explicit 404 gap marker:\n%s", role.Summary)
					}
				case "paginated-truncation":
					if !strings.Contains(role.Summary, "issue comments truncated after 1000 entries") {
						t.Errorf("missing pagination truncation marker:\n%s", role.Summary)
					}
				case "exact-1000-complete":
					if strings.Contains(role.Summary, "issue comments truncated") {
						t.Errorf("complete 1000-entry thread falsely marked truncated:\n%s", role.Summary)
					}
				case "cap-overflow":
					if !strings.Contains(role.Summary, "omitted after 16-reference per-case limit") {
						t.Errorf("missing per-case reference cap marker:\n%s", role.Summary)
					}
				case "request-timeout":
					if !strings.Contains(role.Summary, "request timed out") {
						t.Errorf("missing per-request timeout gap marker:\n%s", role.Summary)
					}
				case "empty", "missing-behind":
					if strings.Contains(role.Summary, "contains "+merge) || strings.Contains(role.Summary, "does not contain "+merge) || !strings.Contains(role.Summary, "containment unknown") {
						t.Errorf("expected containment unknown from incomplete payload:\n%s", role.Summary)
					}
				case "unrelated-compare":
					for _, s := range calls {
						if s == "compare/"+merge+"...13131313" {
							t.Fatal("unrelated link's head treated as a release")
						}
					}
				case "numeric-deploy-build":
					for _, s := range calls {
						if strings.Contains(s, "20260410") {
							t.Fatalf("numeric deploy build id treated as commit SHA in %q", s)
						}
					}
				}
			}
		})
	}
}

func TestCodeHostOmitsAmbiguousSecondsOnlyUntilTheNextQuestion(t *testing.T) {
	const early = "2026-04-10T10:03:59Z"
	const same = "2026-04-10T10:04:00Z"
	const offset = "2026-04-10T12:04:00+02:00"
	const precise = "2026-04-10T10:04:00.4999999999Z"
	const atAsk = "2026-04-10T10:04:00.5Z"
	events := releaseQuestions()
	events[2].At = ts(atAsk)
	events[0].Data = mustRawJSON(t, map[string]any{
		"item_id": "I1", "workstream": "acme", "prs": []string{"acme/service#81"}, "title": "Verify release",
	})

	client := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		var response any
		switch r.URL.Path {
		case "/repos/acme/service/pulls/81":
			response = map[string]any{"number": 81, "merged": true, "merged_at": offset, "merge_commit_sha": replayMerge}
		case "/repos/acme/service/issues/81/comments":
			response = []map[string]any{
				{"id": 1, "body": "prior-comment", "created_at": early, "updated_at": early},
				{"id": 2, "body": "ambiguous-edit", "created_at": early, "updated_at": same},
				{"id": 3, "body": "precise-comment", "created_at": precise, "updated_at": atAsk},
				{"id": 4, "body": "ambiguous-comment", "created_at": same, "updated_at": same},
				{"id": 11, "body": "precise-after", "created_at": early, "updated_at": "2026-04-10T10:04:00.5000000001Z"},
			}
		case "/repos/acme/service/pulls/81/reviews":
			response = []map[string]any{
				{"id": 5, "state": "APPROVED", "submitted_at": same},
				{"id": 6, "state": "COMMENTED", "submitted_at": early, "updated_at": offset, "body": "ambiguous-review-edit"},
				{"id": 7, "state": "COMMENTED", "submitted_at": early},
			}
		case "/repos/acme/service/pulls/81/comments":
			response = []map[string]any{
				{"id": 8, "pull_request_review_id": 5, "body": "ambiguous-parent", "created_at": early, "updated_at": early},
				{"id": 9, "pull_request_review_id": 7, "body": "ambiguous-inline", "created_at": offset, "updated_at": offset},
				{"id": 10, "pull_request_review_id": 7, "body": "precise-inline", "created_at": precise, "updated_at": precise},
			}
		case "/repos/acme/service/compare/" + replayMerge + "...fedcba654321":
			response = map[string]any{"status": "ahead", "ahead_by": 1, "behind_by": 0}
		default:
			t.Errorf("unexpected lookup %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Fatal(err)
		}
	})
	dir := t.TempDir()
	cases := filepath.Join(dir, "cases")
	opts := metronome.Options{CodeHost: metronome.CodeHostOptions{
		Enabled:      true,
		BaseURL:      "https://codehost.example.com",
		Token:        replayCredential,
		Client:       client,
		AllowedRepos: []string{"acme/service"},
	}}
	if _, err := metronome.ExportEventsContext(t.Context(), events, opts, cases, filepath.Join(dir, "decisions.json")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ask-F1-seq-3.case.json", "ask-F2-seq-6.case.json"} {
		c, err := format.ReadCaseFile(filepath.Join(cases, name))
		if err != nil {
			t.Fatal(err)
		}
		summary := evidenceByID(c)[metronome.EvidenceCodeHost].Summary
		for _, present := range []string{"prior-comment", "precise-comment", "precise-inline"} {
			if !strings.Contains(summary, present) {
				t.Errorf("%s lost %q", c.ID, present)
			}
		}
		for _, deferred := range []string{
			"ambiguous-comment", "ambiguous-edit", "precise-after", "review-5 ",
			"ambiguous-review-edit", "ambiguous-parent", "ambiguous-inline", replayMerge,
		} {
			if strings.Contains(summary, deferred) != (c.ID == "ask-F2") {
				t.Errorf("%s: wrong visibility for %q", c.ID, deferred)
			}
		}
	}
}

func TestCodeHostRepoAliasesResolveRenamedLookupsWithoutFollowingRedirectsOrMutatingTrackerFields(t *testing.T) {
	const mergeSHA = "abcdef1234567890"
	const releaseSHA = "fedcba6543210987"
	events := []metronome.Event{
		{
			Seq: 1, ID: "A1", Type: "item_added", At: ts("2026-04-10T10:00:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"workstream": "acme",
				"item_id":    "I81",
				"ref":        "https://github.com/acme/old-service/issues/81",
				"prs":        []string{"acme/old-service#81", "acme/new-service#81"},
				"title":      "Ship acme/old-service#81 migration",
				"intent":     "Preserve historical event log references.",
				"owner":      "pat@example.com",
			}),
		},
		{
			Seq: 2, ID: "A2", Type: "plan_proposed", At: ts("2026-04-10T10:01:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I81",
				"slices":  []map[string]any{{"title": "Cut over", "repo": "acme/old-service"}},
			}),
		},
		{
			Seq: 3, ID: "A3", Type: "plan_approved", At: ts("2026-04-10T10:02:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id": "I81", "revision": 2, "confirmed_tier": 1, "slice_ids": []string{"I81.1"},
			}),
		},
		{
			Seq: 4, ID: "A4", Type: "pr_opened", At: ts("2026-04-10T10:03:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I81.1", "repo": "acme/old-service", "number": 81, "head_sha": mergeSHA,
			}),
		},
		{
			Seq: 5, ID: "A5", Type: "pr_merged", At: ts("2026-04-10T10:04:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"slice_id": "I81.1", "merge_commit": mergeSHA,
			}),
		},
		{
			Seq: 6, ID: "A6", Type: "release_reported", At: ts("2026-04-10T10:05:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"item_id":  "I81",
				"slice_id": "I81.1",
				"outcome":  "deployed",
				"summary":  "Deployed main-" + releaseSHA,
				"evidence": "https://github.com/acme/old-service/compare/1111111..." + releaseSHA,
			}),
		},
		{
			Seq: 7, ID: "A7", Type: "flag_raised", At: ts("2026-04-10T10:06:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id":  "F81",
				"subject":  map[string]any{"kind": "item", "id": "I81"},
				"ask":      "verify",
				"question": "Sign off release of acme/old-service#81 (PR #81)?",
				"owner":    "pat@example.com",
			}),
		},
		{
			Seq: 8, ID: "A8", Type: "flag_resolved", At: ts("2026-04-10T10:07:00Z"),
			Data: mustRawJSON(t, map[string]any{
				"flag_id": "F81", "answer": "Signed off acme/old-service#81", "resolution": "answered",
			}),
		},
	}

	var requestedPaths []string
	redirectDest := false
	client := &http.Client{
		Transport: recordedTransport(func(r *http.Request) (*http.Response, error) {
			requestedPaths = append(requestedPaths, r.URL.Path)
			if strings.HasPrefix(r.URL.Path, "/repos/acme/old-service/") {
				rec := httptest.NewRecorder()
				rec.Header().Set("Location", "https://codehost.example.com"+strings.Replace(r.URL.Path, "/acme/old-service/", "/acme/new-service/", 1))
				rec.WriteHeader(http.StatusMovedPermanently)
				return rec.Result(), nil
			}
			if redirectDest {
				rec := httptest.NewRecorder()
				rec.Header().Set("Location", "https://evil.example.com"+r.URL.Path)
				rec.WriteHeader(http.StatusMovedPermanently)
				return rec.Result(), nil
			}
			switch r.URL.Path {
			case "/repos/acme/new-service/pulls/81":
				return jsonResponse(t, http.StatusOK, map[string]any{
					"number": 81, "merged": true, "merged_at": "2026-04-10T10:04:00Z", "merge_commit_sha": mergeSHA,
				}), nil
			case "/repos/acme/new-service/issues/81/comments":
				return jsonResponse(t, http.StatusOK, []map[string]any{
					{"id": 501, "body": "RENAMED_PRE_QUESTION_COMMENT", "created_at": "2026-04-10T10:03:30Z", "updated_at": "2026-04-10T10:03:30Z"},
					{"id": 502, "body": "LATE_EDITED_COMMENT", "created_at": "2026-04-10T10:03:30Z", "updated_at": "2026-04-10T10:08:00Z"},
				}), nil
			case "/repos/acme/new-service/pulls/81/reviews":
				return jsonResponse(t, http.StatusOK, []map[string]any{
					{"id": 601, "state": "APPROVED", "submitted_at": "2026-04-10T10:03:45Z", "updated_at": "2026-04-10T10:03:45Z", "body": "LGTM_ON_RENAMED_REPO"},
				}), nil
			case "/repos/acme/new-service/pulls/81/comments":
				return jsonResponse(t, http.StatusOK, []any{}), nil
			case "/repos/acme/new-service/compare/" + mergeSHA + "..." + releaseSHA,
				"/repos/acme/new-service/compare/1111111..." + releaseSHA:
				return jsonResponse(t, http.StatusOK, map[string]any{"status": "ahead", "ahead_by": 1, "behind_by": 0}), nil
			default:
				return jsonResponse(t, http.StatusNotFound, map[string]string{"message": "Not Found"}), nil
			}
		}),
	}

	withoutAliasDir := t.TempDir()
	withoutSum, err := metronome.ExportEvents(events, metronome.Options{
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/old-service", "acme/new-service"},
			Client:       client,
		},
	}, filepath.Join(withoutAliasDir, "cases"), filepath.Join(withoutAliasDir, "decisions.json"))
	if err != nil {
		t.Fatalf("without alias export failed: %v", err)
	}
	if withoutSum.CodeHostUnavailable == 0 {
		t.Fatalf("expected 301 on old slug without alias to record unavailable gaps, got %+v", withoutSum)
	}

	requestedPaths = nil
	withAliasDir := t.TempDir()
	withSum, err := metronome.ExportEvents(events, metronome.Options{
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/old-service", "acme/new-service"},
			RepoAliases:  []string{"ACME/OLD-SERVICE=acme/new-service"},
			Client:       client,
		},
	}, filepath.Join(withAliasDir, "cases"), filepath.Join(withAliasDir, "decisions.json"))
	if err != nil {
		t.Fatalf("with alias export failed: %v", err)
	}
	if withSum.CodeHostUnavailable != 0 || withSum.CodeHostOutOfScope != 0 || withSum.CodeHostNotFound != 0 {
		t.Fatalf("expected zero code-host gaps with alias, got %+v", withSum)
	}
	callCounts := map[string]int{}
	for _, p := range requestedPaths {
		if strings.Contains(p, "old-service") {
			t.Fatalf("exporter queried old repository path %q despite alias", p)
		}
		callCounts[p]++
		if callCounts[p] > 1 {
			t.Fatalf("duplicate request for %q (%d times) on mixed old/new references", p, callCounts[p])
		}
	}

	verifyCase, err := format.ReadCaseFile(filepath.Join(withAliasDir, "cases", "ask-F81-seq-7.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if verifyCase.ID != "ask-F81" || verifyCase.Revision != "seq-7" || !strings.Contains(verifyCase.Question, "acme/old-service#81") {
		t.Fatalf("tracker case identity or question mutated by alias: %+v", verifyCase)
	}
	roles := evidenceByID(verifyCase)
	if !strings.Contains(roles[metronome.EvidenceItem].Summary, "acme/old-service") {
		t.Fatalf("expected tracker item role to preserve historical slug:\n%s", roles[metronome.EvidenceItem].Summary)
	}
	chSummary := roles[metronome.EvidenceCodeHost].Summary
	for _, want := range []string{
		"RENAMED_PRE_QUESTION_COMMENT",
		"LGTM_ON_RENAMED_REPO",
		releaseSHA + " contains " + mergeSHA,
	} {
		if !strings.Contains(chSummary, want) {
			t.Errorf("code-host summary missing %q:\n%s", want, chSummary)
		}
	}
	if strings.Contains(chSummary, "LATE_EDITED_COMMENT") {
		t.Errorf("code-host summary leaked post-ask edit:\n%s", chSummary)
	}

	decBytes, err := os.ReadFile(filepath.Join(withAliasDir, "decisions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decBytes), "Signed off acme/old-service#81") {
		t.Fatalf("decision answer was mutated by repo alias:\n%s", decBytes)
	}

	redactedDir := t.TempDir()
	if _, err := metronome.ExportEvents(events, metronome.Options{
		Redact: true,
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/new-service"},
			RepoAliases:  []string{"acme/old-service=acme/new-service"},
			Client:       client,
		},
	}, filepath.Join(redactedDir, "cases"), filepath.Join(redactedDir, "decisions.json")); err != nil {
		t.Fatalf("redacted alias export failed: %v", err)
	}
	redactedCaseRaw, err := os.ReadFile(filepath.Join(redactedDir, "cases", func() string {
		entries, _ := os.ReadDir(filepath.Join(redactedDir, "cases"))
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "ask-") {
				return e.Name()
			}
		}
		return ""
	}()))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"old-service", "new-service", "acme", "RENAMED_PRE_QUESTION_COMMENT"} {
		if strings.Contains(string(redactedCaseRaw), secret) {
			t.Errorf("redacted case leaked %q", secret)
		}
	}

	requestedPaths = nil
	redirectDest = true
	destRedirectDir := t.TempDir()
	destSum, err := metronome.ExportEvents(events, metronome.Options{
		CodeHost: metronome.CodeHostOptions{
			Enabled:      true,
			BaseURL:      "https://codehost.example.com",
			Token:        "tok",
			AllowedRepos: []string{"acme/new-service"},
			RepoAliases:  []string{"acme/old-service=acme/new-service"},
			Client:       client,
		},
	}, filepath.Join(destRedirectDir, "cases"), filepath.Join(destRedirectDir, "decisions.json"))
	if err != nil {
		t.Fatalf("destination redirect export failed: %v", err)
	}
	if destSum.CodeHostUnavailable == 0 {
		t.Fatalf("expected redirect on mapped destination to be refused and counted unavailable, got %+v", destSum)
	}

	for _, badAliases := range [][]string{
		{"missing-equals"},
		{"acme/old=acme/new=extra"},
		{"bad slug/x=acme/new-service"},
		{"acme/old-service=acme/old-service"},
		{"acme/old-service=other/unlisted"},
		{"acme/old-service=acme/new-service", "ACME/OLD-SERVICE=acme/new-service"},
		{"acme/a=acme/b", "acme/b=acme/new-service"},
		{"acme/a=acme/b", "acme/b=acme/a"},
	} {
		err := metronome.ValidateRepoAliases(badAliases, []string{"acme/new-service", "acme/b", "acme/a"})
		if slicesEqual(badAliases, []string{"acme/old-service=other/unlisted"}) {
			err = metronome.ValidateRepoAliases(badAliases, []string{"acme/new-service"})
		}
		if err == nil {
			t.Errorf("expected ValidateRepoAliases(%q) to fail", badAliases)
			continue
		}
		for _, slug := range []string{"old-service", "new-service", "other/unlisted", "acme/a", "acme/b"} {
			if strings.Contains(err.Error(), slug) {
				t.Errorf("error %q disclosed repository slug %q", err.Error(), slug)
			}
		}
	}
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
