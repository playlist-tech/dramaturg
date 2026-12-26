package record

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	SchemaVersion = "v1"

	FileVariable      = "DRAMATURG_RECORD_FILE"
	TelemetryVariable = "DRAMATURG_TELEMETRY"
	doNotTrack        = "DO_NOT_TRACK"

	OutcomeAdvice        = "advice"
	OutcomeInvalidCase   = "invalid_case"
	OutcomeTimeout       = "timeout"
	OutcomeRunnerFailed  = "runner_failed"
	OutcomeNoAdvice      = "no_advice"
	OutcomeInvalidAdvice = "invalid_advice"
	OutcomeOutputFailed  = "output_failed"
	OutcomeError         = "error"

	maxTokenLength = 128
)

var (
	outcomes      = []string{OutcomeAdvice, OutcomeInvalidCase, OutcomeTimeout, OutcomeRunnerFailed, OutcomeNoAdvice, OutcomeInvalidAdvice, OutcomeOutputFailed, OutcomeError}
	verdicts      = []string{"recommend", "abstain"}
	confidences   = []string{"low", "medium", "high"}
	homeVariables = []string{"HOME", "USERPROFILE"}
	plainToken    = regexp.MustCompile(`^[A-Za-z0-9._:/+-]+$`)
)

type Run struct {
	SchemaVersion       string   `json:"schema_version"`
	RunID               string   `json:"run_id"`
	StartedAt           string   `json:"started_at"`
	Command             string   `json:"command"`
	Outcome             string   `json:"outcome"`
	CaseID              string   `json:"case_id,omitempty"`
	CaseRevision        string   `json:"case_revision,omitempty"`
	Scope               string   `json:"scope,omitempty"`
	DecisionKind        string   `json:"decision_kind,omitempty"`
	CaseSchemaVersion   string   `json:"case_schema_version,omitempty"`
	AdviceSchemaVersion string   `json:"advice_schema_version,omitempty"`
	ContractDigest      string   `json:"contract_digest,omitempty"`
	PlaybookIDs         []string `json:"playbook_ids,omitempty"`
	Counterfactual      bool     `json:"counterfactual,omitempty"`
	PlaybookDigest      string   `json:"playbook_digest,omitempty"`
	RunnerLabel         string   `json:"runner_label,omitempty"`
	RunnerInvoked       bool     `json:"runner_invoked"`
	RunnerExitStatus    *int     `json:"runner_exit_status,omitempty"`
	DurationMS          int64    `json:"duration_ms"`
	AdviceValid         bool     `json:"advice_valid"`
	AdviceID            string   `json:"advice_id,omitempty"`
	Verdict             string   `json:"verdict,omitempty"`
	Confidence          string   `json:"confidence,omitempty"`
	InputTokens         *int64   `json:"input_tokens,omitempty"`
	OutputTokens        *int64   `json:"output_tokens,omitempty"`
	CostUSD             *float64 `json:"cost_usd,omitempty"`
}

func NewRunID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "run-" + hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405.000000000")))
	}
	return "run-" + hex.EncodeToString(raw[:])
}

func Token(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= maxTokenLength && plainToken.MatchString(value) {
		return value
	}
	return Opaque(value)
}

func Opaque(value string) string {
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func Location(flag string, lookup func(string) (string, bool)) (string, bool, error) {
	if value, _ := lookup(doNotTrack); value == "1" {
		return "", false, nil
	}
	if value, _ := lookup(TelemetryVariable); strings.EqualFold(value, "off") {
		return "", false, nil
	}
	if flag != "" {
		return flag, true, nil
	}
	if value, _ := lookup(FileVariable); value != "" {
		return value, true, nil
	}
	for _, name := range homeVariables {
		if home, _ := lookup(name); home != "" {
			return filepath.Join(home, ".dramaturg", "runs.jsonl"), true, nil
		}
	}
	return "", false, errors.New("no home directory to keep run records in; set " + FileVariable)
}

func Append(path string, run Run) error {
	run = normalize(run)
	line, err := json.Marshal(run)
	if len(line) >= maxLineBytes {
		run.PlaybookIDs = nil
		line, err = json.Marshal(run)
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func normalize(run Run) Run {
	run.SchemaVersion = SchemaVersion
	if _, err := time.Parse(time.RFC3339Nano, run.StartedAt); err != nil {
		run.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if !slices.Contains(outcomes, run.Outcome) {
		run.Outcome = OutcomeError
	}
	if !slices.Contains(verdicts, run.Verdict) {
		run.Verdict = ""
	}
	if !slices.Contains(confidences, run.Confidence) {
		run.Confidence = ""
	}
	for _, field := range []*string{
		&run.RunID, &run.Command, &run.CaseID, &run.CaseRevision, &run.Scope, &run.DecisionKind,
		&run.CaseSchemaVersion, &run.AdviceSchemaVersion, &run.ContractDigest, &run.PlaybookDigest,
		&run.RunnerLabel,
	} {
		*field = Token(*field)
	}
	run.PlaybookIDs = slices.Clone(run.PlaybookIDs)
	for i, id := range run.PlaybookIDs {
		run.PlaybookIDs[i] = Token(id)
	}
	run.AdviceID = Opaque(run.AdviceID)
	return run
}
