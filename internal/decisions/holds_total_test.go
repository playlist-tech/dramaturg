package decisions_test

import (
	"strings"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/decisions"
)

func heldDecision(wait string) []byte {
	field := ""
	if wait != "" {
		field = `"human_wait":"` + wait + `",`
	}
	return document(`{
		"scope":"example","case_id":"change-1","case_revision":"r1",
		"source":"human","decided_at":"2026-01-15T12:10:00Z","option_id":"hold",
		"asked_person_id":"p1",` + field + `"outcome":"clean",
		"holds":[
			{"since":"2026-01-15T12:00:00Z","until":"2026-01-15T12:04:00Z"},
			{"since":"2026-01-15T12:05:00Z","until":"2026-01-15T12:10:00Z"}
		]
	}`)
}

func TestHoldsLongerThanTheMeasuredWaitAreRefusedWhenTheFileLoads(t *testing.T) {
	if _, err := decisions.Parse(heldDecision("8m")); err == nil || !strings.Contains(err.Error(), "decisions[0].holds: total exceeds human_wait") {
		t.Errorf("nine minutes of holds in an eight minute wait: %v", err)
	}
	for _, wait := range []string{"9m", "10m", ""} {
		if _, err := decisions.Parse(heldDecision(wait)); err != nil {
			t.Errorf("holds within a wait of %q were refused: %v", wait, err)
		}
	}
}
