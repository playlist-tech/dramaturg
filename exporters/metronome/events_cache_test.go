package metronome_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

type rawEventFixture struct {
	seq int64
	raw string
}

func serveRawEvents(mu *sync.Mutex, fixtures *[]rawEventFixture, seenAfter *[]string) *http.Client {
	return inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/events" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer cache-read-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		afterRaw := r.URL.Query().Get("after")
		var after int64
		if afterRaw != "" {
			parsed, err := strconv.ParseInt(afterRaw, 10, 64)
			if err != nil {
				http.Error(w, "bad after", http.StatusBadRequest)
				return
			}
			after = parsed
		}
		limit := metronome.DefaultPageSize
		if limRaw := r.URL.Query().Get("limit"); limRaw != "" {
			parsed, err := strconv.Atoi(limRaw)
			if err != nil || parsed <= 0 {
				http.Error(w, "bad limit", http.StatusBadRequest)
				return
			}
			limit = parsed
		}

		mu.Lock()
		*seenAfter = append(*seenAfter, afterRaw)
		current := slices.Clone(*fixtures)
		mu.Unlock()

		var selected []string
		for _, item := range current {
			if item.seq > after {
				selected = append(selected, item.raw)
				if len(selected) == limit {
					break
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[" + strings.Join(selected, ",") + "]"))
	})
}

func readDirTreeBytes(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	out := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected subdirectory %s in %s", entry.Name(), dir)
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[entry.Name()] = data
	}
	return out
}

func assertSameDirBytes(t *testing.T, label string, got, want map[string][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s file count = %d, want %d (got=%v want=%v)", label, len(got), len(want), keysOf(got), keysOf(want))
	}
	for name, wantBytes := range want {
		gotBytes, ok := got[name]
		if !ok {
			t.Fatalf("%s missing expected file %s", label, name)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("%s file %s differs:\ngot:\n%s\nwant:\n%s", label, name, gotBytes, wantBytes)
		}
	}
}

