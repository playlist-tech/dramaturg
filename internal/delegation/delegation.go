package delegation

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/report"
	"github.com/playlist-tech/dramaturg/schemas"
)

const (
	SchemaVersion = "v1"
	StatusDraft   = "draft"

	FindingNotEnough = "not_enough_evidence"
	FindingSupports  = "supports_delegation"

	ReasonNoProspectiveEvidence     = "no_prospective_evidence"
	ReasonTooFewProspective         = "too_few_prospective"
	ReasonTooFewDecisions           = "too_few_decisions"
	ReasonAgreementBelow            = "agreement_below_threshold"
	ReasonProspectiveAgreementBelow = "prospective_agreement_below_threshold"
	ReasonOutcomesNotSupplied       = "outcomes_not_supplied"
	ReasonOutcomesImmature          = "outcomes_immature"
	ReasonAdverseOutcomes           = "adverse_outcomes"

	sourceHuman     = "human"
	sourceAutomatic = "automatic"
)

type Thresholds struct {
	MinDecisions        int    `json:"min_decisions"`
	MinProspective      int    `json:"min_prospective"`
	MinAgreementPercent int    `json:"min_agreement_percent"`
	MinMature           int    `json:"min_mature"`
	MaxAdverse          int    `json:"max_adverse"`
	AuditSamplePercent  int    `json:"audit_sample_percent"`
	ExpiresAfter        string `json:"expires_after"`
}

func Defaults() Thresholds {
	return Thresholds{
		MinDecisions: 30, MinProspective: 20, MinAgreementPercent: 95, MinMature: 10, MaxAdverse: 0,
		AuditSamplePercent: 20, ExpiresAfter: "720h",
	}
}

func (t Thresholds) check() error {
	expiry, err := time.ParseDuration(t.ExpiresAfter)
	switch {
	case t.MinDecisions < 1 || t.MinProspective < 1 || t.MinMature < 1:
		return errors.New("thresholds: the fewest decisions, prospective decisions and mature outcomes must each be at least 1")
	case t.MaxAdverse < 0:
		return errors.New("thresholds: the adverse outcome limit must not be negative")
	case t.MinAgreementPercent < 1 || t.MinAgreementPercent > 100:
		return errors.New("thresholds: agreement must be a percentage from 1 to 100")
	case t.AuditSamplePercent < 1 || t.AuditSamplePercent > 100:
		return errors.New("thresholds: the audit sample must be a percentage from 1 to 100")
	case err != nil || expiry <= 0:
		return errors.New("thresholds: the expiry must be a positive duration such as 720h")
	}
	return nil
}

type Evidence struct {
	Recommended int `json:"recommended"`
	Agreed      int `json:"agreed"`
	Disagreed   int `json:"disagreed"`
}

func (e Evidence) plus(other Evidence) Evidence {
	return Evidence{e.Recommended + other.Recommended, e.Agreed + other.Agreed, e.Disagreed + other.Disagreed}
}

func (e Evidence) agreementBelow(percent int) bool {
	return e.Agreed*100 < percent*e.Recommended
}

type Excluded struct {
	NotHuman           int `json:"not_human"`
	UnknownSource      int `json:"unknown_source"`
	NoScope            int `json:"no_scope"`
	SingleOption       int `json:"single_option"`
	FreeText           int `json:"free_text"`
	OptionsNotRecorded int `json:"options_not_recorded"`
	Abstained          int `json:"abstained"`
	NoComparison       int `json:"no_comparison"`
	NoAdviceLead       int `json:"no_advice_lead"`
}

type Rule struct {
	Status             string   `json:"status"`
	Scope              string   `json:"scope"`
	DecisionKind       string   `json:"decision_kind"`
	RecommendedOption  string   `json:"recommended_option"`
	Conditions         []string `json:"conditions"`
	Limits             []string `json:"limits"`
	ExpiresAfter       string   `json:"expires_after"`
	AuditSamplePercent int      `json:"audit_sample_percent"`
	RestoreReviewWhen  []string `json:"restore_review_when"`
}

type Assessment struct {
	Scope             string                `json:"scope"`
	DecisionKind      string                `json:"decision_kind"`
	RecommendedOption string                `json:"recommended_option"`
	Finding           string                `json:"finding"`
	Reasons           []string              `json:"reasons"`
	Prospective       Evidence              `json:"prospective"`
	Backtest          Evidence              `json:"backtest"`
	AgreedOutcomes    *report.OutcomeCounts `json:"prospective_agreed_outcomes,omitempty"`
	DraftRule         *Rule                 `json:"draft_rule,omitempty"`
}

