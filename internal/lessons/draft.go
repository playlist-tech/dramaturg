package lessons

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	DraftKind = "lesson_draft"

	DraftDrafted   = "drafted"
	DraftAbstained = "abstained"
	DraftFailed    = "failed"

	FailureNotBound = "decision_not_bound"

	shownSupporting      = 12
	shownCounterexamples = 8
	shownRunes           = 600
)

const rubric = "One person's decisions on one kind of question differed from what an adviser recommended for the same questions. " +
	"The person may not have seen that advice, and there may be only one such decision. " +
	"Each supporting decision says what the adviser recommended and why, what the person chose, and their stated reason when one was recorded. " +
	"Each counterexample is a decision of the same kind where the same person chose otherwise. " +
	"Answer with one or two sentences stating the preference these decisions show, specific enough to tell the supporting decisions from the counterexamples. " +
	"Use only what the evidence says and cite the evidence you relied on. " +
	"Abstain when the decisions show no consistent preference, or when nothing in the evidence separates the supporting decisions from the counterexamples."

type Draft struct {
	Status        string `json:"status"`
	RunID         string `json:"run_id,omitempty"`
	Failure       string `json:"failure,omitempty"`
	StatedReasons int    `json:"stated_reasons"`
}

type decisionKey struct {
	scope, caseID, revision string
}

type Reasons map[decisionKey]string

func ParseReasons(data []byte) (Reasons, error) {
	var file struct {
		Reasons []struct {
			Scope        string `json:"scope"`
			CaseID       string `json:"case_id"`
			CaseRevision string `json:"case_revision"`
			Reason       string `json:"reason"`
		} `json:"reasons"`
	}
	if err := format.DecodeDocument(data, schemas.ReasonsSchemaJSON, &file); err != nil {
		return nil, fmt.Errorf("reasons: %w", err)
	}
	reasons := make(Reasons, len(file.Reasons))
	for i, r := range file.Reasons {
		key := decisionKey{r.Scope, r.CaseID, r.CaseRevision}
		if _, repeated := reasons[key]; repeated {
			return nil, fmt.Errorf("reasons[%d]: more than one reason for case %q revision %q", i, r.CaseID, r.CaseRevision)
		}
		reasons[key] = r.Reason
	}
	return reasons, nil
}

type Sources struct {
	results map[decisionKey]backtest.Result
	set     decisions.Set
	reasons Reasons
}

func NewSources(results []backtest.Result, set decisions.Set, reasons Reasons) Sources {
	indexed := make(map[decisionKey]backtest.Result, len(results))
	for _, r := range results {
		if !r.Counterfactual {
			indexed[decisionKey{r.Scope, r.CaseID, r.CaseRevision}] = r
		}
	}
	return Sources{results: indexed, set: set, reasons: reasons}
}

