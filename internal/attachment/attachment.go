package attachment

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
	"github.com/playlist-tech/dramaturg/schemas"
)

const SchemaVersion = "v1"

type Attachment struct {
	SchemaVersion   string        `json:"schema_version"`
	Scope           string        `json:"scope"`
	DecisionKind    string        `json:"decision_kind"`
	RecipientDigest string        `json:"recipient_digest"`
	AssessedAt      string        `json:"assessed_at"`
	RunID           string        `json:"run_id"`
	CaseDigest      string        `json:"case_digest"`
	InputDigest     string        `json:"input_digest"`
	PlaybookIDs     []string      `json:"playbook_ids,omitempty"`
	PlaybookDigest  string        `json:"playbook_digest,omitempty"`
	Advice          format.Advice `json:"advice"`
}

var recipientKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidRecipient(key string) bool {
	return recipientKey.MatchString(key)
}

func MatchesRecipient(scope, key, binding string) bool {
	return ValidRecipient(key) && binding == digest([2]string{scope, key})
}

func CheckStart(c format.Case, recipient, startedAt string) error {
	if err := checkTarget(c, recipient); err != nil {
		return err
	}
	if order, err := format.CompareRFC3339(c.AskedAt, startedAt); err != nil || order > 0 {
		return errors.New("asked_at is after assessment start, check the clocks and retry")
	}
	return nil
}

func checkTarget(c format.Case, recipient string) error {
	if !ValidRecipient(recipient) || strings.TrimSpace(c.Scope) == "" || strings.ContainsAny(c.Scope, "*?") || c.AskedAt == "" {
		return errors.New("binding requires a recipient key, explicit scope and asked_at")
	}
	return nil
}

func Encode(original, effective format.Case, advice format.Advice, recipient, runID string, at time.Time) ([]byte, error) {
	if err := checkTarget(original, recipient); err != nil {
		return nil, err
	}
	ids, rules := playbook.Identity(effective.Playbook)
	a := Attachment{
		SchemaVersion:   SchemaVersion,
		Scope:           original.Scope,
		DecisionKind:    original.DecisionKind,
		RecipientDigest: digest([2]string{original.Scope, recipient}),
		AssessedAt:      at.UTC().Format(time.RFC3339Nano),
		RunID:           runID,
		CaseDigest:      digest(original),
		InputDigest:     digest(effective),
		PlaybookIDs:     ids,
		PlaybookDigest:  rules,
		Advice:          advice,
	}
	if a.CaseDigest != a.InputDigest {
		n := len(original.Playbook)
		if len(effective.Playbook) <= n || !slices.Equal(original.Playbook, effective.Playbook[:n]) {
			return nil, errors.New("effective case must preserve inline rules")
		}
		effective.Playbook = original.Playbook
		if digest(effective) != a.CaseDigest {
			return nil, errors.New("effective case must preserve the original question and evidence")
		}
	}
	data, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	parsed, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := parsed.CheckCase(original); err != nil {
		return nil, err
	}
	return data, nil
}

func digest[T format.Case | [2]string](value T) string {
	data, _ := json.Marshal(value)
	return record.Digest(data)
}

func Read(path string) (Attachment, error) {
	data, err := format.ReadBoundedFile(path)
	if err != nil {
		return Attachment{}, err
	}
	return Parse(data)
}

func Parse(data []byte) (Attachment, error) {
	var a Attachment
	if err := format.DecodeDocument(data, schemas.AttachmentSchemaJSON, &a); err != nil {
		return Attachment{}, err
	}
	return a, nil
}

func (a Attachment) CheckCase(c format.Case) error {
	if a.Scope != c.Scope || a.DecisionKind != c.DecisionKind || a.CaseDigest != digest(c) {
		return errors.New("attachment is for a different case snapshot")
	}
	if order, err := format.CompareRFC3339(c.AskedAt, a.AssessedAt); err != nil || order > 0 {
		return errors.New("attachment requires asked_at at or before assessed_at")
	}
	if a.CaseDigest == a.InputDigest {
		if !a.matchesRules(c) {
			return errors.New("attachment does not match inline rules")
		}
	} else if len(a.PlaybookIDs) <= len(c.Playbook) {
		return errors.New("attachment is missing applied rules")
	}
	return format.ValidateAdviceForCase(c, a.Advice)
}

func (a Attachment) CheckCurrent(c format.Case, book playbook.Book, recipient string) error {
	if err := checkTarget(c, recipient); err != nil {
		return err
	}
	if !MatchesRecipient(c.Scope, recipient, a.RecipientDigest) {
		return errors.New("attachment recipient changed")
	}
	if err := a.CheckCase(c); err != nil {
		return err
	}
	effective, err := book.Apply(c, playbook.Live)
	if err != nil {
		return err
	}
	if a.InputDigest != digest(effective) || !a.matchesRules(effective) {
		return errors.New("attachment assessment input changed")
	}
	return nil
}

func (a Attachment) matchesRules(c format.Case) bool {
	ids, rules := playbook.Identity(c.Playbook)
	return slices.Equal(ids, a.PlaybookIDs) && rules == a.PlaybookDigest
}
