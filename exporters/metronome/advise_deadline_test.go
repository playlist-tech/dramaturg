package metronome_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/playlist-tech/dramaturg/exporters/metronome"
)

func TestBatchInputTimeLeavesRoomForShutdownAndTheReply(t *testing.T) {
	batch := sixAskGoldenBatchJSON(t)
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		go func() {
			defer writer.Close()
			time.Sleep(115 * time.Second)
			writer.Write(batch)
		}()
		var out bytes.Buffer
		err := metronome.AdviseBatch(t.Context(), reader, &out, metronome.AdviseConfig{
			Now:            func() time.Time { return ts("2026-11-26T09:01:00Z") },
			Runner:         "echo invoked >'" + started + "'; exit 42",
			Jobs:           3,
			RecordPath:     filepath.Join(dir, "records.jsonl"),
			AttachmentsDir: filepath.Join(dir, "archive"),
		})
		if !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 {
			t.Errorf("want deadline and no reply, got %v, %d bytes", err, out.Len())
		}
		if _, err := os.Stat(started); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("runner started without time to shut down: %v", err)
		}
		files, err := os.ReadDir(filepath.Join(dir, "archive"))
		if (err != nil && !errors.Is(err, os.ErrNotExist)) || len(files) != 0 {
			t.Errorf("unexpected archives after deadline: %v, %v", files, err)
		}
	})
}

func TestNoBatchDeadlineKeepsThePerAskTimeoutAndReturnsAdvice(t *testing.T) {
	var batch metronome.AdvisorBatch
	if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
		t.Fatal(err)
	}
	batch.Limits.DeadlineSeconds = 0
	batch.Asks = batch.Asks[4:5]
	input, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = metronome.AdviseBatch(t.Context(), bytes.NewReader(input), &out, metronome.AdviseConfig{
		Runner:     writeFakeAdvisorRunner(t),
		Timeout:    10 * time.Second,
		Now:        func() time.Time { return ts("2026-11-26T09:01:00Z") },
		RecordPath: filepath.Join(t.TempDir(), "records.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Recommendations []metronome.AdvisorReply `json:"recommendations"`
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil || len(reply.Recommendations) != 1 || reply.Recommendations[0].FlagID != batch.Asks[0].FlagID {
		t.Fatalf("expected one matching recommendation, got %s (%v)", out.Bytes(), err)
	}
}

func TestRunnerIsToldTheLimitShortenedByTheBatchDeadline(t *testing.T) {
	var batch metronome.AdvisorBatch
	if err := json.Unmarshal(sixAskGoldenBatchJSON(t), &batch); err != nil {
		t.Fatal(err)
	}
	batch.Limits.DeadlineSeconds = 60
	batch.Asks = batch.Asks[4:5]
	input, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	var out bytes.Buffer

	err = metronome.AdviseBatch(t.Context(), bytes.NewReader(input), &out, metronome.AdviseConfig{
		Runner:     "printf '%s' \"$DRAMATURG_TIMEOUT_SECONDS\" >'" + seen + "'; exec '" + writeFakeAdvisorRunner(t) + "'",
		Timeout:    5 * time.Minute,
		Now:        func() time.Time { return ts("2026-11-26T09:01:00Z") },
		RecordPath: filepath.Join(t.TempDir(), "records.jsonl"),
	})

	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	told, err := strconv.Atoi(string(data))
	if err != nil || told < 30 || told >= 60 {
		t.Errorf("runner was told %q seconds under a 60 second batch deadline and a 5 minute timeout", data)
	}
}

func TestAdvisorDeadlineMustFitADuration(t *testing.T) {
	raw := bytes.Replace(sixAskGoldenBatchJSON(t), []byte(`"deadline_seconds":120`), []byte(`"deadline_seconds":9223372037`), 1)
	if _, err := metronome.ParseAdvisorBatch(bytes.NewReader(raw)); err == nil {
		t.Fatal("accepted a deadline that overflows a duration")
	}
}
