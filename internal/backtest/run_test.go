package backtest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
	"github.com/playlist-tech/dramaturg/internal/record"
)

func parallelConfig(t *testing.T, jobs int, invoke Invoke) Config {
	t.Helper()
	root := filepath.Join("..", "..", "examples", "backtest")
	return Config{CasesDir: filepath.Join(root, "cases"), DecisionsFile: filepath.Join(root, "decisions.json"), OutDir: t.TempDir(), Jobs: jobs, Invoke: invoke}
}

func TestWorkersRespectTheLimitAndJoinOnCancellation(t *testing.T) {
	for _, jobs := range []int{0, 1, 2, 8} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		target := int32(min(3, max(1, jobs)))
		var started, done atomic.Int32
		cfg := parallelConfig(t, jobs, func(ctx context.Context, _ format.Case, _ bool) (format.Advice, record.Run) {
			if started.Add(1) == target {
				cancel()
			}
			<-ctx.Done()
			done.Add(1)
			return format.Advice{}, record.Run{}
		})
		s, err := Run(ctx, cfg)
		cancel()
		if !errors.Is(err, context.Canceled) || s.Completed != 0 || started.Load() != target || done.Load() != target {
			t.Fatalf("jobs=%d: %d started, %d done, summary %+v err %v", jobs, started.Load(), done.Load(), s, err)
		}
		if entries, err := os.ReadDir(cfg.OutDir); err != nil || len(entries) != 0 {
			t.Fatalf("unexpected output %v: %v", entries, err)
		}
	}
}

func TestResultWriteFailureStopsOtherWorkers(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	both := make(chan struct{})
	var calls atomic.Int32
	var dir string
	cfg := parallelConfig(t, 2, func(ctx context.Context, c format.Case, _ bool) (format.Advice, record.Run) {
		if calls.Add(1) == 2 {
			close(both)
		}
		if c.ID == "export" {
			select {
			case <-both:
			case <-ctx.Done():
			}
			if err := os.Mkdir(filepath.Join(dir, "export.result.json"), 0700); err != nil {
				t.Error(err)
			}
		} else {
			<-ctx.Done()
		}
		return format.Advice{Verdict: "abstain"}, record.Run{AdviceValid: true}
	})
	dir = cfg.OutDir
	s, err := Run(ctx, cfg)
	if err == nil || !errors.Is(err, os.ErrExist) && !isRenameError(err) || calls.Load() != 2 || s.Completed != 0 {
		t.Fatalf("calls=%d summary=%+v err=%v", calls.Load(), s, err)
	}
}

func isRenameError(err error) bool {
	var link *os.LinkError
	return errors.As(err, &link) && link.Op == "rename"
}