func TestEventsCacheColdToWarmIncrementalAndEmptyDeltaByteParity(t *testing.T) {
	var mu sync.Mutex
	var seenAfter []string
	allEvents := []rawEventFixture{
		{seq: 1, raw: `{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","actor":"pat@example.com","auth":{"issuer":"https://auth.example.com","subject":"pat"},"data":{"workstream":"acme"}}`},
		{seq: 2, raw: `{"seq":2,"id":"E2","type":"item_added","at":"2026-02-15T08:01:00Z","actor":"intake","data":{"workstream":"acme","item_id":"I_UP","ref":"acme/api#1","title":"Upstream API","owner":"pat@example.com","predicted_tier":1}}`},
		{seq: 3, raw: `{"seq":3,"id":"E3","type":"item_added","at":"2026-02-15T08:02:00Z","actor":"intake","data":{"workstream":"acme","item_id":"I_WEB","ref":"acme/web#2","title":"Web client","intent":"Adopt API v2.","after":["acme/api#1"],"criteria":["Calls v2"],"owner":"pat@example.com","predicted_tier":2}}`},
		{seq: 4, raw: `{"seq":4,"id":"E4","type":"plan_proposed","at":"2026-02-15T08:05:00Z","actor":"planner","data":{"item_id":"I_WEB","run_id":"R1","source":"run","approver":"pat@example.com","slices":[{"title":"Wire v2 client","repo":"acme/web","criteria":["Client wired"]}]}}`},
		{seq: 5, raw: `{"seq":5,"id":"E5","type":"flag_raised","at":"2026-02-15T08:05:00Z","actor":"planner","data":{"flag_id":"F_PLAN","subject":{"kind":"item","id":"I_WEB"},"ask":"approve","question":"Approve plan for Web client?","owner":"pat@example.com"}}`},
		{seq: 6, raw: `{"seq":6,"id":"E6","type":"flag_raised","at":"2026-02-15T08:06:00Z","actor":"runner","data":{"flag_id":"F_ASK","subject":{"kind":"item","id":"I_UP"},"ask":"answer","question":"Keep v1 fallback route?","owner":"pat@example.com"}}`},
		{seq: 7, raw: `{"seq":7,"id":"E7","type":"flag_resolved","at":"2026-02-15T08:10:00Z","actor":"pat@example.com","data":{"flag_id":"F_PLAN","answer":"plan approved","resolution":"closed_without_answer"}}`},
		{seq: 8, raw: `{"seq":8,"id":"E8","type":"plan_approved","at":"2026-02-15T08:10:00Z","actor":"pat@example.com","data":{"item_id":"I_WEB","revision":4,"confirmed_tier":2,"slice_ids":["I_WEB.1"]}}`},
		{seq: 9, raw: `{"seq":9,"id":"E9","type":"flag_resolved","at":"2026-02-15T08:12:00Z","actor":"pat@example.com","data":{"flag_id":"F_ASK","answer":"Yes, keep v1 for one release.","resolution":"answered"}}`},
	}

	activeFixtures := slices.Clone(allEvents[:1])
	client := serveRawEvents(&mu, &activeFixtures, &seenAfter)

	root := t.TempDir()
	cachePath := filepath.Join(root, "private-cache", "events.json")
	stableKey := []byte("fixed-hmac-key-for-events-cache-parity")

	p1Cases := filepath.Join(root, "p1-cases")
	p1Manifest := filepath.Join(root, "p1-pending.json")
	sum1, err := metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
		BaseURL:         "https://metronome.example.com",
		Token:           "cache-read-token",
		PageSize:        2,
		EventsCachePath: cachePath,
		Client:          client,
		Options: metronome.PendingOptions{
			AsOf: "2026-02-15T08:00:30Z",
			Options: metronome.Options{
				Workstream:   "acme",
				RelatedItems: true,
				Key:          stableKey,
			},
		},
	}, p1Cases, p1Manifest)
	if err != nil {
		t.Fatalf("cold ExportPendingHTTP (seq 1): %v", err)
	}
	if sum1.EventsRead != 1 || sum1.CasesWritten != 0 {
		t.Fatalf("phase 1 summary = %+v, want EventsRead=1 CasesWritten=0", sum1)
	}
	info, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("Stat(%s): %v", cachePath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("cache permissions = %04o, want 0600", perm)
	}
	phase1CacheBytes, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(phase1CacheBytes), `"issuer":"https://auth.example.com"`) {
		t.Fatalf("expected raw event fields to be preserved in cache:\n%s", phase1CacheBytes)
	}

	mu.Lock()
	activeFixtures = slices.Clone(allEvents[:6])
	seenAfter = nil
	mu.Unlock()

	p2CachedCases := filepath.Join(root, "p2-cached-cases")
	p2CachedManifest := filepath.Join(root, "p2-cached-pending.json")
	pendingReq := metronome.PendingHTTPRequest{
		BaseURL:         "https://metronome.example.com",
		Token:           "cache-read-token",
		PageSize:        2,
		EventsCachePath: cachePath,
		Client:          client,
		Options: metronome.PendingOptions{
			AsOf: "2026-02-15T08:07:00Z",
			Options: metronome.Options{
				Workstream:   "acme",
				RelatedItems: true,
				Key:          stableKey,
			},
		},
	}
	sum2, err := metronome.ExportPendingHTTP(context.Background(), pendingReq, p2CachedCases, p2CachedManifest)
	if err != nil {
		t.Fatalf("warm ExportPendingHTTP (seq 1 -> 6): %v", err)
	}
	if sum2.EventsRead != 6 || sum2.CasesWritten != 2 {
		t.Fatalf("phase 2 summary = %+v, want EventsRead=6 CasesWritten=2", sum2)
	}

	p2FreshReq := pendingReq
	p2FreshReq.EventsCachePath = ""
	p2FreshCases := filepath.Join(root, "p2-fresh-cases")
	p2FreshManifest := filepath.Join(root, "p2-fresh-pending.json")
	if _, err := metronome.ExportPendingHTTP(context.Background(), p2FreshReq, p2FreshCases, p2FreshManifest); err != nil {
		t.Fatalf("fresh uncached ExportPendingHTTP: %v", err)
	}
	assertSameDirBytes(t, "pending cases (seq 1..6)", readDirTreeBytes(t, p2CachedCases), readDirTreeBytes(t, p2FreshCases))
	gotManifest, err := os.ReadFile(p2CachedManifest)
	if err != nil {
		t.Fatal(err)
	}
	wantManifest, err := os.ReadFile(p2FreshManifest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotManifest, wantManifest) {
		t.Fatalf("pending manifest mismatch:\ngot:\n%s\nwant:\n%s", gotManifest, wantManifest)
	}

	cacheBeforeEmptyDelta, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	seenAfter = nil
	mu.Unlock()

	p3Cases := filepath.Join(root, "p3-empty-delta-cases")
	p3Manifest := filepath.Join(root, "p3-empty-delta-pending.json")
	if _, err := metronome.ExportPendingHTTP(context.Background(), pendingReq, p3Cases, p3Manifest); err != nil {
		t.Fatalf("empty-delta ExportPendingHTTP: %v", err)
	}
	mu.Lock()
	emptyDeltaQueries := slices.Clone(seenAfter)
	mu.Unlock()
	if !slices.Equal(emptyDeltaQueries, []string{"5", "6"}) {
		t.Fatalf("empty-delta after queries = %v, want [5 6]", emptyDeltaQueries)
	}
	cacheAfterEmptyDelta, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cacheAfterEmptyDelta, cacheBeforeEmptyDelta) {
		t.Fatalf("cache bytes changed on empty delta:\nbefore:\n%s\nafter:\n%s", cacheBeforeEmptyDelta, cacheAfterEmptyDelta)
	}

	prettyCachePath := filepath.Join(root, "private-cache", "pretty-seeded.json")
	var parsedAny []any
	if err := json.Unmarshal(cacheBeforeEmptyDelta, &parsedAny); err != nil {
		t.Fatal(err)
	}
	prettySeeded, err := json.MarshalIndent(parsedAny, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	prettySeeded = append(prettySeeded, '\n', '\n')
	if err := os.WriteFile(prettyCachePath, prettySeeded, 0o600); err != nil {
		t.Fatal(err)
	}
	prettyReq := pendingReq
	prettyReq.EventsCachePath = prettyCachePath
	if _, err := metronome.ExportPendingHTTP(context.Background(), prettyReq, filepath.Join(root, "p3-pretty-cases"), ""); err != nil {
		t.Fatalf("pretty-seeded empty-delta ExportPendingHTTP: %v", err)
	}
	prettyAfter, err := os.ReadFile(prettyCachePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(prettyAfter, prettySeeded) {
		t.Fatalf("expected pre-seeded cache file to remain byte-identical on empty delta")
	}

	mu.Lock()
	activeFixtures = slices.Clone(allEvents)
	seenAfter = nil
	mu.Unlock()

	for _, redact := range []bool{false, true} {
		mode := "plain"
		if redact {
			mode = "redacted"
		}
		modeCache := filepath.Join(root, "private-cache", "resolved-"+mode+".json")
		if err := os.WriteFile(modeCache, cacheBeforeEmptyDelta, 0o600); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		seenAfter = nil
		mu.Unlock()

		cachedCases := filepath.Join(root, "resolved-cached-"+mode)
		cachedDec := filepath.Join(root, "resolved-cached-"+mode+".decisions.json")
		resolvedReq := metronome.HTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			PageSize:        2,
			EventsCachePath: modeCache,
			Client:          client,
			Options: metronome.Options{
				Workstream:   "acme",
				RelatedItems: true,
				Redact:       redact,
				Key:          stableKey,
			},
		}
		sum, err := metronome.ExportHTTP(context.Background(), resolvedReq, cachedCases, cachedDec)
		if err != nil {
			t.Fatalf("%s warm ExportHTTP: %v", mode, err)
		}
		if sum.EventsRead != 9 || sum.CasesWritten != 2 || sum.DecisionsWritten != 2 {
			t.Fatalf("%s summary = %+v, want 9 events / 2 cases / 2 decisions", mode, sum)
		}
		mu.Lock()
		deltaQueries := slices.Clone(seenAfter)
		mu.Unlock()
		if !slices.Equal(deltaQueries, []string{"5", "7", "9"}) {
			t.Fatalf("%s delta after queries = %v, want [5 7 9]", mode, deltaQueries)
		}

		freshReq := resolvedReq
		freshReq.EventsCachePath = ""
		freshCases := filepath.Join(root, "resolved-fresh-"+mode)
		freshDec := filepath.Join(root, "resolved-fresh-"+mode+".decisions.json")
		if _, err := metronome.ExportHTTP(context.Background(), freshReq, freshCases, freshDec); err != nil {
			t.Fatalf("%s uncached ExportHTTP: %v", mode, err)
		}
		assertSameDirBytes(t, mode+" resolved cases", readDirTreeBytes(t, cachedCases), readDirTreeBytes(t, freshCases))
		gotDec, err := os.ReadFile(cachedDec)
		if err != nil {
			t.Fatal(err)
		}
		wantDec, err := os.ReadFile(freshDec)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotDec, wantDec) {
			t.Fatalf("%s decisions.json mismatch:\ngot:\n%s\nwant:\n%s", mode, gotDec, wantDec)
		}

		coldFullCache := filepath.Join(root, "private-cache", "cold-full-"+mode+".json")
		coldReq := resolvedReq
		coldReq.EventsCachePath = coldFullCache
		if _, err := metronome.ExportHTTP(context.Background(), coldReq, filepath.Join(root, "cold-cases-"+mode), filepath.Join(root, "cold-dec-"+mode+".json")); err != nil {
			t.Fatalf("%s cold full ExportHTTP: %v", mode, err)
		}
		incBytes, err := os.ReadFile(modeCache)
		if err != nil {
			t.Fatal(err)
		}
		coldBytes, err := os.ReadFile(coldFullCache)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(incBytes, coldBytes) {
			t.Fatalf("%s incremental cache bytes differ from cold full cache:\ninc:\n%s\ncold:\n%s", mode, incBytes, coldBytes)
		}
		if !strings.Contains(string(incBytes), "pat@example.com") || !strings.Contains(string(incBytes), "Yes, keep v1 for one release.") {
			t.Fatalf("expected raw host log in cache even when Redact=%v", redact)
		}

		offlineEvents, err := metronome.ReadEventsFile(modeCache)
		if err != nil {
			t.Fatalf("%s ReadEventsFile(cache): %v", mode, err)
		}
		offlineCases := filepath.Join(root, "offline-cases-"+mode)
		offlineDec := filepath.Join(root, "offline-dec-"+mode+".json")
		if _, err := metronome.ExportEvents(offlineEvents, resolvedReq.Options, offlineCases, offlineDec); err != nil {
			t.Fatalf("%s ExportEvents from cache file: %v", mode, err)
		}
		assertSameDirBytes(t, mode+" offline-from-cache cases", readDirTreeBytes(t, offlineCases), readDirTreeBytes(t, freshCases))
		offlineDecBytes, err := os.ReadFile(offlineDec)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(offlineDecBytes, wantDec) {
			t.Fatalf("%s offline decisions.json from cache differs from uncached HTTP export", mode)
		}
	}
}

