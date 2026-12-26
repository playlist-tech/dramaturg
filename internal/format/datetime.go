package format

import (
	"errors"
	"strings"
	"time"
)

var errInvalidRFC3339 = errors.New("must be an RFC 3339 timestamp")

type parsedInstant struct {
	posix      time.Time
	baseMinute time.Time
	inLeapSec  bool
	leapNanos  int
}

func ParseRFC3339DateTime(s string) (time.Time, error) {
	inst, err := parseRFC3339Instant(s)
	if err != nil {
		return time.Time{}, err
	}
	return inst.posix, nil
}

func RFC3339Elapsed(start, end string) (time.Duration, error) {
	a, err := parseRFC3339Instant(start)
	if err != nil {
		return 0, err
	}
	b, err := parseRFC3339Instant(end)
	if err != nil {
		return 0, err
	}
	return elapsedBetween(a, b), nil
}

func elapsedBetween(a, b parsedInstant) time.Duration {
	switch {
	case !a.inLeapSec && !b.inLeapSec:
		return b.posix.Sub(a.posix)
	case !a.inLeapSec && b.inLeapSec:
		nextMinute := b.baseMinute.Add(time.Minute)
		if a.posix.Before(nextMinute) {
			return nextMinute.Sub(a.posix) + time.Duration(b.leapNanos)
		}
		return -(a.posix.Sub(nextMinute) + (time.Second - time.Duration(b.leapNanos)))
	case a.inLeapSec && !b.inLeapSec:
		return -elapsedBetween(b, a)
	default:
		if a.baseMinute.Equal(b.baseMinute) {
			return time.Duration(b.leapNanos - a.leapNanos)
		}
		if a.baseMinute.Before(b.baseMinute) {
			nextA := a.baseMinute.Add(time.Minute)
			nextB := b.baseMinute.Add(time.Minute)
			return (time.Second - time.Duration(a.leapNanos)) + nextB.Sub(nextA) + time.Duration(b.leapNanos)
		}
		return -elapsedBetween(b, a)
	}
}

func parseRFC3339Instant(s string) (parsedInstant, error) {
	if len(s) < 20 {
		return parsedInstant{}, errInvalidRFC3339
	}
	year, ok := parseFixedDigits(s[0:4])
	if !ok || s[4] != '-' {
		return parsedInstant{}, errInvalidRFC3339
	}
	month, ok := parseFixedDigits(s[5:7])
	if !ok || month < 1 || month > 12 || s[7] != '-' {
		return parsedInstant{}, errInvalidRFC3339
	}
	day, ok := parseFixedDigits(s[8:10])
	if !ok || day < 1 || day > daysInMonth(year, month) {
		return parsedInstant{}, errInvalidRFC3339
	}
	if s[10] != 'T' && s[10] != 't' {
		return parsedInstant{}, errInvalidRFC3339
	}
	hour, ok := parseFixedDigits(s[11:13])
	if !ok || hour > 23 || s[13] != ':' {
		return parsedInstant{}, errInvalidRFC3339
	}
	minute, ok := parseFixedDigits(s[14:16])
	if !ok || minute > 59 || s[16] != ':' {
		return parsedInstant{}, errInvalidRFC3339
	}
	second, ok := parseFixedDigits(s[17:19])
	if !ok || second > 60 {
		return parsedInstant{}, errInvalidRFC3339
	}

	pos := 19
	nanos := 0
	if pos < len(s) && s[pos] == '.' {
		pos++
		fracStart := pos
		scale := 100000000
		for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
			if scale > 0 {
				nanos += int(s[pos]-'0') * scale
				scale /= 10
			}
			pos++
		}
		if pos == fracStart {
			return parsedInstant{}, errInvalidRFC3339
		}
	}

	rem := s[pos:]
	var loc *time.Location
	switch {
	case len(rem) == 1 && (rem[0] == 'Z' || rem[0] == 'z'):
		loc = time.UTC
	case len(rem) == 6 && (rem[0] == '+' || rem[0] == '-') && rem[3] == ':':
		offHour, okH := parseFixedDigits(rem[1:3])
		offMin, okM := parseFixedDigits(rem[4:6])
		if !okH || !okM || offHour > 23 || offMin > 59 {
			return parsedInstant{}, errInvalidRFC3339
		}
		offsetSeconds := (offHour*60 + offMin) * 60
		if rem[0] == '-' {
			offsetSeconds = -offsetSeconds
		}
		if offsetSeconds == 0 {
			loc = time.UTC
		} else {
			loc = time.FixedZone("", offsetSeconds)
		}
	default:
		return parsedInstant{}, errInvalidRFC3339
	}

	baseMin := time.Date(year, time.Month(month), day, hour, minute, 0, 0, loc).UTC()
	if second == 60 {
		if baseMin.Hour() != 23 || baseMin.Minute() != 59 {
			return parsedInstant{}, errInvalidRFC3339
		}
		return parsedInstant{
			posix:      time.Date(year, time.Month(month), day, hour, minute, 59, 999999999, loc),
			baseMinute: baseMin,
			inLeapSec:  true,
			leapNanos:  nanos,
		}, nil
	}

	return parsedInstant{
		posix:      time.Date(year, time.Month(month), day, hour, minute, second, nanos, loc),
		baseMinute: baseMin,
	}, nil
}

func parseFixedDigits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, len(s) > 0
}

func daysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	default:
		return 0
	}
}

func CompareRFC3339(a, b string) (int, error) {
	first, err := parseRFC3339Instant(a)
	if err != nil {
		return 0, err
	}
	second, err := parseRFC3339Instant(b)
	if err != nil {
		return 0, err
	}
	if order := first.baseMinute.Compare(second.baseMinute); order != 0 {
		return order, nil
	}
	return strings.Compare(secondWithinMinute(a), secondWithinMinute(b)), nil
}

func secondWithinMinute(s string) string {
	part := s[17:]
	part = part[:strings.IndexAny(part, "Zz+-")]
	if whole, fraction, ok := strings.Cut(part, "."); ok {
		return whole + strings.TrimRight(fraction, "0")
	}
	return part
}
