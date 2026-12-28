package main

import (
	"bytes"
	"os"
	"testing"
)

func TestCLIRejectsAliasedDecisionFilesBeforeWritingAnyOutput(t *testing.T) {
	for _, flag := range []string{"--responses-out", "--reasons-out"} {
		t.Run(flag, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("events.json", []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			rc := run([]string{"--events", "events.json", "--cases-dir", "cases", "--decisions-out", " decisions.json", flag, "./ decisions.json"}, os.LookupEnv, &stdout, &stderr)
			entries, err := os.ReadDir(".")
			if err != nil || rc == 0 || len(entries) != 1 || entries[0].Name() != "events.json" {
				t.Fatalf("expected refusal before writing, got rc=%d, stderr=%s, files=%v, err=%v", rc, stderr.String(), entries, err)
			}
		})
	}
}
