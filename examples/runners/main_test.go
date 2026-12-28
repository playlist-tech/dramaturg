package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/playlist-tech/dramaturg/internal/assess"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const validAdvice = `{"schema_version":"v1","case_id":"case-acme-export-101","case_revision":"plan-rev-3","verdict":"recommend","recommended_option":"approve_with_fixtures","reason":"The criteria allow fixtures.","confidence":"medium","evidence_ids":["ev-criteria"]}`

func reply(model, prompt string) string {
	if !strings.Contains(prompt, "## Advice schema") || !strings.Contains(prompt, "case-acme-export-101") {
		os.Exit(3)
	}
	switch model {
	case "slow":
		time.Sleep(time.Minute)
	case "invalid":
		return `{"unknown":true}`
	}
	return validAdvice
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "runner":
			modelHTTP.Transport = fakeTransport{}
			os.Args = os.Args[1:]
			main()
			return
		case "--print":
			args := strings.Join(os.Args[2:], " ")
			if !strings.HasPrefix(args, "--model ") || !strings.Contains(args, "--tools  --strict-mcp-config") ||
				!strings.Contains(args, "--output-format json") || os.Getenv("DRAMATURG_USAGE_FILE") != "" {
				os.Exit(4)
			}
			prompt, _ := io.ReadAll(os.Stdin)
			model := os.Args[3]
			result := map[string]any{"result": reply(model, string(prompt))}
			if model != "unmetered" {
				result["usage"] = map[string]int{"input_tokens": 10, "output_tokens": 0}
				result["total_cost_usd"] = 0.03
			}
			if model == "metered" {
				result["usage"] = map[string]int{"input_tokens": 2, "cache_creation_input_tokens": 3, "cache_read_input_tokens": 5, "output_tokens": 0}
			}
			if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
				os.Exit(5)
			}
			return
		}
	}
	os.Exit(m.Run())
}

type fakeTransport struct{}

func (fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var req struct {
		Model    string
		Messages []struct{ Role, Content string }
		Prompt   string
		Stream   bool
	}
	if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Stream {
		return nil, errors.New("bad request")
	}
	out := map[string]any{}
	switch r.URL.String() {
	case "https://example.com/chat":
		if r.Header.Get("Authorization") != "Bearer test-only" || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			return nil, errors.New("bad chat request")
		}
		out["choices"] = []any{map[string]any{"message": map[string]string{"content": reply(req.Model, req.Messages[0].Content)}}}
		if req.Model != "unmetered" {
			out["usage"] = map[string]any{"prompt_tokens": 10, "completion_tokens": 0, "cost_usd": 0.03}
		}
	case "http://127.0.0.1:1234/api/generate":
		if r.Header.Get("Authorization") != "" {
			return nil, errors.New("unexpected authorization")
		}
		out["response"] = reply(req.Model, req.Prompt)
		out["done"] = true
		if req.Model != "unmetered" {
			out["prompt_eval_count"] = 10
			out["eval_count"] = 0
		}
	default:
		return nil, errors.New("unexpected endpoint")
	}
	b, _ := json.Marshal(out)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

func TestInputTotalKeepsReportedZeroAndOmitsUnknownOrInvalidCounts(t *testing.T) {
	zero, read, negative, maxCount := int64(0), int64(5), int64(-1), int64(math.MaxInt64)
	if got := inputTotal(nil, &zero, nil); got == nil || *got != 0 {
		t.Fatal("missing explicit zero")
	}
	if got := inputTotal(nil, nil, &read); got == nil || *got != read {
		t.Fatal("missing cache-only input")
	}
	if inputTotal(nil, nil, nil) != nil || inputTotal(&negative, &read) != nil || inputTotal(&maxCount, &read) != nil {
		t.Fatal("invented input total")
	}
}

func TestAssessmentRunners(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := format.ReadCaseFile("../fixed-option-plan.case.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXAMPLE_MODEL_KEY", "test-only")
	for mode, command := range map[string]string{
		"agent": "agent claude '" + exe + "' %s",
		"chat":  "chat https://example.com/chat %s EXAMPLE_MODEL_KEY",
		"local": "local http://127.0.0.1:1234/api/generate %s",
	} {
		for _, model := range []string{"metered", "unmetered", "stdin", "invalid", "slow"} {
			t.Run(mode+"/"+model, func(t *testing.T) {
				var stderr bytes.Buffer
				req := assess.Request{Case: c, Runner: "'" + exe + "' runner " + fmt.Sprintf(command, model), Timeout: 10 * time.Second, Stderr: &stderr}
				if mode == "chat" {
					req.PassEnv = []string{"EXAMPLE_MODEL_KEY"}
				}
				if model != "stdin" {
					req.WorkDir = t.TempDir()
				}
				if model == "slow" {
					req.Timeout = 500 * time.Millisecond
				}
				res, err := assess.Run(context.Background(), req)
				switch model {
				case "slow":
					if !errors.Is(err, assess.ErrTimeout) {
						t.Fatalf("expected timeout, got %v (%s)", err, &stderr)
					}
					return
				case "invalid":
					if !errors.Is(err, assess.ErrInvalidAdvice) {
						t.Fatalf("expected invalid advice, got %v (%s)", err, &stderr)
					}
					return
				}
				if err != nil || res.Advice.RecommendedOption != "approve_with_fixtures" {
					t.Fatalf("invalid recommendation %v (%s)", err, &stderr)
				}
				if model == "stdin" {
					return
				}
				if model == "unmetered" {
					if _, err := os.Stat(filepath.Join(req.WorkDir, "usage.json")); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("invented usage")
					}
					return
				}
				u := res.Usage
				if u == nil || u.InputTokens == nil || *u.InputTokens != 10 || u.OutputTokens == nil || *u.OutputTokens != 0 {
					t.Fatalf("wrong token figures %+v", u)
				}
				if mode == "local" && u.CostUSD != nil || mode != "local" && (u.CostUSD == nil || *u.CostUSD != 0.03) {
					t.Fatalf("wrong cost %+v", u)
				}
			})
		}
	}
}
