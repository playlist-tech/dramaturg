package format

import (
	"testing"
	"time"
)

func TestCompareRFC3339AfterUsesElapsedTimeAcrossLeapSeconds(t *testing.T) {
	const start = "2016-12-31T23:59:59.0000000001Z"
	for _, tc := range []struct {
		instant string
		want    int
	}{
		{"2016-12-31T23:59:60Z", 1},
		{"2016-12-31T23:59:60.0000000001Z", 0},
		{"2017-01-01T00:00:00Z", -1},
	} {
		if got, err := CompareRFC3339After(start, time.Second, tc.instant); err != nil || got != tc.want {
			t.Errorf("at %s: %d %v", tc.instant, got, err)
		}
	}
}
