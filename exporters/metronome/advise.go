package metronome

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
)

const (
	AdvisorBatchSchemaV1 = 1
	MaxAdvisorBatchBytes = 16 << 20

	defaultMaxReplyBytes       = 1 << 20
	defaultMaxReasonRunes      = 2000
	defaultMaxAnswerRunes      = 2000
	defaultMaxMissingFacts     = 10
	defaultMaxMissingFactRunes = 200
	defaultMaxIntegrityBytes   = 16384
	maxAdvisorTokenBytes       = 64
	maxMetronomeNoteBytes      = 8192
	defaultAdviseRunnerTimeout = 2 * time.Minute
)

var metronomeRunTokenPattern = regexp.MustCompile(`mrt_[A-Za-z0-9]+_[A-Za-z0-9_-]{43}`)

type AdvisorChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type AdvisorSubject struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type AdvisorPart struct {
	ID        string          `json:"id"`
	Label     string          `json:"label"`
	Text      string          `json:"text,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Missing   bool            `json:"missing,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

type AdvisorRelated struct {
	ItemID      string `json:"item_id,omitempty"`
	SliceID     string `json:"slice_id,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Title       string `json:"title,omitempty"`
	Status      string `json:"status,omitempty"`
	SliceStatus string `json:"slice_status,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Relation    string `json:"relation"`
}

type AdvisorRef struct {
	Kind     string `json:"kind"`
	Ref      string `json:"ref,omitempty"`
	Repo     string `json:"repo,omitempty"`
	Number   int    `json:"number,omitempty"`
	HeadSHA  string `json:"head_sha,omitempty"`
	MergeSHA string `json:"merge_sha,omitempty"`
	State    string `json:"state,omitempty"`
	Checks   string `json:"checks,omitempty"`
	Line     string `json:"line,omitempty"`
}

type AdvisorReplyLimits struct {
	MaxReplyBytes       int `json:"max_reply_bytes"`
	MaxReasonRunes      int `json:"max_reason_runes"`
	MaxAnswerRunes      int `json:"max_answer_runes"`
	MaxMissingFacts     int `json:"max_missing_facts"`
	MaxMissingFactRunes int `json:"max_missing_fact_runes"`
	MaxIntegrityBytes   int `json:"max_integrity_bytes"`
	MaxQuestions        int `json:"max_questions"`
	MaxQuestionRunes    int `json:"max_question_runes"`
	MaxQuestionKeyRunes int `json:"max_question_key_runes"`
	DeadlineSeconds     int `json:"deadline_seconds"`
}

func (lim AdvisorReplyLimits) acceptsQuestions() bool {
	return lim.MaxQuestions > 0 && lim.MaxQuestionRunes > 0 && lim.MaxQuestionKeyRunes > 0
}

type AdvisorAsk struct {
	FlagID            string           `json:"flag_id"`
	Token             string           `json:"token"`
	Delivery          int              `json:"delivery"`
	Recheck           bool             `json:"recheck,omitempty"`
	Kind              string           `json:"kind"`
	ProposalKind      string           `json:"proposal_kind,omitempty"`
	Subject           AdvisorSubject   `json:"subject"`
	ItemID            string           `json:"item_id"`
	SliceID           string           `json:"slice_id,omitempty"`
	Question          string           `json:"question"`
	Choices           *[]AdvisorChoice `json:"choices"`
	Owner             string           `json:"owner"`
	OwnerSeq          int64            `json:"owner_seq,omitempty"`
	RaisedSeq         int64            `json:"raised_seq"`
	RaisedAt          string           `json:"raised_at"`
	CriteriaRevision  int64            `json:"criteria_revision"`
	CriteriaRevisedAt string           `json:"criteria_revised_at,omitempty"`
	ProposalSeq       int64            `json:"proposal_seq,omitempty"`
	ProposalAt        string           `json:"proposal_at,omitempty"`
	Context           []AdvisorPart    `json:"context"`
	Related           []AdvisorRelated `json:"related"`
	RelatedTruncated  bool             `json:"related_truncated,omitempty"`
	Refs              []AdvisorRef     `json:"refs"`
}

type AdvisorBatch struct {
	SchemaVersion int                `json:"schema_version"`
	Workstream    string             `json:"workstream"`
	Advisor       string             `json:"advisor"`
	AsOf          string             `json:"as_of"`
	AsOfSeq       int64              `json:"as_of_seq"`
	Limits        AdvisorReplyLimits `json:"limits"`
	Asks          []AdvisorAsk       `json:"asks"`
}

type AdvisorReply struct {
	FlagID       string            `json:"flag_id"`
	Token        string            `json:"token"`
	Choice       string            `json:"choice,omitempty"`
	Answer       string            `json:"answer,omitempty"`
	Abstain      bool              `json:"abstain,omitempty"`
	MissingFacts []string          `json:"missing_facts,omitempty"`
	Questions    []AdvisorQuestion `json:"questions,omitempty"`
	Confidence   string            `json:"confidence,omitempty"`
	Reason       string            `json:"reason"`
	Integrity    string            `json:"integrity,omitempty"`
}

type AdvisorQuestion struct {
	Owner    string `json:"owner"`
	Question string `json:"question"`
	Blocker  string `json:"blocker,omitempty"`
}

type AdviseConfig struct {
	Runner         string
	PlaybookPath   string
	AttachmentsDir string
	RecordPath     string
	RunnerLabel    string
	PassEnv        []string
	Jobs           int
	Timeout        time.Duration
	Stderr         io.Writer
	LookupEnv      func(string) (string, bool)
	Now            func() time.Time
}

type advisorIntegrityDoc struct {
	SchemaVersion   string `json:"schema_version"`
	Scope           string `json:"scope"`
	CaseID          string `json:"case_id"`
	CaseRevision    string `json:"case_revision"`
	DecisionKind    string `json:"decision_kind"`
	RecipientDigest string `json:"recipient_digest"`
	AssessedAt      string `json:"assessed_at"`
	RunID           string `json:"run_id"`
	CaseDigest      string `json:"case_digest"`
	InputDigest     string `json:"input_digest"`
	PlaybookDigest  string `json:"playbook_digest,omitempty"`
	AdviceID        string `json:"advice_id,omitempty"`
}

type preparedAsk struct {
	index int
	batch AdvisorBatch
	ask   AdvisorAsk
	token string
	orig  format.Case
}

func AdvisorOwnerID(workstream, owner string) string {
	ws := trimBlank(workstream)
	if ws == "" {
		ws = defaultWorkstream
	}
	normOwner := trimBlank(owner)
	if normOwner == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("metronome advisor owner\x00" + ws + "\x00" + normOwner))
	return "o_" + hex.EncodeToString(sum[:12])
}

var errAdvisorReplyTooLarge = errors.New("encoded advisor reply is too large")

func advisorSlugger() digester {
	return digester{key: []byte("dramaturg-metronome-advisor-slug-v1")}
}

func normalizeAdvisorLimits(lim AdvisorReplyLimits) (AdvisorReplyLimits, error) {
	if lim.MaxReplyBytes < 0 || lim.MaxReasonRunes < 0 || lim.MaxAnswerRunes < 0 || lim.MaxMissingFacts < 0 || lim.MaxMissingFactRunes < 0 || lim.MaxIntegrityBytes < 0 || lim.MaxQuestions < 0 || lim.MaxQuestionRunes < 0 || lim.MaxQuestionKeyRunes < 0 || lim.DeadlineSeconds < 0 {
		return AdvisorReplyLimits{}, errors.New("advisor batch limits must not be negative")
	}
	if int64(lim.DeadlineSeconds) > math.MaxInt64/int64(time.Second) {
		return AdvisorReplyLimits{}, errors.New("advisor deadline exceeds the supported duration")
	}
	if lim.MaxReplyBytes == 0 {
		lim.MaxReplyBytes = defaultMaxReplyBytes
	}
	if lim.MaxReasonRunes == 0 {
		lim.MaxReasonRunes = defaultMaxReasonRunes
	}
	if lim.MaxAnswerRunes == 0 {
		lim.MaxAnswerRunes = defaultMaxAnswerRunes
	}
	if lim.MaxMissingFacts == 0 {
		lim.MaxMissingFacts = defaultMaxMissingFacts
	}
	if lim.MaxMissingFactRunes == 0 {
		lim.MaxMissingFactRunes = defaultMaxMissingFactRunes
	}
	if lim.MaxIntegrityBytes == 0 {
		lim.MaxIntegrityBytes = defaultMaxIntegrityBytes
	}
	return lim, nil
}

