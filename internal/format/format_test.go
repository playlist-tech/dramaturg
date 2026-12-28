package format_test

import (
	"bytes"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

func TestCaseValidationAcceptsFixedOptionAndFreeTextCases(t *testing.T) {
	fixedJSON := []byte(`{
		"schema_version": "v1",
		"id": "case-acme-101",
		"revision": "rev-4",
		"decision_kind": "plan_approval",
		"question": "Approve the billing export slice using offline fixtures while sandbox access is pending?",
		"scope": "acme-billing",
		"asked_at": "2026-04-12T09:30:00Z",
		"blocker_key": "billing-sandbox-access",
		"options": [
			{"id": "approve_offline", "label": "Approve with offline fixtures"},
			{"id": "hold_for_sandbox", "label": "Hold until live sandbox is ready"},
			{"id": "send_back", "label": "Send back for revision"}
		],
		"evidence": [
			{"id": "ev-criteria", "label": "acceptance-criteria", "ref": "https://example.com/items/101#criteria", "summary": "Offline contract replay is accepted below tier 2."},
			{"id": "ev-plan", "label": "proposed-plan", "ref": "https://example.com/items/101/plan/4"}
		],
		"context": "No production schema or public endpoint changes in this slice.",
		"playbook": [
			{"id": "pb-offline-tier1", "rule": "Prefer offline fixtures for tier-1 slices when live dependencies are external.", "scope": "acme-billing"}
		]
	}`)

	parsedFixed, err := format.ParseCase(fixedJSON)
	if err != nil {
		t.Fatalf("expected fixed-option case to validate, got %v", err)
	}
	if parsedFixed.ID != "case-acme-101" || parsedFixed.BlockerKey != "billing-sandbox-access" || len(parsedFixed.Options) != 3 {
		t.Fatalf("unexpected parsed fixed case: %+v", parsedFixed)
	}

	freeTextJSON := []byte(`{
		"schema_version": "v1",
		"id": "case-acme-102",
		"revision": "rev-1",
		"decision_kind": "owner_question",
		"question": "What retention window should failed webhook deliveries use in the staging replay queue?",
		"evidence": []
	}`)

	parsedFree, err := format.ParseCase(freeTextJSON)
	if err != nil {
		t.Fatalf("expected free-text case to validate, got %v", err)
	}
	if len(parsedFree.Options) != 0 || parsedFree.Question == "" {
		t.Fatalf("unexpected parsed free-text case: %+v", parsedFree)
	}
}

func TestCaseValidationRejectsInvalidFieldsAndNamesEachField(t *testing.T) {
	cases := []struct {
		name      string
		payload   string
		wantField string
	}{
		{
			name:      "missing question",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","evidence":[]}`,
			wantField: "question",
		},
		{
			name:      "wrong schema version",
			payload:   `{"schema_version":"v9","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","evidence":[]}`,
			wantField: "schema_version",
		},
		{
			name:      "whitespace only id",
			payload:   `{"schema_version":"v1","id":"   ","revision":"r1","decision_kind":"plan_approval","question":"Approve?","evidence":[]}`,
			wantField: "id",
		},
		{
			name:      "empty options array",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","options":[],"evidence":[]}`,
			wantField: "options",
		},
		{
			name:      "duplicate option ids",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","options":[{"id":"yes","label":"Yes"},{"id":"yes","label":"Approve"}],"evidence":[]}`,
			wantField: "options[1].id",
		},
		{
			name:      "duplicate evidence ids",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","evidence":[{"id":"e1","label":"plan","ref":"acme#1"},{"id":"e1","label":"diff","ref":"acme#2"}]}`,
			wantField: "evidence[1].id",
		},
		{
			name:      "duplicate playbook ids",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","scope":"acme","decision_kind":"plan_approval","question":"Approve?","evidence":[],"playbook":[{"id":"p1","rule":"One","scope":"acme"},{"id":"p1","rule":"Two","scope":"acme"}]}`,
			wantField: "playbook[1].id",
		},
		{
			name:      "invalid asked_at timestamp",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","asked_at":"not-a-date","evidence":[]}`,
			wantField: "asked_at",
		},
		{
			name:      "unknown property",
			payload:   `{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"plan_approval","question":"Approve?","evidence":[],"human_decision":"approve"}`,
			wantField: "human_decision",
		},
		{
			name:      "duplicate json key",
			payload:   `{"schema_version":"v1","id":"c1","id":"c2","revision":"r1","decision_kind":"plan_approval","question":"Approve?","evidence":[]}`,
			wantField: "id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := format.ParseCase([]byte(tc.payload))
			if err == nil {
				t.Fatalf("expected error naming %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("expected error to name field %q, got %q", tc.wantField, err.Error())
			}
		})
	}
}

func TestAdviceValidationEnforcesRecommendAndAbstainInvariants(t *testing.T) {
	validRecommendOption := []byte(`{
		"schema_version": "v1",
		"id": "adv-101",
		"case_id": "case-acme-101",
		"case_revision": "rev-4",
		"verdict": "recommend",
		"recommended_option": "approve_offline",
		"reason": "Acceptance criteria allow offline fixture verification below tier 2.",
		"confidence": "high",
		"evidence_ids": ["ev-criteria"],
		"missing_facts": [],
		"owner_questions": [
			{"owner": "platform-sandbox-team", "question": "Can staging sandbox credentials be enabled for acme-billing?", "blocker_key": "billing-sandbox-access"}
		],
		"candidate_lessons": [
			{"scope": "acme-billing", "summary": "Document offline fixture eligibility in planning guidance for tier-1 export slices."}
		]
	}`)
	if _, err := format.ParseAdvice(validRecommendOption); err != nil {
		t.Fatalf("expected option recommendation advice to validate, got %v", err)
	}

	validAbstain := []byte(`{
		"schema_version": "v1",
		"case_id": "case-acme-103",
		"case_revision": "rev-2",
		"verdict": "abstain",
		"reason": "No rollback plan or migration verification evidence is attached.",
		"confidence": "low",
		"missing_facts": ["Rollback verification steps for the ledger index migration"]
	}`)
	if _, err := format.ParseAdvice(validAbstain); err != nil {
		t.Fatalf("expected abstention advice to validate, got %v", err)
	}

	invalid := []struct {
		name      string
		payload   string
		wantField string
	}{
		{
			name:      "abstain with recommended_option",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"abstain","recommended_option":"approve","reason":"Missing tests.","confidence":"low"}`,
			wantField: "recommended_option",
		},
		{
			name:      "abstain with recommended_answer",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"abstain","recommended_answer":"Proceed anyway.","reason":"Missing tests.","confidence":"low"}`,
			wantField: "recommended_answer",
		},
		{
			name:      "recommend with neither option nor answer",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"recommend","reason":"Looks ready.","confidence":"medium"}`,
			wantField: "recommended_option",
		},
		{
			name:      "recommend with both option and answer",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"recommend","recommended_option":"approve","recommended_answer":"Use 7 days.","reason":"Looks ready.","confidence":"medium"}`,
			wantField: "recommended_answer",
		},
		{
			name:      "duplicate evidence_ids",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"recommend","recommended_option":"approve","reason":"Looks ready.","confidence":"medium","evidence_ids":["ev-1","ev-1"]}`,
			wantField: "evidence_ids[1]",
		},
		{
			name:      "invalid confidence level",
			payload:   `{"schema_version":"v1","case_id":"c1","case_revision":"r1","verdict":"abstain","reason":"Missing evidence.","confidence":"certain"}`,
			wantField: "confidence",
		},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := format.ParseAdvice([]byte(tc.payload))
			if err == nil {
				t.Fatalf("expected error naming %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("expected error to name field %q, got %q", tc.wantField, err.Error())
			}
		})
	}
}

func TestAdviceAgainstCaseRejectsUnknownOptionsMismatchedIDsStaleRevisionsAndUnknownEvidence(t *testing.T) {
	fixedCase, err := format.ParseCase([]byte(`{
		"schema_version": "v1",
		"id": "case-acme-200",
		"revision": "rev-7",
		"decision_kind": "plan_approval",
		"question": "Approve slice 2?",
		"options": [
			{"id": "approve", "label": "Approve"},
			{"id": "send_back", "label": "Send back"}
		],
		"evidence": [
			{"id": "ev-1", "label": "plan", "ref": "https://example.com/plan/7"}
		]
	}`))
	if err != nil {
		t.Fatalf("unexpected case error: %v", err)
	}

	freeCase, err := format.ParseCase([]byte(`{
		"schema_version": "v1",
		"id": "case-acme-201",
		"revision": "rev-1",
		"decision_kind": "owner_question",
		"question": "Which queue retry backoff should apply?",
		"evidence": []
	}`))
	if err != nil {
		t.Fatalf("unexpected free case error: %v", err)
	}

	checks := []struct {
		name      string
		target    format.Case
		advice    string
		wantField string
	}{
		{
			name:      "different case id",
			target:    fixedCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-999","case_revision":"rev-7","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}`,
			wantField: "case_id",
		},
		{
			name:      "different case revision",
			target:    fixedCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-200","case_revision":"rev-6","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high"}`,
			wantField: "case_revision",
		},
		{
			name:      "unknown option id",
			target:    fixedCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-200","case_revision":"rev-7","verdict":"recommend","recommended_option":"ship_immediately","reason":"Ready.","confidence":"high"}`,
			wantField: "recommended_option",
		},
		{
			name:      "free-text answer given for fixed-option case",
			target:    fixedCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-200","case_revision":"rev-7","verdict":"recommend","recommended_answer":"Approve with note","reason":"Ready.","confidence":"high"}`,
			wantField: "recommended_option",
		},
		{
			name:      "option id given for free-text case",
			target:    freeCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-201","case_revision":"rev-1","verdict":"recommend","recommended_option":"approve","reason":"Use exponential backoff.","confidence":"medium"}`,
			wantField: "recommended_option",
		},
		{
			name:      "evidence_ids referencing unknown case evidence",
			target:    fixedCase,
			advice:    `{"schema_version":"v1","case_id":"case-acme-200","case_revision":"rev-7","verdict":"recommend","recommended_option":"approve","reason":"Ready.","confidence":"high","evidence_ids":["ev-missing"]}`,
			wantField: "evidence_ids[0]",
		},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			_, err := format.ParseAdviceForCase(tc.target, []byte(tc.advice))
			if err == nil {
				t.Fatalf("expected cross-validation error naming %q, got nil", tc.wantField)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("expected error to name %q, got %q", tc.wantField, err.Error())
			}
		})
	}

	if err := format.ValidateAdviceForCase(fixedCase, format.Advice{
		CaseID:            fixedCase.ID,
		CaseRevision:      fixedCase.Revision,
		Verdict:           format.VerdictAbstain,
		RecommendedOption: "approve",
		Reason:            "Contradictory struct",
		Confidence:        format.ConfidenceLow,
	}); err == nil || !strings.Contains(err.Error(), "recommended_option") {
		t.Fatalf("expected ValidateAdviceForCase to reject recommended_option on abstain struct, got %v", err)
	}
}

