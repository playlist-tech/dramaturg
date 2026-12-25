package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

const (
	SchemaVersion   = "v1"
	DefaultMinCases = 10

	resultSuffix = ".result.json"
	unknownKind  = "unknown"

	sourceHuman     = "human"
	sourceAutomatic = "automatic"
)

var (
	statuses      = []string{backtest.StatusExact, backtest.StatusJudged, backtest.StatusAbstained, backtest.StatusFailed, backtest.StatusNotScored}
	wrongOutcomes = []string{"reopened", "reverted", "rolled_back"}
)

type Report struct {
	SchemaVersion string        `json:"schema_version"`
	Cases         int           `json:"cases"`
	MinCases      int           `json:"min_cases"`
	Kinds         []Kind        `json:"kinds"`
	Agreements    Agreements    `json:"agreements"`
	BlockerKeys   BlockerKeys   `json:"blocker_keys"`
	Failures      []FailureKind `json:"failures"`
	RunnerTime    RunnerTime    `json:"runner_time"`
	HumanWait     HumanWait     `json:"human_wait"`
	Usage         *Usage        `json:"usage,omitempty"`
}

type Kind struct {
	DecisionKind string `json:"decision_kind"`
	Cases        int    `json:"cases"`
	EnoughData   bool   `json:"enough_data"`
	ExactMatch   Group  `json:"exact_match"`
	JudgedMatch  Group  `json:"judged_match"`
	Disagreed    Group  `json:"disagreed"`
	Abstained    Group  `json:"abstained"`
	Failed       Group  `json:"failed"`
	NotScored    Group  `json:"not_scored"`
}

type Group struct {
	Count int      `json:"count"`
	Rate  *float64 `json:"rate,omitempty"`
}

type Agreements struct {
	Total      int `json:"total"`
	WentWrong  int `json:"went_wrong"`
	Clean      int `json:"clean"`
	Reopened   int `json:"reopened"`
	Reverted   int `json:"reverted"`
	RolledBack int `json:"rolled_back"`
	Unknown    int `json:"unknown"`
}

type BlockerKeys struct {
	Distinct     int `json:"distinct"`
	CasesWithKey int `json:"cases_with_key"`
	SharedKeys   int `json:"shared_keys"`
}

type FailureKind struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type RunnerTime struct {
	Cases    int    `json:"cases"`
	MedianMS *int64 `json:"median_ms,omitempty"`
	P90MS    *int64 `json:"p90_ms,omitempty"`
}

