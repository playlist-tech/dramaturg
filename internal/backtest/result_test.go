package backtest_test

import (
	"encoding/json"
	"testing"

	"github.com/playlist-tech/dramaturg/internal/backtest"
)

func TestResultDistinguishesDisagreementFromUnscoredAndZeroWaitFromUnknown(t *testing.T) {
	no := false
	for _, tt := range []struct {
		result       backtest.Result
		scored, wait bool
	}{
		{backtest.Result{Status: "exact", Agreed: &no, HumanWait: "0s"}, true, true},
		{backtest.Result{Status: "judged", Agreed: &no}, true, false},
		{backtest.Result{Status: "not_scored", Source: "automatic"}, false, false},
		{backtest.Result{Status: "abstained"}, false, false},
		{backtest.Result{Status: "failed", Failure: "timeout"}, false, false},
	} {
		b, err := json.Marshal(tt.result)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(b, &fields); err != nil {
			t.Fatal(err)
		}
		agreed, scored := fields["agreed"]
		wait, measured := fields["human_wait"]
		if scored != tt.scored || scored && agreed != false || measured != tt.wait || measured && wait != "0s" {
			t.Errorf("unexpected representation: %s", b)
		}
	}
}
