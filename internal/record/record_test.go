package record

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []map[string]any
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var line map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("line %q is not a JSON object: %v", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

func env(values map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	}
}

func TestAppendWritesOneVersionedJSONLinePerRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "runs.jsonl")
	status := 0
	for range 2 {
		run := Run{RunID: NewRunID(), Command: "assess", Outcome: OutcomeAdvice, CaseID: "case-acme-export-101", RunnerExitStatus: &status}
		if err := Append(path, run); err != nil {
			t.Fatal(err)
		}
	}

	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("%d lines, want 2", len(lines))
	}
	if lines[0]["schema_version"] != SchemaVersion || lines[0]["case_id"] != "case-acme-export-101" {
		t.Errorf("first record %v", lines[0])
	}
	if lines[0]["run_id"] == lines[1]["run_id"] {
		t.Error("two runs share a run id")
	}
}

func TestRecordFileIsPrivateToItsOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := Append(path, Run{RunID: NewRunID(), Command: "assess", Outcome: OutcomeAdvice}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
}

func TestNoStringFieldCanCarryFreeText(t *testing.T) {
	text := "Approve the export; ask Pat about the sandbox.\nSecond line."
	var run Run
	value := reflect.ValueOf(&run).Elem()
	for i := range value.NumField() {
		if value.Field(i).Kind() == reflect.String {
			value.Field(i).SetString(text)
		}
	}
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	if err := Append(path, run); err != nil {
		t.Fatal(err)
	}

	for name, field := range readLines(t, path)[0] {
		written, ok := field.(string)
		if !ok {
			continue
		}
		if strings.ContainsFunc(written, unicode.IsSpace) || strings.Contains(written, "Approve") {
			t.Errorf("field %s carried free text: %q", name, written)
		}
	}
}

func TestRecordHoldsOnlyTheDocumentedFields(t *testing.T) {
	documented, err := os.ReadFile(filepath.Join("..", "..", "docs", "run-records.md"))
	if err != nil {
		t.Fatal(err)
	}
	kinds := []reflect.Kind{reflect.String, reflect.Bool, reflect.Int64, reflect.Pointer}
	fields := reflect.TypeOf(Run{})
	for i := range fields.NumField() {
		field := fields.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if !strings.Contains(string(documented), "`"+name+"`") {
			t.Errorf("field %s is not described in docs/run-records.md", name)
		}
		if name == "playbook_ids" && field.Type == reflect.TypeOf([]string{}) {
			continue
		}
		if !slices.Contains(kinds, field.Type.Kind()) {
			t.Errorf("field %s has kind %s; a record holds only identifiers, categories, flags and numbers", name, field.Type.Kind())
		}
		if field.Type.Kind() == reflect.Pointer && !slices.Contains([]reflect.Kind{reflect.Int, reflect.Int64, reflect.Float64}, field.Type.Elem().Kind()) {
			t.Errorf("field %s points to %s, want a number", name, field.Type.Elem().Kind())
		}
	}
}

func TestIdentifiersThatAreNotPlainTokensAreReplacedByADigest(t *testing.T) {
	plain := "case-acme-export-101"
	if got := Token(plain); got != plain {
		t.Errorf("plain identifier became %q", got)
	}
	for _, value := range []string{"two words", "line\nbreak", strings.Repeat("a", 200), "owner@example.com", "team/owner@example.com"} {
		got := Token(value)
		if !strings.HasPrefix(got, "sha256:") || got != Token(value) {
			t.Errorf("Token(%q) = %q, want a stable digest", value, got)
		}
	}
	if Token("") != "" {
		t.Error("an empty identifier did not stay empty")
	}
}

func TestUnknownCategoriesAreNotWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	run := Run{RunID: NewRunID(), Command: "assess", Outcome: "it went fine", Verdict: "probably", Confidence: "very"}
	if err := Append(path, run); err != nil {
		t.Fatal(err)
	}
	line := readLines(t, path)[0]
	if line["outcome"] != OutcomeError {
		t.Errorf("outcome %v, want %q for an unknown value", line["outcome"], OutcomeError)
	}
	for _, name := range []string{"verdict", "confidence"} {
		if _, present := line[name]; present {
			t.Errorf("unknown %s was written: %v", name, line[name])
		}
	}
}