type File struct {
	SchemaVersion        string       `json:"schema_version"`
	Thresholds           Thresholds   `json:"thresholds"`
	Assessments          []Assessment `json:"assessments"`
	Counterfactual       int          `json:"counterfactual"`
	BacktestAlsoRecorded int          `json:"backtest_also_recorded"`
	ProspectiveExcluded  Excluded     `json:"prospective_excluded"`
	BacktestExcluded     Excluded     `json:"backtest_excluded"`
}

type decisionKey struct {
	scope, caseID, revision string
}

type unit struct {
	scope, kind, option string
}

type gathered struct {
	evidence Evidence
	agreed   []backtest.Result
}

func Assess(results []backtest.Result, outcomes *report.Outcomes, thresholds Thresholds) (File, error) {
	if err := thresholds.check(); err != nil {
		return File{}, err
	}
	file := File{SchemaVersion: SchemaVersion, Thresholds: thresholds, Assessments: []Assessment{}}
	var recorded, replayed []backtest.Result
	wasRecorded := make(map[decisionKey]bool)
	wasReplayed := make(map[decisionKey]bool)
	for _, r := range results {
		key := decisionKey{r.Scope, r.CaseID, r.CaseRevision}
		switch {
		case r.Counterfactual:
			file.Counterfactual++
		case r.RecordedAdvice:
			if wasRecorded[key] {
				return File{}, fmt.Errorf("case %q revision %q has more than one result with recorded advice", r.CaseID, r.CaseRevision)
			}
			wasRecorded[key] = true
			recorded = append(recorded, r)
		default:
			if wasReplayed[key] {
				return File{}, fmt.Errorf("case %q revision %q has more than one backtest result", r.CaseID, r.CaseRevision)
			}
			wasReplayed[key] = true
			replayed = append(replayed, r)
		}
	}
	replayed = slices.DeleteFunc(replayed, func(r backtest.Result) bool {
		if wasRecorded[decisionKey{r.Scope, r.CaseID, r.CaseRevision}] {
			file.BacktestAlsoRecorded++
			return true
		}
		return false
	})
	units := make(map[unit]bool)
	prospective := gather(recorded, &file.ProspectiveExcluded)
	backtested := gather(replayed, &file.BacktestExcluded)
	for key := range prospective {
		units[key] = true
	}
	for key := range backtested {
		units[key] = true
	}
	for key := range units {
		a := Assessment{Scope: key.scope, DecisionKind: key.kind, RecommendedOption: key.option, Finding: FindingNotEnough, Reasons: []string{}}
		var agreed []backtest.Result
		if found := prospective[key]; found != nil {
			a.Prospective, agreed = found.evidence, found.agreed
		}
		if found := backtested[key]; found != nil {
			a.Backtest = found.evidence
		}
		all := a.Prospective.plus(a.Backtest)
		switch {
		case a.Prospective.Recommended == 0:
			a.Reasons = append(a.Reasons, ReasonNoProspectiveEvidence)
		case a.Prospective.Recommended < thresholds.MinProspective:
			a.Reasons = append(a.Reasons, ReasonTooFewProspective)
		}
		if all.Recommended < thresholds.MinDecisions {
			a.Reasons = append(a.Reasons, ReasonTooFewDecisions)
		}
		if all.agreementBelow(thresholds.MinAgreementPercent) {
			a.Reasons = append(a.Reasons, ReasonAgreementBelow)
		}
		if a.Prospective.Recommended > 0 && a.Prospective.agreementBelow(thresholds.MinAgreementPercent) {
			a.Reasons = append(a.Reasons, ReasonProspectiveAgreementBelow)
		}
		if outcomes == nil {
			a.Reasons = append(a.Reasons, ReasonOutcomesNotSupplied)
		} else {
			followUp, err := outcomes.Summarize(agreed)
			if err != nil {
				return File{}, err
			}
			counts := followUp.Agreed
			a.AgreedOutcomes = &counts
			if counts.Clean < thresholds.MinMature {
				a.Reasons = append(a.Reasons, ReasonOutcomesImmature)
			}
			if counts.Adverse > thresholds.MaxAdverse {
				a.Reasons = append(a.Reasons, ReasonAdverseOutcomes)
			}
		}
		if len(a.Reasons) == 0 {
			a.Finding = FindingSupports
			a.DraftRule = draft(key, thresholds)
		}
		file.Assessments = append(file.Assessments, a)
	}
	slices.SortFunc(file.Assessments, func(a, b Assessment) int {
		return cmp.Or(cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.DecisionKind, b.DecisionKind), cmp.Compare(a.RecommendedOption, b.RecommendedOption))
	})
	return file, nil
}