func (s Sources) DraftCase(p Proposal) (format.Case, int, error) {
	supporting := latest(p.Supporting, shownSupporting)
	counter := latest(p.Counterexamples, shownCounterexamples)
	c := format.Case{
		SchemaVersion: format.SchemaVersionV1,
		ID:            p.ID,
		DecisionKind:  DraftKind,
		Scope:         p.Scope,
		Question:      rubric,
		Context: fmt.Sprintf(
			"The decisions are of kind %q. %d supporting decisions were found and the most recent %d are shown. "+
				"%d counterexamples were found and the most recent %d are shown. "+
				"In %d more decisions the advice already recommended what the person chose. %d decisions were examined.",
			p.DecisionKind, len(p.Supporting), len(supporting), len(p.Counterexamples), len(counter), p.AlreadyAgreed, p.Examined),
	}
	stated := 0
	add := func(prefix, label string, refs []CaseRef, describe func(backtest.Result, decisions.Decision) string) error {
		for i, ref := range refs {
			key := decisionKey{p.Scope, ref.CaseID, ref.CaseRevision}
			r, found := s.results[key]
			d, decided := s.set.Find(p.Scope, ref.CaseID, ref.CaseRevision)
			if !found || !decided {
				return fmt.Errorf("proposal %s: case %q revision %q is not in the results and decisions supplied", p.ID, ref.CaseID, ref.CaseRevision)
			}
			if !recommends(r) {
				return fmt.Errorf("proposal %s: the result for case %q revision %q holds no recommendation to compare with the decision", p.ID, ref.CaseID, ref.CaseRevision)
			}
			summary := describe(r, d)
			if reason := strings.TrimSpace(s.reasons[key]); reason != "" {
				stated++
				summary += " Their stated reason: " + shorten(reason)
			} else {
				summary += " No reason was recorded."
			}
			c.Evidence = append(c.Evidence, format.Evidence{
				ID:      fmt.Sprintf("%s-%d", prefix, i+1),
				Label:   fmt.Sprintf("%s %d, decided %s", label, i+1, ref.DecidedAt),
				Ref:     "urn:dramaturg:decision:" + digest(ref.CaseID, ref.CaseRevision),
				Summary: summary,
			})
		}
		return nil
	}
	err := errors.Join(
		add("supporting", "Supporting decision", supporting, func(r backtest.Result, d decisions.Decision) string {
			if p.ChosenOption == "" {
				return fmt.Sprintf("The advice recommended this answer: %s Its reason: %s The person answered: %s",
					shorten(r.Advice.RecommendedAnswer), shorten(r.Advice.Reason), shorten(d.Answer))
			}
			return fmt.Sprintf("The advice recommended option %q. Its reason: %s The person chose option %q.",
				r.Advice.RecommendedOption, shorten(r.Advice.Reason), d.OptionID)
		}),
		add("counterexample", "Counterexample", counter, func(r backtest.Result, d decisions.Decision) string {
			return fmt.Sprintf("The advice recommended option %q. Its reason: %s The person chose option %q.",
				r.Advice.RecommendedOption, shorten(r.Advice.Reason), d.OptionID)
		}),
	)
	if err != nil {
		return format.Case{}, 0, err
	}
	var seen []string
	for _, e := range c.Evidence {
		seen = append(seen, e.Ref, e.Summary)
	}
	c.Revision = digest(seen...)
	return c, stated, nil
}

func (s Sources) Bound(p Proposal) bool {
	for _, refs := range [][]CaseRef{latest(p.Supporting, shownSupporting), latest(p.Counterexamples, shownCounterexamples)} {
		for _, ref := range refs {
			if s.results[decisionKey{p.Scope, ref.CaseID, ref.CaseRevision}].DecisionDigest == "" {
				return false
			}
		}
	}
	return true
}

func (p *Proposal) Drafted(advice format.Advice, runID string, stated int) {
	p.Draft = &Draft{Status: DraftAbstained, RunID: runID, StatedReasons: stated}
	if text := strings.TrimSpace(advice.RecommendedAnswer); advice.Verdict == format.VerdictRecommend && text != "" {
		p.Draft.Status = DraftDrafted
		p.ProposedText = text
	}
}

func (p *Proposal) DraftFailed(failure, runID string, stated int) {
	p.Draft = &Draft{Status: DraftFailed, RunID: runID, Failure: failure, StatedReasons: stated}
}

func recommends(r backtest.Result) bool {
	if r.Advice == nil || r.Advice.Verdict != format.VerdictRecommend {
		return false
	}
	recommended := r.Advice.RecommendedOption
	if r.ChosenOption == "" {
		recommended = r.Advice.RecommendedAnswer
	}
	return strings.TrimSpace(recommended) != ""
}

func latest(refs []CaseRef, limit int) []CaseRef {
	if len(refs) > limit {
		return refs[len(refs)-limit:]
	}
	return refs
}

func shorten(text string) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > shownRunes {
		return string(runes[:shownRunes]) + "…"
	}
	return string(runes)
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
