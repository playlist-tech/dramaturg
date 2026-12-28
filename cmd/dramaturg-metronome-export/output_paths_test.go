package main

import (
	"bytes"
	"os"
	"testing"
)

func TestCLIRejectsAliasedDecisionFilesBeforeWritingAnyOutput(t *testing.T) {
	for _, tc := range []struct {
		flag  string
		extra []string
	}{
		{flag: "--responses-out"},
		{flag: "--reasons-out"},
		{flag: "--outcomes-out", extra: []string{"--outcomes-horizon", "24h"}},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("events.json", []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			args := append([]string{"--events", "events.json", "--cases-dir", "cases", "--decisions-out", " decisions.json", tc.flag, "./ decisions.json"}, tc.extra...)
			rc := run(args, os.LookupEnv, &stdout, &stderr)
			entries, err := os.ReadDir(".")
			if err != nil || rc == 0 || len(entries) != 1 || entries[0].Name() != "events.json" {
				t.Fatalf("expected refusal before writing, got rc=%d, stderr=%s, files=%v, err=%v", rc, stderr.String(), entries, err)
			}
		})
	}
}
