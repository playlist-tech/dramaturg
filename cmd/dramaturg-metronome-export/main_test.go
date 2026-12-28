package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCLIExportsFromMetronomeAPIUsingEnvironmentToken(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			if r.Header.Get("Authorization") != "Bearer env-secret-token" {
				http.Error(rec, "forbidden", http.StatusForbidden)
				return rec.Result(), nil
			}
			if r.URL.Query().Get("after") != "" && r.URL.Query().Get("after") != "0" {
				_, _ = rec.Write([]byte(`[]`))
				return rec.Result(), nil
			}
			events := []map[string]any{
				{"seq": 1, "id": "E1", "type": "workstream_created", "at": "2026-02-15T08:00:00Z", "data": map[string]any{"workstream": "acme"}},
				{"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
					"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
					"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
				}},
				{"seq": 3, "id": "E3", "type": "flag_raised", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
					"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
					"ask": "answer", "question": "Use 5m default timeout?", "owner": "pat@example.com",
				}},
				{"seq": 4, "id": "E4", "type": "flag_resolved", "at": "2026-02-15T08:04:00Z", "data": map[string]any{
					"flag_id": "F1", "answer": "Yes, 5m default.", "resolution": "answered",
				}},
			}
			rec.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rec).Encode(events)
			return rec.Result(), nil
		}),
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decisionsPath := filepath.Join(outDir, "decisions.json")

	env := map[string]string{"METRONOME_TOKEN": "env-secret-token"}
	lookup := func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}

	var stdout, stderr bytes.Buffer
	code := runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--workstream", "acme",
		"--cases-dir", casesDir,
		"--decisions-out", decisionsPath,
		"--redact",
	}, lookup, client, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d: stderr=%s", code, stderr.String())
	}

	decData, err := os.ReadFile(decisionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(decData), "Yes, 5m default.") {
		t.Fatalf("expected --redact to redact answer text:\n%s", decData)
	}
	set, err := decisions.Parse(decData)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(casesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	c, err := format.ReadCaseFile(filepath.Join(casesDir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.Lookup(c); err != nil {
		t.Fatal(err)
	}
}

func TestCLIRejectsMissingTokenOrInvalidUsage(t *testing.T) {
	outDir := t.TempDir()
	emptyLookup := func(string) (string, bool) { return "", false }

	for _, args := range [][]string{
		{},
		{"--url", "https://example.com"},
		{"--url", "https://example.com", "--events", "events.json", "--cases-dir", outDir, "--decisions-out", filepath.Join(outDir, "d.json")},
		{"--url", "   ", "--cases-dir", outDir, "--decisions-out", filepath.Join(outDir, "d.json")},
		{"--url", "https://example.com", "--cases-dir", "  ", "--decisions-out", filepath.Join(outDir, "d.json")},
		{"--url", "https://example.com", "--cases-dir", outDir, "--decisions-out", "  "},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, emptyLookup, &stdout, &stderr); code != 2 {
			t.Errorf("args %q: exit %d, want 2 (stderr=%q)", args, code, stderr.String())
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--url", "https://example.com",
		"--cases-dir", filepath.Join(outDir, "cases"),
		"--decisions-out", filepath.Join(outDir, "decisions.json"),
	}, emptyLookup, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "METRONOME_TOKEN") {
		t.Errorf("missing token: exit %d, stderr %q; want exit 1 naming METRONOME_TOKEN", code, stderr.String())
	}
}

func TestCLIKeyEnvProducesRepeatableRedactedOutputWhenConfigured(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
			"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Use 5m default timeout?", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:04:00Z", "data": map[string]any{
			"flag_id": "F1", "answer": "Yes, 5m default.", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	lookup := func(key string) (string, bool) {
		if key == "TEST_EXPORT_HMAC_KEY" {
			return "stable-secret-hmac-key-for-repeatable-export", true
		}
		return "", false
	}

	dir1, dir2 := t.TempDir(), t.TempDir()
	dec1, dec2 := filepath.Join(dir1, "decisions.json"), filepath.Join(dir2, "decisions.json")
	for _, target := range []struct{ dir, dec string }{{filepath.Join(dir1, "cases"), dec1}, {filepath.Join(dir2, "cases"), dec2}} {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"--events", eventsPath,
			"--cases-dir", target.dir,
			"--decisions-out", target.dec,
			"--redact",
			"--key-env", "TEST_EXPORT_HMAC_KEY",
		}, lookup, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr.String())
		}
	}
	b1, err := os.ReadFile(dec1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := os.ReadFile(dec2)
	if err != nil {
		t.Fatal(err)
	}
	if string(b1) != string(b2) {
		t.Fatalf("expected identical output when --key-env supplies the same HMAC key:\nrun1=%s\nrun2=%s", b1, b2)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
		"--key-env", "MISSING_EXPORT_KEY",
	}, lookup, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "MISSING_EXPORT_KEY") {
		t.Fatalf("missing --key-env variable: exit %d, stderr %q", code, stderr.String())
	}
}

