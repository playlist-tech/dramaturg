package metronome

import (
	"bytes"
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
	ObservedThrough   string `json:"observed_through"`
	Horizon           string `json:"horizon"`
	Written           int    `json:"written"`
	Signals           int    `json:"signals,omitempty"`
	HostLinkSignals   int    `json:"host_link_signals,omitempty"`
	HandLinkSignals   int    `json:"hand_link_signals,omitempty"`
	InferredSignals   int    `json:"inferred_signals,omitempty"`
	ReversedLinks     int    `json:"reversed_links,omitempty"`
	ReversedDecisions int    `json:"reversed_decisions,omitempty"`
	LinksNotExported  int    `json:"links_not_exported,omitempty"`
	LinksUnrecognized int    `json:"links_unrecognized,omitempty"`
	Unlinked          int    `json:"unlinked,omitempty"`
	Unsettled         int    `json:"unsettled,omitempty"`
	TimestampSkew     int    `json:"timestamp_skew,omitempty"`
}

type outcomeSignalOrigin int

const (
	outcomeSignalInferred outcomeSignalOrigin = iota
	outcomeSignalHostLink
	outcomeSignalHandLink
)

type recordedOutcomeSignal struct {
	kind   string
	at     time.Time
	origin outcomeSignalOrigin
}

type outcomeLinkDecisionPayload struct {
	AskID         string `json:"ask_id"`
	Revision      int64  `json:"revision"`
	ResolutionSeq int64  `json:"resolution_seq"`
}

type outcomeLinkPayload struct {
	Kind     string                      `json:"kind"`
	Source   string                      `json:"source"`
	Decision *outcomeLinkDecisionPayload `json:"decision"`
}

type observedOutcomeLink struct {
	at              time.Time
	kind            string
	source          string
	hasDecision     bool
	matchedRecordID int
	knownWorkstream string
}

func extractEventOutcomeLink(ev Event) (outcomeLinkPayload, string, string, bool, error) {
	if ev.Type != "outcome_link_recorded" && !bytes.Contains(ev.Data, []byte(`"outcome_link"`)) {
		return outcomeLinkPayload{}, "", "", false, nil
	}
	var wrapper struct {
		ItemID      string          `json:"item_id"`
		FlagID      string          `json:"flag_id"`
		OutcomeLink json.RawMessage `json:"outcome_link"`
		Kind        string          `json:"kind"`
		Source      string          `json:"source"`
		Decision    json.RawMessage `json:"decision"`
	}
	if err := json.Unmarshal(ev.Data, &wrapper); err != nil {
		return outcomeLinkPayload{}, "", "", false, err
	}
	evItemID := trimBlank(wrapper.ItemID)
	evFlagID := trimBlank(wrapper.FlagID)
	rawLink := bytes.TrimSpace(wrapper.OutcomeLink)
	if len(rawLink) > 0 && !bytes.Equal(rawLink, []byte("null")) {
		var parsed outcomeLinkPayload
		if err := json.Unmarshal(rawLink, &parsed); err != nil {
			return outcomeLinkPayload{}, "", "", false, fmt.Errorf("invalid outcome_link: %w", err)
		}
		return parsed, evItemID, evFlagID, true, nil
	}
	if ev.Type == "outcome_link_recorded" {
		rawDec := bytes.TrimSpace(wrapper.Decision)
		hasFlatDecision := len(rawDec) > 0 && !bytes.Equal(rawDec, []byte("null"))
		if trimBlank(wrapper.Kind) != "" || trimBlank(wrapper.Source) != "" || hasFlatDecision {
			var parsed outcomeLinkPayload
			if err := json.Unmarshal(ev.Data, &parsed); err != nil {
				return outcomeLinkPayload{}, "", "", false, fmt.Errorf("invalid outcome_link_recorded: %w", err)
			}
			return parsed, evItemID, evFlagID, true, nil
		}
	}
	return outcomeLinkPayload{}, evItemID, evFlagID, false, nil
}

func matchesOutcomeLinkDecision(rec exportedRecord, dec outcomeLinkDecisionPayload, evItemID string, beforeSeq int64) bool {
	if rec.decidedSeq >= beforeSeq {
		return false
	}
	if evItemID != "" && rec.itemID != evItemID {
		return false
	}
	if dec.Revision < 0 || dec.ResolutionSeq <= 0 || rec.decidedSeq != dec.ResolutionSeq {
		return false
	}
	askID := trimBlank(dec.AskID)
	if rec.isProposal {
		if rec.linkRevision <= 0 || rec.linkRevision != dec.Revision {
			return false
		}
		return rec.proposalFlagID == askID
	}
	if askID == "" || rec.rawFlagID != askID {
		return false
	}
	return rec.linkRevision == dec.Revision
}

