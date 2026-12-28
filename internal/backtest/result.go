package backtest

import (
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	StatusExact     = "exact"
	StatusJudged    = "judged"
	StatusAbstained = "abstained"
	StatusFailed    = "failed"
	StatusNotScored = "not_scored"

	FailureAdviceAfterDecision = "advice_after_decision"
	FailureRecipientChanged    = "recipient_changed"
	FailureRecipientUnverified = "recipient_unverified"

	MaxResultBytes = 8 * format.MaxDocumentBytes
)

type Result struct {
	decisions.Settlement
	SchemaVersion  string         `json:"schema_version"`
	Counterfactual bool           `json:"counterfactual,omitempty"`
	RecordedAdvice bool           `json:"recorded_advice,omitempty"`
	AdviceLead     string         `json:"advice_lead,omitempty"`
	PlaybookIDs    []string       `json:"playbook_ids,omitempty"`
	PlaybookDigest string         `json:"playbook_digest,omitempty"`
	InputDigest    string         `json:"input_digest"`
	DecisionDigest string         `json:"decision_digest,omitempty"`
	CaseID         string         `json:"case_id,omitempty"`
	CaseRevision   string         `json:"case_revision,omitempty"`
	Scope          string         `json:"scope,omitempty"`
	DecisionKind   string         `json:"decision_kind,omitempty"`
	BlockerKey     string         `json:"blocker_key,omitempty"`
	Source         string         `json:"source,omitempty"`
	HumanWait      string         `json:"human_wait,omitempty"`
	Holds          []Hold         `json:"holds,omitempty"`
	ChosenOption   string         `json:"chosen_option,omitempty"`
	OptionCount    *int           `json:"option_count,omitempty"`
	Outcome        string         `json:"outcome"`
	Status         string         `json:"status"`
	Agreed         *bool          `json:"agreed,omitempty"`
	Failure        string         `json:"failure,omitempty"`
	DurationMS     int64          `json:"duration_ms"`
	RunID          string         `json:"run_id,omitempty"`
	JudgeRunID     string         `json:"judge_run_id,omitempty"`
	Advice         *format.Advice `json:"advice,omitempty"`
}

type Hold struct {
	Since string `json:"since"`
	Until string `json:"until"`
}