func TestCLIGitHubFlagReadsEnvironmentTokenAndEnrichesSavedEvents(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "ref": "https://github.com/acme/service/issues/7",
			"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Use 5m default timeout?", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:06:00Z", "data": map[string]any{
			"flag_id": "F1", "answer": "Yes, 5m default.", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	emptyLookup := func(string) (string, bool) { return "", false }
	var stdout, stderr bytes.Buffer

	unexpectedTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected code-host call when --github is omitted: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	code := runWithClient([]string{
		"--events", eventsPath,
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, emptyLookup, unexpectedTransport, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default --github=false export failed: exit %d, stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--events", eventsPath,
		"--github",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, emptyLookup, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "--github-repo") {
		t.Fatalf("missing --github-repo: exit %d, stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--github-repo", "not-a-valid-slug/extra/part",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, func(string) (string, bool) { return "tok", true }, unexpectedTransport, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("invalid --github-repo in --url mode should fail before FetchEvents with exit 2, got %d (%s)", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--github-repo", "acme/service",
		"--github-api", "ftp://bad.example.com",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, func(string) (string, bool) { return "tok", true }, unexpectedTransport, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("invalid --github-api in --url mode should fail before FetchEvents with exit 2, got %d (%s)", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--events", eventsPath,
		"--github",
		"--github-repo", "acme/service",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, emptyLookup, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "GITHUB_TOKEN") {
		t.Fatalf("missing GITHUB_TOKEN: exit %d, stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--events", eventsPath,
		"--github",
		"--github-repo", "acme/service",
		"--github-token-env", "MISSING_CUSTOM_GH_TOKEN",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, emptyLookup, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "MISSING_CUSTOM_GH_TOKEN") {
		t.Fatalf("missing custom --github-token-env: exit %d, stderr %q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"--events", eventsPath,
		"--github",
		"--github-repo", "acme/service",
		"--github-token-env", "",
		"--cases-dir", filepath.Join(t.TempDir(), "cases"),
		"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
	}, emptyLookup, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("empty --github-token-env should fail usage check (exit 2), got %d", code)
	}

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			if r.Header.Get("Authorization") != "Bearer custom-gh-token" {
				http.Error(rec, "unauthorized", http.StatusUnauthorized)
				return rec.Result(), nil
			}
			rec.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/repos/acme/service/pulls/7":
				rec.WriteHeader(http.StatusNotFound)
				_, _ = rec.Write([]byte(`{"message":"Not Found"}`))
			case "/repos/acme/service/issues/7/comments":
				_, _ = rec.Write([]byte(`[{"id":55,"body":"GO_NO_GO_CLEAN_VERDICT","created_at":"2026-02-15T08:03:00Z","updated_at":"2026-02-15T08:03:00Z"}]`))
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	lookup := func(k string) (string, bool) {
		if k == "CUSTOM_GH_TOKEN" {
			return "custom-gh-token", true
		}
		return "", false
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decPath := filepath.Join(outDir, "decisions.json")
	stdout.Reset()
	stderr.Reset()
	code = runWithClient([]string{
		"--events", eventsPath,
		"--github-api", "https://codehost.example.com",
		"--github-token-env", "CUSTOM_GH_TOKEN",
		"--github-repo", "acme/service",
		"--cases-dir", casesDir,
		"--decisions-out", decPath,
	}, lookup, client, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}

	c, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F1-seq-2.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range c.Evidence {
		if ev.ID == "code-host" && strings.Contains(ev.Summary, "GO_NO_GO_CLEAN_VERDICT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected code-host evidence on exported case, got %+v", c.Evidence)
	}
}

func TestCLIGitHubRepoAliasValidatesBeforeNetworkAndResolvesRenamedRepos(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "ref": "https://github.com/acme/legacy-name/issues/7",
			"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Use 5m default timeout?", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:06:00Z", "data": map[string]any{
			"flag_id": "F1", "answer": "Yes, 5m default.", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	unexpectedTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP call on invalid --github-repo-alias: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(string) (string, bool) { return "tok", true }

	for _, badArgs := range [][]string{
		{"--url", "https://metronome.example.com", "--github-repo-alias", "acme/legacy-name=acme/current-name"},
		{"--url", "https://metronome.example.com", "--github-repo", "acme/current-name", "--github-repo-alias", "acme/legacy-name=other/unlisted"},
		{"--url", "https://metronome.example.com", "--github-repo", "acme/current-name", "--github-repo-alias", "acme/current-name=acme/current-name"},
		{"--url", "https://metronome.example.com", "--github-repo", "acme/current-name", "--github-repo-alias", ""},
		{"--url", "https://metronome.example.com", "--github-repo", "acme/current-name", "--github-repo-alias", "not-an-alias", "--redact"},
	} {
		var stdout, stderr bytes.Buffer
		full := append(append([]string{}, badArgs...),
			"--cases-dir", filepath.Join(t.TempDir(), "cases"),
			"--decisions-out", filepath.Join(t.TempDir(), "decisions.json"),
		)
		if code := runWithClient(full, lookup, unexpectedTransport, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2 before FetchEvents, got %d (%s)", badArgs, code, stderr.String())
		}
		for _, slug := range []string{"legacy-name", "current-name", "unlisted"} {
			if strings.Contains(stderr.String(), slug) {
				t.Fatalf("stderr leaked repository slug %q on invalid alias: %s", slug, stderr.String())
			}
		}
	}

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "legacy-name") {
				t.Fatalf("unexpected request to old repository slug: %s", r.URL.Path)
			}
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/repos/acme/current-name/pulls/7":
				rec.WriteHeader(http.StatusNotFound)
				_, _ = rec.Write([]byte(`{"message":"Not Found"}`))
			case "/repos/acme/current-name/issues/7/comments":
				_, _ = rec.Write([]byte(`[{"id":71,"body":"ALIAS_RESOLVED_COMMENT","created_at":"2026-02-15T08:03:00Z","updated_at":"2026-02-15T08:03:00Z"}]`))
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decPath := filepath.Join(outDir, "decisions.json")
	var stdout, stderr bytes.Buffer
	code := runWithClient([]string{
		"--events", eventsPath,
		"--github-api", "https://codehost.example.com",
		"--github-repo", "acme/current-name",
		"--github-repo-alias", "acme/legacy-name=acme/current-name",
		"--cases-dir", casesDir,
		"--decisions-out", decPath,
	}, lookup, client, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("alias export failed: exit %d, stderr %q", code, stderr.String())
	}
	c, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F1-seq-2.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range c.Evidence {
		if ev.ID == "code-host" && strings.Contains(ev.Summary, "ALIAS_RESOLVED_COMMENT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected aliased code-host comment, got %+v", c.Evidence)
	}
}

func TestCLIPendingFlagExportsOpenAsksAndRejectsInvalidFlagCombinations(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
			"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "verify", "question": "Sign off release?", "owner": "pat@example.com",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	unexpectedTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP call on invalid pending CLI flags: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(key string) (string, bool) {
		if key == "PILOT_HMAC_KEY" {
			return "stable-key", true
		}
		return "tok", true
	}

	for _, badArgs := range [][]string{
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--pending-out", filepath.Join(t.TempDir(), "p.json")},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--as-of", "2026-02-15T08:10:00Z"},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--as-of", "not-a-date"},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--pending-out", ""},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, unexpectedTransport, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2 before FetchEvents, got %d (%s)", badArgs, code, stderr.String())
		}
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "pending-cases")
	manifestPath := filepath.Join(outDir, "pending.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--pending",
		"--cases-dir", casesDir,
		"--pending-out", manifestPath,
		"--as-of", "2026-02-15T08:10:00Z",
		"--key-env", "PILOT_HMAC_KEY",
	}, lookup, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("pending CLI export failed: exit %d, stderr %q", code, stderr.String())
	}

	if _, err := format.ReadCaseFile(filepath.Join(casesDir, "ask-F1-seq-2.case.json")); err != nil {
		t.Fatalf("expected pending case file ask-F1-seq-2.case.json: %v", err)
	}
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawManifest), `"schema_version": "dramaturg.metronome.pending.v1"`) || !strings.Contains(string(rawManifest), `"case_id": "ask-F1"`) {
		t.Fatalf("unexpected pending manifest:\n%s", rawManifest)
	}
}