func parseOutcomeLinkSource(raw string) (outcomeSignalOrigin, bool) {
	switch trimBlank(raw) {
	case "host":
		return outcomeSignalHostLink, true
	case "hand":
		return outcomeSignalHandLink, true
	default:
		return 0, false
	}
}

func mapOutcomeLinkKind(raw string) (mapped string, reversed bool, ok bool) {
	switch trimBlank(raw) {
	case "reopened", "fixed_forward":
		return "reopened", false, true
	case "reverted":
		return "reverted", false, true
	case "rolled_back":
		return "rolled_back", false, true
	case "reversed":
		return "", true, true
	default:
		return "", false, false
	}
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

func buildOutcomes(ordered []Event, selected []exportedRecord, links []observedOutcomeLink, opts Options) ([]byte, OutcomesSummary, error) {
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

	work := slices.Clone(selected)
	selectedIdxByRecordID := make(map[int]int, len(work))
	for i, rec := range work {
		selectedIdxByRecordID[rec.recordID] = i
	}
	reversedByIdx := map[int][]time.Time{}
	filterWorkstream := trimBlank(opts.Workstream)
	for _, link := range links {
		if filterWorkstream != "" && link.knownWorkstream != "" && link.knownWorkstream != filterWorkstream {
			continue
		}
		origin, validSource := parseOutcomeLinkSource(link.source)
		mappedKind, isReversed, validKind := mapOutcomeLinkKind(link.kind)
		if !link.hasDecision || !validSource || !validKind {
			summary.LinksUnrecognized++
			continue
		}
		selIdx, inExport := selectedIdxByRecordID[link.matchedRecordID]
		if link.matchedRecordID < 0 || !inExport {
			summary.LinksNotExported++
			continue
		}
		if isReversed {
			summary.ReversedLinks++
			reversedByIdx[selIdx] = append(reversedByIdx[selIdx], link.at)
			continue
		}
		work[selIdx].outcomeSignals = append(slices.Clone(work[selIdx].outcomeSignals), recordedOutcomeSignal{
			kind:   mappedKind,
			at:     link.at,
			origin: origin,
		})
	}

	type countedSignal struct {
		row    outcomeSignalRow
		origin outcomeSignalOrigin
	}
	rows := []outcomeDecisionRow{}
	for idx, rec := range work {
		if trimBlank(rec.itemID) == "" {
			summary.Unlinked++
			continue
		}
		decAt := rec.decision.DecidedAt.UTC()
		decAtStr := decAt.Format(time.RFC3339Nano)
		skewed := false
		adverseInWindow := false
		seenInferred := map[outcomeSignalRow]bool{}
		counted := make([]countedSignal, 0, len(rec.outcomeSignals))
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
			if sig.origin == outcomeSignalInferred {
				if seenInferred[row] {
					continue
				}
				seenInferred[row] = true
			}
			counted = append(counted, countedSignal{
				row:    row,
				origin: sig.origin,
			})
		}
		reversedInWindow := false
		if !skewed {
			for _, revTime := range reversedByIdx[idx] {
				revAt := revTime.UTC()
				if revAt.Before(decAt) {
					skewed = true
					break
				}
				revStr := revAt.Format(time.RFC3339Nano)
				cmp, err := format.CompareRFC3339(revStr, cutoff)
				if err != nil || cmp > 0 {
					skewed = true
					break
				}
				inWin, err := format.CompareRFC3339After(decAtStr, horizon, revStr)
				if err != nil {
					skewed = true
					break
				}
				if inWin >= 0 {
					reversedInWindow = true
				}
			}
		}
		if skewed {
			summary.TimestampSkew++
			continue
		}
		if reversedInWindow && !adverseInWindow {
			summary.ReversedDecisions++
			continue
		}
		if !rec.outcomeSettled && !adverseInWindow {
			summary.Unsettled++
			continue
		}
		slices.SortFunc(counted, func(a, b countedSignal) int {
			if cmp, err := format.CompareRFC3339(a.row.ObservedAt, b.row.ObservedAt); err == nil && cmp != 0 {
				return cmp
			}
			if cmp := strings.Compare(a.row.Kind, b.row.Kind); cmp != 0 {
				return cmp
			}
			return int(a.origin - b.origin)
		})
		sigs := make([]outcomeSignalRow, len(counted))
		for i, c := range counted {
			sigs[i] = c.row
			switch c.origin {
			case outcomeSignalHostLink:
				summary.HostLinkSignals++
			case outcomeSignalHandLink:
				summary.HandLinkSignals++
			default:
				summary.InferredSignals++
			}
		}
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

func prepareOutcomes(ordered []Event, selected []exportedRecord, links []observedOutcomeLink, opts Options, casesDir, primary string, otherOutputs ...string) ([]byte, *OutcomesSummary, error) {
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
	data, summary, err := buildOutcomes(ordered, selected, links, opts)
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
