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
	otherFailure = "other"

	sourceHuman     = "human"
	sourceAutomatic = "automatic"
)

var (
	statuses      = []string{backtest.StatusExact, backtest.StatusJudged, backtest.StatusAbstained, backtest.StatusFailed, backtest.StatusNotScored}
	wrongOutcomes = []string{"reopened", "reverted", "rolled_back"}

	failureReasons = []string{
		record.OutcomeInvalidCase, record.OutcomeTimeout, record.OutcomeRunnerFailed, record.OutcomeNoAdvice,
		record.OutcomeInvalidAdvice, record.OutcomeOutputFailed, record.OutcomeError, "invalid_decision",
		backtest.FailureAdviceAfterDecision, backtest.FailureRecipientChanged, backtest.FailureRecipientUnverified,
	}
)

var ErrNoResults = errors.New("no results")

type Options struct {
	MinCases     int
	MinHumanWait *time.Duration
	Open         *Snapshot
}

type Report struct {
	Counterfactual bool      `json:"counterfactual,omitempty"`
	RecordedAdvice bool      `json:"recorded_advice,omitempty"`
	Coverage       *Coverage `json:"coverage,omitempty"`
	SchemaVersion  string    `json:"schema_version"`
	Cases          int       `json:"cases"`
	MinCases       int       `json:"min_cases"`
	MinHumanWait   string    `json:"min_human_wait,omitempty"`
	Comparisons
	Routed      *Comparisons  `json:"routed,omitempty"`
	BlockerKeys BlockerKeys   `json:"blocker_keys"`
	Failures    []FailureKind `json:"failures"`
	RunnerTime  RunnerTime    `json:"runner_time"`
	HumanWait   HumanWait     `json:"human_wait"`
	Usage       *Usage        `json:"usage,omitempty"`
	Open        *Open         `json:"open_questions,omitempty"`
	Responses   *Responses    `json:"responses,omitempty"`
	FollowUp    *FollowUp     `json:"follow_up,omitempty"`
}

type Comparisons struct {
	Cohorts      Cohorts       `json:"cohorts"`
	SingleOption *SingleOption `json:"single_option,omitempty"`
	Kinds        []Kind        `json:"kinds"`
	Choices      []Choices     `json:"choices"`
	Confidence   []Confidence  `json:"confidence"`
	MissingFacts MissingFacts  `json:"missing_facts"`
	Agreements   Agreements    `json:"agreements"`
}

type Kind struct {
	DecisionKind        string `json:"decision_kind"`
	Cases               int    `json:"cases"`
	EnoughData          bool   `json:"enough_data"`
	ExactMatch          Group  `json:"exact_match"`
	JudgedMatch         Group  `json:"judged_match"`
	Disagreed           Group  `json:"disagreed"`
	Abstained           Group  `json:"abstained"`
	Failed              Group  `json:"failed"`
	ComparisonAbstained Group  `json:"comparison_abstained"`
	NotScored           Group  `json:"not_scored"`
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
	NotRun   int    `json:"not_run"`
	MedianMS *int64 `json:"median_ms,omitempty"`
	P90MS    *int64 `json:"p90_ms,omitempty"`
}

type HumanWait struct {
	Measured                  int      `json:"measured"`
	MedianSeconds             *float64 `json:"median_seconds,omitempty"`
	P90Seconds                *float64 `json:"p90_seconds,omitempty"`
	WithHold                  int      `json:"with_hold"`
	OutsideHoldsMedianSeconds *float64 `json:"outside_holds_median_seconds,omitempty"`
	OutsideHoldsP90Seconds    *float64 `json:"outside_holds_p90_seconds,omitempty"`
	NotApplicable             int      `json:"not_applicable"`
	Unknown                   int      `json:"unknown"`
}

type Usage struct {
	Runs                 int      `json:"runs"`
	RunsFound            int      `json:"runs_found"`
	InputTokens          *int64   `json:"input_tokens,omitempty"`
	RunsWithInputTokens  int      `json:"runs_with_input_tokens"`
	OutputTokens         *int64   `json:"output_tokens,omitempty"`
	RunsWithOutputTokens int      `json:"runs_with_output_tokens"`
	CostUSD              *float64 `json:"cost_usd,omitempty"`
	RunsWithCost         int      `json:"runs_with_cost"`
}

