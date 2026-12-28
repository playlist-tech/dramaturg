package delegation

import (
	"errors"
	"fmt"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/report"
)

type personIndex struct {
	target string
	ids    map[decisionKey]string
}

func AssessByPerson(results []backtest.Result, outcomes *report.Outcomes, thresholds Thresholds, set decisions.Set, target string) (File, error) {
	if target != "" && !attachment.ValidRecipient(target) {
		return File{}, errors.New("--for-person requires an opaque recipient ID")
	}
	people := personIndex{target: target, ids: make(map[decisionKey]string)}
	for _, r := range results {
		if r.Counterfactual || (r.Source != sourceHuman && r.Source != sourceAutomatic) {
			continue
		}
		d, ok := set.Find(r.Scope, r.CaseID, r.CaseRevision)
		if !ok || r.Settlement != d.Settlement || r.Source != d.Source || r.ChosenOption != d.OptionID || (r.DecisionDigest != "" && r.DecisionDigest != backtest.DecisionDigest(d)) {
			return File{}, fmt.Errorf("case %q revision %q: the decisions file does not match the result", r.CaseID, r.CaseRevision)
		}
		if d.AskedPersonID != "" && !attachment.ValidRecipient(d.AskedPersonID) {
			return File{}, fmt.Errorf("case %q revision %q: asked_person_id must be an opaque recipient ID", r.CaseID, r.CaseRevision)
		}
		people.ids[decisionKey{r.Scope, r.CaseID, r.CaseRevision}] = d.AskedPersonID
	}
	return assess(results, outcomes, thresholds, &people)
}

func (f File) checkPeople() error {
	if f.ForPerson != "" && (!f.ByPerson || !attachment.ValidRecipient(f.ForPerson)) {
		return errors.New("for_person requires personal evidence and an opaque recipient ID")
	}
	for _, a := range f.Assessments {
		if f.ByPerson != (a.AskedPersonID != "") || (a.AskedPersonID != "" && !attachment.ValidRecipient(a.AskedPersonID)) || (f.ForPerson != "" && a.AskedPersonID != f.ForPerson) {
			return errors.New("assessment does not match the requested person grouping")
		}
		if a.DraftRule != nil && a.DraftRule.AskedPersonID != a.AskedPersonID {
			return errors.New("draft rule and assessment must name the same asked person")
		}
	}
	return nil
}
