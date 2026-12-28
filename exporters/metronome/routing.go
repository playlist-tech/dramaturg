package metronome

import (
	"errors"

	"github.com/playlist-tech/dramaturg/internal/decisions"
)

type flagSettlement struct {
	decisions.Settlement
	RoutedAnswerer string `json:"routed_answerer"`
}

func (s flagSettlement) allowsOwnerResponse() bool {
	if s == (flagSettlement{}) {
		return true
	}
	return s.ResolvedVia == "local" && s.ResolvedBy == "person" && s.RoutedAnswerer == ""
}

func (o *replayOutcome) checkRouting(workstream string) error {
	for i := range o.resolved {
		rec := &o.resolved[i]
		if rec.routingErr != nil && (workstream == "" || rec.rawWorkstream == workstream) {
			return rec.routingErr
		}
	}
	return nil
}

func (s flagSettlement) apply(rec *exportedRecord, dig digester) error {
	d := &rec.decision
	d.Settlement = s.Settlement
	if s.ResolvedBy == "policy" {
		d.Source = "automatic"
		d.AskedPersonID = ""
		d.HumanWait = ""
		d.Holds = nil
	}
	if !s.ValidFor(d.Source) || (!s.Routed() && s.RoutedAnswerer != "") {
		return errors.New("inconsistent routing markers on flag resolution")
	}
	if s.Routed() && d.Source == "human" {
		d.AnsweredPersonID = dig.formatAskedPersonID(rec.rawWorkstream, s.RoutedAnswerer)
	}
	return nil
}