type HumanWait struct {
	Measured      int      `json:"measured"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
	NotApplicable int      `json:"not_applicable"`
	Unknown       int      `json:"unknown"`
}

type Usage struct {
	Runs           int     `json:"runs"`
	RunsFound      int     `json:"runs_found"`
	RunsWithUsage  int     `json:"runs_with_usage"`
	InputTokens    int64   `json:"input_tokens"`
	OutputTokens   int64   `json:"output_tokens"`
	CostUSD        float64 `json:"cost_usd"`
	RunsWithCost   int     `json:"runs_with_cost"`
	RunsWithTokens int     `json:"runs_with_tokens"`
}

func ReadResults(dir string) ([]backtest.Result, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*"+resultSuffix))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no %s files in %s", "*"+resultSuffix, dir)
	}
	sort.Strings(paths)
	results := make([]backtest.Result, 0, len(paths))
	for _, path := range paths {
		result, err := readResult(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		results = append(results, result)
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].CaseID < results[j].CaseID })
	return results, nil
}

func readResult(path string) (backtest.Result, error) {
	var result backtest.Result
	f, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, format.MaxDocumentBytes+1))
	if err != nil {
		return result, err
	}
	if len(data) > format.MaxDocumentBytes {
		return result, errors.New("result is larger than the document limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return result, err
	}
	return result, check(result)
}

func check(result backtest.Result) error {
	if !slices.Contains(statuses, result.Status) {
		return fmt.Errorf("status %q is not one of %s", result.Status, strings.Join(statuses, ", "))
	}
	scored := result.Status == backtest.StatusExact || result.Status == backtest.StatusJudged
	if scored && result.Agreed == nil {
		return fmt.Errorf("status %s needs agreed", result.Status)
	}
	if !scored && result.Agreed != nil {
		return fmt.Errorf("status %s cannot carry agreed", result.Status)
	}
	if result.HumanWait != "" {
		wait, err := time.ParseDuration(result.HumanWait)
		if err != nil || wait < 0 {
			return fmt.Errorf("human_wait %q is not a non-negative duration", result.HumanWait)
		}
	}
	if result.DurationMS < 0 {
		return errors.New("duration_ms is negative")
	}
	return nil
}

func Build(results []backtest.Result, records []record.Run, minCases int) Report {
	if minCases < 1 {
		minCases = DefaultMinCases
	}
	report := Report{
		SchemaVersion: SchemaVersion,
		Cases:         len(results),
		MinCases:      minCases,
		Kinds:         kinds(results, minCases),
		Failures:      []FailureKind{},
	}

	keyCases := map[string]int{}
	failures := map[string]int{}
	var durations []int64
	var waits []float64
	for _, result := range results {
		if agreed(result) {
			report.Agreements.Total++
			switch result.Outcome {
			case "clean":
				report.Agreements.Clean++
			case "reopened":
				report.Agreements.Reopened++
			case "reverted":
				report.Agreements.Reverted++
			case "rolled_back":
				report.Agreements.RolledBack++
			default:
				report.Agreements.Unknown++
			}
			if slices.Contains(wrongOutcomes, result.Outcome) {
				report.Agreements.WentWrong++
			}
		}
		if result.BlockerKey != "" {
			keyCases[result.BlockerKey]++
			report.BlockerKeys.CasesWithKey++
		}
		if result.Status == backtest.StatusFailed {
			reason := result.Failure
			if reason == "" {
				reason = record.OutcomeError
			}
			failures[reason]++
		}
		durations = append(durations, result.DurationMS)
		switch {
		case result.Source == sourceAutomatic:
			report.HumanWait.NotApplicable++
		case result.Source == sourceHuman && result.HumanWait != "":
			wait, _ := time.ParseDuration(result.HumanWait)
			waits = append(waits, wait.Seconds())
		default:
			report.HumanWait.Unknown++
		}
	}

	report.BlockerKeys.Distinct = len(keyCases)
	for _, count := range keyCases {
		if count > 1 {
			report.BlockerKeys.SharedKeys++
		}
	}
	for reason, count := range failures {
		report.Failures = append(report.Failures, FailureKind{Reason: reason, Count: count})
	}
	sort.Slice(report.Failures, func(i, j int) bool {
		if report.Failures[i].Count != report.Failures[j].Count {
			return report.Failures[i].Count > report.Failures[j].Count
		}
		return report.Failures[i].Reason < report.Failures[j].Reason
	})

	report.RunnerTime.Cases = len(durations)
	if len(durations) > 0 {
		slices.Sort(durations)
		median := int64(math.Round(middle(durations)))
		p90 := durations[nearestRank(len(durations), 0.9)]
		report.RunnerTime.MedianMS, report.RunnerTime.P90MS = &median, &p90
	}
	report.HumanWait.Measured = len(waits)
	if len(waits) > 0 {
		slices.Sort(waits)
		median := middle(waits)
		p90 := waits[nearestRank(len(waits), 0.9)]
		report.HumanWait.MedianSeconds, report.HumanWait.P90Seconds = &median, &p90
	}
	if records != nil {
		report.Usage = usage(results, records)
	}
	return report
}

func agreed(result backtest.Result) bool {
	return result.Agreed != nil && *result.Agreed
}

func kinds(results []backtest.Result, minCases int) []Kind {
	byKind := map[string]*Kind{}
	for _, result := range results {
		name := result.DecisionKind
		if name == "" {
			name = unknownKind
		}
		kind := byKind[name]
		if kind == nil {
			kind = &Kind{DecisionKind: name}
			byKind[name] = kind
		}
		kind.Cases++
		switch {
		case result.Status == backtest.StatusExact && agreed(result):
			kind.ExactMatch.Count++
		case result.Status == backtest.StatusJudged && agreed(result):
			kind.JudgedMatch.Count++
		case result.Status == backtest.StatusExact || result.Status == backtest.StatusJudged:
			kind.Disagreed.Count++
		case result.Status == backtest.StatusAbstained:
			kind.Abstained.Count++
		case result.Status == backtest.StatusFailed:
			kind.Failed.Count++
		default:
			kind.NotScored.Count++
		}
	}
	out := make([]Kind, 0, len(byKind))
	for _, kind := range byKind {
		kind.EnoughData = kind.Cases >= minCases
		if kind.EnoughData {
			for _, group := range []*Group{&kind.ExactMatch, &kind.JudgedMatch, &kind.Disagreed, &kind.Abstained, &kind.Failed, &kind.NotScored} {
				rate := float64(group.Count) / float64(kind.Cases)
				group.Rate = &rate
			}
		}
		out = append(out, *kind)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DecisionKind < out[j].DecisionKind })
	return out
}

func usage(results []backtest.Result, records []record.Run) *Usage {
	byID := map[string]record.Run{}
	for _, run := range records {
		byID[run.RunID] = run
	}
	out := &Usage{}
	seen := map[string]bool{}
	for _, result := range results {
		for _, id := range []string{result.RunID, result.JudgeRunID} {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out.Runs++
			run, found := byID[id]
			if !found {
				continue
			}
			out.RunsFound++
			tokens := run.InputTokens != nil || run.OutputTokens != nil
			if tokens {
				out.RunsWithTokens++
			}
			if run.InputTokens != nil {
				out.InputTokens += *run.InputTokens
			}
			if run.OutputTokens != nil {
				out.OutputTokens += *run.OutputTokens
			}
			if run.CostUSD != nil {
				out.RunsWithCost++
				out.CostUSD += *run.CostUSD
			}
			if tokens || run.CostUSD != nil {
				out.RunsWithUsage++
			}
		}
	}
	return out
}

func middle[T int64 | float64](sorted []T) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return float64(sorted[n/2])
	}
	return (float64(sorted[n/2-1]) + float64(sorted[n/2])) / 2
}

func nearestRank(n int, quantile float64) int {
	rank := int(math.Ceil(quantile * float64(n)))
	if rank < 1 {
		rank = 1
	}
	return rank - 1
}
