package backtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/playbook"
	"github.com/playlist-tech/dramaturg/internal/record"
)

type Config struct {
	Playbook                        playbook.Book
	Counterfactual                  bool
	Jobs                            int
	CasesDir, DecisionsFile, OutDir string
	RecordFile                      string
	Resume                          bool
	Contract                        string
	Invoke                          Invoke
	Recorded                        func(format.Case) []Recorded
	MatchAskedPerson                bool
}

type Recorded struct {
	Advice         format.Advice
	RunID          string
	AssessedAt     time.Time
	PlaybookIDs    []string
	PlaybookDigest string
	Recipient      string
	Failure        string
}

type Summary struct {
	Completed, Resumed, Failed int
}

type item struct {
	path     string
	snapshot format.Case
	decision decisions.Decision
	result   Result
	recorded *Recorded
}

func Run(ctx context.Context, cfg Config) (Summary, error) {
	var summary Summary
	items, err := prepare(cfg)
	if err != nil {
		return summary, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	queue := make(chan item)
	var workers sync.WaitGroup
	var mu sync.Mutex
	for range min(len(items), max(1, cfg.Jobs)) {
		workers.Go(func() {
			for it := range queue {
				if ctx.Err() != nil {
					return
				}
				it.result.score(ctx, it.snapshot, it.decision, it.invoke(cfg))
				if ctx.Err() != nil {
					return
				}
				if err := save(it.path, it.result); err != nil {
					cancel(err)
					return
				}
				mu.Lock()
				summary.Completed++
				if it.result.Status == StatusFailed {
					summary.Failed++
				}
				mu.Unlock()
			}
		})
	}
dispatch:
	for _, it := range items {
		if it.path == "" {
			summary.Resumed++
			continue
		}
		select {
		case queue <- it:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(queue)
	workers.Wait()
	return summary, context.Cause(ctx)
}

func prepare(cfg Config) ([]item, error) {
	if cfg.MatchAskedPerson && cfg.Recorded == nil {
		return nil, errors.New("matching the asked person requires recorded advice")
	}
	if cfg.Recorded != nil && cfg.Counterfactual {
		return nil, errors.New("recorded advice cannot be scored as a counterfactual simulation")
	}
	recordInfo, _ := os.Stat(cfg.RecordFile)
	if sameFile(recordInfo, cfg.DecisionsFile) {
		return nil, errors.New("run records and decisions require separate files")
	}
	file, err := os.Open(cfg.DecisionsFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	set, err := decisions.Read(file)
	if err != nil {
		return nil, fmt.Errorf("decisions: %w", err)
	}
	entries, err := os.ReadDir(cfg.CasesDir)
	if err != nil {
		return nil, err
	}
	seen := make(map[[3]string]bool)
	expected := make(map[string]bool)
	mode := playbook.Historical
	if cfg.Counterfactual {
		mode = playbook.Counterfactual
	}
	if cfg.Recorded != nil {
		mode = playbook.Live
	}
	var items []item
	for _, entry := range entries {
		stem, ok := strings.CutSuffix(entry.Name(), ".case.json")
		if !ok || entry.IsDir() {
			continue
		}
		name := stem + ".result.json"
		expected[name] = true
		it := item{path: filepath.Join(cfg.OutDir, name)}
		input := filepath.Join(cfg.CasesDir, entry.Name())
		if sameFile(recordInfo, input) || sameFile(recordInfo, it.path) || samePath(cfg.RecordFile, it.path) {
			return nil, errors.New("run records must be separate from cases and results")
		}
		c, readErr := format.ReadCaseFile(input)
		if readErr == nil {
			c, readErr = cfg.Playbook.Apply(c, mode)
		}
		if readErr != nil {
			it.result = Result{SchemaVersion: format.SchemaVersionV1, Status: StatusFailed, Failure: record.OutcomeInvalidCase, Outcome: "unknown"}
		} else {
			k := [3]string{c.Scope, c.ID, c.Revision}
			if seen[k] {
				return nil, fmt.Errorf("duplicate case identity in %q", entry.Name())
			}
			seen[k] = true
			it.snapshot = c
			d, lookupErr := set.Lookup(c)
			it.decision = d
			it.result = initialResult(c, d, lookupErr)
		}
		it.result.Counterfactual = cfg.Counterfactual
		it.result.PlaybookIDs, it.result.PlaybookDigest = playbook.Identity(it.snapshot.Playbook)
		inputs := []any{cfg.Contract, rubric, it.snapshot, it.decision, it.result.Failure}
		if cfg.Counterfactual {
			inputs = append(inputs, "counterfactual")
		}
		if cfg.Recorded != nil {
			it.result.RecordedAdvice = true
			if cfg.MatchAskedPerson {
				inputs = append(inputs, "match-asked-person")
			}
			inputs = append(inputs, "recorded", it.attach(cfg.Recorded(it.snapshot), cfg.MatchAskedPerson))
		}
		fingerprint, err := json.Marshal(inputs)
		if err != nil {
			return nil, err
		}
		it.result.InputDigest = record.Digest(fingerprint)
		items = append(items, it)
	}
	if len(items) == 0 {
		return nil, errors.New("no *.case.json files in cases directory")
	}
	if err := os.MkdirAll(cfg.OutDir, 0o700); err != nil {
		return nil, err
	}
	outputs, err := os.ReadDir(cfg.OutDir)
	if err != nil {
		return nil, err
	}
	for _, e := range outputs {
		if !strings.HasSuffix(e.Name(), ".result.json") {
			continue
		}
		if !cfg.Resume {
			return nil, errors.New("results already exist: choose a new directory or use --resume")
		}
		if !expected[e.Name()] || !e.Type().IsRegular() {
			return nil, fmt.Errorf("unexpected result %q", e.Name())
		}
	}
	if cfg.Resume {
		for i, it := range items {
			prior, err := readResult(it.path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("cannot resume %q: %w", it.path, err)
			}
			if prior.Status == StatusFailed && prior.Failure != "" {
				continue
			}
			if !it.matches(prior) {
				return nil, fmt.Errorf("result or inputs changed for %q: choose a new results directory", it.path)
			}
			if prior.OptionCount == nil || prior.DecisionDigest != it.result.DecisionDigest {
				prior.OptionCount = it.result.OptionCount
				prior.DecisionDigest = it.result.DecisionDigest
				if err := save(it.path, prior); err != nil {
					return nil, fmt.Errorf("cannot resume %q: %w", it.path, err)
				}
			}
			items[i].path = ""
		}
	}
	return items, nil
}

func sameFile(info os.FileInfo, name string) bool {
	if info == nil {
		return false
	}
	other, err := os.Stat(name)
	return err == nil && os.SameFile(info, other)
}

func samePath(a, b string) bool {
	if a == "" {
		return false
	}
	x, err := filepath.Abs(a)
	y, other := filepath.Abs(b)
	return err == nil && other == nil && x == y
}

func readResult(path string) (Result, error) {
	var r Result
	f, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxResultBytes+1))
	if err != nil {
		return r, err
	}
	if len(data) > MaxResultBytes {
		return r, errors.New("oversized checkpoint")
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	return r, nil
}

func save(path string, r Result) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".backtest-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(r); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
