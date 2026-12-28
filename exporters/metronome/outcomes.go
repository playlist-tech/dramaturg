package metronome

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/report"
)

type OutcomesSummary struct {
	ObservedThrough string `json:"observed_through"`
	Horizon         string `json:"horizon"`
	Written         int    `json:"written"`
	Signals         int    `json:"signals,omitempty"`
	Unlinked        int    `json:"unlinked,omitempty"`
	Unsettled       int    `json:"unsettled,omitempty"`
	TimestampSkew   int    `json:"timestamp_skew,omitempty"`
}

type recordedOutcomeSignal struct {
	kind string
	at   time.Time
}

type outcomeSignalRow struct {
	Kind       string `json:"kind"`
	ObservedAt string `json:"observed_at"`
}

type outcomeDecisionRow struct {
	Scope        string             `json:"scope"`
	CaseID       string             `json:"case_id"`
	CaseRevision string             `json:"case_revision"`
	DecidedAt    string             `json:"decided_at"`
	Signals      []outcomeSignalRow `json:"signals"`
}

type outcomesFile struct {
	SchemaVersion   string               `json:"schema_version"`
	ObservedThrough string               `json:"observed_through"`
	Horizon         string               `json:"horizon"`
	Decisions       []outcomeDecisionRow `json:"decisions"`
}

func ValidateOutcomesHorizon(raw string) (time.Duration, error) {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return 0, errors.New("invalid --outcomes-horizon; expected positive duration such as 168h")
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0, errors.New("invalid --outcomes-horizon; expected positive duration such as 168h")
	}
	return d, nil
}

func ValidateObservedThrough(raw string) error {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return errors.New("invalid --observed-through timestamp; expected RFC 3339 date-time")
	}
	if _, err := format.ParseRFC3339DateTime(trimmed); err != nil {
		return errors.New("invalid --observed-through timestamp; expected RFC 3339 date-time")
	}
	return nil
}

func validateOutcomesOptions(opts Options, pending bool) error {
	hasOut := trimBlank(opts.OutcomesPath) != ""
	hasHorizon := trimBlank(opts.OutcomesHorizon) != ""
	hasCutoff := trimBlank(opts.ObservedThrough) != ""
	if !hasOut && !hasHorizon && !hasCutoff {
		return nil
	}
	if pending {
		return errors.New("--outcomes-out, --outcomes-horizon and --observed-through cannot be combined with --pending")
	}
	if !hasOut {
		return errors.New("--outcomes-horizon and --observed-through require --outcomes-out")
	}
	if !hasHorizon {
		return errors.New("--outcomes-horizon is required when --outcomes-out is set")
	}
	if _, err := ValidateOutcomesHorizon(opts.OutcomesHorizon); err != nil {
		return err
	}
	if hasCutoff {
		if err := ValidateObservedThrough(opts.ObservedThrough); err != nil {
			return err
		}
	}
	return nil
}

func checkOutcomesOutput(opts Options, casesDir, primary string, otherOutputs ...string) error {
	return checkOptionalOutput("outcomes", opts.OutcomesPath, casesDir, primary, otherOutputs...)
}

func validateContiguousOutcomeHistory(ordered []Event) error {
	for i, ev := range ordered {
		wantSeq := int64(i + 1)
		if ev.Seq != wantSeq {
			return fmt.Errorf("outcomes export requires contiguous event sequences starting at seq 1: expected seq %d, got seq %d", wantSeq, ev.Seq)
		}
	}
	return nil
}

func resolveOutcomesCutoff(ordered []Event, selected []exportedRecord, rawCutoff string) (string, error) {
	var maxAt time.Time
	hasMax := false
	for _, ev := range ordered {
		if !hasMax || ev.At.After(maxAt) {
			maxAt = ev.At.UTC()
			hasMax = true
		}
	}
	cutoff := trimBlank(rawCutoff)
	if cutoff == "" {
		if !hasMax {
			return "", errors.New("--observed-through is required when exporting outcomes from an empty event history")
		}
		cutoff = maxAt.Format(time.RFC3339Nano)
	} else {
		if err := ValidateObservedThrough(cutoff); err != nil {
			return "", err
		}
		if hasMax {
			cmp, err := format.CompareRFC3339(cutoff, maxAt.Format(time.RFC3339Nano))
			if err != nil || cmp < 0 {
				return "", errors.New("--observed-through timestamp predates the latest replayed tracker event")
			}
		}
	}
	for _, rec := range selected {
		decAt := rec.decision.DecidedAt.UTC().Format(time.RFC3339Nano)
		cmp, err := format.CompareRFC3339(cutoff, decAt)
		if err != nil || cmp < 0 {
			return "", errors.New("--observed-through timestamp predates an exported decision timestamp")
		}
	}
	return cutoff, nil
}

