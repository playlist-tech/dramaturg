package metronome

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/lessons"
)

const maxStatedReasonRunes = 4000

type ReasonsSummary struct {
	Written               int `json:"written"`
	DeclinesWithoutReason int `json:"declines_without_reason,omitempty"`
	Shortened             int `json:"shortened,omitempty"`
}

type reasonRow struct {
	Scope        string `json:"scope"`
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
	Reason       string `json:"reason"`
}

type reasonsFile struct {
	SchemaVersion string      `json:"schema_version"`
	Reasons       []reasonRow `json:"reasons"`
}

func isReasonTrimSpace(r rune) bool {
	return unicode.IsSpace(r) || r == '\uFEFF'
}

func sanitizeStatedReason(raw string) (string, bool) {
	valid := strings.ToValidUTF8(raw, "\uFFFD")
	valid = strings.ReplaceAll(valid, "\r\n", "\n")
	valid = strings.ReplaceAll(valid, "\r", "\n")
	mapped := strings.Map(func(r rune) rune {
		switch {
		case r == '\uFEFF':
			return -1
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r):
			return ' '
		default:
			return r
		}
	}, valid)
	cleaned := strings.TrimFunc(mapped, isReasonTrimSpace)
	if cleaned == "" {
		return "", false
	}
	if utf8.RuneCountInString(cleaned) <= maxStatedReasonRunes {
		return cleaned, false
	}
	runes := []rune(cleaned)
	prefix := strings.TrimRightFunc(string(runes[:maxStatedReasonRunes-1]), isReasonTrimSpace)
	return prefix + "…", true
}

func validateReasonsOptions(opts Options, pending bool) error {
	if trimBlank(opts.ReasonsPath) == "" {
		return nil
	}
	if pending {
		return errors.New("--reasons-out cannot be combined with --pending")
	}
	if opts.Redact {
		return errors.New("--reasons-out cannot be combined with --redact")
	}
	return nil
}

func checkReasonsOutputPath(path, casesDir string, otherOutputs ...string) error {
	clean := filepath.Clean(path)
	resolved, err := resolveComparablePath(clean)
	if err != nil {
		return fmt.Errorf("reasons output path: %w", err)
	}
	overlaps, err := pathsOverlap(resolved, casesDir)
	if err != nil {
		return err
	}
	if overlaps {
		return errors.New("reasons output file must not be the cases directory, inside it or above it")
	}
	for _, other := range otherOutputs {
		if trimBlank(other) == "" {
			continue
		}
		overlaps, err := pathsOverlap(resolved, trimBlank(other))
		if err != nil {
			return err
		}
		if overlaps {
			return errors.New("reasons output file and another file of this run must be distinct paths, neither inside the other")
		}
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.IsDir() {
			return fmt.Errorf("reasons output path %s is an existing directory", clean)
		}
		return fmt.Errorf("reasons output file %s already exists", clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reasons output path: %w", err)
	}
	return nil
}

func checkReasonsOutput(opts Options, casesDir string, otherOutputs ...string) error {
	path := trimBlank(opts.ReasonsPath)
	if path == "" {
		return nil
	}
	return checkReasonsOutputPath(path, casesDir, otherOutputs...)
}

func buildReasons(selected []exportedRecord) ([]byte, ReasonsSummary, error) {
	var summary ReasonsSummary
	rows := []reasonRow{}
	for _, rec := range selected {
		if !rec.hasDeclineReasonSlot || rec.decision.Source != "human" {
			continue
		}
		cleaned, shortened := sanitizeStatedReason(rec.statedReason)
		if cleaned == "" {
			summary.DeclinesWithoutReason++
			continue
		}
		if shortened {
			summary.Shortened++
		}
		rows = append(rows, reasonRow{
			Scope:        rec.caseDoc.Scope,
			CaseID:       rec.caseDoc.ID,
			CaseRevision: rec.caseDoc.Revision,
			Reason:       cleaned,
		})
	}
	summary.Written = len(rows)

	data, err := json.MarshalIndent(reasonsFile{
		SchemaVersion: format.SchemaVersionV1,
		Reasons:       rows,
	}, "", "  ")
	if err != nil {
		return nil, ReasonsSummary{}, err
	}
	data = append(data, '\n')
	if _, err := lessons.ParseReasons(data); err != nil {
		return nil, ReasonsSummary{}, fmt.Errorf("validate exported reasons file: %w", err)
	}
	return data, summary, nil
}

func prepareReasons(selected []exportedRecord, opts Options, casesDir string, otherOutputs ...string) ([]byte, *ReasonsSummary, error) {
	if err := validateReasonsOptions(opts, false); err != nil {
		return nil, nil, err
	}
	if trimBlank(opts.ReasonsPath) == "" {
		return nil, nil, nil
	}
	if err := checkReasonsOutput(opts, casesDir, otherOutputs...); err != nil {
		return nil, nil, err
	}
	data, summary, err := buildReasons(selected)
	if err != nil {
		return nil, nil, err
	}
	return data, &summary, nil
}

func writeReasons(path string, data []byte) error {
	if data == nil {
		return nil
	}
	clean := filepath.Clean(trimBlank(path))
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