func ReadResults(dir string) ([]backtest.Result, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), resultSuffix) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("%w: no %s files in %s", ErrNoResults, "*"+resultSuffix, dir)
	}
	results := make([]backtest.Result, 0, len(paths))
	for _, path := range paths {
		result, err := readResult(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if len(results) > 0 && result.Counterfactual != results[0].Counterfactual {
			return nil, errors.New("report counterfactual simulations and historical results in separate directories")
		}
		if len(results) > 0 && result.RecordedAdvice != results[0].RecordedAdvice {
			return nil, errors.New("report recorded advice and replayed results in separate directories")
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
	data, err := io.ReadAll(io.LimitReader(f, backtest.MaxResultBytes+1))
	if err != nil {
		return result, err
	}
	if len(data) > backtest.MaxResultBytes {
		return result, errors.New("result is larger than the result file limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return result, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return result, errors.New("data after the result object")
	}
	return result, check(result)
}

func check(result backtest.Result) error {
	if !result.ValidFor(result.Source) || (result.ResolvedBy == "policy" && (result.Status != backtest.StatusNotScored || result.HumanWait != "")) {
		return errors.New("inconsistent resolution markers or scored policy decision")
	}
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
	if result.Status == backtest.StatusExact && result.ChosenOption != "" {
		if result.Advice == nil || result.Advice.RecommendedOption == "" {
			return errors.New("an exact comparison with a recorded choice needs a recommended option")
		}
		if *result.Agreed != (result.Advice.RecommendedOption == result.ChosenOption) {
			return errors.New("agreed contradicts the chosen and recommended options")
		}
	}
	if result.HumanWait != "" {
		wait, err := time.ParseDuration(result.HumanWait)
		if err != nil || wait < 0 {
			return fmt.Errorf("human_wait %q is not a non-negative duration", result.HumanWait)
		}
	}
	if _, err := held(result); err != nil {
		return err
	}
	if result.DurationMS < 0 {
		return errors.New("duration_ms is negative")
	}
	if result.OptionCount != nil && *result.OptionCount < 0 {
		return errors.New("option_count is negative")
	}
	if result.RecordedAdvice && result.Counterfactual {
		return errors.New("recorded advice cannot be a counterfactual simulation")
	}
	if result.AdviceLead != "" {
		lead, err := time.ParseDuration(result.AdviceLead)
		if err != nil || lead <= 0 || !result.RecordedAdvice {
			return fmt.Errorf("advice_lead %q is not a positive duration on recorded advice", result.AdviceLead)
		}
	}
	return nil
}

func held(result backtest.Result) (time.Duration, error) {
	if len(result.Holds) == 0 {
		return 0, nil
	}
	if result.Source != sourceHuman {
		return 0, errors.New("holds need a decision by a person")
	}
	var total time.Duration
	for i, hold := range result.Holds {
		length, err := format.RFC3339Elapsed(hold.Since, hold.Until)
		if err != nil || length <= 0 {
			return 0, fmt.Errorf("holds[%d] is not an interval of RFC 3339 times with since before until", i)
		}
		if i > 0 {
			if order, err := format.CompareRFC3339(result.Holds[i-1].Until, hold.Since); err != nil || order > 0 {
				return 0, fmt.Errorf("holds[%d] starts before the previous hold ends", i)
			}
		}
		total += length
	}
	if result.HumanWait == "" {
		return 0, nil
	}
	if wait, err := time.ParseDuration(result.HumanWait); err != nil || total > wait {
		return 0, errors.New("holds total more than human_wait")
	}
	return total, nil
}

func Build(results []backtest.Result, records []record.Run, minCases int) Report {
	return BuildWith(results, records, Options{MinCases: minCases})
}

func comparisons(results []backtest.Result, minCases int, minimum *time.Duration) Comparisons {
	out := Comparisons{
		Cohorts:      cohorts(results, minimum),
		SingleOption: singleOption(results),
		Kinds:        kinds(results, minCases),
		Choices:      choices(results, minCases, minimum),
		Confidence:   confidence(results, minCases, minimum),
		MissingFacts: missingFacts(results, minimum),
	}
	for _, result := range results {
		if agreed(result) {
			out.Agreements.Total++
			switch result.Outcome {
			case "clean":
				out.Agreements.Clean++
			case "reopened":
				out.Agreements.Reopened++
			case "reverted":
				out.Agreements.Reverted++
			case "rolled_back":
				out.Agreements.RolledBack++
			default:
				out.Agreements.Unknown++
			}
			if slices.Contains(wrongOutcomes, result.Outcome) {
				out.Agreements.WentWrong++
			}
		}
	}
	return out
}

func BuildWith(results []backtest.Result, records []record.Run, opts Options) Report {
	minCases := opts.MinCases
	if minCases < 1 {
		minCases = DefaultMinCases
	}
	report := Report{
		SchemaVersion: SchemaVersion,
		Cases:         len(results),
		MinCases:      minCases,
		Failures:      []FailureKind{},
	}
	local := results
	if slices.ContainsFunc(results, backtest.Result.Routed) {
		local = nil
		var routed []backtest.Result
		for _, r := range results {
			if r.Routed() {
				routed = append(routed, r)
			} else {
				local = append(local, r)
			}
		}
		group := comparisons(routed, minCases, opts.MinHumanWait)
		report.Routed = &group
	}
	report.Comparisons = comparisons(local, minCases, opts.MinHumanWait)
	if opts.MinHumanWait != nil {
		report.MinHumanWait = opts.MinHumanWait.String()
	}

	keyCases := map[string]int{}
	failures := map[string]int{}
	var durations []int64
	var waits, outside []float64
	for _, result := range results {
		report.Counterfactual = report.Counterfactual || result.Counterfactual
		report.RecordedAdvice = report.RecordedAdvice || result.RecordedAdvice
		if result.BlockerKey != "" {
			keyCases[result.BlockerKey]++
			report.BlockerKeys.CasesWithKey++
		}
		if result.Status == backtest.StatusFailed {
			failures[failureReason(result.Failure)]++
		}
		if !result.RecordedAdvice && (result.RunID != "" || result.JudgeRunID != "") {
			durations = append(durations, result.DurationMS)
		} else {
			report.RunnerTime.NotRun++
		}
		switch {
		case result.Source == sourceAutomatic:
			report.HumanWait.NotApplicable++
		case result.Source == sourceHuman && result.HumanWait != "":
			if wait, err := time.ParseDuration(result.HumanWait); err == nil && wait >= 0 {
				waits = append(waits, wait.Seconds())
				pause, _ := held(result)
				outside = append(outside, (wait - pause).Seconds())
				if pause > 0 {
					report.HumanWait.WithHold++
				}
			} else {
				report.HumanWait.Unknown++
			}
		default:
			report.HumanWait.Unknown++
		}
	}

	if report.RecordedAdvice {
		report.Coverage = coverage(results, minCases)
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
	if report.HumanWait.WithHold > 0 {
		slices.Sort(outside)
		median := middle(outside)
		p90 := outside[nearestRank(len(outside), 0.9)]
		report.HumanWait.OutsideHoldsMedianSeconds, report.HumanWait.OutsideHoldsP90Seconds = &median, &p90
	}
	if records != nil {
		report.Usage = usage(results, records)
	}
	if opts.Open != nil {
		report.Open = openQuestions(*opts.Open, results)
	}
	return report
}

func failureReason(failure string) string {
	if failure == "" {
		return record.OutcomeError
	}
	if slices.Contains(failureReasons, failure) {
		return failure
	}
	return otherFailure
}

func agreed(result backtest.Result) bool {
	return result.Agreed != nil && *result.Agreed
}

func kinds(results []backtest.Result, minCases int) []Kind {
	byKind := map[string]*Kind{}
	for _, result := range results {
		name := record.Token(result.DecisionKind)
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
		case result.JudgeRunID != "":
			kind.ComparisonAbstained.Count++
		default:
			kind.NotScored.Count++
		}
	}
	out := make([]Kind, 0, len(byKind))
	for _, kind := range byKind {
		kind.EnoughData = kind.Cases >= minCases
		if kind.EnoughData {
			for _, group := range []*Group{&kind.ExactMatch, &kind.JudgedMatch, &kind.Disagreed, &kind.Abstained, &kind.Failed, &kind.ComparisonAbstained, &kind.NotScored} {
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
			if run.InputTokens != nil {
				out.RunsWithInputTokens++
				out.InputTokens = sum(out.InputTokens, *run.InputTokens)
			}
			if run.OutputTokens != nil {
				out.RunsWithOutputTokens++
				out.OutputTokens = sum(out.OutputTokens, *run.OutputTokens)
			}
			if run.CostUSD != nil {
				out.RunsWithCost++
				out.CostUSD = sum(out.CostUSD, *run.CostUSD)
			}
		}
	}
	return out
}

func sum[T int64 | float64](total *T, value T) *T {
	if total != nil {
		value += *total
	}
	return &value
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