func TestValidationRejectsInvalidUTF8TrailingTokensAndOversizedFiles(t *testing.T) {
	if _, err := format.ParseCase([]byte{0xff, 0xfe}); err == nil {
		t.Fatal("expected invalid UTF-8 to fail")
	}
	if _, err := format.ParseCase([]byte(`{"schema_version":"v1","id":"c1","revision":"r1","decision_kind":"k","question":"q","evidence":[]} {}`)); err == nil {
		t.Fatal("expected trailing JSON value to fail")
	}

	oversizedPath := filepath.Join(t.TempDir(), "oversized.json")
	if err := os.WriteFile(oversizedPath, bytes.Repeat([]byte(" "), format.MaxDocumentBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := format.ReadCaseFile(oversizedPath); err == nil {
		t.Fatal("expected oversized case file to fail")
	}
}

func TestValidationRejectsDeeplyNestedJSONBeforeStackOverflow(t *testing.T) {
	deepArrays := strings.Repeat("[", 128) + strings.Repeat("]", 128)
	if _, err := format.ParseCase([]byte(deepArrays)); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("expected deep array nesting error, got %v", err)
	}

	deepObjects := strings.Repeat(`{"a":`, 128) + `{}` + strings.Repeat(`}`, 128)
	if _, err := format.ParseAdvice([]byte(deepObjects)); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("expected deep object nesting error, got %v", err)
	}
}

