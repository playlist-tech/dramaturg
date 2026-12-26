package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/attachment"
	"github.com/playlist-tech/dramaturg/internal/backtest"
	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

const attachmentSuffix = ".attachment.json"

type attachmentKey struct {
	scope, id, revision string
}

type recordedAdvice struct {
	attachment attachment.Attachment
	assessed   *format.Case
	candidate  backtest.Recorded
}

func (r recordedAdvice) answers(c format.Case) bool {
	if r.attachment.DecisionKind != c.DecisionKind {
		return false
	}
	if r.assessed == nil {
		return r.attachment.CheckCase(c) == nil
	}
	sameOption := func(a, b format.Option) bool { return a.ID == b.ID }
	return r.assessed.ID == c.ID && r.assessed.Revision == c.Revision &&
		slices.EqualFunc(r.assessed.Options, c.Options, sameOption) && r.attachment.CheckCase(*r.assessed) == nil
}

func loadAttachments(dir string) (func(format.Case) []backtest.Recorded, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	byCase := make(map[attachmentKey][]recordedAdvice)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), attachmentSuffix) {
			continue
		}
		a, err := attachment.Read(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		at, err := format.ParseRFC3339DateTime(a.AssessedAt)
		if err != nil {
			return nil, fmt.Errorf("%s: assessed_at: %w", entry.Name(), err)
		}
		var assessed *format.Case
		snapshot := filepath.Join(dir, strings.TrimSuffix(entry.Name(), attachmentSuffix)+".case.json")
		if c, err := format.ReadCaseFile(snapshot); err == nil {
			assessed = &c
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", filepath.Base(snapshot), err)
		}
		key := attachmentKey{a.Scope, a.Advice.CaseID, a.Advice.CaseRevision}
		byCase[key] = append(byCase[key], recordedAdvice{a, assessed, backtest.Recorded{
			Advice: a.Advice, RunID: a.RunID, AssessedAt: at, PlaybookIDs: a.PlaybookIDs, PlaybookDigest: a.PlaybookDigest,
		}})
	}
	if len(byCase) == 0 {
		return nil, fmt.Errorf("no *%s files in %s", attachmentSuffix, dir)
	}
	return func(c format.Case) []backtest.Recorded {
		found := byCase[attachmentKey{c.Scope, c.ID, c.Revision}]
		candidates := make([]backtest.Recorded, len(found))
		for i, entry := range found {
			candidates[i] = entry.candidate
			switch {
			case entry.attachment.RecipientDigest != found[0].attachment.RecipientDigest:
				return markAll(found, backtest.FailureRecipientChanged)
			case !entry.answers(c):
				candidates[i].Failure = record.OutcomeInvalidAdvice
			}
		}
		return candidates
	}, nil
}

func markAll(found []recordedAdvice, failure string) []backtest.Recorded {
	candidates := make([]backtest.Recorded, len(found))
	for i, entry := range found {
		candidates[i] = entry.candidate
		candidates[i].Failure = failure
	}
	return candidates
}
