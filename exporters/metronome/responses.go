package metronome

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/report"
)

const (
	responseSuperseded            = "superseded"
	responseOpen                  = "open"
	responseDecided               = "decided"
	responseClosedWithoutDecision = "closed_without_decision"
)

type ResponsesSummary struct {
	Written          int `json:"written"`
	Abstained        int `json:"abstained,omitempty"`
	NoIntegrity      int `json:"no_integrity,omitempty"`
	IdentityMismatch int `json:"identity_mismatch,omitempty"`
	AskNotExported   int `json:"ask_not_exported,omitempty"`
	RepeatedRunID    int `json:"repeated_run_id,omitempty"`
	DisplaysToOthers int `json:"displays_to_others,omitempty"`
	DisplaysUnplaced int `json:"displays_unplaced,omitempty"`
}

type responseRow struct {
	Scope            string `json:"scope"`
	CaseID           string `json:"case_id"`
	CaseRevision     string `json:"case_revision"`
	RecommendationID string `json:"recommendation_id"`
	State            string `json:"state"`
	ShownAt          string `json:"shown_at,omitempty"`
}

type responsesFile struct {
	SchemaVersion string        `json:"schema_version"`
	IDSource      string        `json:"id_source"`
	Responses     []responseRow `json:"responses"`
}

type integrityIdentity struct {
	Scope        string `json:"scope"`
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
	RunID        string `json:"run_id"`
}

func parseIntegrity(raw string) (integrityIdentity, bool) {
	var doc integrityIdentity
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return integrityIdentity{}, false
	}
	for _, field := range []string{doc.Scope, doc.CaseID, doc.CaseRevision, doc.RunID} {
		if strings.TrimSpace(field) == "" {
			return integrityIdentity{}, false
		}
	}
	return doc, true
}

type placedAsk struct {
	workstream string
	state      string
	caseDoc    format.Case
}

func placeAsks(outcome *replayOutcome) map[string]placedAsk {
	asks := map[string]placedAsk{}
	for _, c := range outcome.closed {
		asks[c.rawFlagID] = placedAsk{c.rawWorkstream, responseClosedWithoutDecision, c.caseDoc}
	}
	for _, p := range outcome.pending {
		asks[p.rawFlagID] = placedAsk{p.rawWorkstream, responseOpen, p.caseDoc}
	}
	for _, r := range outcome.resolved {
		asks[r.rawFlagID] = placedAsk{r.rawWorkstream, responseDecided, r.caseDoc}
		asks[r.proposalFlagID] = placedAsk{r.rawWorkstream, responseDecided, r.caseDoc}
	}
	delete(asks, "")
	return asks
}

type attachedRecommendation struct {
	flagID           string
	owner            string
	abstain          bool
	integrity        string
	shownAt          string
	displaysToOthers int
}