func TestCLIAskedSinceValidatesBeforeNetworkAndBoundsResolvedAndPendingExports(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Pilot item", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"flag_id": "F_OLD", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Old question?", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:03:00Z", "data": map[string]any{
			"flag_id": "F_OLD", "answer": "Old answer", "resolution": "answered",
		}},
		{"seq": 4, "id": "E4", "type": "flag_raised", "at": "2026-02-15T09:00:00Z", "data": map[string]any{
			"flag_id": "F_NEW", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "verify", "question": "Pilot question?", "owner": "pat@example.com",
		}},
		{"seq": 5, "id": "E5", "type": "flag_resolved", "at": "2026-02-15T09:05:00Z", "data": map[string]any{
			"flag_id": "F_NEW", "answer": "Signed off", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	unexpectedTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP call on invalid --asked-since: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(string) (string, bool) { return "tok", true }

	for _, badArgs := range [][]string{
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--asked-since", ""},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--asked-since", "not-rfc3339"},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--asked-since", "2026-02-15T10:00:00Z", "--as-of", "2026-02-15T09:00:00Z"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, unexpectedTransport, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2 before FetchEvents, got %d (%s)", badArgs, code, stderr.String())
		}
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decPath := filepath.Join(outDir, "decisions.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--asked-since", "2026-02-15T09:00:00Z",
		"--cases-dir", casesDir,
		"--decisions-out", decPath,
	}, lookup, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("asked-since CLI export failed: exit %d, stderr %q", code, stderr.String())
	}
	entries, err := os.ReadDir(casesDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "ask-F_NEW-seq-4.case.json" {
		t.Fatalf("expected only ask-F_NEW-seq-4.case.json, got %v (err=%v)", entries, err)
	}
}

