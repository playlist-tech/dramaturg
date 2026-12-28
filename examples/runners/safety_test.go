package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestConfigurationAndEndpointChecksBeforeSending(t *testing.T) {
	t.Setenv("EXAMPLE_MODEL_KEY", "")
	prev := modelHTTP.Transport
	t.Cleanup(func() { modelHTTP.Transport = prev })
	modelHTTP.Transport = transportFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil })
	for args, missing := range map[string]string{"local": "endpoint", "agent": "client", "agent claude": "executable", "agent claude cli": "model", "chat url m": "key variable name"} {
		if err := run(strings.Fields(args)); err == nil || !strings.Contains(err.Error(), missing) {
			t.Errorf("%q did not identify %s", args, missing)
		}
	}
	if _, _, err := chat("https://example.com", "m", "EXAMPLE_MODEL_KEY", "prompt"); err == nil || !strings.Contains(err.Error(), "EXAMPLE_MODEL_KEY") {
		t.Fatal("missing key not identified")
	}
	t.Setenv("EXAMPLE_MODEL_KEY", "test-only")
	for _, endpoint := range []string{"http://example.com", "https://user@example.com", "https://example.com/?key=foo"} {
		if _, _, err := chat(endpoint, "m", "EXAMPLE_MODEL_KEY", "prompt"); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
	for _, endpoint := range []string{"http://example.com", "http://127.0.0.1.example.com", "http://192.0.2.1"} {
		if _, _, err := local(endpoint, "m", "prompt"); err == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
}

func TestRedirectsAndErrorBodiesStayPrivate(t *testing.T) {
	prev := modelHTTP.Transport
	t.Cleanup(func() { modelHTTP.Transport = prev })
	t.Setenv("EXAMPLE_MODEL_KEY", "test-only")
	for _, status := range []int{307, 403, 200} {
		calls := 0
		modelHTTP.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
			calls++
			if calls > 1 {
				return nil, errors.New("redirected")
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"https://example.com/other"}}, Body: io.NopCloser(strings.NewReader("private text"))}, nil
		})
		answer, _, err := chat("https://example.com/chat", "m", "EXAMPLE_MODEL_KEY", "prompt")
		if err == nil || calls != 1 || answer != "" || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "test-only") {
			t.Fatalf("unsafe response for %d", status)
		}
	}
}

func TestIncompleteGenerationStillReportsBilledUsage(t *testing.T) {
	prev := modelHTTP.Transport
	t.Cleanup(func() { modelHTTP.Transport = prev })
	t.Setenv("EXAMPLE_MODEL_KEY", "test-only")
	t.Setenv("DRAMATURG_CASE_FILE", "../fixed-option-plan.case.json")
	path := t.TempDir() + "/usage.json"
	t.Setenv("DRAMATURG_USAGE_FILE", path)
	modelHTTP.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"finish_reason":"length"}],"usage":{"completion_tokens":41}}`))}, nil
	})
	if err := run([]string{"chat", "https://example.com/chat", "m", "EXAMPLE_MODEL_KEY"}); err == nil {
		t.Fatal("accepted incomplete answer")
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) != `{"output_tokens":41}` {
		t.Errorf("usage missing on truncation %q %v", data, err)
	}
}

func TestAnUnknownAgentClientIsRefusedBeforeAnythingStarts(t *testing.T) {
	t.Setenv("DRAMATURG_CASE_FILE", "../fixed-option-plan.case.json")
	marker := t.TempDir() + "/started"
	script := t.TempDir() + "/client"
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	err := run([]string{"agent", "another", script, "m"})

	if err == nil || !strings.Contains(err.Error(), "claude") {
		t.Fatalf("error %v does not list the supported clients", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the executable was started for an unknown client")
	}
}