func TestValidationHandlesHugeKeyWithManyElementsWithoutQuadraticPathAllocation(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString(`{"`)
	buf.WriteString(strings.Repeat("k", 512*1024))
	buf.WriteString(`":[`)
	for i := range 100000 {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteByte('0')
	}
	buf.WriteString(`]}`)
	payload := buf.Bytes()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	_, err := format.ParseCase(payload)
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)

	if err == nil {
		t.Fatal("expected invalid huge-key payload to fail validation")
	}
	if allocDelta := after.TotalAlloc - before.TotalAlloc; allocDelta > 64<<20 {
		t.Fatalf("expected linear path allocation under 64 MiB, allocated %d MiB", allocDelta>>20)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected linear-time rejection under 2s, took %s", elapsed)
	}
}

func TestValidationEscapesControlCharactersAndBoundsDuplicateHugeKeyFormatting(t *testing.T) {
	_, err := format.ParseCase([]byte("{\"\\u001b[31mboom\\n\": 1, \"schema_version\": \"v1\", \"id\": \"c1\", \"revision\": \"r1\", \"decision_kind\": \"k\", \"question\": \"q\", \"evidence\": []}"))
	if err == nil {
		t.Fatal("expected unexpected-field error")
	}
	msg := err.Error()
	if strings.Contains(msg, "\x1b") || strings.Contains(msg, "\n") {
		t.Fatalf("expected control characters to be escaped in error output, got %q", msg)
	}
	if !strings.Contains(msg, `\x1b[31mboom\n`) {
		t.Fatalf("expected escaped key in error output, got %q", msg)
	}

	hugeKey := strings.Repeat("k", 512*1024)
	var dupBuf bytes.Buffer
	dupBuf.WriteString(`{"`)
	dupBuf.WriteString(hugeKey)
	dupBuf.WriteString(`":{`)
	for i := range 2000 {
		if i > 0 {
			dupBuf.WriteByte(',')
		}
		dupBuf.WriteString(`"dup":1`)
	}
	dupBuf.WriteString(`}}`)

	start := time.Now()
	if _, err := format.ParseCase(dupBuf.Bytes()); err == nil {
		t.Fatal("expected duplicate-field error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected early-exit key truncation under 1s, took %s", elapsed)
	}
}