func TestCLIDecidedSinceValidatesBeforeNetworkAndCoversAlreadyOpenPilotQuestions(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:00:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Pilot item", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"flag_id": "F_PRE", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Decided before pilot?", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"flag_id": "F_PRE", "answer": "Old decision", "resolution": "answered",
		}},
		{"seq": 4, "id": "E4", "type": "flag_raised", "at": "2026-02-15T08:30:00Z", "data": map[string]any{
			"flag_id": "F_ALREADY_OPEN", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "verify", "question": "Opened before pilot, decided during pilot?", "owner": "pat@example.com",
		}},
		{"seq": 5, "id": "E5", "type": "flag_resolved", "at": "2026-02-15T09:05:00Z", "data": map[string]any{
			"flag_id": "F_ALREADY_OPEN", "answer": "Signed off", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	unexpectedTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP call on invalid --decided-since: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(string) (string, bool) { return "tok", true }

	for _, badArgs := range [][]string{
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--decided-since", ""},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json"), "--decided-since", "not-rfc3339"},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decided-since", "2026-02-15T09:00:00Z"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, unexpectedTransport, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2 before FetchEvents, got %d (%s)", badArgs, code, stderr.String())
		}
	}

	outDir := t.TempDir()
	casesDir := filepath.Join(outDir, "cases")
	decPath := filepath.Join(outDir, "decisions.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--decided-since", "2026-02-15T09:00:00Z",
		"--cases-dir", casesDir,
		"--decisions-out", decPath,
	}, lookup, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("decided-since CLI export failed: exit %d, stderr %q", code, stderr.String())
	}
	entries, err := os.ReadDir(casesDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "ask-F_ALREADY_OPEN-seq-4.case.json" {
		t.Fatalf("expected only ask-F_ALREADY_OPEN-seq-4.case.json, got %v (err=%v)", entries, err)
	}
}