func TestEventsCacheAnchorMismatchFailsClosedWithoutTouchingCacheOrOutputs(t *testing.T) {
	initial := []rawEventFixture{
		{seq: 1, raw: `{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{"workstream":"SECRET_WS"}}`},
		{seq: 2, raw: `{"seq":2,"id":"E2","type":"item_added","at":"2026-02-15T08:01:00Z","data":{"workstream":"SECRET_WS","item_id":"I1","title":"SECRET_TITLE","owner":"secret@example.com"}}`},
		{seq: 3, raw: `{"seq":3,"id":"E3","type":"flag_raised","at":"2026-02-15T08:02:00Z","data":{"flag_id":"F1","subject":{"kind":"item","id":"I1"},"ask":"answer","question":"SECRET_QUESTION","owner":"secret@example.com"}}`},
		{seq: 4, raw: `{"seq":4,"id":"E4_SECRET","type":"flag_resolved","at":"2026-02-15T08:04:00Z","data":{"flag_id":"F1","answer":"SECRET_ANSWER","resolution":"answered"}}`},
	}

	var mu sync.Mutex
	var seenAfter []string
	active := slices.Clone(initial)
	seedClient := serveRawEvents(&mu, &active, &seenAfter)

	seedDir := t.TempDir()
	seedCache := filepath.Join(seedDir, "seed-events.json")
	if _, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
		BaseURL:         "https://metronome.example.com",
		Token:           "cache-read-token",
		EventsCachePath: seedCache,
		Client:          seedClient,
	}, filepath.Join(seedDir, "cases"), filepath.Join(seedDir, "decisions.json")); err != nil {
		t.Fatalf("seed ExportHTTP: %v", err)
	}
	originalCacheBytes, err := os.ReadFile(seedCache)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		client *http.Client
	}{
		{
			name: "server_wiped_empty",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[]`))
			}),
		},
		{
			name: "server_truncated_shorter",
			client: func() *http.Client {
				short := slices.Clone(initial[:2])
				var m sync.Mutex
				var s []string
				return serveRawEvents(&m, &short, &s)
			}(),
		},
		{
			name: "anchor_seq_skipped",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":5,"id":"E5","type":"item_done","at":"2026-02-15T08:05:00Z","data":{"item_id":"I1"}}]`))
			}),
		},
		{
			name: "anchor_id_changed",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":4,"id":"OTHER_E4_SECRET","type":"flag_resolved","at":"2026-02-15T08:04:00Z","data":{"flag_id":"F1","answer":"OTHER","resolution":"answered"}}]`))
			}),
		},
		{
			name: "anchor_type_changed",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":4,"id":"E4_SECRET","type":"item_done","at":"2026-02-15T08:04:00Z","data":{"item_id":"I1"}}]`))
			}),
		},
		{
			name: "anchor_timestamp_changed",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":4,"id":"E4_SECRET","type":"flag_resolved","at":"2026-02-15T08:04:01Z","data":{"flag_id":"F1","answer":"SECRET_ANSWER","resolution":"answered"}}]`))
			}),
		},
		{
			name: "anchor_actor_changed",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":4,"id":"E4_SECRET","type":"flag_resolved","at":"2026-02-15T08:04:00Z","actor":"different-actor@example.com","data":{"flag_id":"F1","answer":"SECRET_ANSWER","resolution":"answered"}}]`))
			}),
		},
		{
			name: "anchor_data_visibility_changed",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[{"seq":4,"id":"E4_SECRET","type":"flag_resolved","at":"2026-02-15T08:04:00Z","data":{"flag_id":"F1","resolution":"answered"}}]`))
			}),
		},
		{
			name: "server_rewound_to_seq_1",
			client: inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`[` + initial[0].raw + `]`))
			}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cacheDir := filepath.Join(dir, "cache")
			if err := os.MkdirAll(cacheDir, 0o700); err != nil {
				t.Fatal(err)
			}
			cachePath := filepath.Join(cacheDir, "events.json")
			if err := os.WriteFile(cachePath, originalCacheBytes, 0o600); err != nil {
				t.Fatal(err)
			}

			resolvedCases := filepath.Join(dir, "resolved-cases")
			resolvedDec := filepath.Join(dir, "decisions.json")
			_, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
				BaseURL:         "https://metronome.example.com",
				Token:           "cache-read-token",
				EventsCachePath: cachePath,
				Client:          tc.client,
				Options:         metronome.Options{Redact: true},
			}, resolvedCases, resolvedDec)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "anchor") {
				t.Fatalf("expected anchor mismatch error from ExportHTTP, got %v", err)
			}
			for _, secret := range []string{"SECRET_WS", "SECRET_TITLE", "SECRET_QUESTION", "SECRET_ANSWER", "E4_SECRET", "OTHER_E4_SECRET", "cache-read-token"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("anchor error leaked %q: %v", secret, err)
				}
			}

			pendingCases := filepath.Join(dir, "pending-cases")
			pendingManifest := filepath.Join(dir, "pending.json")
			_, err = metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
				BaseURL:         "https://metronome.example.com",
				Token:           "cache-read-token",
				EventsCachePath: cachePath,
				Client:          tc.client,
				Options:         metronome.PendingOptions{Options: metronome.Options{Redact: true}},
			}, pendingCases, pendingManifest)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "anchor") {
				t.Fatalf("expected anchor mismatch error from ExportPendingHTTP, got %v", err)
			}

			afterBytes, err := os.ReadFile(cachePath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterBytes, originalCacheBytes) {
				t.Fatalf("cache was modified after anchor failure:\ngot:\n%s\nwant:\n%s", afterBytes, originalCacheBytes)
			}
			cacheEntries, err := os.ReadDir(cacheDir)
			if err != nil || len(cacheEntries) != 1 {
				t.Fatalf("expected only events.json in cacheDir, got %v (err=%v)", cacheEntries, err)
			}
			for _, target := range []string{resolvedCases, resolvedDec, pendingCases, pendingManifest} {
				if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
					t.Fatalf("expected %s not to be written on anchor failure (stat err=%v)", target, statErr)
				}
			}
		})
	}
}

func TestEventsCacheRejectsUnsafePathsAndCorruptCachesBeforeNetwork(t *testing.T) {
	noNetworkClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected HTTP request %s %s", r.Method, r.URL.String())
	})

	t.Run("unsafe_paths", func(t *testing.T) {
		root := t.TempDir()
		realCasesDir := filepath.Join(root, "real-cases")
		if err := os.MkdirAll(realCasesDir, 0o700); err != nil {
			t.Fatal(err)
		}
		symlinkCasesDir := filepath.Join(root, "linked-cases")
		if err := os.Symlink(realCasesDir, symlinkCasesDir); err != nil {
			t.Fatal(err)
		}
		existingDir := filepath.Join(root, "existing-dir")
		if err := os.MkdirAll(existingDir, 0o700); err != nil {
			t.Fatal(err)
		}
		targetFile := filepath.Join(root, "target.json")
		if err := os.WriteFile(targetFile, []byte("[]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		symlinkCache := filepath.Join(root, "symlink-cache.json")
		if err := os.Symlink(targetFile, symlinkCache); err != nil {
			t.Fatal(err)
		}
		uncreatedCasesDir := filepath.Join(root, "uncreated-cases")
		danglingDirIntoCases := filepath.Join(root, "dangling-cache-dir")
		if err := os.Symlink(filepath.Join(uncreatedCasesDir, "nested"), danglingDirIntoCases); err != nil {
			t.Fatal(err)
		}

		decPath := filepath.Join(root, "decisions.json")
		manifestPath := filepath.Join(root, "pending.json")

		badResolved := []struct {
			name      string
			casesDir  string
			decPath   string
			cachePath string
		}{
			{name: "blank_whitespace", casesDir: filepath.Join(root, "c1"), decPath: decPath, cachePath: "   "},
			{name: "equals_cases_dir", casesDir: filepath.Join(root, "c2"), decPath: decPath, cachePath: filepath.Join(root, "c2")},
			{name: "inside_cases_dir", casesDir: filepath.Join(root, "c3"), decPath: decPath, cachePath: filepath.Join(root, "c3", "events.json")},
			{name: "nested_inside_cases_dir", casesDir: filepath.Join(root, "c4"), decPath: decPath, cachePath: filepath.Join(root, "c4", "sub", "events.json")},
			{name: "inside_cases_dir_via_symlink", casesDir: symlinkCasesDir, decPath: decPath, cachePath: filepath.Join(realCasesDir, "events.json")},
			{name: "inside_uncreated_cases_dir_via_dangling_symlink", casesDir: uncreatedCasesDir, decPath: decPath, cachePath: filepath.Join(danglingDirIntoCases, "events.json")},
			{name: "equals_decisions_out", casesDir: filepath.Join(root, "c5"), decPath: decPath, cachePath: decPath},
			{name: "existing_directory", casesDir: filepath.Join(root, "c6"), decPath: decPath, cachePath: existingDir},
			{name: "symlink_cache_file", casesDir: filepath.Join(root, "c7"), decPath: decPath, cachePath: symlinkCache},
		}

		for _, tc := range badResolved {
			_, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
				BaseURL:         "https://metronome.example.com",
				Token:           "cache-read-token",
				EventsCachePath: tc.cachePath,
				Client:          noNetworkClient,
			}, tc.casesDir, tc.decPath)
			if err == nil {
				t.Fatalf("%s: expected ExportHTTP error for cachePath=%q", tc.name, tc.cachePath)
			}
		}

		_, err := metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			EventsCachePath: manifestPath,
			Client:          noNetworkClient,
		}, filepath.Join(root, "cp1"), manifestPath)
		if err == nil {
			t.Fatal("expected ExportPendingHTTP error when cachePath equals manifestPath")
		}

		_, err = metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			EventsCachePath: filepath.Join(realCasesDir, "events.json"),
			Client:          noNetworkClient,
		}, symlinkCasesDir, manifestPath)
		if err == nil {
			t.Fatal("expected ExportPendingHTTP error when cachePath is inside symlinked casesDir")
		}
	})

	t.Run("corrupt_existing_cache", func(t *testing.T) {
		badPayloads := []struct {
			name string
			body string
		}{
			{name: "empty_file", body: ""},
			{name: "whitespace_only", body: "   \n\t "},
			{name: "tail_envelope_truncated", body: `{"events":[],"truncated":true}`},
			{name: "tail_envelope_object", body: `{"events":[{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{"workstream":"acme"}}]}`},
			{name: "malformed_json", body: `[{"seq":1`},
			{name: "trailing_tokens", body: `[] {"extra":true}`},
			{name: "null_element", body: `[null]`},
			{name: "non_positive_seq", body: `[{"seq":0,"id":"SECRET_ID","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{}}]`},
			{name: "missing_timestamp", body: `[{"seq":1,"id":"SECRET_ID","type":"workstream_created","data":{}}]`},
			{name: "duplicate_seq", body: `[{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{}},{"seq":1,"id":"E2","type":"workstream_created","at":"2026-02-15T08:01:00Z","data":{}}]`},
			{name: "out_of_order_seq", body: `[{"seq":2,"id":"E2","type":"workstream_created","at":"2026-02-15T08:01:00Z","data":{}},{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{}}]`},
			{name: "truncated_start_seq_gt_1", body: `[{"seq":2,"id":"E2","type":"workstream_created","at":"2026-02-15T08:01:00Z","data":{"workstream":"acme"}}]`},
			{name: "holed_cache_missing_middle_seq", body: `[{"seq":1,"id":"E1","type":"item_added","at":"2026-02-15T08:00:00Z","data":{"workstream":"acme","item_id":"I1","title":"Item"}},{"seq":3,"id":"E3","type":"workstream_created","at":"2026-02-15T08:02:00Z","data":{"workstream":"other"}}]`},
		}

		for _, tc := range badPayloads {
			dir := t.TempDir()
			cachePath := filepath.Join(dir, "corrupt-cache.json")
			if err := os.WriteFile(cachePath, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
				BaseURL:         "https://metronome.example.com",
				Token:           "cache-read-token",
				EventsCachePath: cachePath,
				Client:          noNetworkClient,
				Options:         metronome.Options{Redact: true},
			}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
			if err == nil {
				t.Fatalf("%s: expected error for corrupt cache", tc.name)
			}
			if strings.Contains(err.Error(), "SECRET_ID") {
				t.Fatalf("%s: error leaked raw event ID: %v", tc.name, err)
			}
			got, readErr := os.ReadFile(cachePath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != tc.body {
				t.Fatalf("%s: corrupt cache was overwritten: got %q, want %q", tc.name, got, tc.body)
			}
		}

		oversizedDir := t.TempDir()
		oversizedCache := filepath.Join(oversizedDir, "oversized.json")
		f, err := os.OpenFile(oversizedCache, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(metronome.MaxEventsFileBytes + 1); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		_, err = metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			EventsCachePath: oversizedCache,
			Client:          noNetworkClient,
		}, filepath.Join(oversizedDir, "cases"), filepath.Join(oversizedDir, "decisions.json"))
		if err == nil || !strings.Contains(err.Error(), "byte limit") {
			t.Fatalf("expected byte limit error for oversized cache, got %v", err)
		}
	})
}

func TestEventsCacheRejectsRemoteSequenceGapsAndMissingTimestampsWithoutRewritingCache(t *testing.T) {
	seedFixtures := []rawEventFixture{
		{seq: 1, raw: `{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{"workstream":"acme"}}`},
		{seq: 2, raw: `{"seq":2,"id":"E2","type":"item_added","at":"2026-02-15T08:01:00Z","data":{"workstream":"acme","item_id":"I1","title":"Item","owner":"pat@example.com"}}`},
	}

	t.Run("cold_cache_remote_gap_writes_no_cache", func(t *testing.T) {
		gapped := []rawEventFixture{
			seedFixtures[0],
			seedFixtures[1],
			{seq: 4, raw: `{"seq":4,"id":"E4","type":"item_done","at":"2026-02-15T08:05:00Z","data":{"item_id":"I1"}}`},
		}
		var mu sync.Mutex
		var seen []string
		client := serveRawEvents(&mu, &gapped, &seen)

		dir := t.TempDir()
		cachePath := filepath.Join(dir, "cache.json")
		_, err := metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			PageSize:        2,
			EventsCachePath: cachePath,
			Client:          client,
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "pending.json"))
		if err == nil || !strings.Contains(err.Error(), "contiguous") {
			t.Fatalf("expected contiguous sequence error on cold gapped stream, got %v", err)
		}
		if _, statErr := os.Stat(cachePath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no cache file written on gapped stream (stat err=%v)", statErr)
		}
	})

	t.Run("warm_cache_remote_gap_across_pages_preserves_prior_cache", func(t *testing.T) {
		var seedMu sync.Mutex
		var seedSeen []string
		activeSeed := slices.Clone(seedFixtures)
		seedClient := serveRawEvents(&seedMu, &activeSeed, &seedSeen)

		dir := t.TempDir()
		cachePath := filepath.Join(dir, "cache.json")
		if _, err := metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			PageSize:        2,
			EventsCachePath: cachePath,
			Client:          seedClient,
		}, filepath.Join(dir, "seed-cases"), ""); err != nil {
			t.Fatalf("seed warm cache: %v", err)
		}
		priorBytes, err := os.ReadFile(cachePath)
		if err != nil {
			t.Fatal(err)
		}

		gappedLaterPage := []rawEventFixture{
			seedFixtures[0],
			seedFixtures[1],
			{seq: 3, raw: `{"seq":3,"id":"E3","type":"flag_raised","at":"2026-02-15T08:02:00Z","data":{"flag_id":"F1","subject":{"kind":"item","id":"I1"},"ask":"answer","question":"Q?","owner":"pat@example.com"}}`},
			{seq: 5, raw: `{"seq":5,"id":"E5","type":"item_done","at":"2026-02-15T08:05:00Z","data":{"item_id":"I1"}}`},
		}
		var mu sync.Mutex
		var seen []string
		gappedClient := serveRawEvents(&mu, &gappedLaterPage, &seen)

		_, err = metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			PageSize:        2,
			EventsCachePath: cachePath,
			Client:          gappedClient,
		}, filepath.Join(dir, "gapped-cases"), filepath.Join(dir, "gapped-pending.json"))
		if err == nil || !strings.Contains(err.Error(), "contiguous") {
			t.Fatalf("expected contiguous sequence error on warm gapped delta, got %v", err)
		}
		afterBytes, err := os.ReadFile(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(afterBytes, priorBytes) {
			t.Fatalf("expected warm cache untouched when later delta page has a sequence gap:\ngot:\n%s\nwant:\n%s", afterBytes, priorBytes)
		}
	})

	t.Run("remote_missing_timestamp_writes_no_cache", func(t *testing.T) {
		badRemote := []rawEventFixture{
			seedFixtures[0],
			{seq: 2, raw: `{"seq":2,"id":"E2","type":"workstream_created","data":{"workstream":"other"}}`},
		}
		var mu sync.Mutex
		var seen []string
		client := serveRawEvents(&mu, &badRemote, &seen)

		dir := t.TempDir()
		cachePath := filepath.Join(dir, "cache.json")
		_, err := metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
			BaseURL:         "https://metronome.example.com",
			Token:           "cache-read-token",
			PageSize:        1,
			EventsCachePath: cachePath,
			Client:          client,
		}, filepath.Join(dir, "cases"), filepath.Join(dir, "decisions.json"))
		if err == nil || !strings.Contains(err.Error(), "missing timestamp") {
			t.Fatalf("expected missing timestamp error, got %v", err)
		}
		if _, statErr := os.Stat(cachePath); !os.IsNotExist(statErr) {
			t.Fatalf("expected no cache written on missing timestamp (stat err=%v)", statErr)
		}
	})
}