func TestValidationRejectsUnicodeWhitespaceOnlyStringsMatchingECMA262(t *testing.T) {
	ecmaWhiteSpace := []rune{
		0x0009, 0x000A, 0x000B, 0x000C, 0x000D, 0x0020, 0x00A0, 0x1680,
		0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007,
		0x2008, 0x2009, 0x200A, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000,
		0xFEFF,
	}
	for _, r := range ecmaWhiteSpace {
		payload, err := json.Marshal(map[string]any{
			"schema_version": "v1",
			"id":             string(r),
			"revision":       "rev-1",
			"decision_kind":  "plan_approval",
			"question":       "Approve?",
			"evidence":       []any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := format.ParseCase(payload); err == nil || !strings.Contains(err.Error(), "id") {
			t.Fatalf("expected ECMA-262 whitespace U+%04X to be rejected naming id, got %v", r, err)
		}
	}

	nelPayload, err := json.Marshal(map[string]any{
		"schema_version": "v1",
		"id":             "\u0085",
		"revision":       "rev-1",
		"decision_kind":  "plan_approval",
		"question":       "Approve?",
		"evidence":       []any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.ParseCase(nelPayload); err != nil {
		t.Fatalf("expected U+0085 (not ECMA-262 whitespace) to match ECMA-262 \\S, got %v", err)
	}

	advicePayload, err := json.Marshal(map[string]any{
		"schema_version": "v1",
		"case_id":        "case-1",
		"case_revision":  "rev-1",
		"verdict":        "abstain",
		"reason":         string(ecmaWhiteSpace),
		"confidence":     "low",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := format.ParseAdvice(advicePayload); err == nil || !strings.Contains(err.Error(), "reason") {
		t.Fatalf("expected unicode-whitespace reason to be rejected naming reason, got %v", err)
	}
}

func TestEmbeddedSchemasMatchGoStructTagsWithoutDrift(t *testing.T) {
	assertSchemaMatchesStruct(t, schemas.CaseSchemaJSON, reflect.TypeOf(format.Case{}))
	assertSchemaMatchesStruct(t, schemas.AdviceSchemaJSON, reflect.TypeOf(format.Advice{}))
}

func assertSchemaMatchesStruct(t *testing.T, rawSchema []byte, typ reflect.Type) {
	t.Helper()
	var doc struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(rawSchema, &doc); err != nil {
		t.Fatalf("unmarshal schema for %s: %v", typ.Name(), err)
	}

	structFields := map[string]reflect.StructField{}
	for i := 0; i < typ.NumField(); i++ {
		sf := typ.Field(i)
		tag := strings.Split(sf.Tag.Get("json"), ",")[0]
		if tag != "" && tag != "-" {
			structFields[tag] = sf
		}
	}

	for prop, propRaw := range doc.Properties {
		sf, ok := structFields[prop]
		if !ok {
			t.Errorf("schema property %q missing from Go struct %s", prop, typ.Name())
			continue
		}
		hasOmitEmpty := strings.Contains(sf.Tag.Get("json"), "omitempty")
		isRequired := slices.Contains(doc.Required, prop)
		if isRequired && hasOmitEmpty {
			t.Errorf("required schema property %q on %s should not carry omitempty", prop, typ.Name())
		}
		if !isRequired && !hasOmitEmpty {
			t.Errorf("optional schema property %q on %s must carry omitempty", prop, typ.Name())
		}

		if sf.Type.Kind() == reflect.Slice && sf.Type.Elem().Kind() == reflect.Struct {
			var arrDoc struct {
				Items json.RawMessage `json:"items"`
			}
			if err := json.Unmarshal(propRaw, &arrDoc); err != nil {
				t.Fatalf("unmarshal array property %q: %v", prop, err)
			}
			assertSchemaMatchesStruct(t, arrDoc.Items, sf.Type.Elem())
		}
	}

	for field := range structFields {
		if _, ok := doc.Properties[field]; !ok {
			t.Errorf("Go struct %s field %q missing from JSON Schema", typ.Name(), field)
		}
	}
}

func TestCheckedInExamplesValidateAndUseOnlySyntheticDomains(t *testing.T) {
	examplesDir := filepath.Join("..", "..", "examples")
	caseFiles, err := filepath.Glob(filepath.Join(examplesDir, "*.case.json"))
	if err != nil {
		t.Fatalf("glob examples: %v", err)
	}
	if len(caseFiles) < 3 {
		t.Fatalf("expected at least 3 example case files, found %d", len(caseFiles))
	}

	urlPattern := regexp.MustCompile(`https?://[^\s"]+`)

	for _, casePath := range caseFiles {
		base := strings.TrimSuffix(casePath, ".case.json")
		advicePath := base + ".advice.json"

		caseBytes, err := os.ReadFile(casePath)
		if err != nil {
			t.Fatalf("read %s: %v", casePath, err)
		}
		adviceBytes, err := os.ReadFile(advicePath)
		if err != nil {
			t.Fatalf("read %s: %v", advicePath, err)
		}

		for _, raw := range [][]byte{caseBytes, adviceBytes} {
			for _, rawURL := range urlPattern.FindAllString(string(raw), -1) {
				parsedURL, err := url.Parse(rawURL)
				if err != nil || parsedURL.Hostname() != "example.com" {
					t.Errorf("example URL %q must use example.com", rawURL)
				}
			}
		}

		c, err := format.ParseCase(caseBytes)
		if err != nil {
			t.Fatalf("validate %s: %v", casePath, err)
		}
		if _, err := format.ParseAdviceForCase(c, adviceBytes); err != nil {
			t.Fatalf("cross-validate %s and %s: %v", casePath, advicePath, err)
		}
	}
}

func TestValidationEnforcesStrictRFC3339DateTimeGrammar(t *testing.T) {
	caseWithAskedAt := func(ts string) []byte {
		return []byte(`{
			"schema_version":"v1",
			"id":"case-1",
			"revision":"r1",
			"decision_kind":"plan_approval",
			"question":"Proceed?",
			"asked_at":"` + ts + `",
			"evidence":[{"id":"e1","label":"Spec","ref":"https://example.com/spec"}]
		}`)
	}

	valid := []string{
		"2026-03-14T16:20:00Z",
		"2026-03-14t16:20:00z",
		"2026-03-14t16:20:00.123456789123z",
		"2024-02-29T00:00:00+00:00",
		"1990-12-31T23:59:60Z",
		"1990-12-31t15:59:60-08:00",
		"1991-01-01T08:59:60+09:00",
		"1937-01-01T12:00:27.87+00:20",
	}
	for _, ts := range valid {
		if _, err := format.ParseCase(caseWithAskedAt(ts)); err != nil {
			t.Errorf("expected valid RFC 3339 date-time %q to pass, got %v", ts, err)
		}
	}

	invalid := []string{
		"2026-03-14T16:20:00,5Z",
		"2026-03-14T6:20:00Z",
		"2026-3-14T16:20:00Z",
		"2026-03-4T16:20:00Z",
		"2026-03-14 16:20:00Z",
		"2026-03-14T16:20:00",
		"2026-03-14T16:20:00.",
		"2026-03-14T16:20:00.Z",
		"2026-02-29T12:00:00Z",
		"2100-02-29T12:00:00Z",
		"2026-04-31T12:00:00Z",
		"2026-03-14T24:00:00Z",
		"2026-03-14T16:60:00Z",
		"1990-12-31T23:59:61Z",
		"2026-03-14T23:59:60Z",
		"2026-03-15T08:59:60+09:00",
		"2017-12-31T23:59:60Z",
		"1990-12-31T23:58:60Z",
		"1990-12-31T15:59:60-07:00",
		"2026-03-14T16:20:00+24:00",
		"2026-03-14T16:20:00+00:60",
		"2026-03-14T16:20:00+8:00",
	}
	for _, ts := range invalid {
		if _, err := format.ParseCase(caseWithAskedAt(ts)); err == nil || !strings.Contains(err.Error(), "asked_at") {
			t.Errorf("expected non-RFC 3339 date-time %q to fail on asked_at, got %v", ts, err)
		}
	}

	ordered := []string{
		"1990-12-31T23:59:59.5Z",
		"1990-12-31T23:59:60.0Z",
		"1990-12-31t15:59:60.4-08:00",
		"1991-01-01T00:00:00.0Z",
		"1991-01-01T00:00:00.5Z",
		"1998-12-31T23:59:60.2Z",
	}
	for i := range ordered {
		for j := range ordered {
			ab, err := format.RFC3339Elapsed(ordered[i], ordered[j])
			if err != nil {
				t.Fatalf("RFC3339Elapsed(%q, %q): %v", ordered[i], ordered[j], err)
			}
			ba, err := format.RFC3339Elapsed(ordered[j], ordered[i])
			if err != nil {
				t.Fatalf("RFC3339Elapsed(%q, %q): %v", ordered[j], ordered[i], err)
			}
			if ab != -ba {
				t.Fatalf("asymmetric elapsed(%q, %q) = %s vs -%s", ordered[i], ordered[j], ab, ba)
			}
			if i < j && ab <= 0 {
				t.Fatalf("expected positive elapsed(%q, %q), got %s", ordered[i], ordered[j], ab)
			}
		}
	}
}

func TestTimestampOrderAndElapsedAcrossInsertionsAndPrecisionLimits(t *testing.T) {
	for _, tt := range []struct {
		start, end string
		order      int
		elapsed    time.Duration
	}{
		{"1990-12-31T23:59:59Z", "1991-01-01T00:00:00Z", -1, 2 * time.Second},
		{"1991-01-01T08:59:60.5+09:00", "1991-01-01T00:00:00Z", -1, 500 * time.Millisecond},
		{"2016-12-31T23:59:59.999999999Z", "2016-12-31T23:59:60Z", -1, 1},
		{"2015-06-30T23:59:60Z", "2016-12-31T23:59:60Z", -1, 550*24*time.Hour + time.Second},
		{"2017-12-31T23:59:59Z", "2018-01-01T00:00:00Z", -1, time.Second},
		{"2026-03-14T16:25:00.1234567891Z", "2026-03-14T16:25:00.1234567899Z", -1, 0},
		{"2026-03-14T16:25:00.1234567891Z", "2026-03-14T17:25:00.123456789100+01:00", 0, 0},
		{"2026-03-14T16:25:00.9999999999Z", "2026-03-14T16:25:01.000000001Z", -1, 1},
		{"1990-12-31T23:59:60Z", "2400-01-01T00:00:00Z", -1, math.MaxInt64},
	} {
		forward, err := format.RFC3339Elapsed(tt.start, tt.end)
		if err != nil || forward != tt.elapsed {
			t.Errorf("%s to %s: got %v, %v, want %v", tt.start, tt.end, forward, err, tt.elapsed)
		}
		wantReverse := -tt.elapsed
		if tt.elapsed == math.MaxInt64 {
			wantReverse = math.MinInt64
		}
		reverse, err := format.RFC3339Elapsed(tt.end, tt.start)
		if err != nil || reverse != wantReverse {
			t.Errorf("%s to %s: got %v, %v, want %v", tt.end, tt.start, reverse, err, wantReverse)
		}
		a, errA := format.CompareRFC3339(tt.start, tt.end)
		b, errB := format.CompareRFC3339(tt.end, tt.start)
		if errA != nil || errB != nil || a != tt.order || b != -tt.order {
			t.Errorf("order for %s and %s: %d, %v and %d, %v", tt.start, tt.end, a, errA, b, errB)
		}
	}
}

func TestSchemaIntegerTypeAcceptsWholeNumbersOnly(t *testing.T) {
	schema := []byte(`{"type":"object","additionalProperties":false,"required":["count"],"properties":{"count":{"type":"integer","minimum":0}}}`)
	var target struct {
		Count int `json:"count"`
	}
	for _, tc := range []struct {
		raw  string
		want int
	}{{"0", 0}, {"3", 3}} {
		if err := format.DecodeDocument([]byte(`{"count":`+tc.raw+`}`), schema, &target); err != nil || target.Count != tc.want {
			t.Fatalf("whole number %d: %v, decoded %d", tc.want, err, target.Count)
		}
	}
	for _, document := range []string{`{"count":-1}`, `{"count":1.5}`, `{"count":"3"}`, `{"count":null}`, `{"count":1e2}`, `{"count":99999999999999999999}`} {
		if err := format.DecodeDocument([]byte(document), schema, &target); err == nil {
			t.Errorf("accepted %s", document)
		}
	}
}