func TestCLIRelatedItemsFlagIsOptInDefaultOff(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:00:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I_SIB", "ref": "acme/api#1", "title": "Upstream contract", "labels": []string{"wave-1"}, "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I_CUR", "ref": "acme/web#2", "title": "Web client", "after": []string{"acme/api#1"}, "labels": []string{"wave-1"}, "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_raised", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"flag_id": "F_CUR", "subject": map[string]any{"kind": "item", "id": "I_CUR"},
			"ask": "answer", "question": "Ready to proceed?", "owner": "pat@example.com",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := func(string) (string, bool) { return "", false }

	offCases := filepath.Join(t.TempDir(), "off-cases")
	var out1, err1 bytes.Buffer
	if code := run([]string{"--events", eventsPath, "--pending", "--cases-dir", offCases}, lookup, &out1, &err1); code != 0 {
		t.Fatalf("default pending export failed: exit %d stderr=%q", code, err1.String())
	}
	offBytes, err := os.ReadFile(filepath.Join(offCases, "ask-F_CUR-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(offBytes), `"related-items"`) {
		t.Fatalf("expected related-items omitted by default:\n%s", string(offBytes))
	}

	onCases := filepath.Join(t.TempDir(), "on-cases")
	var out2, err2 bytes.Buffer
	if code := run([]string{"--events", eventsPath, "--pending", "--related-items", "--cases-dir", onCases}, lookup, &out2, &err2); code != 0 {
		t.Fatalf("--related-items pending export failed: exit %d stderr=%q", code, err2.String())
	}
	onBytes, err := os.ReadFile(filepath.Join(onCases, "ask-F_CUR-seq-3.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onBytes), `"related-items"`) || !strings.Contains(string(onBytes), "after:acme/api#1") {
		t.Fatalf("expected related-items with explicit after link when --related-items is passed:\n%s", string(onBytes))
	}
}

func TestCLIEventsCacheSupportsIncrementalURLPollsAndRejectsInvalidCombinations(t *testing.T) {
	savedEventsPath := filepath.Join(t.TempDir(), "saved.json")
	if err := os.WriteFile(savedEventsPath, []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	noNetworkTransport := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP call on invalid --events-cache flags: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(key string) (string, bool) {
		if key == "METRONOME_TOKEN" {
			return "cli-cache-token", true
		}
		if key == "PILOT_KEY" {
			return "stable-pilot-key", true
		}
		return "", false
	}

	for _, badArgs := range [][]string{
		{"--events", savedEventsPath, "--events-cache", filepath.Join(t.TempDir(), "cache.json"), "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
		{"--url", "https://metronome.example.com", "--events-cache", "", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
		{"--url", "https://metronome.example.com", "--events-cache", "   ", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, noNetworkTransport, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2 before FetchEvents, got %d (%s)", badArgs, code, stderr.String())
		}
	}

	badCasesDir := filepath.Join(t.TempDir(), "cases")
	var badOut, badErr bytes.Buffer
	if code := runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", filepath.Join(badCasesDir, "events.json"),
		"--cases-dir", badCasesDir,
		"--decisions-out", filepath.Join(t.TempDir(), "d.json"),
	}, lookup, noNetworkTransport, &badOut, &badErr); code != 1 {
		t.Fatalf("cache inside --cases-dir: want exit 1 before network, got %d (%s)", code, badErr.String())
	}

	serverEvents := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-02-15T08:00:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Incremental poll item", "owner": "pat@example.com",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "verify", "question": "Sign off release?", "owner": "pat@example.com",
		}},
	}
	var seenAfter []string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			if r.Header.Get("Authorization") != "Bearer cli-cache-token" {
				http.Error(rec, "unauthorized", http.StatusUnauthorized)
				return rec.Result(), nil
			}
			afterStr := r.URL.Query().Get("after")
			seenAfter = append(seenAfter, afterStr)
			var after int
			if afterStr != "" {
				for _, ch := range afterStr {
					after = after*10 + int(ch-'0')
				}
			}
			out := make([]map[string]any, 0)
			for _, ev := range serverEvents {
				if ev["seq"].(int) > after {
					out = append(out, ev)
				}
			}
			rec.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rec).Encode(out)
			return rec.Result(), nil
		}),
	}

	root := t.TempDir()
	cachePath := filepath.Join(root, "cache", "events.json")

	var out1, err1 bytes.Buffer
	code := runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", cachePath,
		"--pending",
		"--as-of", "2026-02-15T08:05:00Z",
		"--key-env", "PILOT_KEY",
		"--cases-dir", filepath.Join(root, "poll1-cases"),
		"--pending-out", filepath.Join(root, "poll1.json"),
	}, lookup, client, &out1, &err1)
	if code != 0 {
		t.Fatalf("poll 1 failed: exit %d stderr=%q", code, err1.String())
	}
	cacheAfterPoll1, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}

	seenAfter = nil
	var out2, err2 bytes.Buffer
	code = runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", cachePath,
		"--pending",
		"--as-of", "2026-02-15T08:06:00Z",
		"--key-env", "PILOT_KEY",
		"--cases-dir", filepath.Join(root, "poll2-cases"),
		"--pending-out", filepath.Join(root, "poll2.json"),
	}, lookup, client, &out2, &err2)
	if code != 0 {
		t.Fatalf("poll 2 (empty delta) failed: exit %d stderr=%q", code, err2.String())
	}
	if len(seenAfter) != 2 || seenAfter[0] != "1" || seenAfter[1] != "2" {
		t.Fatalf("poll 2 after queries = %v, want [1 2]", seenAfter)
	}
	cacheAfterPoll2, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cacheAfterPoll2, cacheAfterPoll1) {
		t.Fatalf("expected cache bytes unchanged on empty delta")
	}

	serverEvents = append(serverEvents, map[string]any{
		"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-02-15T08:08:00Z",
		"data": map[string]any{"flag_id": "F1", "answer": "Signed off.", "resolution": "answered"},
	})
	seenAfter = nil
	resolvedCases := filepath.Join(root, "resolved-cases")
	resolvedDec := filepath.Join(root, "decisions.json")
	var out3, err3 bytes.Buffer
	code = runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", cachePath,
		"--key-env", "PILOT_KEY",
		"--cases-dir", resolvedCases,
		"--decisions-out", resolvedDec,
	}, lookup, client, &out3, &err3)
	if code != 0 {
		t.Fatalf("resolved incremental export failed: exit %d stderr=%q", code, err3.String())
	}
	if len(seenAfter) != 2 || seenAfter[0] != "1" || seenAfter[1] != "3" {
		t.Fatalf("resolved after queries = %v, want [1 3]", seenAfter)
	}
	c, err := format.ReadCaseFile(filepath.Join(resolvedCases, "ask-F1-seq-2.case.json"))
	if err != nil {
		t.Fatal(err)
	}
	decBytes, err := os.ReadFile(resolvedDec)
	if err != nil {
		t.Fatal(err)
	}
	set, err := decisions.Parse(decBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.Lookup(c); err != nil {
		t.Fatal(err)
	}
}

