package format

import (
	"fmt"
	"strings"
)

const (
	SchemaVersionV1 = "v1"

	VerdictRecommend = "recommend"
	VerdictAbstain   = "abstain"

	ConfidenceLow    = "low"
	ConfidenceMedium = "medium"
	ConfidenceHigh   = "high"
)

type Case struct {
	SchemaVersion string          `json:"schema_version"`
	ID            string          `json:"id"`
	Revision      string          `json:"revision"`
	DecisionKind  string          `json:"decision_kind"`
	Question      string          `json:"question"`
	Scope         string          `json:"scope,omitempty"`
	AskedAt       string          `json:"asked_at,omitempty"`
	BlockerKey    string          `json:"blocker_key,omitempty"`
	Options       []Option        `json:"options,omitempty"`
	Evidence      []Evidence      `json:"evidence"`
	Context       string          `json:"context,omitempty"`
	Playbook      []PlaybookEntry `json:"playbook,omitempty"`
}

type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Evidence struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Ref     string `json:"ref"`
	Summary string `json:"summary,omitempty"`
}

type PlaybookEntry struct {
	ApprovedAt string `json:"approved_at,omitempty"`
	ID         string `json:"id"`
	Rule       string `json:"rule"`
	Scope      string `json:"scope"`
}

type Advice struct {
	SchemaVersion     string            `json:"schema_version"`
	ID                string            `json:"id,omitempty"`
	CaseID            string            `json:"case_id"`
	CaseRevision      string            `json:"case_revision"`
	Verdict           string            `json:"verdict"`
	RecommendedOption string            `json:"recommended_option,omitempty"`
	RecommendedAnswer string            `json:"recommended_answer,omitempty"`
	Reason            string            `json:"reason"`
	Confidence        string            `json:"confidence"`
	EvidenceIDs       []string          `json:"evidence_ids,omitempty"`
	MissingFacts      []string          `json:"missing_facts,omitempty"`
	OwnerQuestions    []OwnerQuestion   `json:"owner_questions,omitempty"`
	CandidateLessons  []CandidateLesson `json:"candidate_lessons,omitempty"`
}

type OwnerQuestion struct {
	Owner      string `json:"owner"`
	Question   string `json:"question"`
	BlockerKey string `json:"blocker_key,omitempty"`
}

type CandidateLesson struct {
	Scope   string `json:"scope"`
	Summary string `json:"summary"`
}

type FieldError struct {
	Field   string
	Message string
}

func (e FieldError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

type ValidationError struct {
	Issues []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Issues))
	for i, issue := range e.Issues {
		parts[i] = issue.Error()
	}
	return strings.Join(parts, "; ")
}
