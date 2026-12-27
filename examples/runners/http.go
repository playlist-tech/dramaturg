package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"regexp"

	"github.com/playlist-tech/dramaturg/internal/assess"
)

var modelHTTP = &http.Client{
	Transport:     &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func chat(endpoint, model, keyName, prompt string) (string, assess.Usage, error) {
	var usage assess.Usage
	if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(keyName) {
		return "", usage, errors.New("expected a key variable name")
	}
	key := os.Getenv(keyName)
	if key == "" {
		return "", usage, fmt.Errorf("missing key variable %s", keyName)
	}
	request := map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": prompt}}}
	var response struct {
		Choices []struct {
			Message      struct{ Content string }
			FinishReason string `json:"finish_reason"`
		}
		Usage struct {
			Input  *int64   `json:"prompt_tokens"`
			Output *int64   `json:"completion_tokens"`
			Cost   *float64 `json:"cost_usd"`
		}
	}
	if err := post(endpoint, key, request, &response); err != nil {
		return "", usage, err
	}
	usage = assess.Usage{InputTokens: response.Usage.Input, OutputTokens: response.Usage.Output, CostUSD: response.Usage.Cost}
	if len(response.Choices) != 1 {
		return "", usage, errors.New("expected one chat choice")
	}
	choice := response.Choices[0]
	if choice.FinishReason != "" && choice.FinishReason != "stop" {
		return "", usage, errors.New("incomplete chat reply")
	}
	return choice.Message.Content, usage, nil
}

func local(endpoint, model, prompt string) (string, assess.Usage, error) {
	var usage assess.Usage
	request := map[string]any{"model": model, "prompt": prompt, "stream": false, "format": "json"}
	var response struct {
		Response   string
		Done       bool
		DoneReason string   `json:"done_reason"`
		Input      *int64   `json:"prompt_eval_count"`
		Output     *int64   `json:"eval_count"`
		Cost       *float64 `json:"cost_usd"`
	}
	if err := post(endpoint, "", request, &response); err != nil {
		return "", usage, err
	}
	usage = assess.Usage{InputTokens: response.Input, OutputTokens: response.Output, CostUSD: response.Cost}
	if !response.Done || (response.DoneReason != "" && response.DoneReason != "stop") {
		return "", usage, errors.New("incomplete local reply")
	}
	return response.Response, usage, nil
}

func post(endpoint, key string, request, reply any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return errors.New("cannot encode model request")
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil || req.URL.Hostname() == "" || req.URL.User != nil || req.URL.RawQuery != "" || req.URL.Fragment != "" {
		return errors.New("invalid model endpoint")
	}
	if key != "" {
		if req.URL.Scheme != "https" {
			return errors.New("chat requires an HTTPS endpoint")
		}
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		addr, err := netip.ParseAddr(req.URL.Hostname())
		if err != nil || !addr.IsLoopback() || req.URL.Scheme != "http" {
			return errors.New("local requires an HTTP loopback IP endpoint")
		}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := modelHTTP.Do(req)
	if err != nil {
		return errors.New("model request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("model returned HTTP %d", resp.StatusCode)
	}
	b, err := bounded(resp.Body)
	if err != nil || json.Unmarshal(b, reply) != nil {
		return errors.New("invalid model response")
	}
	return nil
}
