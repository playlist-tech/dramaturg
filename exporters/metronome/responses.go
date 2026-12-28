package metronome

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

var generatedRunID = regexp.MustCompile(`^run-[0-9a-f]{24,64}$`)

var recordedResponses = []string{"accepted_unchanged", "edited", "rejected"}

type ResponsesSummary struct {
	Written          int `json:"written"`
	Abstained        int `json:"abstained,omitempty"`
	NoChoiceOrAnswer int `json:"no_choice_or_answer,omitempty"`
	NoIntegrity      int `json:"no_integrity,omitempty"`
	IdentityMismatch int `json:"identity_mismatch,omitempty"`
	AskNotExported   int `json:"ask_not_exported,omitempty"`
	RepeatedRunID    int `json:"repeated_run_id,omitempty"`
	DisplaysToOthers int `json:"displays_to_others,omitempty"`
	DisplaysUnplaced int `json:"displays_unplaced,omitempty"`

	Responded               int `json:"responded,omitempty"`
	ResponsesExcluded       int `json:"responses_excluded,omitempty"`
	ResponsesUnrecognized   int `json:"responses_unrecognized,omitempty"`
	ResponsesUnplaced       int `json:"responses_unplaced,omitempty"`
	ResponsesWithoutDisplay int `json:"responses_without_display,omitempty"`
}

type responseRow struct {
	Scope            string `json:"scope"`
	CaseID           string `json:"case_id"`
	CaseRevision     string `json:"case_revision"`
	RecommendationID string `json:"recommendation_id"`
	State            string `json:"state"`
	ShownAt          string `json:"shown_at,omitempty"`
	Response         string `json:"response,omitempty"`
	RespondedAt      string `json:"responded_at,omitempty"`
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
	for _, field := range []string{doc.Scope, doc.CaseID, doc.CaseRevision} {
		if strings.TrimSpace(field) == "" {
			return integrityIdentity{}, false
		}
	}
	return doc, generatedRunID.MatchString(doc.RunID)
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
	recommends       bool
	integrity        string
	shownAt          time.Time
	displaysToOthers int
	response         string
	respondedAt      time.Time
	shownBefore      bool
}

func buildResponses(events []Event, outcome *replayOutcome, workstream string, redact bool, dig digester) ([]byte, ResponsesSummary, error) {
	filter := trimBlank(workstream)
	if err := outcome.checkRouting(filter); err != nil {
		return nil, ResponsesSummary{}, err
	}
	var summary ResponsesSummary
	byID := map[string]*attachedRecommendation{}
	byFlag := map[string][]*attachedRecommendation{}
	var flagOrder []string
	resolved := map[string]bool{}
	asks := placeAsks(outcome)
	inAnotherWorkstream := func(flagID string) bool {
		ask, placed := asks[flagID]
		return filter != "" && placed && ask.workstream != filter
	}
	for _, ev := range events {
		switch ev.Type {
		case "recommendation_attached":
			var p struct {
				ID        string `json:"id"`
				FlagID    string `json:"flag_id"`
				Owner     string `json:"owner"`
				Choice    string `json:"choice"`
				Answer    string `json:"answer"`
				Abstain   bool   `json:"abstain"`
				Integrity string `json:"integrity"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if p.ID == "" || p.FlagID == "" || byID[p.ID] != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): needs a flag_id and an id not used before", ev.Seq, ev.Type)
			}
			rec := &attachedRecommendation{
				flagID: p.FlagID, owner: p.Owner, abstain: p.Abstain, integrity: p.Integrity,
				recommends: strings.TrimSpace(p.Choice) != "" || strings.TrimSpace(p.Answer) != "",
			}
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
				if !inAnotherWorkstream(p.FlagID) {
					summary.DisplaysUnplaced++
				}
			case rec.owner == "" || p.Recipient != rec.owner:
				rec.displaysToOthers++
			case rec.shownAt.IsZero() || ev.At.Before(rec.shownAt):
				rec.shownAt = ev.At
			}
		case "flag_resolved":
			var p struct {
				flagSettlement
				FlagID         string `json:"flag_id"`
				Recommendation string `json:"recommendation"`
				Response       string `json:"recommendation_response"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, ResponsesSummary{}, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if resolved[p.FlagID] {
				continue
			}
			resolved[p.FlagID] = true
			if p.Response == "" {
				continue
			}
			rec := byID[p.Recommendation]
			if rec == nil || rec.flagID != p.FlagID {
				if !inAnotherWorkstream(p.FlagID) {
					summary.ResponsesUnplaced++
				}
				continue
			}
			if p.Routed() || p.ResolvedBy == "policy" {
				if !inAnotherWorkstream(p.FlagID) {
					summary.ResponsesExcluded++
				}
				continue
			}
			rec.response, rec.respondedAt = p.Response, ev.At
			rec.shownBefore = !rec.shownAt.IsZero() && !rec.shownAt.After(ev.At)
		}
	}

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
			case !rec.recommends:
				summary.NoChoiceOrAnswer++
			case !readable:
				summary.NoIntegrity++
			case !placed:
				summary.AskNotExported++
			case doc.Scope != ask.caseDoc.Scope || doc.CaseID != ask.caseDoc.ID || doc.CaseRevision != ask.caseDoc.Revision:
				summary.IdentityMismatch++
			default:
				row := responseRow{
					Scope: doc.Scope, CaseID: doc.CaseID, CaseRevision: doc.CaseRevision,
					RecommendationID: doc.RunID, State: responseSuperseded,
				}
				if !rec.shownAt.IsZero() {
					row.ShownAt = rec.shownAt.UTC().Format(time.RFC3339Nano)
				}
				if i == len(recs)-1 {
					row.State = ask.state
				}
				if rec.response != "" {
					switch {
					case !slices.Contains(recordedResponses, rec.response):
						summary.ResponsesUnrecognized++
					case row.State != responseDecided:
						summary.ResponsesUnplaced++
					case !rec.shownBefore:
						summary.ResponsesWithoutDisplay++
					default:
						row.Response = rec.response
						row.RespondedAt = rec.respondedAt.UTC().Format(time.RFC3339Nano)
					}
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
			if row.RecommendationID == "" {
				continue
			}
			if row.Response != "" {
				summary.Responded++
			}
			rows = append(rows, row)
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

func checkResponsesOutput(opts Options, casesDir, primary string, otherOutputs ...string) error {
	return checkOptionalOutput("responses", opts.ResponsesPath, casesDir, primary, otherOutputs...)
}

func prepareResponses(ordered []Event, opts Options, dig digester, casesDir, primary string, otherOutputs ...string) ([]byte, *ResponsesSummary, error) {
	if trimBlank(opts.ResponsesPath) == "" {
		return nil, nil, nil
	}
	if err := checkResponsesOutput(opts, casesDir, primary, otherOutputs...); err != nil {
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
