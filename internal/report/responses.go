package report

import (
	"errors"
	"fmt"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

type decisionKey struct {
	Scope        string `json:"scope"`
	CaseID       string `json:"case_id"`
	CaseRevision string `json:"case_revision"`
}

type recommendationKey struct {
	decisionKey
	RecommendationID string `json:"recommendation_id"`
}

type hostResponse struct {
	recommendationKey
	State       string `json:"state"`
	ShownAt     string `json:"shown_at"`
	Response    string `json:"response"`
	RespondedAt string `json:"responded_at"`
}

type HostResponses struct {
	IDSource string         `json:"id_source"`
	Entries  []hostResponse `json:"responses"`
}

type Responses struct {
	Current                int `json:"current"`
	Shown                  int `json:"shown"`
	NoReceipt              int `json:"no_receipt"`
	AcceptedUnchanged      int `json:"accepted_unchanged"`
	Edited                 int `json:"edited"`
	Rejected               int `json:"rejected"`
	Unanswered             int `json:"unanswered"`
	Open                   int `json:"open"`
	ClosedWithoutDecision  int `json:"closed_without_decision"`
	Decided                int `json:"decided"`
	Superseded             int `json:"superseded"`
	Linked                 int `json:"linked"`
	Matched                int `json:"matched"`
	MatchedWithoutResponse int `json:"matched_without_response"`
}

func ReadResponses(path string) (HostResponses, error) {
	data, err := format.ReadBoundedFile(path)
	if err != nil {
		return HostResponses{}, err
	}
	return ParseResponses(data)
}

func ParseResponses(data []byte) (HostResponses, error) {
	var host HostResponses
	if err := format.DecodeDocument(data, schemas.ResponsesSchemaJSON, &host); err != nil {
		return HostResponses{}, fmt.Errorf("host responses: %w", err)
	}
	seen := map[recommendationKey]bool{}
	current := map[decisionKey]bool{}
	for i, r := range host.Entries {
		if seen[r.recommendationKey] {
			return HostResponses{}, fmt.Errorf("responses[%d].recommendation_id repeats a recommendation for this case revision", i)
		}
		seen[r.recommendationKey] = true
		if r.State != "superseded" {
			if current[r.decisionKey] {
				return HostResponses{}, fmt.Errorf("responses[%d].state gives a second current recommendation for this case revision", i)
			}
			current[r.decisionKey] = true
		}
		if r.ShownAt != "" && r.RespondedAt != "" {
			if order, err := format.CompareRFC3339(r.ShownAt, r.RespondedAt); err != nil || order > 0 {
				return HostResponses{}, fmt.Errorf("responses[%d].responded_at must be at or after shown_at", i)
			}
		}
	}
	return host, nil
}

func (host HostResponses) Summarize(results []backtest.Result) (*Responses, error) {
	decisions := map[recommendationKey]*bool{}
	for _, r := range results {
		if !r.RecordedAdvice || r.Counterfactual {
			return nil, errors.New("--responses requires recorded advice from --attachments")
		}
		if r.Routed() || r.Source != sourceHuman || r.Advice == nil || r.Advice.Verdict != format.VerdictRecommend {
			continue
		}
		id := r.Advice.ID
		if host.IDSource == "run_id" {
			id = r.RunID
		}
		key := recommendationKey{decisionKey{r.Scope, r.CaseID, r.CaseRevision}, id}
		if _, exists := decisions[key]; exists {
			return nil, errors.New("results repeat a recorded recommendation for the same case revision")
		}
		decisions[key] = r.Agreed
	}

	var counts Responses
	for _, r := range host.Entries {
		switch r.State {
		case "superseded":
			counts.Superseded++
			continue
		case "open":
			counts.Open++
		case "closed_without_decision":
			counts.ClosedWithoutDecision++
		case "decided":
			counts.Decided++
			if agreed, ok := decisions[r.recommendationKey]; ok {
				counts.Linked++
				if agreed != nil && *agreed {
					counts.Matched++
					if r.Response == "" {
						counts.MatchedWithoutResponse++
					}
				}
			}
		}
		counts.Current++
		if r.ShownAt != "" {
			counts.Shown++
		} else {
			counts.NoReceipt++
		}
		switch r.Response {
		case "accepted_unchanged":
			counts.AcceptedUnchanged++
		case "edited":
			counts.Edited++
		case "rejected":
			counts.Rejected++
		case "":
			if r.ShownAt != "" {
				counts.Unanswered++
			}
		}
	}
	return &counts, nil
}

func responseMarkdown(b *strings.Builder, r *Responses) {
	if r == nil {
		return
	}
	b.WriteString("## Host responses\n\n")
	fmt.Fprintf(b, "The host recorded %d current recommendations. %d superseded recommendations are counted separately.\n\n", r.Current, r.Superseded)
	b.WriteString("| Observation | Count |\n| --- | --- |\n")
	row := func(label string, n, total int) { fmt.Fprintf(b, "| %s | %d of %d |\n", label, n, total) }
	row("Shown", r.Shown, r.Current)
	row("No display receipt", r.NoReceipt, r.Current)
	row("Accepted unchanged", r.AcceptedUnchanged, r.Current)
	row("Edited", r.Edited, r.Current)
	row("Rejected", r.Rejected, r.Current)
	row("Unanswered among those shown", r.Unanswered, r.Shown)
	row("Still open", r.Open, r.Current)
	row("Closed without a decision", r.ClosedWithoutDecision, r.Current)
	row("Decided", r.Decided, r.Current)
	row("Decided with a matching recommendation ID in the results", r.Linked, r.Decided)
	row("Decision agreed without an explicit response", r.MatchedWithoutResponse, r.Matched)
	b.WriteString("\nDisplay receipts, explicit responses and question state are counted independently. The last row uses only linked decisions that agreed with the recommendation.\n\n")
}