func buildOutcomes(ordered []Event, selected []exportedRecord, opts Options) ([]byte, OutcomesSummary, error) {
	horizon, err := ValidateOutcomesHorizon(opts.OutcomesHorizon)
	if err != nil {
		return nil, OutcomesSummary{}, err
	}
	cutoff, err := resolveOutcomesCutoff(ordered, selected, opts.ObservedThrough)
	if err != nil {
		return nil, OutcomesSummary{}, err
	}
	horizonRaw := trimBlank(opts.OutcomesHorizon)
	summary := OutcomesSummary{
		ObservedThrough: cutoff,
		Horizon:         horizonRaw,
	}
	rows := []outcomeDecisionRow{}
	for _, rec := range selected {
		if trimBlank(rec.itemID) == "" {
			summary.Unlinked++
			continue
		}
		decAt := rec.decision.DecidedAt.UTC()
		decAtStr := decAt.Format(time.RFC3339Nano)
		skewed := false
		adverseInWindow := false
		seen := map[outcomeSignalRow]bool{}
		sigs := make([]outcomeSignalRow, 0, len(rec.outcomeSignals))
		for _, sig := range rec.outcomeSignals {
			sigAt := sig.at.UTC()
			if sigAt.Before(decAt) {
				skewed = true
				break
			}
			obsStr := sigAt.Format(time.RFC3339Nano)
			cmp, err := format.CompareRFC3339(obsStr, cutoff)
			if err != nil || cmp > 0 {
				skewed = true
				break
			}
			inWin, err := format.CompareRFC3339After(decAtStr, horizon, obsStr)
			if err != nil {
				skewed = true
				break
			}
			if inWin >= 0 {
				adverseInWindow = true
			}
			row := outcomeSignalRow{
				Kind:       sig.kind,
				ObservedAt: obsStr,
			}
			if !seen[row] {
				seen[row] = true
				sigs = append(sigs, row)
			}
		}
		if skewed {
			summary.TimestampSkew++
			continue
		}
		if !rec.outcomeSettled && !adverseInWindow {
			summary.Unsettled++
			continue
		}
		slices.SortFunc(sigs, func(a, b outcomeSignalRow) int {
			if cmp, err := format.CompareRFC3339(a.ObservedAt, b.ObservedAt); err == nil && cmp != 0 {
				return cmp
			}
			return strings.Compare(a.Kind, b.Kind)
		})
		summary.Signals += len(sigs)
		rows = append(rows, outcomeDecisionRow{
			Scope:        rec.caseDoc.Scope,
			CaseID:       rec.caseDoc.ID,
			CaseRevision: rec.caseDoc.Revision,
			DecidedAt:    decAtStr,
			Signals:      sigs,
		})
	}
	summary.Written = len(rows)

	data, err := json.MarshalIndent(outcomesFile{
		SchemaVersion:   format.SchemaVersionV1,
		ObservedThrough: cutoff,
		Horizon:         horizonRaw,
		Decisions:       rows,
	}, "", "  ")
	if err != nil {
		return nil, OutcomesSummary{}, err
	}
	data = append(data, '\n')
	if _, err := report.ParseOutcomes(data); err != nil {
		return nil, OutcomesSummary{}, fmt.Errorf("validate exported outcomes file: %w", err)
	}
	return data, summary, nil
}

func prepareOutcomes(ordered []Event, selected []exportedRecord, opts Options, casesDir, primary string, otherOutputs ...string) ([]byte, *OutcomesSummary, error) {
	if err := validateOutcomesOptions(opts, false); err != nil {
		return nil, nil, err
	}
	if trimBlank(opts.OutcomesPath) == "" {
		return nil, nil, nil
	}
	if err := checkOutcomesOutput(opts, casesDir, primary, otherOutputs...); err != nil {
		return nil, nil, err
	}
	if err := validateContiguousOutcomeHistory(ordered); err != nil {
		return nil, nil, err
	}
	data, summary, err := buildOutcomes(ordered, selected, opts)
	if err != nil {
		return nil, nil, err
	}
	return data, &summary, nil
}

func writeOutcomes(path string, data []byte) error {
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