func TestCLIResponsesOutWritesTheHostResponsesFileOnlyWhenAsked(t *testing.T) {
	integrity := `{"scope":"acme","case_id":"ask-F1","case_revision":"seq-3","run_id":"run-7692c3ad3540bb803c020b3a"}`
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "workstream_created", "at": "2026-02-15T08:00:00Z", "data": map[string]any{"workstream": "acme"}},
		{"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "ref": "https://example.com/issues/1",
			"title": "Add timeout check", "intent": "Bound runner runtime.", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "flag_raised", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"flag_id": "F1", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Use 5m default timeout?", "owner": "pat@example.com",
		}},
		{"seq": 4, "id": "E4", "type": "recommendation_attached", "at": "2026-02-15T08:03:00Z", "data": map[string]any{
			"id": "F1.r1", "flag_id": "F1", "owner": "pat@example.com", "answer": "Yes.", "reason": "Matches the docs.",
			"advisor": "example-advisor", "integrity": integrity,
		}},
		{"seq": 5, "id": "E5", "type": "render_receipt", "at": "2026-02-15T08:03:30Z", "data": map[string]any{
			"flag_id": "F1", "recommendation": "F1.r1", "surface": "inbox", "recipient": "pat@example.com",
		}},
		{"seq": 6, "id": "E6", "type": "flag_resolved", "at": "2026-02-15T08:04:00Z", "data": map[string]any{
			"flag_id": "F1", "answer": "Yes, 5m default.", "resolution": "answered",
		}},
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.json")
	if err := os.WriteFile(eventsPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	noEnv := func(string) (string, bool) { return "", false }

	var stdout, stderr bytes.Buffer
	responsesPath := filepath.Join(dir, "responses.json")
	code := run([]string{"--events", eventsPath, "--cases-dir", filepath.Join(dir, "cases"), "--decisions-out", filepath.Join(dir, "decisions.json"), "--responses-out", responsesPath}, noEnv, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	written, err := os.ReadFile(responsesPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id_source": "run_id"`, `"recommendation_id": "run-7692c3ad3540bb803c020b3a"`, `"state": "decided"`, `"shown_at": "2026-02-15T08:03:30Z"`} {
		if !strings.Contains(string(written), want) {
			t.Errorf("responses file lacks %s:\n%s", want, written)
		}
	}
	if !strings.Contains(stdout.String(), `"responses":{"written":1}`) {
		t.Errorf("summary %s", stdout.String())
	}

	stdout.Reset()
	code = run([]string{"--events", eventsPath, "--cases-dir", filepath.Join(dir, "plain"), "--decisions-out", filepath.Join(dir, "plain.json")}, noEnv, &stdout, &stderr)
	if code != 0 || strings.Contains(stdout.String(), "responses") {
		t.Errorf("exit %d, summary %s", code, stdout.String())
	}

	code = run([]string{"--events", eventsPath, "--cases-dir", filepath.Join(dir, "blank"), "--decisions-out", filepath.Join(dir, "blank.json"), "--responses-out", " "}, noEnv, &stdout, &stderr)
	if code != 2 {
		t.Errorf("a blank --responses-out exited %d, want usage", code)
	}
}

func TestCLIRefusesAResponsesPathThatOverlapsTheEventsCacheBeforeFetching(t *testing.T) {
	noNetwork := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("fetched events before refusing the paths: %s", r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(key string) (string, bool) { return "token", key == "METRONOME_TOKEN" }

	for name, paths := range map[string]func(dir string) (cache, responses string){
		"the same path": func(dir string) (string, string) {
			return filepath.Join(dir, "x.json"), filepath.Join(dir, "x.json")
		},
		"the same path in another letter case": func(dir string) (string, string) {
			return filepath.Join(dir, "x.json"), filepath.Join(dir, "X.JSON")
		},
		"the same path through a linked directory": func(dir string) (string, string) {
			if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
				t.Skip(err)
			}
			return filepath.Join(dir, "real", "x.json"), filepath.Join(dir, "link", "x.json")
		},
		"the cache below the responses path": func(dir string) (string, string) {
			return filepath.Join(dir, "r", "cache.json"), filepath.Join(dir, "r")
		},
	} {
		for _, mode := range [][]string{{"--decisions-out", "decisions.json"}, {"--pending"}} {
			t.Run(name+" "+mode[0], func(t *testing.T) {
				dir := t.TempDir()
				cache, responses := paths(dir)
				args := []string{"--url", "https://metronome.example.com", "--redact", "--events-cache", cache, "--responses-out", responses, "--cases-dir", filepath.Join(dir, "cases")}
				if mode[0] == "--decisions-out" {
					args = append(args, mode[0], filepath.Join(dir, mode[1]))
				} else {
					args = append(args, mode[0])
				}

				var stdout, stderr bytes.Buffer
				code := runWithClient(args, lookup, noNetwork, &stdout, &stderr)

				if code != 1 || !strings.Contains(stderr.String(), "responses output") {
					t.Fatalf("exit %d: %s", code, stderr.String())
				}
				for _, path := range []string{cache, responses, filepath.Join(dir, "cases")} {
					if _, err := os.Lstat(path); err == nil {
						t.Errorf("%s was written before the refusal", path)
					}
				}
			})
		}
	}
}

func TestCLIAdvisorOwnerIDsMatchesHostPseudonymousDigestAndRejectsRedactOrKeyEnv(t *testing.T) {
	eventsPath := filepath.Join(t.TempDir(), "events.json")
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "item_added", "at": "2026-11-26T09:00:00Z", "data": map[string]any{
			"workstream": "default", "item_id": "I1", "title": "item 1", "owner": "pat",
		}},
		{"seq": 2, "id": "E2", "type": "flag_raised", "at": "2026-11-26T09:00:00Z", "data": map[string]any{
			"flag_id": "F2", "subject": map[string]any{"kind": "item", "id": "I1"},
			"ask": "answer", "question": "Which rollout order?", "owner": "pat",
		}},
		{"seq": 3, "id": "E3", "type": "flag_resolved", "at": "2026-11-26T09:05:00Z", "data": map[string]any{
			"flag_id": "F2", "answer": "Canary first.", "resolution": "answered",
		}},
	}
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventsPath, rawEvents, 0o600); err != nil {
		t.Fatal(err)
	}

	lookup := func(key string) (string, bool) {
		if key == "PILOT_KEY" {
			return "secret", true
		}
		return "", false
	}
	for _, badArgs := range [][]string{
		{"--events", eventsPath, "--advisor-owner-ids", "--redact", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
		{"--events", eventsPath, "--advisor-owner-ids", "--key-env", "PILOT_KEY", "--cases-dir", filepath.Join(t.TempDir(), "c"), "--decisions-out", filepath.Join(t.TempDir(), "d.json")},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(badArgs, lookup, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: want exit 2, got %d (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	outDir := t.TempDir()
	decPath := filepath.Join(outDir, "decisions.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--advisor-owner-ids",
		"--cases-dir", filepath.Join(outDir, "cases"),
		"--decisions-out", decPath,
	}, lookup, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d stderr=%q", code, stderr.String())
	}
	decBytes, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decBytes), `"asked_person_id": "o_cb4d11d56e9e3ecf10f2e3e3"`) {
		t.Fatalf("expected o_cb4d11d56e9e3ecf10f2e3e3 in decisions.json:\n%s", decBytes)
	}
}