func TestLocationFollowsFlagThenVariableThenHome(t *testing.T) {
	home := map[string]string{"HOME": "/home/acme"}
	cases := []struct {
		name string
		flag string
		env  map[string]string
		want string
	}{
		{"default under home", "", home, "/home/acme/.dramaturg/runs.jsonl"},
		{"home from the profile variable", "", map[string]string{"USERPROFILE": "/users/acme"}, "/users/acme/.dramaturg/runs.jsonl"},
		{"variable", "", map[string]string{"HOME": "/home/acme", FileVariable: "/var/acme/runs.jsonl"}, "/var/acme/runs.jsonl"},
		{"flag wins", "/tmp/acme.jsonl", map[string]string{"HOME": "/home/acme", FileVariable: "/var/acme/runs.jsonl"}, "/tmp/acme.jsonl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, enabled, err := Location(tc.flag, env(tc.env))
			if err != nil || !enabled || path != tc.want {
				t.Errorf("Location = %q, %v, %v; want %q enabled", path, enabled, err, tc.want)
			}
		})
	}
}

func TestRecordingIsOffWhenAskedNotToTrack(t *testing.T) {
	for _, values := range []map[string]string{
		{"HOME": "/home/acme", "DO_NOT_TRACK": "1"},
		{"HOME": "/home/acme", TelemetryVariable: "off"},
		{"HOME": "/home/acme", TelemetryVariable: "OFF", FileVariable: "/var/acme/runs.jsonl"},
	} {
		path, enabled, err := Location("/tmp/acme.jsonl", env(values))
		if err != nil || enabled || path != "" {
			t.Errorf("%v: Location = %q, %v, %v; want recording off", values, path, enabled, err)
		}
	}
}

func TestLocationWithoutAHomeOrAPathIsAnError(t *testing.T) {
	if _, enabled, err := Location("", env(nil)); err == nil || enabled {
		t.Errorf("enabled %v, error %v; want an error and no recording", enabled, err)
	}
}

func TestAppendReportsAFileItCannotWrite(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Append(filepath.Join(blocker, "runs.jsonl"), Run{RunID: NewRunID()}); err == nil {
		t.Error("writing under a regular file succeeded")
	}
}

func TestAdviceIDIsNeverStoredAsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	for _, id := range []string{"approve-the-export-and-ask-pat", "sha256:approve-the-export", "QXBwcm92ZSB0aGUgZXhwb3J0"} {
		if err := Append(path, Run{RunID: NewRunID(), Command: "assess", Outcome: OutcomeAdvice, AdviceID: id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, line := range readLines(t, path) {
		written := line["advice_id"].(string)
		if !strings.HasPrefix(written, "sha256:") || len(written) != len("sha256:")+32 || strings.Contains(written, "approve") {
			t.Errorf("advice_id stored as %q", written)
		}
	}
}

func TestPlaybookIDsAreSanitizedAndKeepRunLinesReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.jsonl")
	ids := []string{"team-rule", "owner@example.com"}
	if err := Append(path, Run{PlaybookIDs: ids}); err != nil {
		t.Fatal(err)
	}
	if ids[1] != "owner@example.com" {
		t.Fatal("modified caller's ids")
	}
	many := make([]string, 10000)
	for i := range many {
		many[i] = strings.Repeat("x", 120)
	}
	if err := Append(path, Run{PlaybookIDs: many, PlaybookDigest: "digest"}); err != nil {
		t.Fatal(err)
	}
	runs, err := Read(path)
	if err != nil || len(runs) != 2 {
		t.Fatalf("read: %v", err)
	}
	if !slices.Equal(runs[0].PlaybookIDs, []string{"team-rule", Opaque(ids[1])}) || runs[1].PlaybookDigest != "digest" || len(runs[1].PlaybookIDs) > 0 {
		t.Fatal("incorrect playbook identity")
	}
}
