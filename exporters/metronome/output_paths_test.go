package metronome_test

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

func TestExportRefusesOverlappingPathsBeforeFetchingEvents(t *testing.T) {
	for _, tc := range []struct {
		name, primary, cache, responses, reasons, outcomes string
		pending                                            bool
	}{
		{"cache alias", " decisions", "./ decisions", "", "", "", false},
		{"nested cache", "decisions", "decisions/cache", "", "", "", false},
		{"cache above manifest", "cache/manifest", "cache", "", "", "", true},
		{"case alias", "manifest", "MANIFEST", "", "", "", true},
		{"cache in cases", "manifest", "CASES/cache", "", "", "", true},
		{"responses alias", " manifest", "", "./ manifest", "", "", true},
		{"reasons under decisions", "decisions ", "", "", "decisions /reasons", "", false},
		{"trimmed cache", "decisions", " cache ", "cache", "", "", false},
		{"trimmed responses", "decisions", "", " responses ", "responses", "", false},
		{"reasons alias cache", "decisions", "cache", "", "CACHE", "", false},
		{"outcomes alias decisions", " decisions", "", "", "", "./ decisions", false},
		{"outcomes alias reasons", "decisions", "", "", "reasons", "REASONS", false},
		{"outcomes alias responses", "decisions", "", "responses", "", "RESPONSES", false},
		{"outcomes alias cache", "decisions", "cache", "", "", "CACHE", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			client := inMemoryClient(func(http.ResponseWriter, *http.Request) {
				t.Fatal("unexpected HTTP request")
			})
			opts := metronome.Options{
				ResponsesPath: tc.responses,
				ReasonsPath:   tc.reasons,
				OutcomesPath:  tc.outcomes,
			}
			if tc.outcomes != "" {
				opts.OutcomesHorizon = "24h"
			}
			const base = "https://example.com"
			var err error
			if tc.pending {
				_, err = metronome.ExportPendingHTTP(context.Background(), metronome.PendingHTTPRequest{
					BaseURL: base, Token: "test", Client: client, EventsCachePath: tc.cache,
					Options: metronome.PendingOptions{Options: opts},
				}, "cases", tc.primary)
			} else {
				_, err = metronome.ExportHTTP(context.Background(), metronome.HTTPRequest{
					BaseURL: base, Token: "test", Client: client, EventsCachePath: tc.cache, Options: opts,
				}, "cases", tc.primary)
			}
			if err == nil {
				t.Fatal("expected path conflict")
			}
			if files, err := os.ReadDir("."); err != nil || len(files) > 0 {
				t.Fatalf("unexpected files %v, err %v", files, err)
			}
		})
	}
}

func TestExportPreservesDistinctDecisionFilenameWithLeadingSpace(t *testing.T) {
	t.Chdir(t.TempDir())
	opts := metronome.Options{ResponsesPath: "result"}
	if _, err := metronome.ExportEvents(nil, opts, "cases", " result"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{" result", "result"} {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
	}
}