func TestEventsCacheCheckpointsVerifiedPagesOnMidStreamFailureAndResumesOnRetry(t *testing.T) {
	fixtures := []rawEventFixture{
		{seq: 1, raw: `{"seq":1,"id":"E1","type":"workstream_created","at":"2026-02-15T08:00:00Z","data":{"workstream":"acme"}}`},
		{seq: 2, raw: `{"seq":2,"id":"E2","type":"item_added","at":"2026-02-15T08:01:00Z","data":{"workstream":"acme","item_id":"I1","title":"Resumable cache fill","owner":"pat@example.com"}}`},
		{seq: 3, raw: `{"seq":3,"id":"E3","type":"flag_raised","at":"2026-02-15T08:02:00Z","data":{"flag_id":"F1","subject":{"kind":"item","id":"I1"},"ask":"answer","question":"Use 5m timeout?","owner":"pat@example.com"}}`},
		{seq: 4, raw: `{"seq":4,"id":"E4","type":"flag_resolved","at":"2026-02-15T08:04:00Z","data":{"flag_id":"F1","answer":"Yes.","resolution":"answered"}}`},
		{seq: 5, raw: `{"seq":5,"id":"E5","type":"flag_raised","at":"2026-02-15T08:06:00Z","data":{"flag_id":"F2","subject":{"kind":"item","id":"I1"},"ask":"verify","question":"Sign off release?","owner":"pat@example.com"}}`},
		{seq: 6, raw: `{"seq":6,"id":"E6","type":"item_owner_changed","at":"2026-02-15T08:07:00Z","data":{"item_id":"I1","owner":"sam@example.com","flags":["F2"]}}`},
	}

	var mu sync.Mutex
	var seenAfter []string
	failThirdPage := true
	baseClient := serveRawEvents(&mu, &fixtures, &seenAfter)
	flakyClient := inMemoryClient(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		shouldFail := failThirdPage && r.URL.Query().Get("after") == "4"
		if shouldFail {
			seenAfter = append(seenAfter, r.URL.Query().Get("after"))
		}
		mu.Unlock()
		if shouldFail {
			http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
			return
		}
		resp, err := baseClient.Transport.RoundTrip(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		_, _ = w.Write(buf.Bytes())
	})

	root := t.TempDir()
	cachePath := filepath.Join(root, "cache", "events.json")
	stableKey := []byte("resumable-events-cache-test-key")
	req := metronome.PendingHTTPRequest{
		BaseURL:         "https://metronome.example.com",
		Token:           "cache-read-token",
		PageSize:        2,
		EventsCachePath: cachePath,
		Client:          flakyClient,
		Options: metronome.PendingOptions{
			AsOf: "2026-02-15T08:10:00Z",
			Options: metronome.Options{
				Workstream: "acme",
				Key:        stableKey,
			},
		},
	}

	attempt1Cases := filepath.Join(root, "attempt1-cases")
	attempt1Manifest := filepath.Join(root, "attempt1-pending.json")
	_, err := metronome.ExportPendingHTTP(context.Background(), req, attempt1Cases, attempt1Manifest)
	if err == nil {
		t.Fatal("expected attempt 1 to fail on page 3 of 4")
	}
	for _, target := range []string{attempt1Cases, attempt1Manifest} {
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s not to exist after failed attempt 1 (stat err=%v)", target, statErr)
		}
	}
	mu.Lock()
	attempt1Queries := slices.Clone(seenAfter)
	seenAfter = nil
	failThirdPage = false
	mu.Unlock()
	if !slices.Equal(attempt1Queries, []string{"", "2", "4"}) {
		t.Fatalf("attempt 1 queries = %v, want [\"\" 2 4]", attempt1Queries)
	}

	checkpointedEvents, err := metronome.ReadEventsFile(cachePath)
	if err != nil {
		t.Fatalf("expected verified pages 1..2 to be checkpointed in %s: %v", cachePath, err)
	}
	if len(checkpointedEvents) != 4 || checkpointedEvents[3].Seq != 4 {
		t.Fatalf("checkpointed events len=%d last=%+v, want seq 1..4", len(checkpointedEvents), checkpointedEvents)
	}
	info, err := os.Stat(cachePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("checkpointed cache stat err=%v mode=%v, want 0600", err, info)
	}

	attempt2Cases := filepath.Join(root, "attempt2-cases")
	attempt2Manifest := filepath.Join(root, "attempt2-pending.json")
	sum2, err := metronome.ExportPendingHTTP(context.Background(), req, attempt2Cases, attempt2Manifest)
	if err != nil {
		t.Fatalf("attempt 2 resume failed: %v", err)
	}
	if sum2.EventsRead != 6 || sum2.CasesWritten != 1 {
		t.Fatalf("attempt 2 summary = %+v, want EventsRead=6 CasesWritten=1", sum2)
	}
	mu.Lock()
	attempt2Queries := slices.Clone(seenAfter)
	mu.Unlock()
	if !slices.Equal(attempt2Queries, []string{"3", "5", "6"}) {
		t.Fatalf("attempt 2 queries = %v, want [3 5 6] (one extra anchor request plus remaining tail)", attempt2Queries)
	}

	cleanColdCache := filepath.Join(root, "cache", "clean-cold.json")
	cleanReq := req
	cleanReq.EventsCachePath = cleanColdCache
	cleanCases := filepath.Join(root, "clean-cases")
	cleanManifest := filepath.Join(root, "clean-pending.json")
	if _, err := metronome.ExportPendingHTTP(context.Background(), cleanReq, cleanCases, cleanManifest); err != nil {
		t.Fatalf("clean cold ExportPendingHTTP: %v", err)
	}

	resumedCacheBytes, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	cleanCacheBytes, err := os.ReadFile(cleanColdCache)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(resumedCacheBytes, cleanCacheBytes) {
		t.Fatalf("resumed cache bytes differ from clean cold cache:\nresumed:\n%s\nclean:\n%s", resumedCacheBytes, cleanCacheBytes)
	}
	assertSameDirBytes(t, "resumed pending cases", readDirTreeBytes(t, attempt2Cases), readDirTreeBytes(t, cleanCases))
	gotManifest, err := os.ReadFile(attempt2Manifest)
	if err != nil {
		t.Fatal(err)
	}
	wantManifest, err := os.ReadFile(cleanManifest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotManifest, wantManifest) {
		t.Fatalf("resumed manifest differs from clean cold manifest")
	}
}