func TestCLIReasonsOutWritesStatedReasonsAndRejectsInvalidCombinations(t *testing.T) {
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "workstream_created", "at": "2026-02-15T08:00:00Z", "data": map[string]any{"workstream": "acme"}},
		{"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Split migration", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "plan_proposed", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"item_id": "I1", "run_id": "R1", "approver": "pat@example.com",
			"slices": []map[string]any{{"title": "Combined slice", "repo": "acme/service"}},
		}},
		{"seq": 4, "id": "E4", "type": "plan_declined", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"item_id": "I1", "revision": 3, "reason": "Split schema migration into its own slice.",
		}},
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.json")
	if err := os.WriteFile(eventsPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	noNetwork := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected network call before CLI validation: %s", r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(key string) (string, bool) { return "token", key == "METRONOME_TOKEN" }

	for _, badArgs := range [][]string{
		{"--events", eventsPath, "--cases-dir", filepath.Join(dir, "c1"), "--decisions-out", filepath.Join(dir, "d1.json"), "--reasons-out", " "},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(dir, "c2"), "--reasons-out", filepath.Join(dir, "r2.json")},
		{"--url", "https://metronome.example.com", "--redact", "--cases-dir", filepath.Join(dir, "c3"), "--decisions-out", filepath.Join(dir, "d3.json"), "--reasons-out", filepath.Join(dir, "r3.json")},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, noNetwork, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: exit %d, want 2 (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	var overlapOut, overlapErr bytes.Buffer
	cachePath := filepath.Join(dir, "shared.json")
	if code := runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", cachePath,
		"--reasons-out", filepath.Join(dir, "SHARED.json"),
		"--cases-dir", filepath.Join(dir, "c4"),
		"--decisions-out", filepath.Join(dir, "d4.json"),
	}, lookup, noNetwork, &overlapOut, &overlapErr); code != 1 || !strings.Contains(overlapErr.String(), "reasons output") {
		t.Fatalf("cache overlap: exit %d, stderr %q", code, overlapErr.String())
	}

	reasonsPath := filepath.Join(dir, "reasons.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--cases-dir", filepath.Join(dir, "cases"),
		"--decisions-out", filepath.Join(dir, "decisions.json"),
		"--reasons-out", reasonsPath,
	}, lookup, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	written, err := os.ReadFile(reasonsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"case_id": "plan-I1"`, `"case_revision": "seq-3"`, `"reason": "Split schema migration into its own slice."`} {
		if !strings.Contains(string(written), want) {
			t.Errorf("reasons.json lacks %s:\n%s", want, written)
		}
	}
	if !strings.Contains(stdout.String(), `"reasons":{"written":1}`) {
		t.Errorf("stdout summary lacks reasons count: %s", stdout.String())
	}
}

func TestCLIOutcomesOutWritesFollowUpFileAndRejectsInvalidCombinations(t *testing.T) {
	events := []map[string]any{
		{"seq": 1, "id": "E1", "type": "workstream_created", "at": "2026-02-15T08:00:00Z", "data": map[string]any{"workstream": "acme"}},
		{"seq": 2, "id": "E2", "type": "item_added", "at": "2026-02-15T08:01:00Z", "data": map[string]any{
			"workstream": "acme", "item_id": "I1", "title": "Add timeout check", "owner": "pat@example.com",
		}},
		{"seq": 3, "id": "E3", "type": "plan_proposed", "at": "2026-02-15T08:02:00Z", "data": map[string]any{
			"item_id": "I1", "run_id": "R1", "approver": "pat@example.com",
			"slices": []map[string]any{{"title": "Slice 1", "repo": "acme/service"}},
		}},
		{"seq": 4, "id": "E4", "type": "plan_approved", "at": "2026-02-15T08:05:00Z", "data": map[string]any{
			"item_id": "I1", "revision": 3, "confirmed_tier": 1, "slice_ids": []string{"I1.1"},
		}},
		{"seq": 5, "id": "E5", "type": "deploy_revert", "at": "2026-02-15T12:00:00Z", "data": map[string]any{"item_id": "I1"}},
	}
	encoded, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, "events.json")
	if err := os.WriteFile(eventsPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	noNetwork := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected network call before CLI validation: %s", r.URL.String())
			return nil, nil
		}),
	}
	lookup := func(key string) (string, bool) { return "token", key == "METRONOME_TOKEN" }

	for _, badArgs := range [][]string{
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c1"), "--decisions-out", filepath.Join(dir, "d1.json"), "--outcomes-out", " ", "--outcomes-horizon", "24h"},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c2"), "--decisions-out", filepath.Join(dir, "d2.json"), "--outcomes-out", filepath.Join(dir, "o2.json")},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c3"), "--decisions-out", filepath.Join(dir, "d3.json"), "--outcomes-horizon", "24h"},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c4"), "--decisions-out", filepath.Join(dir, "d4.json"), "--observed-through", "2026-02-20T00:00:00Z"},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c5"), "--decisions-out", filepath.Join(dir, "d5.json"), "--outcomes-out", filepath.Join(dir, "o5.json"), "--outcomes-horizon", "0s"},
		{"--url", "https://metronome.example.com", "--cases-dir", filepath.Join(dir, "c6"), "--decisions-out", filepath.Join(dir, "d6.json"), "--outcomes-out", filepath.Join(dir, "o6.json"), "--outcomes-horizon", "24h", "--observed-through", "bad"},
		{"--url", "https://metronome.example.com", "--pending", "--cases-dir", filepath.Join(dir, "c7"), "--outcomes-out", filepath.Join(dir, "o7.json"), "--outcomes-horizon", "24h"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithClient(badArgs, lookup, noNetwork, &stdout, &stderr); code != 2 {
			t.Fatalf("args %v: exit %d, want 2 (stderr=%q)", badArgs, code, stderr.String())
		}
	}

	var overlapOut, overlapErr bytes.Buffer
	if code := runWithClient([]string{
		"--url", "https://metronome.example.com",
		"--events-cache", filepath.Join(dir, "shared.json"),
		"--outcomes-out", filepath.Join(dir, "SHARED.json"),
		"--outcomes-horizon", "24h",
		"--cases-dir", filepath.Join(dir, "c8"),
		"--decisions-out", filepath.Join(dir, "d8.json"),
	}, lookup, noNetwork, &overlapOut, &overlapErr); code != 1 || !strings.Contains(overlapErr.String(), "outcomes output") {
		t.Fatalf("cache overlap: exit %d, stderr %q", code, overlapErr.String())
	}

	outcomesPath := filepath.Join(dir, "outcomes.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"--events", eventsPath,
		"--cases-dir", filepath.Join(dir, "cases"),
		"--decisions-out", filepath.Join(dir, "decisions.json"),
		"--outcomes-out", outcomesPath,
		"--outcomes-horizon", "168h",
		"--observed-through", "2026-02-25T00:00:00Z",
	}, lookup, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	written, err := os.ReadFile(outcomesPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"observed_through": "2026-02-25T00:00:00Z"`,
		`"horizon": "168h"`,
		`"case_id": "plan-I1"`,
		`"kind": "reverted"`,
		`"observed_at": "2026-02-15T12:00:00Z"`,
	} {
		if !strings.Contains(string(written), want) {
			t.Errorf("outcomes.json lacks %s:\n%s", want, written)
		}
	}
	if !strings.Contains(stdout.String(), `"outcomes":{"observed_through":"2026-02-25T00:00:00Z","horizon":"168h","written":1,"signals":1,"inferred_signals":1}`) {
		t.Errorf("stdout summary lacks outcomes counts: %s", stdout.String())
	}
}