func gather(results []backtest.Result, excluded *Excluded) map[unit]*gathered {
	units := make(map[unit]*gathered)
	for _, r := range results {
		recommends := r.Advice != nil && r.Advice.Verdict == format.VerdictRecommend
		switch {
		case r.Source == sourceAutomatic:
			excluded.NotHuman++
		case r.Source != sourceHuman:
			excluded.UnknownSource++
		case r.Scope == "":
			excluded.NoScope++
		case r.ChosenOption == "":
			excluded.FreeText++
		case r.OptionCount == nil:
			excluded.OptionsNotRecorded++
		case *r.OptionCount < 2:
			excluded.SingleOption++
		case r.RecordedAdvice && !leads(r.AdviceLead):
			excluded.NoAdviceLead++
		case !recommends:
			excluded.Abstained++
		case r.Agreed == nil || r.Status != backtest.StatusExact || r.Advice.RecommendedOption == "":
			excluded.NoComparison++
		default:
			key := unit{r.Scope, r.DecisionKind, r.Advice.RecommendedOption}
			if units[key] == nil {
				units[key] = &gathered{}
			}
			found := units[key]
			found.evidence.Recommended++
			if *r.Agreed {
				found.evidence.Agreed++
				found.agreed = append(found.agreed, r)
			} else {
				found.evidence.Disagreed++
			}
		}
	}
	return units
}

func leads(recorded string) bool {
	lead, err := time.ParseDuration(recorded)
	return err == nil && lead > 0
}

func draft(key unit, thresholds Thresholds) *Rule {
	return &Rule{
		Status:            StatusDraft,
		Scope:             key.scope,
		DecisionKind:      key.kind,
		RecommendedOption: key.option,
		Conditions: []string{
			"the question is of this decision kind in this scope and offers more than one option",
			"a current recommendation for this question names this option and is not an abstention",
			"the recommendation was produced for the question's current revision and its intended owner",
		},
		Limits: []string{
			"applies to this option only; any other recommendation goes to the owner",
			"never applies to a question the host does not let the owner settle alone",
			"the owner can revoke the rule at any time",
		},
		ExpiresAfter:       thresholds.ExpiresAfter,
		AuditSamplePercent: thresholds.AuditSamplePercent,
		RestoreReviewWhen: []string{
			"an adverse outcome is linked to a decision made under the rule",
			"the owner disagrees with a sampled decision often enough that agreement falls below the threshold in this file",
			"the options offered for this decision kind change",
			"the rule expires",
		},
	}
}

func Parse(data []byte) (File, error) {
	var file File
	if err := format.DecodeDocument(data, schemas.DelegationSchemaJSON, &file); err != nil {
		return File{}, err
	}
	if err := file.Thresholds.check(); err != nil {
		return File{}, err
	}
	counts := []int{file.Counterfactual, file.BacktestAlsoRecorded}
	for _, e := range []Excluded{file.ProspectiveExcluded, file.BacktestExcluded} {
		counts = append(counts, e.NotHuman, e.UnknownSource, e.NoScope, e.SingleOption, e.FreeText, e.OptionsNotRecorded, e.Abstained, e.NoComparison, e.NoAdviceLead)
	}
	for _, a := range file.Assessments {
		for _, e := range []Evidence{a.Prospective, a.Backtest} {
			if e.Agreed+e.Disagreed != e.Recommended {
				return File{}, fmt.Errorf("assessment for %q: agreed and disagreed must add up to recommended", a.DecisionKind)
			}
			counts = append(counts, e.Agreed, e.Disagreed)
		}
		if o := a.AgreedOutcomes; o != nil {
			if o.Decisions != a.Prospective.Agreed || o.Adverse+o.Clean+o.Pending+o.Unknown != o.Decisions {
				return File{}, fmt.Errorf("assessment for %q: outcomes must cover the prospective decisions that agreed", a.DecisionKind)
			}
			counts = append(counts, o.Adverse, o.Clean, o.Pending, o.Unknown)
		}
		if (a.Finding == FindingSupports) != (len(a.Reasons) == 0) {
			return File{}, fmt.Errorf("assessment for %q: only a finding with no reasons against it can support delegation", a.DecisionKind)
		}
	}
	if slices.ContainsFunc(counts, func(n int) bool { return n < 0 }) {
		return File{}, errors.New("counts must not be negative")
	}
	return file, nil
}

func Marshal(file File) ([]byte, error) {
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