func buildResponses(events []Event, outcome *replayOutcome, workstream string, redact bool, dig digester) ([]byte, ResponsesSummary, error) {
	var summary ResponsesSummary
	byID := map[string]*attachedRecommendation{}
	byFlag := map[string][]*attachedRecommendation{}
	var flagOrder []string
	for _, ev := range events {
		switch ev.Type {
		case "recommendation_attached":
			var p struct {
				ID        string `json:"id"`
				FlagID    string `json:"flag_id"`
				Owner     string `json:"owner"`
				Abstain   bool   `json:"abstain"`
				Integrity string `json:"integrity"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if p.ID == "" || p.FlagID == "" || byID[p.ID] != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): needs a flag_id and an id not used before", ev.Seq, ev.Type)
			}
			rec := &attachedRecommendation{flagID: p.FlagID, owner: p.Owner, abstain: p.Abstain, integrity: p.Integrity}
			byID[p.ID] = rec
			if byFlag[p.FlagID] == nil {
				flagOrder = append(flagOrder, p.FlagID)
			}
			byFlag[p.FlagID] = append(byFlag[p.FlagID], rec)
		case "render_receipt":
			var p struct {
				FlagID         string `json:"flag_id"`
				Recommendation string `json:"recommendation"`
				Recipient      string `json:"recipient"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			rec := byID[p.Recommendation]
			switch {
			case rec == nil || rec.flagID != p.FlagID:
				summary.DisplaysUnplaced++
			case rec.owner == "" || p.Recipient != rec.owner:
				rec.displaysToOthers++
			case rec.shownAt == "":
				rec.shownAt = ev.At.UTC().Format(time.RFC3339Nano)
			}
		}
	}

	asks := placeAsks(outcome)
	filter := trimBlank(workstream)
	rows := []responseRow{}
	for _, flagID := range flagOrder {
		ask, placed := asks[flagID]
		recs := byFlag[flagID]
		var kept []responseRow
		rowOfRun := map[string]int{}
		for i, rec := range recs {
			doc, readable := parseIntegrity(rec.integrity)
			if filter != "" && placed && ask.workstream != filter {
				continue
			}
			if filter != "" && !placed && readable && doc.Scope != formatScope(filter, redact, dig) {
				continue
			}
			summary.DisplaysToOthers += rec.displaysToOthers
			switch {
			case rec.abstain:
				summary.Abstained++
			case !readable:
				summary.NoIntegrity++
			case !placed:
				summary.AskNotExported++
			case doc.Scope != ask.caseDoc.Scope || doc.CaseID != ask.caseDoc.ID || doc.CaseRevision != ask.caseDoc.Revision:
				summary.IdentityMismatch++
			default:
				row := responseRow{
					Scope: doc.Scope, CaseID: doc.CaseID, CaseRevision: doc.CaseRevision,
					RecommendationID: doc.RunID, State: responseSuperseded, ShownAt: rec.shownAt,
				}
				if i == len(recs)-1 {
					row.State = ask.state
				}
				if earlier, repeated := rowOfRun[doc.RunID]; repeated {
					summary.RepeatedRunID++
					kept[earlier].RecommendationID = ""
				}
				rowOfRun[doc.RunID] = len(kept)
				kept = append(kept, row)
			}
		}
		for _, row := range kept {
			if row.RecommendationID != "" {
				rows = append(rows, row)
			}
		}
	}
	summary.Written = len(rows)

	data, err := json.MarshalIndent(responsesFile{SchemaVersion: format.SchemaVersionV1, IDSource: "run_id", Responses: rows}, "", "  ")
	if err != nil {
		return nil, ResponsesSummary{}, err
	}
	data = append(data, '\n')
	if _, err := report.ParseResponses(data); err != nil {
		return nil, ResponsesSummary{}, fmt.Errorf("validate exported responses file: %w", err)
	}
	return data, summary, nil
}

func checkResponsesOutputPath(path, casesDir string, otherOutputs ...string) error {
	clean := filepath.Clean(path)
	if info, err := os.Lstat(clean); err == nil {
		if info.IsDir() {
			return fmt.Errorf("responses output path %s is an existing directory", clean)
		}
		return fmt.Errorf("responses output file %s already exists", clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	resolved, err := resolveComparablePath(clean)
	if err != nil {
		return err
	}
	resolvedCases, err := resolveComparablePath(casesDir)
	if err != nil {
		return err
	}
	if resolved == resolvedCases || isStrictlyWithinDir(resolvedCases, resolved) {
		return errors.New("responses output file must not be the cases directory or inside it")
	}
	for _, other := range otherOutputs {
		if trimBlank(other) == "" {
			continue
		}
		resolvedOther, err := resolveComparablePath(other)
		if err != nil {
			return err
		}
		if resolved == resolvedOther {
			return errors.New("responses output file and the other output file must be distinct paths")
		}
	}
	return nil
}

func prepareResponses(ordered []Event, opts Options, dig digester, casesDir string, otherOutputs ...string) ([]byte, *ResponsesSummary, error) {
	path := trimBlank(opts.ResponsesPath)
	if path == "" {
		return nil, nil, nil
	}
	if err := checkResponsesOutputPath(path, casesDir, otherOutputs...); err != nil {
		return nil, nil, err
	}
	outcome, err := replayHistoryWithPending(ordered, opts.Redact, false, codeHostScope{}, dig)
	if err != nil {
		return nil, nil, err
	}
	data, summary, err := buildResponses(ordered, outcome, opts.Workstream, opts.Redact, dig)
	if err != nil {
		return nil, nil, err
	}
	return data, &summary, nil
}

func writeResponses(path string, data []byte) error {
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