func ParseAdvisorBatch(r io.Reader) (AdvisorBatch, error) {
	if r == nil {
		return AdvisorBatch{}, errors.New("advisor batch reader is required")
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxAdvisorBatchBytes+1))
	if err != nil {
		return AdvisorBatch{}, fmt.Errorf("read advisor batch: %w", err)
	}
	if len(data) > MaxAdvisorBatchBytes {
		return AdvisorBatch{}, fmt.Errorf("advisor batch exceeds %d byte limit", MaxAdvisorBatchBytes)
	}
	if !utf8.Valid(data) {
		return AdvisorBatch{}, errors.New("advisor batch must be valid UTF-8")
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return AdvisorBatch{}, errors.New("expected advisor batch JSON object on standard input")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var batch AdvisorBatch
	if err := dec.Decode(&batch); err != nil {
		return AdvisorBatch{}, fmt.Errorf("decode advisor batch: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return AdvisorBatch{}, errors.New("unexpected trailing JSON data after advisor batch")
	}
	if batch.SchemaVersion != AdvisorBatchSchemaV1 {
		return AdvisorBatch{}, fmt.Errorf("unsupported advisor batch schema_version %d", batch.SchemaVersion)
	}
	if trimBlank(batch.Workstream) == "" {
		return AdvisorBatch{}, errors.New("advisor batch workstream is required")
	}
	if trimBlank(batch.AsOf) != "" {
		if _, err := format.ParseRFC3339DateTime(trimBlank(batch.AsOf)); err != nil {
			return AdvisorBatch{}, errors.New("advisor batch as_of must be an RFC 3339 date-time")
		}
	}
	if batch.Asks == nil {
		return AdvisorBatch{}, errors.New("advisor batch asks array is required")
	}
	limits, err := normalizeAdvisorLimits(batch.Limits)
	if err != nil {
		return AdvisorBatch{}, err
	}
	batch.Limits = limits

	seenFlags := make(map[string]bool, len(batch.Asks))
	for i, ask := range batch.Asks {
		flagID := trimBlank(ask.FlagID)
		if flagID == "" {
			return AdvisorBatch{}, fmt.Errorf("advisor batch asks[%d] is missing flag_id", i)
		}
		if seenFlags[flagID] {
			return AdvisorBatch{}, fmt.Errorf("advisor batch contains duplicate flag_id %s", flagID)
		}
		seenFlags[flagID] = true
		if err := validateAdvisorToken(ask.Token); err != nil {
			return AdvisorBatch{}, fmt.Errorf("advisor batch ask %s: %w", flagID, err)
		}
		if !attachment.ValidRecipient(ask.Owner) {
			return AdvisorBatch{}, fmt.Errorf("advisor batch ask %s has invalid owner recipient key", flagID)
		}
	}
	return batch, nil
}

func validateAdvisorToken(token string) error {
	if token == "" || strings.TrimSpace(token) != token || len(token) > maxAdvisorTokenBytes {
		return errors.New("invalid revision token")
	}
	if !utf8.ValidString(token) || strings.ContainsAny(token, "\n\r\t") {
		return errors.New("revision token contains invalid characters")
	}
	if strings.ContainsFunc(token, unicode.IsControl) {
		return errors.New("revision token contains control characters")
	}
	return nil
}

func BuildAdvisorCase(batch AdvisorBatch, ask AdvisorAsk) (format.Case, bool, string, error) {
	if trimBlank(batch.Workstream) == "" {
		return format.Case{}, false, "", errors.New("batch workstream is required")
	}
	if err := validateAdvisorToken(ask.Token); err != nil {
		return format.Case{}, false, "", err
	}
	if !attachment.ValidRecipient(ask.Owner) {
		return format.Case{}, false, "", errors.New("ask owner must be a valid recipient key")
	}
	slug := advisorSlugger()
	scope := slug.safeSlug(batch.Workstream)

	subjKind := trimBlank(ask.Subject.Kind)
	if subjKind != "item" && subjKind != "slice" {
		return format.Case{}, false, "unsupported_subject", nil
	}
	if ask.Choices == nil {
		return format.Case{}, false, "missing_choices", nil
	}
	question := trimBlank(ask.Question)
	if question == "" {
		return format.Case{}, false, "", fmt.Errorf("ask %s is missing question text", ask.FlagID)
	}

	var proposalParts, amendmentParts int
	for _, part := range ask.Context {
		switch trimBlank(part.ID) {
		case "proposal":
			proposalParts++
		case "amendment":
			amendmentParts++
		}
	}
	if proposalParts > 1 || amendmentParts > 1 || (proposalParts > 0 && amendmentParts > 0) {
		return format.Case{}, false, "", fmt.Errorf("ask %s carries ambiguous proposal context parts", ask.FlagID)
	}
	partKind := ""
	if proposalParts == 1 {
		partKind = "plan"
	} else if amendmentParts == 1 {
		partKind = "amend"
	}
	rawExplicitKind := trimBlank(ask.ProposalKind)
	explicitKind := ""
	switch rawExplicitKind {
	case "":
	case "plan":
		explicitKind = "plan"
	case "amendment", "amend":
		explicitKind = "amend"
	default:
		return format.Case{}, false, "", fmt.Errorf("ask %s has unsupported proposal_kind %q", ask.FlagID, ask.ProposalKind)
	}
	if explicitKind != "" && partKind != "" && explicitKind != partKind {
		return format.Case{}, false, "", fmt.Errorf("ask %s proposal_kind %q contradicts context part %q", ask.FlagID, rawExplicitKind, partKind)
	}
	resolvedPropKind := explicitKind
	if resolvedPropKind == "" {
		resolvedPropKind = partKind
	}

	var caseID, caseRev, decisionKind, askedAt string
	var options []format.Option

	if ask.ProposalSeq > 0 {
		if resolvedPropKind == "" {
			return format.Case{}, false, "", fmt.Errorf("proposal ask %s (proposal_seq=%d) is missing plan or amendment identity", ask.FlagID, ask.ProposalSeq)
		}
		itemID := trimBlank(ask.ItemID)
		if itemID == "" && subjKind == "item" {
			itemID = trimBlank(ask.Subject.ID)
		}
		if itemID == "" {
			return format.Case{}, false, "", fmt.Errorf("proposal ask %s is missing item_id", ask.FlagID)
		}
		askedAt = trimBlank(ask.ProposalAt)
		if askedAt == "" {
			return format.Case{}, false, "", fmt.Errorf("proposal ask %s is missing proposal_at", ask.FlagID)
		}
		if _, err := format.ParseRFC3339DateTime(askedAt); err != nil {
			return format.Case{}, false, "", fmt.Errorf("proposal ask %s has invalid proposal_at: %w", ask.FlagID, err)
		}
		hostChoices := *ask.Choices
		if len(hostChoices) == 0 {
			return format.Case{}, false, "unsupported_choices", nil
		}
		seenOpt := map[string]bool{}
		for _, ch := range hostChoices {
			opt, ok := mapHostProposalChoice(ch)
			if !ok || seenOpt[opt.ID] {
				return format.Case{}, false, "unsupported_choices", nil
			}
			seenOpt[opt.ID] = true
			options = append(options, opt)
		}
		caseID = resolvedPropKind + "-" + slug.safeSlug(itemID)
		caseRev = fmt.Sprintf("seq-%d", ask.ProposalSeq)
		decisionKind = "plan_approval"
	} else {
		if resolvedPropKind != "" {
			return format.Case{}, false, "", fmt.Errorf("ask %s carries %s context without proposal_seq", ask.FlagID, resolvedPropKind)
		}
		if ask.RaisedSeq <= 0 {
			return format.Case{}, false, "", fmt.Errorf("ask %s has non-positive raised_seq %d", ask.FlagID, ask.RaisedSeq)
		}
		askedAt = trimBlank(ask.RaisedAt)
		if askedAt == "" {
			return format.Case{}, false, "", fmt.Errorf("ask %s is missing raised_at", ask.FlagID)
		}
		if _, err := format.ParseRFC3339DateTime(askedAt); err != nil {
			return format.Case{}, false, "", fmt.Errorf("ask %s has invalid raised_at: %w", ask.FlagID, err)
		}
		if len(*ask.Choices) > 0 {
			return format.Case{}, false, "unsupported_choices", nil
		}
		kindSlug := trimBlank(ask.Kind)
		if kindSlug == "" {
			return format.Case{}, false, "", fmt.Errorf("ask %s is missing kind", ask.FlagID)
		}
		caseID = "ask-" + slug.safeSlug(ask.FlagID)
		caseRev = fmt.Sprintf("seq-%d", ask.RaisedSeq)
		decisionKind = "ask_" + slug.safeSlug(kindSlug)
	}

	evidence := buildAdvisorCaseEvidence(ask, slug)
	c := format.Case{
		SchemaVersion: format.SchemaVersionV1,
		ID:            caseID,
		Revision:      caseRev,
		DecisionKind:  decisionKind,
		Question:      question,
		Scope:         scope,
		AskedAt:       askedAt,
		Options:       options,
		Evidence:      evidence,
	}
	rawCase, err := json.Marshal(c)
	if err != nil {
		return format.Case{}, false, "", err
	}
	parsed, err := format.ParseCase(rawCase)
	if err != nil {
		return format.Case{}, false, "", fmt.Errorf("validate built case for ask %s: %w", ask.FlagID, err)
	}
	return parsed, true, "", nil
}

func mapHostProposalChoice(ch AdvisorChoice) (format.Option, bool) {
	switch trimBlank(ch.ID) {
	case "approve":
		label := trimBlank(ch.Label)
		if label == "" {
			label = "Approve plan"
		}
		return format.Option{ID: "approve", Label: label}, true
	case "send-back":
		label := trimBlank(ch.Label)
		if label == "" {
			label = "Send plan back"
		}
		return format.Option{ID: "send_back", Label: label}, true
	default:
		return format.Option{}, false
	}
}

func mapDramaturgOptionToHostChoice(optionID string) string {
	if optionID == "send_back" {
		return "send-back"
	}
	return optionID
}

func buildAdvisorCaseEvidence(ask AdvisorAsk, slug digester) []format.Evidence {
	partsByID := make(map[string]AdvisorPart, len(ask.Context))
	var extraParts []AdvisorPart
	for _, part := range ask.Context {
		id := trimBlank(part.ID)
		switch id {
		case "item", "details", "criteria", "slice", "proposal", "amendment", "send_backs", "wait", "slice_wait":
			partsByID[id] = part
		default:
			if id != "" && !part.Missing {
				extraParts = append(extraParts, part)
			}
		}
	}

	var evidence []format.Evidence

	if ev, ok := buildAdvisorItemEvidence(ask, partsByID, slug); ok {
		evidence = append(evidence, ev)
	}
	if part, has := partsByID["proposal"]; has && !part.Missing {
		if ev, ok := buildAdvisorProposalEvidence(ask, part, false, slug); ok {
			evidence = append(evidence, ev)
		}
	}
	if part, has := partsByID["amendment"]; has && !part.Missing {
		if ev, ok := buildAdvisorProposalEvidence(ask, part, true, slug); ok {
			evidence = append(evidence, ev)
		}
	}
	if ev, ok := buildAdvisorSliceEvidence(ask, partsByID, slug); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildAdvisorReviewRefEvidence(ask, slug); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildAdvisorDeployRefEvidence(ask, slug); ok {
		evidence = append(evidence, ev)
	}
	if part, has := partsByID["send_backs"]; has && !part.Missing {
		if ev, ok := buildAdvisorHistoryEvidence(ask, part, slug); ok {
			evidence = append(evidence, ev)
		}
	}
	if ev, ok := buildAdvisorWaitEvidence(ask, partsByID["wait"], partsByID["slice_wait"], slug); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildAdvisorRelatedEvidence(ask, slug); ok {
		evidence = append(evidence, ev)
	}
	usedIDs := make(map[string]bool, len(evidence)+len(extraParts)+1)
	for _, ev := range evidence {
		usedIDs[ev.ID] = true
	}
	for _, part := range extraParts {
		summary := renderRawAdvisorPart(part)
		if summary == "" {
			continue
		}
		baseID := slug.safeSlug(part.ID)
		id := baseID
		for n := 2; usedIDs[id]; n++ {
			id = fmt.Sprintf("%s-%d", baseID, n)
		}
		usedIDs[id] = true
		label := trimBlank(part.Label)
		if label == "" {
			label = id
		}
		evidence = append(evidence, format.Evidence{
			ID:      id,
			Label:   label,
			Ref:     fmt.Sprintf("urn:metronome:ask:%s:%s", slug.safeSlug(ask.FlagID), id),
			Summary: summary,
		})
	}
	if len(evidence) == 0 {
		subjID := trimBlank(ask.Subject.ID)
		if subjID == "" {
			subjID = ask.FlagID
		}
		evidence = append(evidence, format.Evidence{
			ID:      "subject",
			Label:   "Tracked subject",
			Ref:     fmt.Sprintf("urn:metronome:%s:%s", slug.safeSlug(ask.Subject.Kind), slug.safeSlug(subjID)),
			Summary: fmt.Sprintf("Subject: %s %s", trimBlank(ask.Subject.Kind), subjID),
		})
	}
	return evidence
}

func renderRawAdvisorPart(part AdvisorPart) string {
	if data := bytes.TrimSpace(part.Data); len(data) > 0 {
		if part.Truncated && trimBlank(part.ID) == "answered_asks" && data[0] == '[' {
			return string(data) + "\n[shortened: host omitted older answers]"
		}
		if part.Truncated {
			return string(data) + "\n[shortened: host omitted content]"
		}
		return string(data)
	}
	if trimBlank(part.Text) == "" {
		return ""
	}
	body := strings.TrimSpace(part.Text)
	if part.Truncated {
		body += "\n[shortened: truncated at 8192 bytes by host]"
	}
	return body
}

func renderCriteriaPartLines(part AdvisorPart, heading string) []string {
	if part.Missing {
		return nil
	}
	if !part.Truncated && len(bytes.TrimSpace(part.Data)) > 0 {
		var list []string
		if err := json.Unmarshal(part.Data, &list); err == nil {
			cleaned := cleanList(list)
			if len(cleaned) == 0 {
				return nil
			}
			lines := []string{heading + ":"}
			for _, item := range cleaned {
				lines = append(lines, "- "+item)
			}
			return lines
		}
	}
	raw := renderRawAdvisorPart(part)
	if raw == "" {
		return nil
	}
	return []string{heading + ":\n" + raw}
}

func buildAdvisorItemEvidence(ask AdvisorAsk, parts map[string]AdvisorPart, slug digester) (format.Evidence, bool) {
	var lines []string
	itemRef := ""
	itemID := trimBlank(ask.ItemID)

	if itemPart, has := parts["item"]; has && !itemPart.Missing {
		var parsed struct {
			ID     string   `json:"id"`
			Ref    string   `json:"ref"`
			Title  string   `json:"title"`
			Intent string   `json:"intent"`
			Status string   `json:"status"`
			Tier   int      `json:"tier"`
			Labels []string `json:"labels"`
		}
		if !itemPart.Truncated && len(bytes.TrimSpace(itemPart.Data)) > 0 && json.Unmarshal(itemPart.Data, &parsed) == nil {
			if trimBlank(parsed.ID) != "" {
				itemID = trimBlank(parsed.ID)
			}
			itemRef = trimBlank(parsed.Ref)
			if trimBlank(parsed.Title) != "" {
				lines = append(lines, fmt.Sprintf("Item %s: %s", itemID, trimBlank(parsed.Title)))
			} else if itemID != "" {
				lines = append(lines, "Item "+itemID)
			}
			if trimBlank(parsed.Status) != "" {
				lines = append(lines, fmt.Sprintf("Status: %s (tier %d)", trimBlank(parsed.Status), parsed.Tier))
			} else {
				lines = append(lines, fmt.Sprintf("Tier: %d", parsed.Tier))
			}
			if itemRef != "" {
				lines = append(lines, "Ref: "+itemRef)
			}
			if trimBlank(parsed.Intent) != "" {
				lines = append(lines, "Intent: "+trimBlank(parsed.Intent))
			}
			if labels := cleanList(parsed.Labels); len(labels) > 0 {
				lines = append(lines, "Labels: "+strings.Join(labels, ", "))
			}
		} else if raw := renderRawAdvisorPart(itemPart); raw != "" {
			lines = append(lines, "Item:\n"+raw)
		}
	}

	if detailsPart, has := parts["details"]; has && !detailsPart.Missing {
		if raw := renderRawAdvisorPart(detailsPart); raw != "" {
			lines = append(lines, "Details: "+raw)
		}
	}

	if trimBlank(ask.Subject.Kind) == "item" {
		if critPart, has := parts["criteria"]; has && !critPart.Missing {
			heading := "Acceptance criteria"
			if ask.CriteriaRevision > 0 {
				heading = fmt.Sprintf("Acceptance criteria (revision %d)", ask.CriteriaRevision)
			}
			lines = append(lines, renderCriteriaPartLines(critPart, heading)...)
		}
	}

	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	ref := fmt.Sprintf("urn:metronome:item:%s", slug.safeSlug(itemID))
	if itemRef != "" && (strings.HasPrefix(itemRef, "https://") || strings.HasPrefix(itemRef, "http://")) &&
		!strings.ContainsFunc(itemRef, unicode.IsSpace) && !strings.ContainsFunc(itemRef, unicode.IsControl) {
		ref = itemRef
	}
	return format.Evidence{
		ID:      "item",
		Label:   "Work item",
		Ref:     ref,
		Summary: strings.Join(lines, "\n"),
	}, true
}

func advisorDecisionSummary(d planDecisionPayload, answer, answeredAt string) string {
	line := fmt.Sprintf("Decision %q assumed=%q", d.Question, d.Assumed)
	if trimBlank(answer) != "" {
		line += fmt.Sprintf(" answer=%q", answer)
	}
	if at := trimBlank(answeredAt); at != "" {
		line += fmt.Sprintf(" answered_at=%q", at)
	}
	if len(d.Options) > 0 {
		line += fmt.Sprintf(" options=%q", d.Options)
	}
	if len(d.Affects) > 0 {
		line += fmt.Sprintf(" affects=%v", d.Affects)
	}
	return line
}

func buildAdvisorProposalEvidence(ask AdvisorAsk, part AdvisorPart, isAmend bool, slug digester) (format.Evidence, bool) {
	type proposalSlice struct {
		Title            string                `json:"title"`
		Repo             string                `json:"repo"`
		Criteria         []string              `json:"criteria"`
		Approvers        int                   `json:"approvers"`
		Notes            string                `json:"notes"`
		After            []int                 `json:"after"`
		AfterItems       []string              `json:"after_items"`
		AssumedDecisions []planDecisionPayload `json:"assumed_decisions"`
		Release          bool                  `json:"release"`
	}
	formatSlice := func(idx int, sl proposalSlice) string {
		var b strings.Builder
		fmt.Fprintf(&b, "%d. %s", idx, trimBlank(sl.Title))
		if repo := trimBlank(sl.Repo); repo != "" {
			fmt.Fprintf(&b, " [%s]", repo)
		}
		if sl.Approvers > 0 {
			fmt.Fprintf(&b, " (approvers: %d)", sl.Approvers)
		}
		if sl.Release {
			b.WriteString(" (release)")
		}
		if len(sl.After) > 0 {
			b.WriteString(fmt.Sprintf(" (after slices: %v)", sl.After))
		}
		if afterItems := cleanList(sl.AfterItems); len(afterItems) > 0 {
			b.WriteString(" (after items: " + strings.Join(afterItems, ", ") + ")")
		}
		if notes := trimBlank(sl.Notes); notes != "" {
			b.WriteString("\n   Notes: " + notes)
		}
		for _, decision := range sl.AssumedDecisions {
			b.WriteString("\n   " + advisorDecisionSummary(decision, "", ""))
		}
		for _, c := range cleanList(sl.Criteria) {
			b.WriteString("\n   - " + c)
		}
		return b.String()
	}

	var lines []string
	label := "Proposed plan"
	if isAmend {
		label = "Proposed plan amendment"
		var parsed struct {
			Affected []int `json:"affected"`
			Changes  []struct {
				Decision int    `json:"decision"`
				Previous string `json:"previous"`
				Answer   string `json:"answer"`
			} `json:"changes"`
			Patch  []proposalSlice `json:"patch"`
			Reason string          `json:"reason"`
		}
		if !part.Truncated && len(bytes.TrimSpace(part.Data)) > 0 && json.Unmarshal(part.Data, &parsed) == nil {
			lines = append(lines, fmt.Sprintf("Amendment revision seq-%d:", ask.ProposalSeq))
			if len(parsed.Affected) > 0 {
				lines = append(lines, fmt.Sprintf("Affected slice positions: %v", parsed.Affected))
			}
			for _, ch := range parsed.Changes {
				lines = append(lines, fmt.Sprintf("Decision %d changed: %q -> %q", ch.Decision, ch.Previous, ch.Answer))
			}
			if reason := trimBlank(parsed.Reason); reason != "" {
				lines = append(lines, "Earlier send-back reason: "+reason)
			}
			for i, sl := range parsed.Patch {
				lines = append(lines, formatSlice(i+1, sl))
			}
		} else if raw := renderRawAdvisorPart(part); raw != "" {
			lines = append(lines, fmt.Sprintf("Amendment revision seq-%d:\n%s", ask.ProposalSeq, raw))
		}
	} else {
		var slicesList []proposalSlice
		if !part.Truncated && len(bytes.TrimSpace(part.Data)) > 0 && json.Unmarshal(part.Data, &slicesList) == nil {
			lines = append(lines, fmt.Sprintf("Plan proposal revision seq-%d (%d slices):", ask.ProposalSeq, len(slicesList)))
			for i, sl := range slicesList {
				lines = append(lines, formatSlice(i+1, sl))
			}
		} else if raw := renderRawAdvisorPart(part); raw != "" {
			lines = append(lines, fmt.Sprintf("Plan proposal revision seq-%d:\n%s", ask.ProposalSeq, raw))
		}
	}

	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	return format.Evidence{
		ID:      "proposal",
		Label:   label,
		Ref:     fmt.Sprintf("urn:metronome:proposal:%s:%d", slug.safeSlug(ask.ItemID), ask.ProposalSeq),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorSliceEvidence(ask AdvisorAsk, parts map[string]AdvisorPart, slug digester) (format.Evidence, bool) {
	slicePart, has := parts["slice"]
	var lines []string
	sliceID := trimBlank(ask.SliceID)
	if has && !slicePart.Missing {
		var parsed struct {
			ID         string   `json:"id"`
			Title      string   `json:"title"`
			Repo       string   `json:"repo"`
			Status     string   `json:"status"`
			Criteria   []string `json:"criteria"`
			Approvers  int      `json:"approvers"`
			Notes      string   `json:"notes"`
			Position   int      `json:"position"`
			AfterItems []string `json:"after_items"`
			Decisions  []struct {
				planDecisionPayload
				Answer     string `json:"answer"`
				AnsweredAt string `json:"answered_at"`
			} `json:"decisions"`
		}
		if !slicePart.Truncated && len(bytes.TrimSpace(slicePart.Data)) > 0 && json.Unmarshal(slicePart.Data, &parsed) == nil {
			if trimBlank(parsed.ID) != "" {
				sliceID = trimBlank(parsed.ID)
			}
			lines = append(lines, fmt.Sprintf("Slice %s: %s", sliceID, trimBlank(parsed.Title)))
			if parsed.Position > 0 {
				lines = append(lines, fmt.Sprintf("Position: %d", parsed.Position))
			}
			if deps := cleanList(parsed.AfterItems); len(deps) > 0 {
				lines = append(lines, "After items: "+strings.Join(deps, ", "))
			}
			for _, decision := range parsed.Decisions {
				lines = append(lines, advisorDecisionSummary(decision.planDecisionPayload, decision.Answer, decision.AnsweredAt))
			}
			if trimBlank(parsed.Repo) != "" {
				lines = append(lines, "Repository: "+trimBlank(parsed.Repo))
			}
			if trimBlank(parsed.Status) != "" {
				lines = append(lines, fmt.Sprintf("Status: %s (approvers: %d)", trimBlank(parsed.Status), parsed.Approvers))
			}
			if trimBlank(parsed.Notes) != "" {
				lines = append(lines, "Notes: "+trimBlank(parsed.Notes))
			}
			if crit := cleanList(parsed.Criteria); len(crit) > 0 && trimBlank(ask.Subject.Kind) != "slice" {
				lines = append(lines, "Slice criteria:")
				for _, c := range crit {
					lines = append(lines, "- "+c)
				}
			}
		} else if raw := renderRawAdvisorPart(slicePart); raw != "" {
			lines = append(lines, "Slice:\n"+raw)
		}
	}
	if trimBlank(ask.Subject.Kind) == "slice" {
		if critPart, hasCrit := parts["criteria"]; hasCrit && !critPart.Missing {
			heading := "Slice acceptance criteria"
			if ask.CriteriaRevision > 0 {
				heading = fmt.Sprintf("Slice acceptance criteria (revision %d)", ask.CriteriaRevision)
			}
			lines = append(lines, renderCriteriaPartLines(critPart, heading)...)
		}
	}
	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	if sliceID == "" {
		sliceID = ask.Subject.ID
	}
	return format.Evidence{
		ID:      "slice",
		Label:   "Target slice",
		Ref:     fmt.Sprintf("urn:metronome:slice:%s", slug.safeSlug(sliceID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorReviewRefEvidence(ask AdvisorAsk, slug digester) (format.Evidence, bool) {
	var lines []string
	for _, ref := range ask.Refs {
		if trimBlank(ref.Kind) != "pull_request" {
			continue
		}
		desc := fmt.Sprintf("PR %s#%d", trimBlank(ref.Repo), ref.Number)
		if trimBlank(ref.State) != "" {
			desc += " (" + trimBlank(ref.State) + ")"
		}
		if checks := trimBlank(ref.Checks); checks != "" {
			desc += " checks=" + checks
		}
		if trimBlank(ref.HeadSHA) != "" {
			desc += " head=" + trimBlank(ref.HeadSHA)
		}
		if trimBlank(ref.MergeSHA) != "" {
			desc += " merge=" + trimBlank(ref.MergeSHA)
		}
		lines = append(lines, desc)
	}
	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	return format.Evidence{
		ID:      "review",
		Label:   "Linked pull requests",
		Ref:     fmt.Sprintf("urn:metronome:review:%s", slug.safeSlug(ask.FlagID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorDeployRefEvidence(ask AdvisorAsk, slug digester) (format.Evidence, bool) {
	var lines []string
	for _, ref := range ask.Refs {
		if trimBlank(ref.Kind) != "deploy" {
			continue
		}
		var parts []string
		if trimBlank(ref.State) != "" {
			parts = append(parts, "state="+trimBlank(ref.State))
		}
		if trimBlank(ref.Line) != "" {
			parts = append(parts, trimBlank(ref.Line))
		}
		if len(parts) > 0 {
			lines = append(lines, "Deploy: "+strings.Join(parts, " — "))
		}
	}
	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	return format.Evidence{
		ID:      "deploy",
		Label:   "Deploy status",
		Ref:     fmt.Sprintf("urn:metronome:deploy:%s", slug.safeSlug(ask.FlagID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorHistoryEvidence(ask AdvisorAsk, part AdvisorPart, slug digester) (format.Evidence, bool) {
	var backs []struct {
		Revision int64  `json:"revision"`
		Kind     string `json:"kind"`
		Reason   string `json:"reason"`
		At       string `json:"at"`
	}
	var lines []string
	if !part.Truncated && len(bytes.TrimSpace(part.Data)) > 0 && json.Unmarshal(part.Data, &backs) == nil {
		for _, sb := range backs {
			line := fmt.Sprintf("- %s", trimBlank(sb.Kind))
			if sb.Revision > 0 {
				line += fmt.Sprintf(" (seq-%d)", sb.Revision)
			}
			if trimBlank(sb.At) != "" {
				line += " at " + trimBlank(sb.At)
			}
			if trimBlank(sb.Reason) != "" {
				line += ": " + trimBlank(sb.Reason)
			}
			lines = append(lines, line)
		}
	} else if raw := renderRawAdvisorPart(part); raw != "" {
		lines = append(lines, raw)
	}
	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	return format.Evidence{
		ID:      "history",
		Label:   "Earlier send-backs",
		Ref:     fmt.Sprintf("urn:metronome:history:%s", slug.safeSlug(ask.ItemID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorWaitEvidence(ask AdvisorAsk, itemWait, sliceWait AdvisorPart, slug digester) (format.Evidence, bool) {
	renderOneWait := func(prefix string, part AdvisorPart) string {
		if trimBlank(part.ID) == "" || part.Missing {
			return ""
		}
		var parsed struct {
			Reason    string `json:"reason"`
			Since     string `json:"since"`
			RevisitAt string `json:"revisit_at"`
		}
		if !part.Truncated && len(bytes.TrimSpace(part.Data)) > 0 && json.Unmarshal(part.Data, &parsed) == nil {
			var pieces []string
			if trimBlank(parsed.Since) != "" {
				pieces = append(pieces, "since "+trimBlank(parsed.Since))
			}
			if trimBlank(parsed.RevisitAt) != "" {
				pieces = append(pieces, "revisit_at "+trimBlank(parsed.RevisitAt))
			}
			if trimBlank(parsed.Reason) != "" {
				pieces = append(pieces, "reason: "+trimBlank(parsed.Reason))
			}
			if len(pieces) > 0 {
				return prefix + ": " + strings.Join(pieces, ", ")
			}
			return ""
		}
		raw := renderRawAdvisorPart(part)
		if trimBlank(raw) == "" {
			return ""
		}
		return prefix + ": " + raw
	}
	var lines []string
	if line := renderOneWait("Recorded item wait", itemWait); line != "" {
		lines = append(lines, line)
	}
	if line := renderOneWait("Recorded slice wait", sliceWait); line != "" {
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return format.Evidence{}, false
	}
	return format.Evidence{
		ID:      "wait",
		Label:   "Recorded wait",
		Ref:     fmt.Sprintf("urn:metronome:wait:%s", slug.safeSlug(ask.FlagID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func buildAdvisorRelatedEvidence(ask AdvisorAsk, slug digester) (format.Evidence, bool) {
	if len(ask.Related) == 0 && !ask.RelatedTruncated {
		return format.Evidence{}, false
	}
	lines := make([]string, 0, len(ask.Related))
	for _, rel := range ask.Related {
		itemID := trimBlank(rel.ItemID)
		ref := trimBlank(rel.Ref)
		var line string
		switch {
		case itemID != "" && ref != "":
			line = fmt.Sprintf("- %s (ref %s)", itemID, ref)
		case itemID != "":
			line = "- " + itemID
		case ref != "":
			line = "- unresolved ref " + ref
		default:
			line = "- related dependency"
		}
		if id := trimBlank(rel.SliceID); id != "" {
			line += " (slice " + id + ")"
		}
		if trimBlank(rel.Title) != "" {
			line += ": " + trimBlank(rel.Title)
		}
		if trimBlank(rel.Status) != "" {
			line += " [" + trimBlank(rel.Status) + "]"
		}
		if status := trimBlank(rel.SliceStatus); status != "" {
			line += " (slice status=" + status + ")"
		}
		if trimBlank(rel.Relation) != "" {
			line += " (" + trimBlank(rel.Relation) + ")"
		}
		if trimBlank(rel.Reason) != "" {
			line += " — reason: " + trimBlank(rel.Reason)
		}
		lines = append(lines, line)
	}
	if ask.RelatedTruncated {
		lines = append(lines, "[shortened: host omitted dependents or siblings]")
	}
	return format.Evidence{
		ID:      "related-items",
		Label:   "Related items",
		Ref:     fmt.Sprintf("urn:metronome:related:%s", slug.safeSlug(ask.FlagID)),
		Summary: strings.Join(lines, "\n"),
	}, true
}

func sanitizeAdvisorText(field, raw string, singleLine bool) (string, error) {
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("advisor %s is not valid UTF-8", field)
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	if singleLine {
		normalized = strings.NewReplacer("\n", " ", "\t", " ").Replace(normalized)
	}
	if strings.ContainsFunc(normalized, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) {
		return "", fmt.Errorf("advisor %s contains disallowed control characters", field)
	}
	if metronomeRunTokenPattern.MatchString(normalized) {
		return "", fmt.Errorf("advisor %s contains a run credential", field)
	}
	return strings.TrimSpace(normalized), nil
}

func clipAdvisorText(text string, maxRunes, maxBytes int) string {
	if maxRunes <= 0 || maxBytes <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes && len(text) <= maxBytes {
		return text
	}
	const ellipsis = "..."
	if maxRunes <= 3 || maxBytes <= 3 {
		out := string(runes[:min(len(runes), maxRunes)])
		for len(out) > maxBytes && len(out) > 0 {
			_, sz := utf8.DecodeLastRuneInString(out)
			out = out[:len(out)-sz]
		}
		return out
	}
	limitRunes := min(len(runes), maxRunes-3)
	prefix := string(runes[:limitRunes])
	for len(prefix)+len(ellipsis) > maxBytes && len(prefix) > 0 {
		_, sz := utf8.DecodeLastRuneInString(prefix)
		prefix = prefix[:len(prefix)-sz]
	}
	return strings.TrimRightFunc(prefix, unicode.IsSpace) + ellipsis
}

func formatAdvisorReply(item preparedAsk, book playbook.Book, att attachment.Attachment) (AdvisorReply, error) {
	ask := item.ask
	normLimits, err := normalizeAdvisorLimits(item.batch.Limits)
	if err != nil {
		return AdvisorReply{}, err
	}
	if err := validateAdvisorToken(ask.Token); err != nil {
		return AdvisorReply{}, err
	}
	if item.token == "" || ask.Token != item.token {
		return AdvisorReply{}, fmt.Errorf("ask %s revision token does not match assessed token", ask.FlagID)
	}
	if trimBlank(ask.FlagID) == "" {
		return AdvisorReply{}, errors.New("ask flag_id is required")
	}
	if ask.Choices == nil {
		return AdvisorReply{}, errors.New("ask choices list is required")
	}
	currentCase, eligible, skipReason, err := BuildAdvisorCase(item.batch, ask)
	if err != nil {
		return AdvisorReply{}, err
	}
	if !eligible {
		return AdvisorReply{}, fmt.Errorf("ask %s is not eligible for advice (%s)", ask.FlagID, skipReason)
	}
	if err := att.CheckCurrent(currentCase, book, ask.Owner); err != nil {
		return AdvisorReply{}, fmt.Errorf("attachment is not current for ask %s: %w", ask.FlagID, err)
	}

	advice := att.Advice
	confidence := trimBlank(advice.Confidence)
	if confidence != "low" && confidence != "medium" && confidence != "high" {
		return AdvisorReply{}, fmt.Errorf("unsupported confidence category %q", advice.Confidence)
	}

	reason, err := sanitizeAdvisorText("reason", advice.Reason, false)
	if err != nil {
		return AdvisorReply{}, err
	}
	if reason == "" {
		return AdvisorReply{}, errors.New("recommendation reason must not be blank")
	}

	var sanitizedFacts []string
	for _, fact := range advice.MissingFacts {
		cleanedFact, err := sanitizeAdvisorText("missing_fact", fact, true)
		if err != nil {
			return AdvisorReply{}, err
		}
		if cleanedFact != "" {
			sanitizedFacts = append(sanitizedFacts, cleanedFact)
		}
	}

	reply := AdvisorReply{
		FlagID:     trimBlank(ask.FlagID),
		Token:      ask.Token,
		Confidence: confidence,
	}

	structured := normLimits.acceptsQuestions()
	if structured {
		questions, err := advisorQuestions(advice.OwnerQuestions, normLimits)
		if err != nil {
			return AdvisorReply{}, err
		}
		reply.Questions = questions
	}

	switch advice.Verdict {
	case "abstain":
		reply.Abstain = true
		reply.MissingFacts = advisorMissingFacts(sanitizedFacts, normLimits)
		reply.Reason = clipAdvisorText(reason, normLimits.MaxReasonRunes, maxMetronomeNoteBytes)

	case "recommend":
		if len(currentCase.Options) > 0 {
			hostChoice := mapDramaturgOptionToHostChoice(advice.RecommendedOption)
			allowed := false
			for _, ch := range *ask.Choices {
				if trimBlank(ch.ID) == hostChoice {
					allowed = true
					break
				}
			}
			if !allowed {
				return AdvisorReply{}, fmt.Errorf("recommended choice %q is not accepted by ask %s", hostChoice, ask.FlagID)
			}
			reply.Choice = hostChoice
		} else {
			if len(*ask.Choices) > 0 {
				return AdvisorReply{}, fmt.Errorf("free-text recommendation cannot answer fixed-choice ask %s", ask.FlagID)
			}
			answer, err := sanitizeAdvisorText("answer", advice.RecommendedAnswer, false)
			if err != nil {
				return AdvisorReply{}, err
			}
			if answer == "" {
				return AdvisorReply{}, errors.New("recommended answer must not be blank")
			}
			if utf8.RuneCountInString(answer) > normLimits.MaxAnswerRunes || len(answer) > maxMetronomeNoteBytes {
				return AdvisorReply{}, fmt.Errorf("recommended answer exceeds host limit (%d runes / %d bytes)", normLimits.MaxAnswerRunes, maxMetronomeNoteBytes)
			}
			reply.Answer = answer
		}
		if structured {
			reply.MissingFacts = advisorMissingFacts(sanitizedFacts, normLimits)
		} else if len(sanitizedFacts) > 0 {
			reason = reason + " (Noted gaps: " + strings.Join(sanitizedFacts, "; ") + ")"
		}
		reply.Reason = clipAdvisorText(reason, normLimits.MaxReasonRunes, maxMetronomeNoteBytes)

	default:
		return AdvisorReply{}, fmt.Errorf("unsupported advice verdict %q", advice.Verdict)
	}

	integrityDoc := advisorIntegrityDoc{
		SchemaVersion:   attachment.SchemaVersion,
		Scope:           att.Scope,
		CaseID:          advice.CaseID,
		CaseRevision:    advice.CaseRevision,
		DecisionKind:    att.DecisionKind,
		RecipientDigest: att.RecipientDigest,
		AssessedAt:      att.AssessedAt,
		RunID:           att.RunID,
		CaseDigest:      att.CaseDigest,
		InputDigest:     att.InputDigest,
		PlaybookDigest:  att.PlaybookDigest,
		AdviceID:        record.Opaque(advice.ID),
	}
	integrityBytes, err := json.Marshal(integrityDoc)
	if err != nil {
		return AdvisorReply{}, err
	}
	integrityStr, err := sanitizeAdvisorText("integrity", string(integrityBytes), true)
	if err != nil {
		return AdvisorReply{}, err
	}
	if len(integrityStr) > normLimits.MaxIntegrityBytes {
		return AdvisorReply{}, fmt.Errorf("integrity document (%d bytes) exceeds max_integrity_bytes (%d)", len(integrityStr), normLimits.MaxIntegrityBytes)
	}
	reply.Integrity = integrityStr
	return reply, nil
}

func advisorMissingFacts(facts []string, lim AdvisorReplyLimits) []string {
	if len(facts) == 0 {
		return nil
	}
	kept := make([]string, 0, min(len(facts), lim.MaxMissingFacts))
	for _, fact := range facts[:min(len(facts), lim.MaxMissingFacts)] {
		kept = append(kept, clipAdvisorText(fact, lim.MaxMissingFactRunes, maxMetronomeNoteBytes))
	}
	return kept
}

func advisorQuestions(asked []format.OwnerQuestion, lim AdvisorReplyLimits) ([]AdvisorQuestion, error) {
	var kept []AdvisorQuestion
	for _, q := range asked {
		if len(kept) == lim.MaxQuestions {
			break
		}
		owner, err := sanitizeAdvisorText("question owner", q.Owner, true)
		if err != nil {
			return nil, err
		}
		question, err := sanitizeAdvisorText("question", q.Question, false)
		if err != nil {
			return nil, err
		}
		blocker, err := sanitizeAdvisorText("question blocker", q.BlockerKey, true)
		if err != nil {
			return nil, err
		}
		if owner == "" || question == "" || !fitsAdvisorKey(owner, lim) {
			continue
		}
		if !fitsAdvisorKey(blocker, lim) {
			blocker = ""
		}
		kept = append(kept, AdvisorQuestion{
			Owner:    owner,
			Question: clipAdvisorText(question, lim.MaxQuestionRunes, maxMetronomeNoteBytes),
			Blocker:  blocker,
		})
	}
	return kept, nil
}

func fitsAdvisorKey(key string, lim AdvisorReplyLimits) bool {
	return utf8.RuneCountInString(key) <= lim.MaxQuestionKeyRunes && len(key) <= maxMetronomeNoteBytes
}

func sameExistingFile(pathA, pathB string) bool {
	infoA, errA := os.Stat(pathA)
	if errA != nil {
		return false
	}
	infoB, errB := os.Stat(pathB)
	if errB != nil {
		return false
	}
	return os.SameFile(infoA, infoB)
}

func isWithinExistingDirInode(dirInfo os.FileInfo, targetPath string) bool {
	cur, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return false
	}
	for {
		if info, err := os.Stat(cur); err == nil && os.SameFile(dirInfo, info) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func validateAdvisePaths(rawAttachmentsDir, playbookPath, explicitRecordPath, effectiveRecordPath string, recordEnabled bool) (string, error) {
	cleanPlaybook := trimBlank(playbookPath)
	var recordCandidates []string
	if cleanExplicit := trimBlank(explicitRecordPath); cleanExplicit != "" {
		recordCandidates = append(recordCandidates, cleanExplicit)
	}
	if recordEnabled {
		if cleanEffective := trimBlank(effectiveRecordPath); cleanEffective != "" && !slices.Contains(recordCandidates, cleanEffective) {
			recordCandidates = append(recordCandidates, cleanEffective)
		}
	}

	if cleanPlaybook != "" && len(recordCandidates) > 0 {
		resolvedPlaybook, err := resolveComparablePath(cleanPlaybook)
		if err != nil {
			return "", err
		}
		for _, recPath := range recordCandidates {
			resolvedRec, err := resolveComparablePath(recPath)
			if err != nil {
				return "", err
			}
			if resolvedPlaybook == resolvedRec || sameExistingFile(cleanPlaybook, recPath) {
				return "", errors.New("record file must not be the same file as playbook")
			}
		}
	}

	if rawAttachmentsDir == "" {
		return "", nil
	}
	trimmed := trimBlank(rawAttachmentsDir)
	if trimmed == "" {
		return "", errors.New("attachments directory path must not be blank")
	}
	cleanDir := filepath.Clean(trimmed)
	var existingDirInfo os.FileInfo
	if linfo, err := os.Lstat(cleanDir); err == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("attachments directory must not be a symbolic link")
		}
		if !linfo.IsDir() {
			return "", errors.New("attachments path exists and is not a directory")
		}
		existingDirInfo = linfo
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	resolvedDir, err := resolveComparablePath(cleanDir)
	if err != nil {
		return "", err
	}
	others := make([]string, 0, 1+len(recordCandidates))
	if cleanPlaybook != "" {
		others = append(others, cleanPlaybook)
	}
	others = append(others, recordCandidates...)
	for _, other := range others {
		resolvedOther, err := resolveComparablePath(other)
		if err != nil {
			return "", err
		}
		if resolvedDir == resolvedOther || isStrictlyWithinDir(resolvedDir, resolvedOther) {
			return "", errors.New("playbook and record paths must be outside attachments directory")
		}
		if existingDirInfo != nil && isWithinExistingDirInode(existingDirInfo, other) {
			return "", errors.New("playbook and record paths must be outside attachments directory")
		}
	}
	return cleanDir, nil
}

func encodeAdvisorEnvelope(ordered []AdvisorReply, maxReplyBytes int) ([]byte, error) {
	if ordered == nil {
		ordered = []AdvisorReply{}
	}
	envelope := struct {
		Recommendations []AdvisorReply `json:"recommendations"`
	}{
		Recommendations: ordered,
	}
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	encoded = append(encoded, '\n')
	if !utf8.Valid(encoded) {
		return nil, errors.New("encoded advisor reply is not valid UTF-8")
	}
	if len(encoded) > maxReplyBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds max_reply_bytes (%d)", errAdvisorReplyTooLarge, len(encoded), maxReplyBytes)
	}
	return encoded, nil
}

func encodeAdvisorEnvelopeWithinLimit(ordered []AdvisorReply, limits AdvisorReplyLimits) ([]byte, error) {
	encoded, err := encodeAdvisorEnvelope(ordered, limits.MaxReplyBytes)
	if !limits.acceptsQuestions() || !errors.Is(err, errAdvisorReplyTooLarge) {
		return encoded, err
	}
	trimmed := slices.Clone(ordered)
	for i := range trimmed {
		trimmed[i].Questions = nil
	}
	encoded, err = encodeAdvisorEnvelope(trimmed, limits.MaxReplyBytes)
	if !errors.Is(err, errAdvisorReplyTooLarge) {
		return encoded, err
	}
	for i := range trimmed {
		trimmed[i].MissingFacts = nil
	}
	return encodeAdvisorEnvelope(trimmed, limits.MaxReplyBytes)
}

func writeExclusiveArtifact(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".dramaturg-advise-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(tmpName, path); err == nil {
		return nil
	}
	excl, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := excl.Write(data); err != nil {
		_ = excl.Close()
		_ = os.Remove(path)
		return err
	}
	return excl.Close()
}

func advisorBudget(total time.Duration) (run, shutdown time.Duration) {
	reply := min(2*time.Second, total/10)
	available := total - reply
	shutdown = min(assess.MaxShutdownWait, available/2)
	return available - shutdown, shutdown
}

// AdviseBatch assesses every eligible ask in a Metronome v1 advisor batch.
// Metronome advances its delivery cursor for all asks in a chunk on exit 0 (never
// retrying omitted asks at that revision token), and on a non-zero exit before the
// host deadline binary-splits multi-ask chunks to advise healthy siblings, retries a
// lone failing ask once, and skips only a persistent single-ask failure.
func AdviseBatch(ctx context.Context, r io.Reader, w io.Writer, cfg AdviseConfig) error {
	batchStart := time.Now()
	if trimBlank(cfg.Runner) == "" {
		return errors.New("a runner command is required")
	}
	if w == nil {
		return errors.New("advisor output writer is required")
	}
	if cfg.Jobs < 0 {
		return errors.New("jobs must not be negative")
	}
	perAskTimeout := cfg.Timeout
	if perAskTimeout == 0 {
		perAskTimeout = defaultAdviseRunnerTimeout
	}
	if perAskTimeout < 0 {
		return errors.New("timeout must be greater than zero")
	}
	lookup := cfg.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	recordPath, recordEnabled, recordLocErr := record.Location(trimBlank(cfg.RecordPath), lookup)
	cleanAttachmentsDir, err := validateAdvisePaths(cfg.AttachmentsDir, cfg.PlaybookPath, cfg.RecordPath, recordPath, recordEnabled && recordLocErr == nil)
	if err != nil {
		return err
	}
	book, err := playbook.Load(trimBlank(cfg.PlaybookPath))
	if err != nil {
		return err
	}
	batch, err := ParseAdvisorBatch(r)
	if err != nil {
		return err
	}

	var prepared []preparedAsk
	for i, ask := range batch.Asks {
		c, eligible, reason, err := BuildAdvisorCase(batch, ask)
		if err != nil {
			return err
		}
		if !eligible {
			if cfg.Stderr != nil {
				fmt.Fprintf(cfg.Stderr, "dramaturg-metronome-advise: skipping ask %s (%s)\n", ask.FlagID, reason)
			}
			continue
		}
		prepared = append(prepared, preparedAsk{
			index: i,
			batch: batch,
			ask:   ask,
			token: ask.Token,
			orig:  c,
		})
	}

	if len(prepared) == 0 {
		encoded, err := encodeAdvisorEnvelope(nil, batch.Limits.MaxReplyBytes)
		if err != nil {
			return err
		}
		_, err = w.Write(encoded)
		return err
	}

	batchCtx := ctx
	runBudget, shutdownBudget := advisorBudget(time.Duration(batch.Limits.DeadlineSeconds) * time.Second)
	if runBudget > 0 {
		var cancelBatch context.CancelFunc
		batchCtx, cancelBatch = context.WithDeadline(ctx, batchStart.Add(runBudget))
		defer cancelBatch()
	}

	var recordMu sync.Mutex
	appendRunRecord := func(run record.Run) {
		if recordLocErr != nil {
			if cfg.Stderr != nil {
				recordMu.Lock()
				fmt.Fprintf(cfg.Stderr, "dramaturg-metronome-advise: run record not written: %v\n", recordLocErr)
				recordMu.Unlock()
			}
			return
		}
		if !recordEnabled {
			return
		}
		recordMu.Lock()
		defer recordMu.Unlock()
		if err := record.Append(recordPath, run); err != nil && cfg.Stderr != nil {
			fmt.Fprintf(cfg.Stderr, "dramaturg-metronome-advise: run record not written: %v\n", err)
		}
	}

	type completedAsk struct {
		reply    AdvisorReply
		stem     string
		caseJSON []byte
		attJSON  []byte
		runRec   record.Run
	}
	slug := advisorSlugger()
	contractDigest := assess.ContractDigest()
	completed := make([]*completedAsk, len(batch.Asks))

	runCtx, cancelRun := context.WithCancelCause(batchCtx)
	defer cancelRun(nil)

	jobs := max(1, cfg.Jobs)
	if jobs > len(prepared) {
		jobs = len(prepared)
	}
	queue := make(chan preparedAsk, len(prepared))
	for _, item := range prepared {
		queue <- item
	}
	close(queue)

	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	var stderrMu sync.Mutex
	recordFailure := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
			cancelRun(err)
		}
		errMu.Unlock()
	}

	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range queue {
				if err := runCtx.Err(); err != nil {
					cause := context.Cause(runCtx)
					if cause == nil {
						cause = err
					}
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, cause))
					return
				}
				startedWall := time.Now()
				startedClock := nowFn().UTC()
				runRec := record.Run{
					RunID:             record.NewRunID(),
					StartedAt:         startedClock.Format(time.RFC3339Nano),
					Command:           "advise",
					RunnerLabel:       cfg.RunnerLabel,
					ContractDigest:    contractDigest,
					CaseID:            item.orig.ID,
					CaseRevision:      item.orig.Revision,
					Scope:             item.orig.Scope,
					DecisionKind:      item.orig.DecisionKind,
					CaseSchemaVersion: item.orig.SchemaVersion,
				}

				if err := attachment.CheckStart(item.orig, item.ask.Owner, runRec.StartedAt); err != nil {
					runRec.Outcome = record.OutcomeInvalidCase
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, err))
					return
				}
				effective, err := book.Apply(item.orig, playbook.Live)
				if err != nil {
					runRec.Outcome = record.OutcomeInvalidCase
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, err))
					return
				}
				runRec.PlaybookIDs, runRec.PlaybookDigest = playbook.Identity(effective.Playbook)

				askTimeout := perAskTimeout
				if dl, ok := runCtx.Deadline(); ok {
					rem := time.Until(dl)
					if rem <= 0 {
						runRec.Outcome = record.OutcomeTimeout
						runRec.DurationMS = time.Since(startedWall).Milliseconds()
						appendRunRecord(runRec)
						recordFailure(fmt.Errorf("ask %s: batch deadline exceeded", item.ask.FlagID))
						return
					}
					if rem < askTimeout {
						askTimeout = rem
					}
				}

				workDir, err := os.MkdirTemp("", "dramaturg-advise-work-*")
				if err != nil {
					runRec.Outcome = record.OutcomeError
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: create runner work dir: %w", item.ask.FlagID, err))
					return
				}
				var runStderr bytes.Buffer
				var stderrSink io.Writer
				if cfg.Stderr != nil {
					stderrSink = &runStderr
				}
				res, err := assess.Run(runCtx, assess.Request{
					Case:           effective,
					Runner:         cfg.Runner,
					Timeout:        askTimeout,
					ShutdownBudget: shutdownBudget,
					PassEnv:        cfg.PassEnv,
					WorkDir:        workDir,
					Stderr:         stderrSink,
					LookupEnv:      lookup,
				})
				_ = os.RemoveAll(workDir)
				if cfg.Stderr != nil && runStderr.Len() > 0 {
					stderrMu.Lock()
					_, _ = cfg.Stderr.Write(runStderr.Bytes())
					stderrMu.Unlock()
				}
				runRec.RunnerInvoked = res.RunnerInvoked
				runRec.RunnerExitStatus = res.ExitStatus
				if res.Usage != nil {
					runRec.InputTokens = res.Usage.InputTokens
					runRec.OutputTokens = res.Usage.OutputTokens
					runRec.CostUSD = res.Usage.CostUSD
				}
				if err != nil {
					runRec.Outcome = classifyAssessError(err)
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, err))
					return
				}

				assessedAt := nowFn().UTC()
				if assessedAt.Before(startedClock) {
					assessedAt = startedClock
				}
				attBytes, err := attachment.Encode(item.orig, effective, res.Advice, item.ask.Owner, runRec.RunID, assessedAt)
				if err != nil {
					runRec.Outcome = record.OutcomeOutputFailed
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, err))
					return
				}
				att, err := attachment.Parse(attBytes)
				if err != nil {
					runRec.Outcome = record.OutcomeOutputFailed
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(fmt.Errorf("ask %s: %w", item.ask.FlagID, err))
					return
				}

				reply, err := formatAdvisorReply(item, book, att)
				if err != nil {
					runRec.Outcome = record.OutcomeInvalidAdvice
					runRec.DurationMS = time.Since(startedWall).Milliseconds()
					appendRunRecord(runRec)
					recordFailure(err)
					return
				}

				out := &completedAsk{
					reply: reply,
				}
				if cleanAttachmentsDir != "" {
					rawOrig, err := json.MarshalIndent(item.orig, "", "  ")
					if err != nil {
						runRec.Outcome = record.OutcomeOutputFailed
						runRec.DurationMS = time.Since(startedWall).Milliseconds()
						appendRunRecord(runRec)
						recordFailure(fmt.Errorf("encode archived case for ask %s: %w", item.ask.FlagID, err))
						return
					}
					out.stem = fmt.Sprintf("%s-%s-%s", slug.safeSlug(item.orig.ID), slug.safeSlug(item.orig.Revision), slug.safeSlug(runRec.RunID))
					out.caseJSON = append(rawOrig, '\n')
					out.attJSON = attBytes
				}

				runRec.Outcome = record.OutcomeAdvice
				runRec.AdviceValid = true
				runRec.AdviceID = res.Advice.ID
				runRec.AdviceSchemaVersion = res.Advice.SchemaVersion
				runRec.Verdict = res.Advice.Verdict
				runRec.Confidence = res.Advice.Confidence
				runRec.DurationMS = time.Since(startedWall).Milliseconds()
				out.runRec = runRec

				completed[item.index] = out
			}
		}()
	}
	wg.Wait()

	flushCompletedRecords := func(outcome string) {
		for _, entry := range completed {
			if entry == nil {
				continue
			}
			rec := entry.runRec
			rec.Outcome = outcome
			appendRunRecord(rec)
		}
	}

	if firstErr != nil {
		flushCompletedRecords(record.OutcomeOutputFailed)
		return firstErr
	}
	if err := runCtx.Err(); err != nil {
		flushCompletedRecords(record.OutcomeOutputFailed)
		if cause := context.Cause(runCtx); cause != nil {
			return cause
		}
		return err
	}

	ordered := make([]AdvisorReply, 0, len(prepared))
	for _, entry := range completed {
		if entry != nil {
			ordered = append(ordered, entry.reply)
		}
	}
	encoded, err := encodeAdvisorEnvelopeWithinLimit(ordered, batch.Limits)
	if err != nil {
		flushCompletedRecords(record.OutcomeOutputFailed)
		return err
	}

	var writtenPaths []string
	cleanupArchives := func() {
		for i := len(writtenPaths) - 1; i >= 0; i-- {
			_ = os.Remove(writtenPaths[i])
		}
	}
	if cleanAttachmentsDir != "" {
		for _, entry := range completed {
			if entry == nil {
				continue
			}
			casePath := filepath.Join(cleanAttachmentsDir, entry.stem+".case.json")
			if err := writeExclusiveArtifact(casePath, entry.caseJSON); err != nil {
				cleanupArchives()
				flushCompletedRecords(record.OutcomeOutputFailed)
				return fmt.Errorf("archive case snapshot %s: %w", entry.stem, err)
			}
			writtenPaths = append(writtenPaths, casePath)
			attPath := filepath.Join(cleanAttachmentsDir, entry.stem+".attachment.json")
			if err := writeExclusiveArtifact(attPath, entry.attJSON); err != nil {
				cleanupArchives()
				flushCompletedRecords(record.OutcomeOutputFailed)
				return fmt.Errorf("archive attachment %s: %w", entry.stem, err)
			}
			writtenPaths = append(writtenPaths, attPath)
		}
	}
	if _, err = w.Write(encoded); err != nil {
		cleanupArchives()
		flushCompletedRecords(record.OutcomeOutputFailed)
		return err
	}
	flushCompletedRecords(record.OutcomeAdvice)
	return nil
}

func classifyAssessError(err error) string {
	switch {
	case errors.Is(err, assess.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return record.OutcomeTimeout
	case errors.Is(err, assess.ErrRunnerFailed):
		return record.OutcomeRunnerFailed
	case errors.Is(err, assess.ErrNoAdvice):
		return record.OutcomeNoAdvice
	case errors.Is(err, assess.ErrInvalidAdvice):
		return record.OutcomeInvalidAdvice
	default:
		return record.OutcomeError
	}
}
