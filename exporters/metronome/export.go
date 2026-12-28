package metronome

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	DefaultTokenVariable    = "METRONOME_TOKEN"
	DefaultPageSize         = 500
	MaxPageBytes            = 16 << 20
	MaxEventsFileBytes      = 64 << 20
	MaxTotalEvents          = 200000
	PendingManifestSchemaV1 = "dramaturg.metronome.pending.v1"
	defaultHTTPTimeout      = 30 * time.Second
	defaultWorkstream       = "default"
)

type Event struct {
	Seq   int64           `json:"seq"`
	ID    string          `json:"id"`
	Type  string          `json:"type"`
	At    time.Time       `json:"at"`
	Actor string          `json:"actor,omitempty"`
	Data  json.RawMessage `json:"data"`
}

type Options struct {
	Workstream      string
	AskedSince      string
	DecidedSince    string
	RelatedItems    bool
	Redact          bool
	AdvisorOwnerIDs bool
	Key             []byte
	CodeHost        CodeHostOptions

	ResponsesPath   string
	ReasonsPath     string
	OutcomesPath    string
	OutcomesHorizon string
	ObservedThrough string
}

type HTTPRequest struct {
	BaseURL           string
	Token             string
	EventsCachePath   string
	PageSize          int
	FetchTimeout      time.Duration
	AllowInsecureHTTP bool
	Client            *http.Client
	Options           Options
}

type PendingOptions struct {
	Options
	AsOf string
}

type PendingHTTPRequest struct {
	BaseURL           string
	Token             string
	EventsCachePath   string
	PageSize          int
	FetchTimeout      time.Duration
	AllowInsecureHTTP bool
	Client            *http.Client
	Options           PendingOptions
}

type PendingHold struct {
	Since     string `json:"since"`
	RevisitAt string `json:"revisit_at"`
}

type PendingHoldSpan struct {
	Since string `json:"since"`
	Until string `json:"until"`
}

type PendingEntry struct {
	Scope         string            `json:"scope"`
	CaseID        string            `json:"case_id"`
	CaseRevision  string            `json:"case_revision"`
	DecisionKind  string            `json:"decision_kind"`
	AskedAt       string            `json:"asked_at"`
	AskedPersonID string            `json:"asked_person_id,omitempty"`
	BlockerKey    string            `json:"blocker_key,omitempty"`
	BlockedItems  *int              `json:"blocked_items,omitempty"`
	CaseFile      string            `json:"case_file"`
	Hold          *PendingHold      `json:"hold,omitempty"`
	Holds         []PendingHoldSpan `json:"holds,omitempty"`
	ItemID        string            `json:"item_id,omitempty"`
	FlagID        string            `json:"flag_id,omitempty"`
}

type PendingManifest struct {
	SchemaVersion string         `json:"schema_version"`
	AsOf          string         `json:"as_of,omitempty"`
	Pending       []PendingEntry `json:"pending"`
}

func ValidatePendingAsOf(raw string) error {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return errors.New("invalid --as-of timestamp; expected RFC 3339 date-time")
	}
	if _, err := format.ParseRFC3339DateTime(trimmed); err != nil {
		return errors.New("invalid --as-of timestamp; expected RFC 3339 date-time")
	}
	return nil
}

func ValidateAskedSince(raw string) error {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return errors.New("invalid --asked-since timestamp; expected RFC 3339 date-time")
	}
	if _, err := format.ParseRFC3339DateTime(trimmed); err != nil {
		return errors.New("invalid --asked-since timestamp; expected RFC 3339 date-time")
	}
	return nil
}

func ValidateAskedSinceWindow(askedSince, asOf string) error {
	since := trimBlank(askedSince)
	if since != "" {
		if err := ValidateAskedSince(since); err != nil {
			return err
		}
	}
	until := trimBlank(asOf)
	if until != "" {
		if err := ValidatePendingAsOf(until); err != nil {
			return err
		}
	}
	if since != "" && until != "" {
		cmp, err := format.CompareRFC3339(since, until)
		if err != nil || cmp > 0 {
			return errors.New("--asked-since timestamp cannot be later than --as-of")
		}
	}
	return nil
}

func matchesAskedSince(askedAt, askedSince string) (bool, error) {
	if askedSince == "" {
		return true, nil
	}
	cmp, err := format.CompareRFC3339(askedAt, askedSince)
	if err != nil {
		return false, fmt.Errorf("compare asked_at against --asked-since: %w", err)
	}
	return cmp >= 0, nil
}

func ValidateDecidedSince(raw string) error {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return errors.New("invalid --decided-since timestamp; expected RFC 3339 date-time")
	}
	if _, err := format.ParseRFC3339DateTime(trimmed); err != nil {
		return errors.New("invalid --decided-since timestamp; expected RFC 3339 date-time")
	}
	return nil
}

func matchesDecidedSince(decidedAt time.Time, decidedSince string) (bool, error) {
	if decidedSince == "" {
		return true, nil
	}
	cmp, err := format.CompareRFC3339(decidedAt.UTC().Format(time.RFC3339Nano), decidedSince)
	if err != nil {
		return false, fmt.Errorf("compare decided_at against --decided-since: %w", err)
	}
	return cmp >= 0, nil
}

type Summary struct {
	EventsRead            int `json:"events_read"`
	CasesWritten          int `json:"cases_written"`
	DecisionsWritten      int `json:"decisions_written"`
	CodeHostCasesEnriched int `json:"code_host_cases_enriched,omitempty"`
	CodeHostNotFound      int `json:"code_host_not_found,omitempty"`
	CodeHostUnavailable   int `json:"code_host_unavailable,omitempty"`
	CodeHostOutOfScope    int `json:"code_host_out_of_scope,omitempty"`
	CodeHostCapped        int `json:"code_host_capped,omitempty"`

	Responses  *ResponsesSummary `json:"responses,omitempty"`
	Reasons    *ReasonsSummary   `json:"reasons,omitempty"`
	Outcomes   *OutcomesSummary  `json:"outcomes,omitempty"`
	PlanClaims *PlanClaimSummary `json:"plan_claims,omitempty"`
}

func validatePersonIDOptions(opts Options) error {
	if !opts.AdvisorOwnerIDs {
		return nil
	}
	if opts.Redact {
		return errors.New("--advisor-owner-ids cannot be combined with --redact")
	}
	if len(opts.Key) > 0 {
		return errors.New("--advisor-owner-ids cannot be combined with --key-env")
	}
	return nil
}

func ExportHTTP(ctx context.Context, req HTTPRequest, casesDir, decisionsPath string) (Summary, error) {
	if err := checkOutputPaths(casesDir, decisionsPath); err != nil {
		return Summary{}, err
	}
	if err := checkEventsCacheOutputPaths(req.EventsCachePath, casesDir, decisionsPath); err != nil {
		return Summary{}, err
	}
	if err := checkResponsesOutput(req.Options, casesDir, decisionsPath, req.EventsCachePath); err != nil {
		return Summary{}, err
	}
	if err := validateReasonsOptions(req.Options, false); err != nil {
		return Summary{}, err
	}
	if err := checkReasonsOutput(req.Options, casesDir, decisionsPath, req.Options.ResponsesPath, req.EventsCachePath); err != nil {
		return Summary{}, err
	}
	if err := validateOutcomesOptions(req.Options, false); err != nil {
		return Summary{}, err
	}
	if err := checkOutcomesOutput(req.Options, casesDir, decisionsPath, req.Options.ResponsesPath, req.Options.ReasonsPath, req.EventsCachePath); err != nil {
		return Summary{}, err
	}
	if err := validatePersonIDOptions(req.Options); err != nil {
		return Summary{}, err
	}
	if trimBlank(req.Options.AskedSince) != "" {
		if err := ValidateAskedSince(req.Options.AskedSince); err != nil {
			return Summary{}, err
		}
	}
	if trimBlank(req.Options.DecidedSince) != "" {
		if err := ValidateDecidedSince(req.Options.DecidedSince); err != nil {
			return Summary{}, err
		}
	}
	var fetcher *codeHostFetcher
	if req.Options.CodeHost.Enabled {
		var err error
		fetcher, err = newCodeHostFetcher(req.Options.CodeHost)
		if err != nil {
			return Summary{}, err
		}
	}
	fetchCtx := ctx
	var cancel context.CancelFunc
	if req.FetchTimeout > 0 {
		fetchCtx, cancel = context.WithTimeout(ctx, req.FetchTimeout)
		defer cancel()
	}
	events, err := FetchEvents(fetchCtx, req)
	if err != nil {
		return Summary{}, err
	}
	opts := req.Options
	if trimBlank(opts.OutcomesPath) != "" && trimBlank(opts.ObservedThrough) == "" {
		now := time.Now().UTC()
		for _, ev := range events {
			if ev.At.After(now) {
				now = ev.At.UTC()
			}
		}
		opts.ObservedThrough = now.Format(time.RFC3339Nano)
	}
	return exportEventsWithFetcher(ctx, events, opts, fetcher, casesDir, decisionsPath)
}

func ExportPendingHTTP(ctx context.Context, req PendingHTTPRequest, casesDir, manifestPath string) (Summary, error) {
	if err := checkPendingOutputPaths(casesDir, manifestPath); err != nil {
		return Summary{}, err
	}
	if err := checkEventsCacheOutputPaths(req.EventsCachePath, casesDir, manifestPath); err != nil {
		return Summary{}, err
	}
	if err := checkResponsesOutput(req.Options.Options, casesDir, manifestPath, req.EventsCachePath); err != nil {
		return Summary{}, err
	}
	if err := validateReasonsOptions(req.Options.Options, true); err != nil {
		return Summary{}, err
	}
	if err := validateOutcomesOptions(req.Options.Options, true); err != nil {
		return Summary{}, err
	}
	if err := validatePersonIDOptions(req.Options.Options); err != nil {
		return Summary{}, err
	}
	if trimBlank(req.Options.DecidedSince) != "" {
		return Summary{}, errors.New("--decided-since cannot be combined with --pending")
	}
	if trimBlank(req.Options.AsOf) != "" {
		if err := ValidatePendingAsOf(req.Options.AsOf); err != nil {
			return Summary{}, err
		}
	}
	if err := ValidateAskedSinceWindow(req.Options.AskedSince, req.Options.AsOf); err != nil {
		return Summary{}, err
	}
	var fetcher *codeHostFetcher
	if req.Options.CodeHost.Enabled {
		var err error
		fetcher, err = newCodeHostFetcher(req.Options.CodeHost)
		if err != nil {
			return Summary{}, err
		}
	}
	fetchCtx := ctx
	var cancel context.CancelFunc
	if req.FetchTimeout > 0 {
		fetchCtx, cancel = context.WithTimeout(ctx, req.FetchTimeout)
		defer cancel()
	}
	events, err := FetchEvents(fetchCtx, HTTPRequest{
		BaseURL:           req.BaseURL,
		Token:             req.Token,
		EventsCachePath:   req.EventsCachePath,
		PageSize:          req.PageSize,
		FetchTimeout:      req.FetchTimeout,
		AllowInsecureHTTP: req.AllowInsecureHTTP,
		Client:            req.Client,
		Options:           req.Options.Options,
	})
	if err != nil {
		return Summary{}, err
	}
	opts := req.Options
	if trimBlank(opts.AsOf) == "" {
		now := time.Now().UTC()
		for _, ev := range events {
			if ev.At.After(now) {
				now = ev.At.UTC()
			}
		}
		opts.AsOf = now.Format(time.RFC3339Nano)
	}
	return exportPendingEventsWithFetcher(ctx, events, opts, fetcher, casesDir, manifestPath)
}

func FetchEvents(ctx context.Context, req HTTPRequest) ([]Event, error) {
	cleanCache, cacheExists, err := validateEventsCacheFileTarget(req.EventsCachePath)
	if err != nil {
		return nil, err
	}
	token := trimBlank(req.Token)
	eventsURL, err := validateEventsEndpoint(req.BaseURL, token, req.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	if hasHeaderControl(token) {
		return nil, errors.New("API token contains invalid control characters")
	}

	var cachedEvents []Event
	var cachedRaw []json.RawMessage
	if cacheExists {
		cachedEvents, cachedRaw, err = readEventsCacheFile(cleanCache)
		if err != nil {
			return nil, err
		}
	}

	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}

	client := buildReadOnlyClient(req.Client)
	all := slices.Clone(cachedEvents)
	var deltaRaw []json.RawMessage

	var cursor int64
	var anchor Event
	anchorVerified := true
	if len(cachedEvents) > 0 {
		anchor = cachedEvents[len(cachedEvents)-1]
		cursor = anchor.Seq - 1
		anchorVerified = false
	}

	for {
		pageURL := *eventsURL
		query := url.Values{}
		if cursor > 0 {
			query.Set("after", strconv.FormatInt(cursor, 10))
		}
		query.Set("limit", strconv.Itoa(pageSize))
		pageURL.RawQuery = query.Encode()

		page, pageRaw, err := fetchEventsPageRaw(ctx, client, pageURL.String(), token)
		if err != nil {
			if cleanCache != "" && anchorVerified && len(deltaRaw) > 0 && isRetryableEventsPageError(err) {
				combinedRaw := make([]json.RawMessage, 0, len(cachedRaw)+len(deltaRaw))
				combinedRaw = append(combinedRaw, cachedRaw...)
				combinedRaw = append(combinedRaw, deltaRaw...)
				_ = writeEventsCacheAtomic(cleanCache, combinedRaw)
			}
			return nil, err
		}
		if len(page) == 0 {
			if !anchorVerified {
				return nil, fmt.Errorf("events cache anchor mismatch at seq %d: remote event stream ended before cached sequence", anchor.Seq)
			}
			break
		}
		pageEvents := make([]Event, 0, len(page))
		var pageDeltaRaw []json.RawMessage
		if cleanCache != "" {
			pageDeltaRaw = make([]json.RawMessage, 0, len(page))
		}
		for i, ev := range page {
			if !anchorVerified {
				if !matchesEventsCacheAnchor(anchor, ev) {
					return nil, fmt.Errorf("events cache anchor mismatch at seq %d: remote event stream does not match cached history", anchor.Seq)
				}
				anchorVerified = true
				cursor = ev.Seq
				continue
			}
			if ev.Seq <= cursor {
				return nil, fmt.Errorf("event API pagination did not advance after seq %d (got seq %d)", cursor, ev.Seq)
			}
			if cleanCache != "" {
				if ev.Seq != cursor+1 {
					return nil, fmt.Errorf("events cache requires contiguous event sequences: expected seq %d after seq %d, got seq %d", cursor+1, cursor, ev.Seq)
				}
				if ev.At.IsZero() {
					return nil, fmt.Errorf("event seq %d is missing timestamp", ev.Seq)
				}
			}
			cursor = ev.Seq
			pageEvents = append(pageEvents, ev)
			if len(all)+len(pageEvents) > MaxTotalEvents {
				return nil, fmt.Errorf("event history exceeds %d event limit", MaxTotalEvents)
			}
			if cleanCache != "" {
				pageDeltaRaw = append(pageDeltaRaw, pageRaw[i])
			}
		}
		all = append(all, pageEvents...)
		deltaRaw = append(deltaRaw, pageDeltaRaw...)
	}

	if cleanCache != "" && (!cacheExists || len(deltaRaw) > 0) {
		combinedRaw := make([]json.RawMessage, 0, len(cachedRaw)+len(deltaRaw))
		combinedRaw = append(combinedRaw, cachedRaw...)
		combinedRaw = append(combinedRaw, deltaRaw...)
		if err := writeEventsCacheAtomic(cleanCache, combinedRaw); err != nil {
			return nil, err
		}
	}
	return all, nil
}

func validateEventsEndpoint(rawBaseURL, token string, allowInsecureHTTP bool) (*url.URL, error) {
	trimmed := trimBlank(rawBaseURL)
	if trimmed == "" {
		return nil, errors.New("Metronome base URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, errors.New("invalid Metronome base URL")
	}
	if parsed.User != nil {
		return nil, errors.New("Metronome base URL must not embed credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("Metronome base URL must not carry query parameters or a fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, errors.New("Metronome base URL must include a host")
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if token != "" && !allowInsecureHTTP && !isLoopbackHost(host) {
			return nil, fmt.Errorf("refusing to send bearer token over cleartext http to non-loopback host %q", host)
		}
	default:
		return nil, fmt.Errorf("unsupported URL scheme %q; use https (or http for loopback)", parsed.Scheme)
	}
	return parsed.JoinPath("v1", "events"), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hasHeaderControl(value string) bool {
	return strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r)
	})
}

var errRefusedEventsRedirect = errors.New("refusing HTTP redirect from Metronome event API")

type retryableEventsPageError struct {
	err error
}

func (e retryableEventsPageError) Error() string { return e.err.Error() }
func (e retryableEventsPageError) Unwrap() error { return e.err }

func isRetryableEventsPageError(err error) bool {
	var target retryableEventsPageError
	return errors.As(err, &target)
}

func buildReadOnlyClient(base *http.Client) *http.Client {
	var client http.Client
	if base != nil {
		client = *base
	} else {
		client.Timeout = defaultHTTPTimeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errRefusedEventsRedirect
	}
	return &client
}

func fetchEventsPageRaw(ctx context.Context, client *http.Client, endpoint, token string) ([]Event, []json.RawMessage, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("build event API request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		wrapped := fmt.Errorf("request Metronome events: %w", err)
		if !errors.Is(err, errRefusedEventsRedirect) {
			return nil, nil, retryableEventsPageError{err: wrapped}
		}
		return nil, nil, wrapped
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes+1))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return nil, nil, retryableEventsPageError{err: fmt.Errorf("read Metronome events response: %w", readErr)}
	}
	if closeErr != nil {
		return nil, nil, fmt.Errorf("close Metronome events response: %w", closeErr)
	}
	if len(body) > MaxPageBytes {
		return nil, nil, fmt.Errorf("Metronome events page exceeds %d byte limit", MaxPageBytes)
	}
	if resp.StatusCode != http.StatusOK {
		statusErr := fmt.Errorf("Metronome event API returned HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode <= 599) {
			return nil, nil, retryableEventsPageError{err: statusErr}
		}
		return nil, nil, statusErr
	}
	return decodeEventsPageRaw(body)
}

func decodeEventsPageRaw(data []byte) ([]Event, []json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, errors.New("empty events payload")
	}
	if trimmed[0] != '[' {
		return nil, nil, errors.New("expected JSON array from Metronome event API")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var rawList []json.RawMessage
	if err := dec.Decode(&rawList); err != nil {
		return nil, nil, fmt.Errorf("decode events array: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("unexpected trailing JSON data after events array")
	}
	if rawList == nil {
		return nil, nil, errors.New("expected JSON array of events")
	}
	events := make([]Event, 0, len(rawList))
	cleanedRaw := make([]json.RawMessage, 0, len(rawList))
	for i, raw := range rawList {
		elem := bytes.TrimSpace(raw)
		if len(elem) == 0 || elem[0] != '{' {
			return nil, nil, fmt.Errorf("decode events array: entry %d is not a JSON object", i)
		}
		var ev Event
		if err := json.Unmarshal(elem, &ev); err != nil {
			return nil, nil, fmt.Errorf("decode events array: %w", err)
		}
		events = append(events, ev)
		cleanedRaw = append(cleanedRaw, json.RawMessage(slices.Clone(elem)))
	}
	return events, cleanedRaw, nil
}

func matchesEventsCacheAnchor(cached, remote Event) bool {
	return remote.Seq == cached.Seq &&
		remote.ID == cached.ID &&
		remote.Type == cached.Type &&
		remote.At.Equal(cached.At) &&
		remote.Actor == cached.Actor &&
		equalJSONPayload(cached.Data, remote.Data)
}

func equalJSONPayload(a, b json.RawMessage) bool {
	ta := bytes.TrimSpace(a)
	tb := bytes.TrimSpace(b)
	if len(ta) == 0 && len(tb) == 0 {
		return true
	}
	if bytes.Equal(ta, tb) {
		return true
	}
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}
	va, errA := decodeCanonicalJSONValue(ta)
	vb, errB := decodeCanonicalJSONValue(tb)
	if errA != nil || errB != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func decodeCanonicalJSONValue(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing JSON tokens")
	}
	return val, nil
}

func validateEventsCacheFileTarget(rawPath string) (string, bool, error) {
	if rawPath == "" {
		return "", false, nil
	}
	trimmed := trimBlank(rawPath)
	if trimmed == "" {
		return "", false, errors.New("events cache file path must not be blank")
	}
	cleanCache := filepath.Clean(trimmed)
	linfo, err := os.Lstat(cleanCache)
	if errors.Is(err, os.ErrNotExist) {
		return cleanCache, false, nil
	}
	if err != nil {
		return "", false, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return "", false, errors.New("events cache path must not be a symbolic link")
	}
	if linfo.IsDir() {
		return "", false, errors.New("events cache path is an existing directory")
	}
	if !linfo.Mode().IsRegular() {
		return "", false, errors.New("events cache path must be a regular file")
	}
	return cleanCache, true, nil
}

func checkEventsCacheOutputPaths(rawCachePath, casesDir, otherOutputPath string) error {
	cleanCache, _, err := validateEventsCacheFileTarget(rawCachePath)
	if err != nil || cleanCache == "" {
		return err
	}
	return checkOutputSeparation("events cache", cleanCache, casesDir, otherOutputPath)
}

func resolveComparablePath(raw string) (string, error) {
	cur, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", err
	}
	const maxSymlinkHops = 40
	hops := 0
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := make([]string, 0, 1+len(suffix))
			parts = append(parts, resolved)
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if linfo, lerr := os.Lstat(cur); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return "", errors.New("too many symbolic link levels")
			}
			linkTarget, rerr := os.Readlink(cur)
			if rerr != nil {
				return "", rerr
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
			}
			cur = filepath.Clean(linkTarget)
			continue
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			parts := make([]string, 0, 1+len(suffix))
			parts = append(parts, cur)
			for i := len(suffix) - 1; i >= 0; i-- {
				parts = append(parts, suffix[i])
			}
			return filepath.Join(parts...), nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func isStrictlyWithinDir(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readEventsCacheFile(cleanCache string) ([]Event, []json.RawMessage, error) {
	f, err := os.Open(cleanCache)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("events cache path must be a regular file")
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxEventsFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > MaxEventsFileBytes {
		return nil, nil, fmt.Errorf("events cache exceeds %d byte limit", MaxEventsFileBytes)
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, errors.New("events cache file is empty")
	}
	if trimmed[0] != '[' {
		return nil, nil, errors.New("events cache must be a /v1/events JSON array")
	}

	events, cleanedRaw, err := decodeEventsPageRaw(trimmed)
	if err != nil {
		return nil, nil, fmt.Errorf("read events cache: %w", err)
	}
	if len(events) > MaxTotalEvents {
		return nil, nil, fmt.Errorf("events cache exceeds %d event limit", MaxTotalEvents)
	}
	for i, ev := range events {
		if ev.Seq <= 0 {
			return nil, nil, fmt.Errorf("events cache entry %d has non-positive seq %d", i, ev.Seq)
		}
		expectedSeq := int64(i + 1)
		if ev.Seq != expectedSeq {
			return nil, nil, fmt.Errorf("events cache must contain contiguous sequences starting at 1 (expected seq %d at entry %d, got seq %d)", expectedSeq, i, ev.Seq)
		}
		if ev.At.IsZero() {
			return nil, nil, fmt.Errorf("events cache seq %d is missing timestamp", ev.Seq)
		}
	}
	return events, cleanedRaw, nil
}

func writeEventsCacheAtomic(cleanCache string, rawEvents []json.RawMessage) error {
	var buf bytes.Buffer
	if len(rawEvents) == 0 {
		buf.WriteString("[]\n")
	} else {
		buf.WriteString("[\n")
		for i, raw := range rawEvents {
			if i > 0 {
				buf.WriteString(",\n")
			}
			trimmed := bytes.TrimSpace(raw)
			if buf.Len()+len(trimmed)+3 > MaxEventsFileBytes {
				return fmt.Errorf("events cache exceeds %d byte limit", MaxEventsFileBytes)
			}
			buf.Write(trimmed)
		}
		buf.WriteString("\n]\n")
	}
	if buf.Len() > MaxEventsFileBytes {
		return fmt.Errorf("events cache exceeds %d byte limit", MaxEventsFileBytes)
	}

	dir := filepath.Dir(cleanCache)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".dramaturg-events-cache-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, cleanCache); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

func ReadEventsFile(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxEventsFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxEventsFileBytes {
		return nil, fmt.Errorf("%s exceeds %d byte limit", path, MaxEventsFileBytes)
	}
	return decodeEventsPayload(data)
}

type tailEnvelope struct {
	Events    *[]Event `json:"events"`
	Context   []Event  `json:"context"`
	Truncated *bool    `json:"truncated"`
}

func decodeEventsArray(data []byte) ([]Event, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("empty events payload")
	}
	if trimmed[0] != '[' {
		return nil, errors.New("expected JSON array from Metronome event API")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var list []Event
	if err := dec.Decode(&list); err != nil {
		return nil, fmt.Errorf("decode events array: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing JSON data after events array")
	}
	if list == nil {
		return nil, errors.New("expected JSON array of events")
	}
	return list, nil
}

func decodeEventsPayload(data []byte) ([]Event, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("empty events payload")
	}
	if trimmed[0] == '[' {
		return decodeEventsArray(trimmed)
	}
	if trimmed[0] != '{' {
		return nil, errors.New("expected JSON array or events envelope object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var env tailEnvelope
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("decode events envelope: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected trailing JSON data after events envelope")
	}
	if env.Events == nil {
		return nil, errors.New("events envelope is missing required events array")
	}
	if env.Truncated != nil && *env.Truncated {
		return nil, errors.New("events file is a truncated ?tail= snapshot; export full history from /v1/events instead")
	}
	events := *env.Events
	bySeq := make(map[int64]Event, len(env.Context)+len(events))
	for _, ev := range env.Context {
		if _, dup := bySeq[ev.Seq]; dup {
			return nil, fmt.Errorf("duplicate event seq %d", ev.Seq)
		}
		bySeq[ev.Seq] = ev
	}
	for _, ev := range events {
		if _, dup := bySeq[ev.Seq]; dup {
			return nil, fmt.Errorf("duplicate event seq %d", ev.Seq)
		}
		bySeq[ev.Seq] = ev
	}
	merged := make([]Event, 0, len(bySeq))
	for _, ev := range bySeq {
		merged = append(merged, ev)
	}
	slices.SortFunc(merged, func(a, b Event) int {
		if a.Seq < b.Seq {
			return -1
		}
		if a.Seq > b.Seq {
			return 1
		}
		return 0
	})
	return merged, nil
}

func ExportEvents(events []Event, opts Options, casesDir, decisionsPath string) (Summary, error) {
	return ExportEventsContext(context.Background(), events, opts, casesDir, decisionsPath)
}

func ExportEventsContext(ctx context.Context, events []Event, opts Options, casesDir, decisionsPath string) (Summary, error) {
	if err := checkOutputPaths(casesDir, decisionsPath); err != nil {
		return Summary{}, err
	}
	if err := validatePersonIDOptions(opts); err != nil {
		return Summary{}, err
	}
	if err := validateReasonsOptions(opts, false); err != nil {
		return Summary{}, err
	}
	if err := checkReasonsOutput(opts, casesDir, decisionsPath, opts.ResponsesPath); err != nil {
		return Summary{}, err
	}
	if err := validateOutcomesOptions(opts, false); err != nil {
		return Summary{}, err
	}
	if err := checkOutcomesOutput(opts, casesDir, decisionsPath, opts.ResponsesPath, opts.ReasonsPath); err != nil {
		return Summary{}, err
	}
	if trimBlank(opts.AskedSince) != "" {
		if err := ValidateAskedSince(opts.AskedSince); err != nil {
			return Summary{}, err
		}
	}
	if trimBlank(opts.DecidedSince) != "" {
		if err := ValidateDecidedSince(opts.DecidedSince); err != nil {
			return Summary{}, err
		}
	}
	var fetcher *codeHostFetcher
	if opts.CodeHost.Enabled {
		var err error
		fetcher, err = newCodeHostFetcher(opts.CodeHost)
		if err != nil {
			return Summary{}, err
		}
	}
	return exportEventsWithFetcher(ctx, events, opts, fetcher, casesDir, decisionsPath)
}

func ExportPendingEvents(events []Event, opts PendingOptions, casesDir, manifestPath string) (Summary, error) {
	return ExportPendingEventsContext(context.Background(), events, opts, casesDir, manifestPath)
}

func ExportPendingEventsContext(ctx context.Context, events []Event, opts PendingOptions, casesDir, manifestPath string) (Summary, error) {
	if err := checkPendingOutputPaths(casesDir, manifestPath); err != nil {
		return Summary{}, err
	}
	if err := validatePersonIDOptions(opts.Options); err != nil {
		return Summary{}, err
	}
	if trimBlank(opts.DecidedSince) != "" {
		return Summary{}, errors.New("--decided-since cannot be combined with --pending")
	}
	if trimBlank(opts.AsOf) != "" {
		if err := ValidatePendingAsOf(opts.AsOf); err != nil {
			return Summary{}, err
		}
	}
	if err := ValidateAskedSinceWindow(opts.AskedSince, opts.AsOf); err != nil {
		return Summary{}, err
	}
	var fetcher *codeHostFetcher
	if opts.CodeHost.Enabled {
		var err error
		fetcher, err = newCodeHostFetcher(opts.CodeHost)
		if err != nil {
			return Summary{}, err
		}
	}
	return exportPendingEventsWithFetcher(ctx, events, opts, fetcher, casesDir, manifestPath)
}

func exportPendingEventsWithFetcher(ctx context.Context, events []Event, opts PendingOptions, fetcher *codeHostFetcher, casesDir, manifestPath string) (Summary, error) {
	if err := validateReasonsOptions(opts.Options, true); err != nil {
		return Summary{}, err
	}
	if err := validateOutcomesOptions(opts.Options, true); err != nil {
		return Summary{}, err
	}
	if trimBlank(opts.DecidedSince) != "" {
		return Summary{}, errors.New("--decided-since cannot be combined with --pending")
	}
	ordered, err := normalizeEvents(events)
	if err != nil {
		return Summary{}, err
	}

	askedSince := trimBlank(opts.AskedSince)
	if askedSince != "" {
		if err := ValidateAskedSince(askedSince); err != nil {
			return Summary{}, err
		}
	}
	asOf := trimBlank(opts.AsOf)
	if asOf != "" {
		if err := ValidateAskedSinceWindow(askedSince, asOf); err != nil {
			return Summary{}, err
		}
		if len(ordered) > 0 {
			latestAt := ordered[len(ordered)-1].At.UTC().Format(time.RFC3339Nano)
			cmp, err := format.CompareRFC3339(asOf, latestAt)
			if err != nil || cmp < 0 {
				return Summary{}, errors.New("--as-of timestamp predates the latest replayed tracker event")
			}
		}
	} else if len(ordered) > 0 {
		asOf = ordered[len(ordered)-1].At.UTC().Format(time.RFC3339Nano)
	}

	if err := validatePersonIDOptions(opts.Options); err != nil {
		return Summary{}, err
	}
	var dig digester
	if opts.AdvisorOwnerIDs {
		dig = advisorSlugger()
		dig.advisorOwnerIDs = true
	} else {
		dig, err = newDigester(opts.Key)
		if err != nil {
			return Summary{}, err
		}
	}

	var chScope codeHostScope
	if fetcher != nil {
		chScope = fetcher.scope
	}
	outcome, err := replayHistoryWithPending(ordered, opts.Redact, opts.RelatedItems, chScope, dig)
	if err != nil {
		return Summary{}, err
	}
	pendingRecords := outcome.pending

	codeHostCtx := ctx
	if fetcher != nil && fetcher.totalTimeout > 0 {
		var cancel context.CancelFunc
		codeHostCtx, cancel = context.WithTimeout(ctx, fetcher.totalTimeout)
		defer cancel()
	}

	filterWorkstream := trimBlank(opts.Workstream)

	var asOfTime time.Time
	var hasAsOfTime bool
	if asOf != "" {
		parsedAsOf, err := format.ParseRFC3339DateTime(asOf)
		if err != nil {
			return Summary{}, err
		}
		asOfTime = parsedAsOf.UTC()
		hasAsOfTime = true
	}

	var encoded []encodedPendingCase
	seenFiles := make(map[string]bool, len(pendingRecords))
	var chEnriched, chNotFound, chUnavailable, chOutOfScope, chCapped int

	for _, rec := range pendingRecords {
		if filterWorkstream != "" && rec.rawWorkstream != filterWorkstream {
			continue
		}
		keep, err := matchesAskedSince(rec.caseDoc.AskedAt, askedSince)
		if err != nil {
			return Summary{}, err
		}
		if !keep {
			continue
		}
		if fetcher != nil {
			cutoff := asOf
			if cutoff == "" {
				cutoff = rec.caseDoc.AskedAt
			}
			ev, stats, ok, err := fetcher.buildRoleForCase(codeHostCtx, cutoff, rec.targets, opts.Redact, dig)
			if err != nil {
				return Summary{}, err
			}
			chNotFound += stats.notFound
			chUnavailable += stats.unavailable
			chOutOfScope += stats.outOfScope
			chCapped += stats.capped
			if ok {
				chEnriched++
				rec.caseDoc.Evidence = append(slices.Clone(rec.caseDoc.Evidence), ev)
			}
		}

		rawCase, err := json.MarshalIndent(rec.caseDoc, "", "  ")
		if err != nil {
			return Summary{}, err
		}
		rawCase = append(rawCase, '\n')
		if _, err := format.ParseCase(rawCase); err != nil {
			return Summary{}, fmt.Errorf("validate exported pending case %s@%s: %w", rec.caseDoc.ID, rec.caseDoc.Revision, err)
		}
		filename := caseFilename(rec.caseDoc.ID, rec.caseDoc.Revision, dig)
		if seenFiles[filename] {
			return Summary{}, fmt.Errorf("duplicate exported pending case filename %s", filename)
		}
		seenFiles[filename] = true

		entry := PendingEntry{
			Scope:         rec.caseDoc.Scope,
			CaseID:        rec.caseDoc.ID,
			CaseRevision:  rec.caseDoc.Revision,
			DecisionKind:  rec.caseDoc.DecisionKind,
			AskedAt:       rec.caseDoc.AskedAt,
			AskedPersonID: dig.formatAskedPersonID(rec.rawWorkstream, rec.askedOwner),
			BlockerKey:    rec.blockerKey,
			CaseFile:      filename,
		}
		if hasAsOfTime {
			entry.Hold = activePendingHoldAt(rec.waits, asOfTime)
			entry.Holds = pendingHoldSpansAt(rec.caseDoc.AskedAt, asOfTime, rec.waits)
		}
		if !opts.Redact {
			entry.ItemID = trimBlank(rec.itemID)
			entry.FlagID = trimBlank(rec.rawFlagID)
		}
		encoded = append(encoded, encodedPendingCase{
			filename:        filename,
			data:            rawCase,
			entry:           entry,
			hasBlockedItems: rec.hasBlockedItems,
			blockedItemIDs:  rec.blockedItemIDs,
		})
	}
	assignPendingBlockedItemCounts(encoded)

	var manifestBytes []byte
	hasManifest := trimBlank(manifestPath) != ""
	if hasManifest {
		entries := make([]PendingEntry, 0, len(encoded))
		for _, ec := range encoded {
			entries = append(entries, ec.entry)
		}
		manifest := PendingManifest{
			SchemaVersion: PendingManifestSchemaV1,
			AsOf:          asOf,
			Pending:       entries,
		}
		var err error
		manifestBytes, err = json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return Summary{}, err
		}
		manifestBytes = append(manifestBytes, '\n')
	}

	responsesBytes, responsesSummary, err := prepareResponses(ordered, opts.Options, dig, casesDir, manifestPath)
	if err != nil {
		return Summary{}, err
	}

	cleanCasesDir := filepath.Clean(casesDir)
	if err := os.MkdirAll(cleanCasesDir, 0o700); err != nil {
		return Summary{}, err
	}
	if hasManifest {
		if err := os.MkdirAll(filepath.Dir(filepath.Clean(manifestPath)), 0o700); err != nil {
			return Summary{}, err
		}
	}
	for _, ec := range encoded {
		target := filepath.Join(cleanCasesDir, ec.filename)
		if filepath.Dir(target) != cleanCasesDir {
			return Summary{}, fmt.Errorf("refusing unsafe case path %q", ec.filename)
		}
		if err := os.WriteFile(target, ec.data, 0o600); err != nil {
			return Summary{}, err
		}
	}
	if hasManifest {
		if err := os.WriteFile(filepath.Clean(manifestPath), manifestBytes, 0o600); err != nil {
			return Summary{}, err
		}
	}
	if err := writeResponses(opts.ResponsesPath, responsesBytes); err != nil {
		return Summary{}, err
	}

	return Summary{
		EventsRead:            len(ordered),
		CasesWritten:          len(encoded),
		DecisionsWritten:      0,
		CodeHostCasesEnriched: chEnriched,
		CodeHostNotFound:      chNotFound,
		CodeHostUnavailable:   chUnavailable,
		CodeHostOutOfScope:    chOutOfScope,
		CodeHostCapped:        chCapped,
		Responses:             responsesSummary,
	}, nil
}

func exportEventsWithFetcher(ctx context.Context, events []Event, opts Options, fetcher *codeHostFetcher, casesDir, decisionsPath string) (Summary, error) {
	ordered, err := normalizeEvents(events)
	if err != nil {
		return Summary{}, err
	}

	if err := validatePersonIDOptions(opts); err != nil {
		return Summary{}, err
	}
	if err := validateReasonsOptions(opts, false); err != nil {
		return Summary{}, err
	}
	if err := checkReasonsOutput(opts, casesDir, decisionsPath, opts.ResponsesPath); err != nil {
		return Summary{}, err
	}
	if err := validateOutcomesOptions(opts, false); err != nil {
		return Summary{}, err
	}
	if err := checkOutcomesOutput(opts, casesDir, decisionsPath, opts.ResponsesPath, opts.ReasonsPath); err != nil {
		return Summary{}, err
	}
	collectOutcomes := trimBlank(opts.OutcomesPath) != ""
	if collectOutcomes {
		if err := validateContiguousOutcomeHistory(ordered); err != nil {
			return Summary{}, err
		}
	}
	var dig digester
	if opts.AdvisorOwnerIDs {
		dig = advisorSlugger()
		dig.advisorOwnerIDs = true
	} else {
		dig, err = newDigester(opts.Key)
		if err != nil {
			return Summary{}, err
		}
	}

	var chScope codeHostScope
	if fetcher != nil {
		chScope = fetcher.scope
	}
	replayed, err := replayHistoryFull(ordered, opts.Redact, opts.RelatedItems, collectOutcomes, chScope, dig)
	if err != nil {
		return Summary{}, err
	}
	records := replayed.resolved

	codeHostCtx := ctx
	if fetcher != nil && fetcher.totalTimeout > 0 {
		var cancel context.CancelFunc
		codeHostCtx, cancel = context.WithTimeout(ctx, fetcher.totalTimeout)
		defer cancel()
	}

	askedSince := trimBlank(opts.AskedSince)
	if askedSince != "" {
		if err := ValidateAskedSince(askedSince); err != nil {
			return Summary{}, err
		}
	}
	decidedSince := trimBlank(opts.DecidedSince)
	if decidedSince != "" {
		if err := ValidateDecidedSince(decidedSince); err != nil {
			return Summary{}, err
		}
	}

	filterWorkstream := trimBlank(opts.Workstream)
	var selected []exportedRecord
	var chEnriched, chNotFound, chUnavailable, chOutOfScope, chCapped int
	for _, rec := range records {
		if filterWorkstream != "" && rec.rawWorkstream != filterWorkstream {
			continue
		}
		keepAsked, err := matchesAskedSince(rec.caseDoc.AskedAt, askedSince)
		if err != nil {
			return Summary{}, err
		}
		if !keepAsked {
			continue
		}
		keepDecided, err := matchesDecidedSince(rec.decision.DecidedAt, decidedSince)
		if err != nil {
			return Summary{}, err
		}
		if !keepDecided {
			continue
		}
		if rec.routingErr != nil {
			return Summary{}, rec.routingErr
		}
		if fetcher != nil {
			ev, stats, ok, err := fetcher.buildRoleForCase(codeHostCtx, rec.caseDoc.AskedAt, rec.targets, opts.Redact, dig)
			if err != nil {
				return Summary{}, err
			}
			chNotFound += stats.notFound
			chUnavailable += stats.unavailable
			chOutOfScope += stats.outOfScope
			chCapped += stats.capped
			if ok {
				chEnriched++
				rec.caseDoc.Evidence = append(slices.Clone(rec.caseDoc.Evidence), ev)
			}
		}
		selected = append(selected, rec)
	}

	type encodedCase struct {
		filename              string
		data                  []byte
		parsed                format.Case
		contradictorySendBack bool
	}

	encodedCases := make([]encodedCase, 0, len(selected))
	decisionList := make([]decisions.Decision, 0, len(selected))
	seenFiles := make(map[string]bool, len(selected))

	for _, rec := range selected {
		rawCase, err := json.MarshalIndent(rec.caseDoc, "", "  ")
		if err != nil {
			return Summary{}, err
		}
		rawCase = append(rawCase, '\n')
		parsedCase, err := format.ParseCase(rawCase)
		if err != nil {
			return Summary{}, fmt.Errorf("validate exported case %s@%s: %w", rec.caseDoc.ID, rec.caseDoc.Revision, err)
		}
		filename := caseFilename(rec.caseDoc.ID, rec.caseDoc.Revision, dig)
		if seenFiles[filename] {
			return Summary{}, fmt.Errorf("duplicate exported case filename %s", filename)
		}
		seenFiles[filename] = true
		encodedCases = append(encodedCases, encodedCase{
			filename:              filename,
			data:                  rawCase,
			parsed:                parsedCase,
			contradictorySendBack: rec.contradictorySendBack,
		})
		decisionList = append(decisionList, rec.decision)
	}

	decFile := decisions.File{
		SchemaVersion: format.SchemaVersionV1,
		Decisions:     decisionList,
	}
	decBytes, err := json.MarshalIndent(decFile, "", "  ")
	if err != nil {
		return Summary{}, err
	}
	decBytes = append(decBytes, '\n')

	decSet, err := decisions.Parse(decBytes)
	if err != nil {
		return Summary{}, fmt.Errorf("validate exported decisions file: %w", err)
	}
	for _, ec := range encodedCases {
		checkCase := ec.parsed
		if ec.contradictorySendBack {
			checkCase.Options = append(slices.Clone(ec.parsed.Options), format.Option{
				ID:    "send_back",
				Label: "Send plan back",
			})
		}
		if _, err := decSet.Lookup(checkCase); err != nil {
			return Summary{}, fmt.Errorf("cross-check exported decision for %s: %w", ec.filename, err)
		}
	}

	responsesBytes, responsesSummary, err := prepareResponses(ordered, opts, dig, casesDir, decisionsPath)
	if err != nil {
		return Summary{}, err
	}
	reasonsBytes, reasonsSummary, err := prepareReasons(selected, opts, casesDir, decisionsPath, opts.ResponsesPath)
	if err != nil {
		return Summary{}, err
	}
	outcomesBytes, outcomesSummary, err := prepareOutcomes(ordered, selected, replayed.outcomeLinks, opts, casesDir, decisionsPath, opts.ResponsesPath, opts.ReasonsPath)
	if err != nil {
		return Summary{}, err
	}

	cleanCasesDir := filepath.Clean(casesDir)
	if err := os.MkdirAll(cleanCasesDir, 0o700); err != nil {
		return Summary{}, err
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Clean(decisionsPath)), 0o700); err != nil {
		return Summary{}, err
	}
	for _, ec := range encodedCases {
		target := filepath.Join(cleanCasesDir, ec.filename)
		if filepath.Dir(target) != cleanCasesDir {
			return Summary{}, fmt.Errorf("refusing unsafe case path %q", ec.filename)
		}
		if err := os.WriteFile(target, ec.data, 0o600); err != nil {
			return Summary{}, err
		}
	}
	if err := os.WriteFile(filepath.Clean(decisionsPath), decBytes, 0o600); err != nil {
		return Summary{}, err
	}
	if err := writeResponses(opts.ResponsesPath, responsesBytes); err != nil {
		return Summary{}, err
	}
	if err := writeReasons(opts.ReasonsPath, reasonsBytes); err != nil {
		return Summary{}, err
	}
	if err := writeOutcomes(opts.OutcomesPath, outcomesBytes); err != nil {
		return Summary{}, err
	}

	return Summary{
		EventsRead:            len(ordered),
		CasesWritten:          len(encodedCases),
		DecisionsWritten:      len(decisionList),
		PlanClaims:            summarizePlanClaims(selected),
		CodeHostCasesEnriched: chEnriched,
		CodeHostNotFound:      chNotFound,
		CodeHostUnavailable:   chUnavailable,
		CodeHostOutOfScope:    chOutOfScope,
		CodeHostCapped:        chCapped,
		Responses:             responsesSummary,
		Reasons:               reasonsSummary,
		Outcomes:              outcomesSummary,
	}, nil
}

func checkOutputPaths(casesDir, decisionsPath string) error {
	if trimBlank(casesDir) == "" {
		return errors.New("cases output directory is required")
	}
	if trimBlank(decisionsPath) == "" {
		return errors.New("decisions output file path is required")
	}
	cleanCases := filepath.Clean(casesDir)
	cleanDec := filepath.Clean(decisionsPath)
	if cleanCases == cleanDec {
		return errors.New("cases directory and decisions file must be distinct paths")
	}
	entries, err := os.ReadDir(cleanCases)
	if err == nil && len(entries) > 0 {
		return fmt.Errorf("cases directory %s already exists and is not empty", cleanCases)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info, err := os.Stat(cleanDec); err == nil {
		if info.IsDir() {
			return fmt.Errorf("decisions output path %s is an existing directory", cleanDec)
		}
		return fmt.Errorf("decisions output file %s already exists", cleanDec)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func checkPendingOutputPaths(casesDir, manifestPath string) error {
	if trimBlank(casesDir) == "" {
		return errors.New("cases output directory is required")
	}
	cleanCases := filepath.Clean(casesDir)
	entries, err := os.ReadDir(cleanCases)
	if err == nil && len(entries) > 0 {
		return fmt.Errorf("cases directory %s already exists and is not empty", cleanCases)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if trimBlank(manifestPath) != "" {
		cleanManifest := filepath.Clean(manifestPath)
		if cleanCases == cleanManifest {
			return errors.New("cases directory and pending manifest file must be distinct paths")
		}
		if info, err := os.Stat(cleanManifest); err == nil {
			if info.IsDir() {
				return fmt.Errorf("pending manifest path %s is an existing directory", cleanManifest)
			}
			return fmt.Errorf("pending manifest file %s already exists", cleanManifest)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func normalizeEvents(events []Event) ([]Event, error) {
	if len(events) > MaxTotalEvents {
		return nil, fmt.Errorf("event history exceeds %d event limit", MaxTotalEvents)
	}
	ordered := slices.Clone(events)
	slices.SortStableFunc(ordered, func(a, b Event) int {
		if a.Seq < b.Seq {
			return -1
		}
		if a.Seq > b.Seq {
			return 1
		}
		return 0
	})
	for i, ev := range ordered {
		if ev.Seq <= 0 {
			return nil, fmt.Errorf("event %q has non-positive seq %d", ev.ID, ev.Seq)
		}
		if ev.At.IsZero() {
			return nil, fmt.Errorf("event seq %d is missing timestamp", ev.Seq)
		}
		if i > 0 && ordered[i-1].Seq == ev.Seq {
			return nil, fmt.Errorf("duplicate event seq %d", ev.Seq)
		}
	}
	return ordered, nil
}

type exportedRecord struct {
	recordID              int
	isProposal            bool
	rawWorkstream         string
	itemID                string
	rawFlagID             string
	proposalFlagID        string
	linkRevision          int64
	decidedSeq            int64
	routingErr            error
	contradictorySendBack bool
	hasDeclineReasonSlot  bool
	statedReason          string
	planClaim             *planClaim
	outcomeSettled        bool
	outcomeSignals        []recordedOutcomeSignal
	caseDoc               format.Case
	decision              decisions.Decision
	targets               codeHostTargets
}

type trackedWaitInterval struct {
	since   time.Time
	until   time.Time
	cleared bool
}

func appendTrackedWait(waits []trackedWaitInterval, since, revisitAt time.Time) []trackedWaitInterval {
	since = since.UTC()
	revisitAt = revisitAt.UTC()
	if len(waits) > 0 && !waits[len(waits)-1].cleared {
		last := &waits[len(waits)-1]
		if since.Before(last.until) {
			last.until = since
		}
		last.cleared = true
		if !last.until.After(last.since) {
			waits = waits[:len(waits)-1]
		}
	}
	if !revisitAt.After(since) {
		return waits
	}
	return append(waits, trackedWaitInterval{
		since: since,
		until: revisitAt,
	})
}

func clearTrackedWait(waits []trackedWaitInterval, clearAt time.Time) []trackedWaitInterval {
	if len(waits) == 0 || waits[len(waits)-1].cleared {
		return waits
	}
	clearUTC := clearAt.UTC()
	last := &waits[len(waits)-1]
	if clearUTC.Before(last.until) {
		last.until = clearUTC
	}
	last.cleared = true
	if !last.until.After(last.since) {
		return waits[:len(waits)-1]
	}
	return waits
}

func coalesceWaitIntervals(groups ...[]trackedWaitInterval) []trackedWaitInterval {
	var all []trackedWaitInterval
	for _, g := range groups {
		for _, w := range g {
			if w.until.After(w.since) {
				all = append(all, trackedWaitInterval{
					since:   w.since.UTC(),
					until:   w.until.UTC(),
					cleared: true,
				})
			}
		}
	}
	if len(all) == 0 {
		return nil
	}
	slices.SortFunc(all, func(a, b trackedWaitInterval) int {
		if c := a.since.Compare(b.since); c != 0 {
			return c
		}
		return a.until.Compare(b.until)
	})
	merged := all[:1]
	for _, cur := range all[1:] {
		last := &merged[len(merged)-1]
		if !cur.since.After(last.until) {
			if cur.until.After(last.until) {
				last.until = cur.until
			}
			continue
		}
		merged = append(merged, cur)
	}
	return merged
}

func resolvedHoldIntervals(askedAt, decidedAt time.Time, groups ...[]trackedWaitInterval) []decisions.Hold {
	askedUTC := askedAt.UTC()
	decidedUTC := decidedAt.UTC()
	if !decidedUTC.After(askedUTC) {
		return nil
	}
	merged := coalesceWaitIntervals(groups...)
	var out []decisions.Hold
	for _, w := range merged {
		since := w.since
		if since.Before(askedUTC) {
			since = askedUTC
		}
		until := w.until
		if until.After(decidedUTC) {
			until = decidedUTC
		}
		if until.After(since) {
			out = append(out, decisions.Hold{
				Since: since,
				Until: until,
			})
		}
	}
	return out
}

func activePendingHoldAt(merged []trackedWaitInterval, asOf time.Time) *PendingHold {
	asOfUTC := asOf.UTC()
	for _, w := range merged {
		if !asOfUTC.Before(w.since) && asOfUTC.Before(w.until) {
			return &PendingHold{
				Since:     w.since.UTC().Format(time.RFC3339Nano),
				RevisitAt: w.until.UTC().Format(time.RFC3339Nano),
			}
		}
	}
	return nil
}

type pendingExportedRecord struct {
	seq             int64
	rawWorkstream   string
	itemID          string
	rawFlagID       string
	askKind         string
	askedOwner      string
	stage           questionStage
	blockerKey      string
	hasBlockedItems bool
	blockedItemIDs  []string
	caseDoc         format.Case
	targets         codeHostTargets
	waits           []trackedWaitInterval
}

type priorSendBack struct {
	seq    int64
	kind   string
	reason string
}

type priorAnsweredAsk struct {
	seq      int64
	flagID   string
	subject  string
	question string
	answer   string
}

type pendingProposal struct {
	kind           string
	seq            int64
	askedAt        time.Time
	rawWorkstream  string
	itemID         string
	question       string
	askedOwner     string
	proposalSource string
	canSendBack    bool
	flagID         string
	slices         []sliceSpecPayload
	decisions      []planDecisionPayload
	evidence       []format.Evidence
	targets        codeHostTargets
}

type openAsk struct {
	seq                 int64
	criteriaRevision    int64
	closedSeq           int64
	closedWithoutAnswer bool
	askedAt             time.Time
	rawWorkstream       string
	itemID              string
	subject             subjectPayload
	subjectLabel        string
	flagID              string
	askKind             string
	askedOwner          string
	rawQuestion         string
	isRefineFlag        bool
	caseDoc             format.Case
	targets             codeHostTargets
}

type itemState struct {
	id                  string
	workstream          string
	workstreamKnown     bool
	ref                 string
	title               string
	intent              string
	details             string
	criteria            []string
	labels              []string
	after               []string
	prs                 []string
	started             string
	plannedSlices       []sliceSpecPayload
	rollout             *rolloutPayload
	skippedStages       []string
	predictedTier       int
	tierDefaulted       bool
	confirmedTier       int
	tierConfirmed       bool
	owner               string
	status              string
	activePlanRunID     string
	activeRefineRunID   string
	hasActiveRefinement bool
	criteriaRevised     bool
	lastRunID           string

	refinement          *refinementState
	pendingRefineAsk    *openAsk
	queuedAmendChanges  []decisionChangePayload
	queuedAmendAffected []int

	hasApprovedPlan     bool
	approvedPlanSeq     int64
	approvedDecisions   []approvedDecisionState
	sliceIDs            []string
	deploy              *itemDeployState
	release             *itemReleaseState
	priorSendBacks      []priorSendBack
	priorAsks           []priorAnsweredAsk
	pendingPlan         *pendingProposal
	pendingAmend        *pendingProposal
	waits               []trackedWaitInterval
	lastSeq             int64
	done                bool
	terminalAtSeq       int64
	lastApprovedPlanIdx int
	decisionIndices     []int
}

type sliceState struct {
	id            string
	itemID        string
	approvalSeq   int64
	title         string
	repo          string
	notes         string
	criteria      []string
	afterItems    []string
	status        string
	branch        string
	lastRunID     string
	parkedHeld    bool
	droppedReason string
	droppedAtSeq  int64
	waits         []trackedWaitInterval
	review        *sliceReviewState
}

type sliceSpecPayload struct {
	Replaces   int      `json:"replaces,omitempty"`
	Title      string   `json:"title"`
	Repo       string   `json:"repo"`
	Notes      string   `json:"notes,omitempty"`
	Criteria   []string `json:"criteria,omitempty"`
	Approvers  []string `json:"approvers,omitempty"`
	After      []int    `json:"after,omitempty"`
	AfterItems []string `json:"after_items,omitempty"`
	SourceRef  string   `json:"source_ref,omitempty"`
	PRs        []string `json:"prs,omitempty"`
	Release    bool     `json:"release,omitempty"`
}

func importedSliceSpecs(specs []sliceSpecPayload) bool {
	return len(specs) > 0 && !slices.ContainsFunc(specs, func(spec sliceSpecPayload) bool {
		return spec.SourceRef == ""
	})
}

func (it *itemState) backlogAuthored() bool {
	return it != nil && len(it.plannedSlices) > 0 && it.started == "" && !importedSliceSpecs(it.plannedSlices)
}

func proposalApprovalOptions(canSendBack bool) []format.Option {
	if !canSendBack {
		return []format.Option{
			{ID: "approve", Label: "Approve plan"},
		}
	}
	return []format.Option{
		{ID: "approve", Label: "Approve plan"},
		{ID: "send_back", Label: "Send plan back"},
	}
}

func legacyBacklogProposal(previous, proposed Event, it *itemState, specs []sliceSpecPayload, repoRenames map[string]string) bool {
	if it == nil || previous.Type != "plan_started" || previous.Actor != proposed.Actor || !previous.At.Equal(proposed.At) ||
		len(it.plannedSlices) == 0 || importedSliceSpecs(it.plannedSlices) || !equalLegacySliceSpecs(it.plannedSlices, specs, repoRenames) {
		return false
	}
	var started struct {
		ItemID string `json:"item_id"`
	}
	if json.Unmarshal(previous.Data, &started) != nil || started.ItemID != it.id {
		return false
	}
	startRequest, proposalRequest := eventRequestPrefix(previous.ID), eventRequestPrefix(proposed.ID)
	return startRequest == "" || proposalRequest == "" || startRequest == proposalRequest
}

func equalLegacySliceSpecs(a, b []sliceSpecPayload, repoRenames map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		left, right := a[i], b[i]
		if normLeft := resolveRenamedRepo(canonicalRepoKey(left.Repo), repoRenames); normLeft != "" {
			left.Repo = normLeft
		}
		if normRight := resolveRenamedRepo(canonicalRepoKey(right.Repo), repoRenames); normRight != "" {
			right.Repo = normRight
		}
		if left.Replaces != right.Replaces ||
			left.Title != right.Title ||
			left.Repo != right.Repo ||
			left.Notes != right.Notes ||
			left.SourceRef != right.SourceRef ||
			left.Release != right.Release ||
			!slices.Equal(left.Criteria, right.Criteria) ||
			!slices.Equal(left.Approvers, right.Approvers) ||
			!slices.Equal(left.After, right.After) ||
			!slices.Equal(left.AfterItems, right.AfterItems) ||
			!slices.Equal(left.PRs, right.PRs) {
			return false
		}
	}
	return true
}

func eventRequestPrefix(id string) string {
	if separator := strings.LastIndexByte(id, '/'); separator > 0 {
		if _, err := strconv.Atoi(id[separator+1:]); err == nil {
			return id[:separator]
		}
	}
	return ""
}

type planDecisionPayload struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Assumed  string   `json:"assumed"`
	Affects  []int    `json:"affects,omitempty"`
}

type decisionOverridePayload struct {
	Decision int    `json:"decision"`
	Answer   string `json:"answer"`
}

type decisionChangePayload struct {
	Decision int    `json:"decision"`
	Previous string `json:"previous"`
	Answer   string `json:"answer"`
}

type subjectPayload struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type plannedReleaseMemberPayload struct {
	ItemID string `json:"item_id"`
}

type plannedReleaseState struct {
	id      string
	name    string
	members []string
}

type closedAsk struct {
	rawWorkstream string
	rawFlagID     string
	caseDoc       format.Case
}

type replayOutcome struct {
	resolved     []exportedRecord
	pending      []pendingExportedRecord
	closed       []closedAsk
	outcomeLinks []observedOutcomeLink
}

func replayHistory(events []Event, redact, includeRelated, collectOutcomes bool, chScope codeHostScope, dig digester) ([]exportedRecord, error) {
	outcome, err := replayHistoryFull(events, redact, includeRelated, collectOutcomes, chScope, dig)
	if err != nil {
		return nil, err
	}
	if err := outcome.checkRouting(""); err != nil {
		return nil, err
	}
	return outcome.resolved, nil
}

func replayHistoryWithPending(events []Event, redact, includeRelated bool, chScope codeHostScope, dig digester) (*replayOutcome, error) {
	return replayHistoryFull(events, redact, includeRelated, false, chScope, dig)
}

type trackedItemPR struct {
	itemID string
	repo   string
	number int
}

func replayHistoryFull(events []Event, redact, includeRelated, collectOutcomes bool, chScope codeHostScope, dig digester) (*replayOutcome, error) {
	collectCodeHost := chScope.enabled()
	workstreams := map[string]*workstreamState{}
	items := map[string]*itemState{}
	slicesByID := map[string]*sliceState{}
	runs := map[string]*runState{}
	plannedReleases := map[string]*plannedReleaseState{}
	openFlags := map[string]*openAsk{}
	closedFlags := map[string]bool{}
	settlements := map[string]flagSettlement{}
	pairedApprovalFlags := map[string]bool{}
	autoNoticeFlags := map[string]bool{}
	resolvedAskIdx := map[string]int{}
	var askWorkstream map[string]string
	if collectOutcomes {
		askWorkstream = map[string]string{}
	}
	repoRenames := map[string]string{}
	var trackedPRs []trackedItemPR
	var records []exportedRecord
	var closedAsks []closedAsk
	var observedLinks []observedOutcomeLink
	var currentSeq int64
	var evHasOutcomeLink bool

	recordTrackedPR := func(itemID, rawRepo string, number int) {
		if !collectOutcomes {
			return
		}
		id := trimBlank(itemID)
		repo := resolveRenamedRepo(canonicalRepoKey(rawRepo), repoRenames)
		if id == "" || repo == "" || number <= 0 {
			return
		}
		for _, existing := range trackedPRs {
			if existing.itemID == id && existing.repo == repo && existing.number == number {
				return
			}
		}
		trackedPRs = append(trackedPRs, trackedItemPR{itemID: id, repo: repo, number: number})
	}

	touchItem := func(it *itemState) {
		if it != nil && currentSeq > it.lastSeq {
			it.lastSeq = currentSeq
		}
	}

	touchSliceItem := func(sl *sliceState) {
		if sl != nil && sl.itemID != "" {
			touchItem(items[sl.itemID])
		}
	}

	ensureWorkstream := func(name string) *workstreamState {
		wsName := trimBlank(name)
		if wsName == "" {
			wsName = defaultWorkstream
		}
		ws := workstreams[wsName]
		if ws == nil {
			ws = newWorkstreamState(wsName)
			workstreams[wsName] = ws
		}
		return ws
	}

	ensureItem := func(id string) *itemState {
		it := items[id]
		if it == nil {
			it = &itemState{
				id:                  id,
				lastApprovedPlanIdx: -1,
			}
			items[id] = it
		}
		return it
	}

	ensureSlice := func(sliceID, itemID string) *sliceState {
		sl := slicesByID[sliceID]
		if sl == nil {
			if trimBlank(itemID) == "" {
				if prefix, _, ok := strings.Cut(sliceID, "."); ok {
					itemID = prefix
				}
			}
			sl = &sliceState{
				id:     sliceID,
				itemID: itemID,
				status: "queued",
			}
			slicesByID[sliceID] = sl
		} else if sl.itemID == "" && trimBlank(itemID) != "" {
			sl.itemID = itemID
		}
		return sl
	}

	ensureSliceReview := func(sl *sliceState, seq int64) *sliceReviewState {
		if sl.review == nil {
			sl.review = &sliceReviewState{}
		}
		if seq > sl.review.lastSeq {
			sl.review.lastSeq = seq
		}
		return sl.review
	}

	ensureDeploy := func(it *itemState, seq int64) *itemDeployState {
		if it.deploy == nil {
			it.deploy = &itemDeployState{}
		}
		if seq > it.deploy.lastSeq {
			it.deploy.lastSeq = seq
		}
		return it.deploy
	}

	ensureRelease := func(it *itemState, seq int64) *itemReleaseState {
		if it.release == nil {
			it.release = &itemReleaseState{}
		}
		if seq > it.release.lastSeq {
			it.release.lastSeq = seq
		}
		return it.release
	}

	recordItemOutcomeSignal := func(itemID string, afterSeq int64, at time.Time, excludeFlagID, kind string) {
		if !collectOutcomes || evHasOutcomeLink {
			return
		}
		it := items[itemID]
		if it == nil {
			return
		}
		for _, idx := range it.decisionIndices {
			if records[idx].decidedSeq >= afterSeq {
				continue
			}
			if excludeFlagID != "" && records[idx].rawFlagID == excludeFlagID {
				continue
			}
			records[idx].outcomeSignals = append(records[idx].outcomeSignals, recordedOutcomeSignal{
				kind:   kind,
				at:     at,
				origin: outcomeSignalInferred,
			})
		}
	}

	markItemOutcome := func(itemID string, afterSeq int64, at time.Time, excludeFlagID, outcome string, onlyIfUnknown bool) {
		it := items[itemID]
		if it == nil {
			return
		}
		for _, idx := range it.decisionIndices {
			if records[idx].decidedSeq >= afterSeq {
				continue
			}
			if excludeFlagID != "" && records[idx].rawFlagID == excludeFlagID {
				continue
			}
			if collectOutcomes {
				if onlyIfUnknown {
					records[idx].outcomeSettled = true
				} else if !evHasOutcomeLink {
					records[idx].outcomeSignals = append(records[idx].outcomeSignals, recordedOutcomeSignal{
						kind:   outcome,
						at:     at,
						origin: outcomeSignalInferred,
					})
				}
			}
			cur := records[idx].decision.Outcome
			if onlyIfUnknown && cur != "unknown" {
				continue
			}
			if !onlyIfUnknown && (cur == "reverted" || cur == "rolled_back") {
				continue
			}
			records[idx].decision.Outcome = outcome
		}
	}

	finalizeAskDecision := func(open *openAsk, answerText, fallbackOwner string, recordInPriorAsks bool, decidedSeq int64, decidedAt time.Time) (int, error) {
		if decidedAt.Before(open.askedAt) {
			return -1, fmt.Errorf("event seq %d: ask resolution timestamp %s predates ask timestamp %s", decidedSeq, decidedAt.UTC().Format(time.RFC3339Nano), open.askedAt.UTC().Format(time.RFC3339Nano))
		}
		askedOwner := open.askedOwner
		if askedOwner == "" {
			askedOwner = trimBlank(fallbackOwner)
		}
		answerValue := answerText
		if redact {
			answerValue = dig.placeholder("answer", answerValue)
		}
		var askItem *itemState
		var askSlice *sliceState
		switch open.subject.Kind {
		case "item":
			askItem = items[open.subject.ID]
		case "slice":
			askSlice = slicesByID[open.subject.ID]
			if askSlice != nil && askSlice.itemID != "" {
				askItem = items[askSlice.itemID]
			}
		}
		if askItem == nil && trimBlank(open.itemID) != "" {
			askItem = items[open.itemID]
		}
		var waitGroups [][]trackedWaitInterval
		if askItem != nil && len(askItem.waits) > 0 {
			waitGroups = append(waitGroups, askItem.waits)
		}
		if askSlice != nil && len(askSlice.waits) > 0 {
			waitGroups = append(waitGroups, askSlice.waits)
		}
		dec := decisions.Decision{
			Scope:         open.caseDoc.Scope,
			CaseID:        open.caseDoc.ID,
			CaseRevision:  open.caseDoc.Revision,
			Source:        "human",
			DecidedAt:     decidedAt.UTC(),
			Answer:        answerValue,
			AskedPersonID: dig.formatAskedPersonID(open.rawWorkstream, askedOwner),
			HumanWait:     decidedAt.Sub(open.askedAt).String(),
			Holds:         resolvedHoldIntervals(open.askedAt, decidedAt, waitGroups...),
			Outcome:       "unknown",
		}
		idx := len(records)
		records = append(records, exportedRecord{
			recordID:      idx,
			rawWorkstream: open.rawWorkstream,
			itemID:        open.itemID,
			rawFlagID:     open.flagID,
			linkRevision:  open.criteriaRevision,
			decidedSeq:    decidedSeq,
			caseDoc:       open.caseDoc,
			decision:      dec,
			targets:       open.targets,
		})
		resolvedAskIdx[open.flagID] = idx
		if trimBlank(open.itemID) != "" {
			it := ensureItem(open.itemID)
			it.decisionIndices = append(it.decisionIndices, idx)
			if recordInPriorAsks {
				it.priorAsks = append(it.priorAsks, priorAnsweredAsk{
					seq:      decidedSeq,
					flagID:   open.flagID,
					subject:  open.subjectLabel,
					question: open.rawQuestion,
					answer:   answerText,
				})
			}
		}
		return idx, nil
	}

	finalizeProposal := func(it *itemState, prop *pendingProposal, optionID string, decidedSeq int64, decidedAt time.Time) (int, error) {
		if decidedAt.Before(prop.askedAt) {
			return -1, fmt.Errorf("event seq %d: decision timestamp %s predates proposal timestamp %s", decidedSeq, decidedAt.UTC().Format(time.RFC3339Nano), prop.askedAt.UTC().Format(time.RFC3339Nano))
		}
		scope := formatScope(prop.rawWorkstream, redact, dig)
		caseID := formatCaseID(prop.kind, prop.itemID, redact, dig)
		revision := fmt.Sprintf("seq-%d", prop.seq)
		question := prop.question
		if redact {
			question = dig.placeholder("question", question)
		}
		c := format.Case{
			SchemaVersion: format.SchemaVersionV1,
			ID:            caseID,
			Revision:      revision,
			DecisionKind:  "plan_approval",
			Question:      question,
			Scope:         scope,
			AskedAt:       prop.askedAt.UTC().Format(time.RFC3339Nano),
			Options:       proposalApprovalOptions(prop.canSendBack),
			Evidence:      prop.evidence,
		}
		wait := decidedAt.Sub(prop.askedAt).String()
		var itemWaits [][]trackedWaitInterval
		if it != nil && len(it.waits) > 0 {
			itemWaits = append(itemWaits, it.waits)
		}
		dec := decisions.Decision{
			Scope:         scope,
			CaseID:        caseID,
			CaseRevision:  revision,
			Source:        "human",
			DecidedAt:     decidedAt.UTC(),
			OptionID:      optionID,
			AskedPersonID: dig.formatAskedPersonID(prop.rawWorkstream, prop.askedOwner),
			HumanWait:     wait,
			Holds:         resolvedHoldIntervals(prop.askedAt, decidedAt, itemWaits...),
			Outcome:       "unknown",
		}
		idx := len(records)
		records = append(records, exportedRecord{
			recordID:              idx,
			isProposal:            true,
			rawWorkstream:         prop.rawWorkstream,
			itemID:                prop.itemID,
			proposalFlagID:        prop.flagID,
			linkRevision:          prop.seq,
			decidedSeq:            decidedSeq,
			contradictorySendBack: optionID == "send_back" && !prop.canSendBack,
			caseDoc:               c,
			decision:              dec,
			targets:               prop.targets,
		})
		it.decisionIndices = append(it.decisionIndices, idx)
		return idx, nil
	}

	for evIdx, ev := range events {
		currentSeq = ev.Seq
		evHasOutcomeLink = false
		if collectOutcomes {
			evOutcomeLink, evOutcomeItemID, evOutcomeFlagID, hasLink, err := extractEventOutcomeLink(ev)
			if err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			evHasOutcomeLink = hasLink
			if evHasOutcomeLink {
				matchedRecordID := -1
				hasDecision := evOutcomeLink.Decision != nil
				if hasDecision {
					for i := range records {
						if matchesOutcomeLinkDecision(records[i], *evOutcomeLink.Decision, evOutcomeItemID, ev.Seq) {
							matchedRecordID = records[i].recordID
							break
						}
					}
				}
				knownWS := ""
				if evOutcomeItemID != "" {
					if it := items[evOutcomeItemID]; it != nil && it.workstreamKnown {
						knownWS = it.workstream
					}
				}
				if knownWS == "" && evOutcomeFlagID != "" {
					knownWS = askWorkstream[evOutcomeFlagID]
				}
				if knownWS == "" && matchedRecordID >= 0 {
					knownWS = records[matchedRecordID].rawWorkstream
				}
				if knownWS == "" && hasDecision {
					if askID := trimBlank(evOutcomeLink.Decision.AskID); askID != "" {
						knownWS = askWorkstream[askID]
					}
				}
				observedLinks = append(observedLinks, observedOutcomeLink{
					at:              ev.At,
					kind:            trimBlank(evOutcomeLink.Kind),
					source:          trimBlank(evOutcomeLink.Source),
					hasDecision:     hasDecision,
					matchedRecordID: matchedRecordID,
					knownWorkstream: knownWS,
				})
			}
		}
		switch ev.Type {
		case "workstream_created":
			var p struct {
				Workstream string `json:"workstream"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.lastSeq = ev.Seq

		case "workstream_stages_set":
			var p struct {
				Workstream string             `json:"workstream"`
				Stages     []string           `json:"stages"`
				Skips      []stageSkipPayload `json:"stage_skips"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			if cleaned := cleanList(p.Stages); len(cleaned) > 0 {
				ws.stages = cleaned
				ws.ownStages = true
			}
			ws.stageSkips = slices.Clone(p.Skips)
			ws.lastSeq = ev.Seq

		case "workstream_plan_gate_set":
			var p struct {
				Own        *[]string `json:"own"`
				Workstream string    `json:"workstream"`
				Gate       struct {
					Approval      string `json:"approval"`
					HumanFromTier int    `json:"human_from_tier"`
				} `json:"gate"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.ownPlanGate = p.Own == nil || slices.Contains(*p.Own, "plan_gate.approval")
			ws.planGateApproval = trimBlank(p.Gate.Approval)
			ws.planGateHumanFromTier = p.Gate.HumanFromTier
			ws.lastSeq = ev.Seq

		case "workstream_refine_confirm_set":
			var p struct {
				Own          *[]string `json:"own"`
				Workstream   string    `json:"workstream"`
				ConfirmAbove int       `json:"confirm_above"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.ownRefineConfirm = p.Own == nil || len(*p.Own) > 0
			ws.refineConfirmAbove = p.ConfirmAbove
			ws.lastSeq = ev.Seq

		case "workstream_rank_confirm_set":
			var p struct {
				Own          *[]string `json:"own"`
				Workstream   string    `json:"workstream"`
				ConfirmAbove int       `json:"confirm_above"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.ownRankConfirm = p.Own == nil || len(*p.Own) > 0
			ws.rankConfirmAbove = p.ConfirmAbove
			ws.lastSeq = ev.Seq

		case "workstream_merge_set":
			var p struct {
				Own        *[]string `json:"own"`
				Workstream string    `json:"workstream"`
				Settings   struct {
					AutoTiers []int `json:"auto_tiers"`
				} `json:"settings"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.ownMergeAutoTiers = p.Own == nil || slices.Contains(*p.Own, "merge.auto_tiers")
			ws.mergeAutoTiers = slices.Clone(p.Settings.AutoTiers)
			ws.lastSeq = ev.Seq

		case "workstream_release_set":
			var p struct {
				Own        *[]string `json:"own"`
				Workstream string    `json:"workstream"`
				Settings   struct {
					ClaimTiers       string `json:"claim_tiers"`
					Deploy           bool   `json:"deploy"`
					DeployRetryLimit int    `json:"deploy_retry_limit"`
				} `json:"settings"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			ws.ownReleaseClaimTiers = p.Own == nil || slices.Contains(*p.Own, "release.claim_tiers")
			if ct := trimBlank(p.Settings.ClaimTiers); ct != "" {
				ws.releaseClaimTiers = ct
			}
			ws.ownReleaseDeploy = p.Own == nil || slices.Contains(*p.Own, "release.deploy")
			ws.releaseDeploy = p.Settings.Deploy
			ws.ownReleaseRetryLimit = p.Own == nil || slices.Contains(*p.Own, "release.deploy_retry_limit")
			ws.releaseDeployRetryLimit = p.Settings.DeployRetryLimit
			ws.lastSeq = ev.Seq

		case "workstream_settings_inherited":
			var p struct {
				Workstream string   `json:"workstream"`
				Fields     []string `json:"fields"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			ws := ensureWorkstream(p.Workstream)
			for _, field := range p.Fields {
				switch trimBlank(field) {
				case "stages":
					ws.ownStages = false
					ws.stages = []string{"plan", "execute", "review", "release"}
					ws.stageSkips = nil
				case "plan_gate.approval":
					ws.ownPlanGate = false
				case "merge.auto_tiers":
					ws.ownMergeAutoTiers = false
				case "release.claim_tiers":
					ws.ownReleaseClaimTiers = false
				case "release.deploy":
					ws.ownReleaseDeploy = false
				case "release.deploy_retry_limit":
					ws.ownReleaseRetryLimit = false
				}
			}
			ws.lastSeq = ev.Seq

		case "item_added":
			var p struct {
				Workstream    string             `json:"workstream"`
				ItemID        string             `json:"item_id"`
				Ref           string             `json:"ref"`
				Title         string             `json:"title"`
				Intent        string             `json:"intent"`
				Details       string             `json:"details"`
				Criteria      []string           `json:"criteria"`
				Labels        []string           `json:"labels"`
				After         []string           `json:"after"`
				PRs           []string           `json:"prs"`
				Started       string             `json:"started"`
				Slices        []sliceSpecPayload `json:"slices"`
				Rollout       *rolloutPayload    `json:"rollout"`
				Owner         string             `json:"owner"`
				PredictedTier int                `json:"predicted_tier"`
				TierDefaulted bool               `json:"tier_defaulted"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			ws := trimBlank(p.Workstream)
			if ws == "" {
				ws = defaultWorkstream
			}
			_ = ensureWorkstream(ws)
			it.workstream = ws
			it.workstreamKnown = true
			it.ref = p.Ref
			it.title = p.Title
			it.intent = p.Intent
			it.details = p.Details
			it.criteria = cleanList(p.Criteria)
			it.labels = cleanList(p.Labels)
			it.after = cleanList(p.After)
			it.prs = cleanList(p.PRs)
			it.started = p.Started
			it.plannedSlices = slices.Clone(p.Slices)
			it.rollout = p.Rollout
			it.owner = p.Owner
			it.status = "ready"
			it.done = false
			it.terminalAtSeq = 0
			it.predictedTier = p.PredictedTier
			it.tierDefaulted = p.TierDefaulted

		case "item_updated", "item_restored":
			var p struct {
				ItemID         string              `json:"item_id"`
				Title          string              `json:"title"`
				Intent         string              `json:"intent"`
				Details        string              `json:"details"`
				Criteria       []string            `json:"criteria"`
				Labels         []string            `json:"labels"`
				After          []string            `json:"after"`
				PRs            []string            `json:"prs"`
				Started        string              `json:"started"`
				ImportedSlices *[]sliceSpecPayload `json:"imported_slices"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			prevTitle := it.title
			prevLabels := it.labels
			prevAfter := it.after
			prevPRs := it.prs
			prevStatus := it.status
			prevDone := it.done
			it.title = p.Title
			it.intent = p.Intent
			it.details = p.Details
			if !it.criteriaRevised {
				it.criteria = cleanList(p.Criteria)
			}
			it.labels = cleanList(p.Labels)
			hasOpenItemAsk := false
			for _, open := range openFlags {
				if open.itemID == it.id && strings.HasPrefix(open.subjectLabel, "item ") {
					hasOpenItemAsk = true
					break
				}
			}
			planningRefresh := ev.Type == "item_updated" && !hasOpenItemAsk &&
				((it.status == "planning" && it.activePlanRunID == "" && it.pendingPlan == nil && !it.hasApprovedPlan && len(it.sliceIDs) == 0) ||
					(it.status == "refining" && it.activeRefineRunID == "" && !it.hasActiveRefinement))
			if !planningRefresh {
				it.after = cleanList(p.After)
				it.prs = cleanList(p.PRs)
				if ev.Type == "item_restored" || prevStatus == "ready" {
					it.started = p.Started
					if p.ImportedSlices != nil {
						it.plannedSlices = slices.Clone(*p.ImportedSlices)
					}
				}
			}
			if ev.Type == "item_restored" {
				it.status = "ready"
				it.done = false
				it.terminalAtSeq = 0
			}
			if it.title != prevTitle ||
				!slices.Equal(it.labels, prevLabels) ||
				!slices.Equal(it.after, prevAfter) ||
				!slices.Equal(it.prs, prevPRs) ||
				it.status != prevStatus ||
				it.done != prevDone {
				touchItem(it)
			}

		case "item_prs_observed":
			var p struct {
				ItemID string   `json:"item_id"`
				PRs    []string `json:"prs"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				if cleaned := cleanList(p.PRs); len(cleaned) > 0 && !slices.Equal(it.prs, cleaned) {
					it.prs = cleaned
					touchItem(it)
				}
			}

		case "item_rollout_updated":
			var p struct {
				ItemID  string          `json:"item_id"`
				Rollout *rolloutPayload `json:"rollout"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				ensureItem(p.ItemID).rollout = p.Rollout
			}

		case "stage_skipped":
			var p struct {
				ItemID string `json:"item_id"`
				Stage  string `json:"stage"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" && trimBlank(p.Stage) != "" {
				it := ensureItem(p.ItemID)
				entry := trimBlank(p.Stage)
				if r := trimBlank(p.Reason); r != "" {
					entry += " (" + r + ")"
				}
				it.skippedStages = append(it.skippedStages, entry)
			}

		case "item_owner_changed", "item_source_owner_normalised":
			var p struct {
				ItemID   string   `json:"item_id"`
				Owner    string   `json:"owner"`
				Flags    []string `json:"flags"`
				Approver bool     `json:"approver"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			newOwner := trimBlank(p.Owner)
			if trimBlank(p.ItemID) != "" && newOwner != "" {
				it := ensureItem(p.ItemID)
				it.owner = newOwner
				if it.pendingRefineAsk != nil {
					it.pendingRefineAsk.askedOwner = newOwner
				}
				if p.Approver {
					if it.pendingPlan != nil {
						it.pendingPlan.askedOwner = newOwner
					}
					if it.pendingAmend != nil {
						it.pendingAmend.askedOwner = newOwner
					}
				}
			}
			if newOwner != "" {
				for _, fid := range p.Flags {
					if open := openFlags[fid]; open != nil {
						open.askedOwner = newOwner
					}
					for _, candidateItem := range items {
						if candidateItem.pendingPlan != nil && candidateItem.pendingPlan.flagID == fid {
							candidateItem.pendingPlan.askedOwner = newOwner
						}
						if candidateItem.pendingAmend != nil && candidateItem.pendingAmend.flagID == fid {
							candidateItem.pendingAmend.askedOwner = newOwner
						}
					}
				}
			}

		case "criteria_revised":
			var p struct {
				Target   subjectPayload `json:"target"`
				Criteria []string       `json:"criteria"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			switch p.Target.Kind {
			case "item":
				if it := items[p.Target.ID]; it != nil {
					it.criteria = cleanList(p.Criteria)
					it.criteriaRevised = true
				}
			case "slice":
				if sl := slicesByID[p.Target.ID]; sl != nil {
					sl.criteria = cleanList(p.Criteria)
				}
			}

		case "refine_started":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				if it.status != "refining" {
					it.status = "refining"
					touchItem(it)
				}
			}

		case "plan_started":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				if it.status != "planning" {
					it.status = "planning"
					touchItem(it)
				}
			}

		case "item_shelved":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				it.status = "shelved"
				it.done = false
				it.terminalAtSeq = ev.Seq
			}

		case "refine_decided":
			var p struct {
				RunID    string `json:"run_id"`
				ItemID   string `json:"item_id"`
				FlagID   string `json:"flag_id"`
				Decision struct {
					Outcome  string   `json:"outcome"`
					Reason   string   `json:"reason"`
					Criteria []string `json:"criteria"`
					Tier     *int     `json:"tier"`
					Evidence []string `json:"evidence"`
				} `json:"decision"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			closeRun(it.activeRefineRunID, runs)
			it.activeRefineRunID = ""
			it.hasActiveRefinement = true
			it.pendingRefineAsk = nil
			var tierCopy *int
			if p.Decision.Tier != nil {
				v := *p.Decision.Tier
				tierCopy = &v
			}
			it.refinement = &refinementState{
				seq:      ev.Seq,
				runID:    trimBlank(p.RunID),
				flagID:   trimBlank(p.FlagID),
				outcome:  trimBlank(p.Decision.Outcome),
				reason:   trimBlank(p.Decision.Reason),
				tier:     tierCopy,
				criteria: cleanList(p.Decision.Criteria),
				evidence: cleanList(p.Decision.Evidence),
				status:   "pending",
			}

		case "refine_accepted":
			var p struct {
				ItemID  string `json:"item_id"`
				By      string `json:"by"`
				Outcome string `json:"outcome"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			closeRun(it.activeRefineRunID, runs)
			it.activeRefineRunID = ""
			expectedFlagID := ""
			if it.refinement != nil {
				expectedFlagID = it.refinement.flagID
				if trimBlank(p.By) == "auto" {
					it.refinement.status = "auto"
				} else {
					it.refinement.status = "accepted"
				}
				switch it.refinement.outcome {
				case "go":
					it.status = "ready"
					if !it.criteriaRevised && len(it.refinement.criteria) > 0 {
						it.criteria = slices.Clone(it.refinement.criteria)
					}
					if it.refinement.tier != nil {
						it.predictedTier = *it.refinement.tier
						it.tierDefaulted = false
					}
				case "no_go":
					it.status = "dropped"
					it.terminalAtSeq = ev.Seq
				case "not_yet":
					it.status = "ready"
				}
			} else {
				it.status = "ready"
			}
			pending := it.pendingRefineAsk
			it.pendingRefineAsk = nil
			if pending != nil {
				delete(openFlags, pending.flagID)
				if expectedFlagID != "" &&
					pending.flagID == expectedFlagID &&
					pending.closedWithoutAnswer &&
					ev.Seq == pending.closedSeq+1 &&
					trimBlank(p.By) != "auto" {
					if _, err := finalizeAskDecision(pending, "Agreed", it.owner, true, ev.Seq, ev.At); err != nil {
						return nil, err
					}
				}
			}

		case "refine_sent_back":
			var p struct {
				ItemID string `json:"item_id"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			closeRun(it.activeRefineRunID, runs)
			it.activeRefineRunID = ""
			it.hasActiveRefinement = false
			it.status = "refining"
			expectedFlagID := ""
			if it.refinement != nil {
				expectedFlagID = it.refinement.flagID
				it.refinement.status = "sent_back"
			}
			reason := trimBlank(p.Reason)
			pending := it.pendingRefineAsk
			it.pendingRefineAsk = nil
			if pending != nil {
				delete(openFlags, pending.flagID)
				if expectedFlagID != "" &&
					pending.flagID == expectedFlagID &&
					pending.closedWithoutAnswer &&
					ev.Seq == pending.closedSeq+1 {
					ans := "send-back"
					if reason != "" {
						ans = "send-back: " + reason
					}
					if _, err := finalizeAskDecision(pending, ans, it.owner, false, ev.Seq, ev.At); err != nil {
						return nil, err
					}
				}
			}
			if reason != "" {
				it.priorSendBacks = append(it.priorSendBacks, priorSendBack{
					seq:    ev.Seq,
					kind:   "refine_sent_back",
					reason: reason,
				})
			}

		case "pr_adopted":
			var p struct {
				Workstream string   `json:"workstream"`
				ItemID     string   `json:"item_id"`
				Ref        string   `json:"ref"`
				Title      string   `json:"title"`
				Intent     string   `json:"intent"`
				Owner      string   `json:"owner"`
				SliceID    string   `json:"slice_id"`
				SliceTitle string   `json:"slice_title"`
				Repo       string   `json:"repo"`
				Number     int      `json:"number"`
				HeadSHA    string   `json:"head_sha"`
				Criteria   []string `json:"criteria"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				recordTrackedPR(p.ItemID, p.Repo, p.Number)
				touchItem(it)
				ws := trimBlank(p.Workstream)
				if ws == "" {
					ws = defaultWorkstream
				}
				_ = ensureWorkstream(ws)
				it.workstream = ws
				it.workstreamKnown = true
				if trimBlank(it.title) == "" {
					it.title = p.Title
				}
				if trimBlank(it.intent) == "" {
					it.intent = p.Intent
				}
				if trimBlank(it.ref) == "" {
					it.ref = p.Ref
				}
				if trimBlank(it.owner) == "" {
					it.owner = p.Owner
				}
				if trimBlank(p.SliceID) != "" {
					sl := ensureSlice(p.SliceID, p.ItemID)
					sl.title = p.SliceTitle
					sl.repo = p.Repo
					sl.criteria = cleanList(p.Criteria)
					sl.status = "pr_open"
					if p.Number > 0 || trimBlank(p.Repo) != "" {
						rv := ensureSliceReview(sl, ev.Seq)
						rv.repo = p.Repo
						rv.number = p.Number
						rv.headSHA = p.HeadSHA
						rv.status = "adopted"
					}
					if !slices.Contains(it.sliceIDs, p.SliceID) {
						it.sliceIDs = append(it.sliceIDs, p.SliceID)
					}
					it.hasApprovedPlan = true
					it.status = "executing"
					closeRun(it.lastRunID, runs)
					closeRun(it.activePlanRunID, runs)
					closeRun(it.activeRefineRunID, runs)
					it.activePlanRunID = ""
					it.activeRefineRunID = ""
					if it.approvedPlanSeq == 0 {
						it.approvedPlanSeq = ev.Seq
					}
				}
			}

		case "amend_queued":
			var p struct {
				ItemID   string                  `json:"item_id"`
				Affected []int                   `json:"affected"`
				Changes  []decisionChangePayload `json:"changes"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				it.queuedAmendAffected = slices.Clone(p.Affected)
				it.queuedAmendChanges = slices.Clone(p.Changes)
			}

		case "plan_proposed", "amend_proposed":
			var p struct {
				ItemID    string                `json:"item_id"`
				RunID     string                `json:"run_id"`
				Source    string                `json:"source"`
				Slices    []sliceSpecPayload    `json:"slices"`
				Decisions []planDecisionPayload `json:"decisions"`
				Approver  string                `json:"approver"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := items[p.ItemID]
			if it == nil || !it.workstreamKnown {
				return nil, fmt.Errorf("event seq %d (%s): missing item context for %q; export full /v1/events history", ev.Seq, ev.Type, p.ItemID)
			}
			touchItem(it)
			it.done = false
			kind := "plan"
			questionPrefix := "Approve the proposed plan"
			proposalSource := p.Source
			if ev.Type == "amend_proposed" {
				kind = "amend"
				questionPrefix = "Approve the proposed plan amendment"
			} else if p.RunID != "" {
				switch proposalSource {
				case "run", "":
					proposalSource = "run"
				default:
					proposalSource = "claimant"
				}
			} else if proposalSource == "" {
				proposalSource = "hand"
				if evIdx > 0 && legacyBacklogProposal(events[evIdx-1], ev, it, p.Slices, repoRenames) {
					proposalSource = "backlog"
				}
			}
			title := trimBlank(it.title)
			if title == "" {
				title = dig.safeSlug(it.id)
			}
			defaultQuestion := fmt.Sprintf("%s for %s (%d slices)?", questionPrefix, title, len(p.Slices))
			askedOwner := trimBlank(p.Approver)
			if askedOwner == "" {
				askedOwner = trimBlank(it.owner)
			}
			evidence := buildProposalEvidence(workstreams[it.workstream], it, items, slicesByID, runs, repoRenames, kind, ev.Seq, p.Slices, p.Decisions, includeRelated, redact, dig)
			var targets codeHostTargets
			if collectCodeHost {
				unredacted := evidence
				if redact {
					unredacted = buildProposalEvidence(workstreams[it.workstream], it, items, slicesByID, runs, repoRenames, kind, ev.Seq, p.Slices, p.Decisions, includeRelated, false, dig)
				}
				var targetItem *itemState
				if kind == "amend" {
					targetItem = it
				} else if it != nil {
					cp := *it
					cp.sliceIDs = nil
					targetItem = &cp
				}
				targets = snapshotCodeHostTargets(chScope, targetItem, nil, slicesByID, p.Slices, defaultQuestion, unredacted)
			}
			canSendBack := kind != "plan" || (!it.backlogAuthored() && proposalSource != "backlog")
			prop := &pendingProposal{
				kind:           kind,
				seq:            ev.Seq,
				askedAt:        ev.At,
				rawWorkstream:  it.workstream,
				itemID:         it.id,
				question:       defaultQuestion,
				askedOwner:     askedOwner,
				proposalSource: proposalSource,
				canSendBack:    canSendBack,
				slices:         slices.Clone(p.Slices),
				decisions:      slices.Clone(p.Decisions),
				evidence:       evidence,
				targets:        targets,
			}
			if ev.Type == "amend_proposed" {
				it.pendingAmend = prop
			} else {
				it.pendingPlan = prop
			}
			closeRun(it.activePlanRunID, runs)
			it.activePlanRunID = ""

		case "plan_approved":
			var p struct {
				ItemID        string                    `json:"item_id"`
				Revision      int64                     `json:"revision"`
				ConfirmedTier int                       `json:"confirmed_tier"`
				SliceIDs      []string                  `json:"slice_ids"`
				Overrides     []decisionOverridePayload `json:"overrides"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			it := items[p.ItemID]
			if it == nil || it.pendingPlan == nil {
				continue
			}
			if p.Revision != 0 && p.Revision != it.pendingPlan.seq {
				continue
			}
			touchItem(it)
			approvedSpecs := it.pendingPlan.slices
			approvedDecs := applyDecisionOverrides(it.pendingPlan.decisions, p.Overrides)
			idx, err := finalizeProposal(it, it.pendingPlan, "approve", ev.Seq, ev.At)
			if err != nil {
				return nil, err
			}
			it.lastApprovedPlanIdx = idx
			records[idx].planClaim = newPlanClaim(it.pendingPlan, p.SliceIDs)
			it.pendingPlan = nil
			it.status = "executing"
			closeRun(it.lastRunID, runs)
			closeRun(it.activePlanRunID, runs)
			closeRun(it.activeRefineRunID, runs)
			it.activePlanRunID = ""
			it.activeRefineRunID = ""
			if it.deploy != nil {
				it.deploy.started = false
			}
			if it.release != nil {
				it.release.awaiting = false
			}
			it.predictedTier = p.ConfirmedTier
			it.confirmedTier = p.ConfirmedTier
			it.tierConfirmed = true
			it.tierDefaulted = false
			it.hasApprovedPlan = true
			it.approvedPlanSeq = ev.Seq
			it.approvedDecisions = approvedDecs
			it.sliceIDs = slices.Clone(p.SliceIDs)
			for i, sid := range p.SliceIDs {
				sl := &sliceState{
					approvalSeq: ev.Seq,
					id:          sid,
					itemID:      it.id,
					status:      "queued",
				}
				if i < len(approvedSpecs) {
					sl.title = approvedSpecs[i].Title
					sl.repo = approvedSpecs[i].Repo
					sl.notes = approvedSpecs[i].Notes
					sl.criteria = cleanList(approvedSpecs[i].Criteria)
					sl.afterItems = cleanList(approvedSpecs[i].AfterItems)
				}
				slicesByID[sid] = sl
			}

		case "plan_decided":
			var p struct {
				ItemID    string                    `json:"item_id"`
				Overrides []decisionOverridePayload `json:"overrides"`
				Changes   []decisionChangePayload   `json:"changes"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				if it := items[p.ItemID]; it != nil && len(it.approvedDecisions) > 0 {
					touchItem(it)
					for _, ov := range p.Overrides {
						if ov.Decision >= 1 && ov.Decision <= len(it.approvedDecisions) && trimBlank(ov.Answer) != "" {
							ans := trimBlank(ov.Answer)
							d := &it.approvedDecisions[ov.Decision-1]
							d.answer = ans
							d.overridden = ans != d.assumed
						}
					}
					applyDecisionChanges(it.approvedDecisions, p.Changes)
				}
			}

		case "plan_auto_approved":
			var p struct {
				ItemID   string `json:"item_id"`
				NoticeID string `json:"notice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if p.NoticeID != "" {
				autoNoticeFlags[p.NoticeID] = true
				closedFlags[p.NoticeID] = true
				delete(openFlags, p.NoticeID)
			}
			if it := items[p.ItemID]; it != nil && it.lastApprovedPlanIdx >= 0 {
				records[it.lastApprovedPlanIdx].decision.Source = "automatic"
				records[it.lastApprovedPlanIdx].decision.AskedPersonID = ""
				records[it.lastApprovedPlanIdx].decision.HumanWait = ""
				records[it.lastApprovedPlanIdx].decision.Holds = nil
			}

		case "plan_declined":
			var p struct {
				ItemID   string `json:"item_id"`
				Revision int64  `json:"revision"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			closeRun(it.lastRunID, runs)
			closeRun(it.activePlanRunID, runs)
			it.activePlanRunID = ""
			if it.pendingPlan != nil && (p.Revision == 0 || p.Revision == it.pendingPlan.seq) {
				idx, err := finalizeProposal(it, it.pendingPlan, "send_back", ev.Seq, ev.At)
				if err != nil {
					return nil, err
				}
				records[idx].hasDeclineReasonSlot = true
				records[idx].statedReason = p.Reason
				it.pendingPlan = nil
			}
			if reason := trimBlank(p.Reason); reason != "" {
				it.priorSendBacks = append(it.priorSendBacks, priorSendBack{
					seq:    ev.Seq,
					kind:   "declined",
					reason: reason,
				})
			}

		case "plan_sent_back":
			var p struct {
				ItemID   string   `json:"item_id"`
				Revision int64    `json:"revision"`
				Reason   string   `json:"reason"`
				Queued   bool     `json:"queued"`
				SliceIDs []string `json:"slice_ids"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			if it.lastApprovedPlanIdx >= 0 {
				records[it.lastApprovedPlanIdx].decision.Outcome = "reopened"
				if collectOutcomes && !evHasOutcomeLink {
					records[it.lastApprovedPlanIdx].outcomeSignals = append(records[it.lastApprovedPlanIdx].outcomeSignals, recordedOutcomeSignal{
						kind:   "reopened",
						at:     ev.At,
						origin: outcomeSignalInferred,
					})
				}
				it.lastApprovedPlanIdx = -1
			}
			for _, sid := range it.sliceIDs {
				delete(slicesByID, sid)
			}
			for _, sid := range p.SliceIDs {
				delete(slicesByID, trimBlank(sid))
			}
			closeRun(it.lastRunID, runs)
			closeRun(it.activePlanRunID, runs)
			closeRun(it.activeRefineRunID, runs)
			it.activePlanRunID = ""
			it.activeRefineRunID = ""
			it.pendingPlan = nil
			it.pendingAmend = nil
			it.queuedAmendChanges = nil
			it.queuedAmendAffected = nil
			it.deploy = nil
			if it.release != nil && trimBlank(it.release.plannedStatus) != "" {
				it.release = &itemReleaseState{
					lastSeq:       ev.Seq,
					plannedStatus: it.release.plannedStatus,
				}
			} else {
				it.release = nil
			}
			it.sliceIDs = nil
			it.hasApprovedPlan = false
			it.approvedPlanSeq = 0
			it.confirmedTier = 0
			it.tierConfirmed = false
			it.approvedDecisions = nil
			if p.Queued {
				it.status = "ready"
			} else {
				it.status = "planning"
			}
			it.done = false
			if reason := trimBlank(p.Reason); reason != "" {
				it.priorSendBacks = append(it.priorSendBacks, priorSendBack{
					seq:    ev.Seq,
					kind:   "withdrawn",
					reason: reason,
				})
			}

		case "amend_approved":
			var p struct {
				ItemID   string   `json:"item_id"`
				Revision int64    `json:"revision"`
				SliceIDs []string `json:"slice_ids"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			it := items[p.ItemID]
			if it == nil || it.pendingAmend == nil {
				continue
			}
			if p.Revision != 0 && p.Revision != it.pendingAmend.seq {
				continue
			}
			touchItem(it)
			patchSpecs := it.pendingAmend.slices
			if _, err := finalizeProposal(it, it.pendingAmend, "approve", ev.Seq, ev.At); err != nil {
				return nil, err
			}
			it.pendingAmend = nil
			closeRun(it.lastRunID, runs)
			closeRun(it.activePlanRunID, runs)
			it.activePlanRunID = ""
			if it.deploy != nil {
				it.deploy.started = false
			}
			if it.release != nil {
				it.release.awaiting = false
			}
			applyDecisionChanges(it.approvedDecisions, it.queuedAmendChanges)
			it.queuedAmendChanges = nil
			it.queuedAmendAffected = nil
			it.approvedPlanSeq = ev.Seq
			appendedIdx := len(it.sliceIDs)
			if len(p.SliceIDs) > len(it.sliceIDs) {
				it.sliceIDs = slices.Clone(p.SliceIDs)
			} else {
				for _, spec := range patchSpecs {
					if spec.Replaces == 0 {
						it.sliceIDs = append(it.sliceIDs, fmt.Sprintf("%s.%d", it.id, len(it.sliceIDs)+1))
					}
				}
			}
			for _, spec := range patchSpecs {
				if spec.Replaces > 0 && spec.Replaces <= len(it.sliceIDs) {
					sid := it.sliceIDs[spec.Replaces-1]
					slicesByID[sid] = &sliceState{
						id:         sid,
						itemID:     it.id,
						status:     "queued",
						title:      spec.Title,
						repo:       spec.Repo,
						notes:      spec.Notes,
						criteria:   cleanList(spec.Criteria),
						afterItems: cleanList(spec.AfterItems),
					}
				} else if spec.Replaces == 0 && appendedIdx < len(it.sliceIDs) {
					sid := it.sliceIDs[appendedIdx]
					appendedIdx++
					slicesByID[sid] = &sliceState{
						id:         sid,
						itemID:     it.id,
						status:     "queued",
						title:      spec.Title,
						repo:       spec.Repo,
						notes:      spec.Notes,
						criteria:   cleanList(spec.Criteria),
						afterItems: cleanList(spec.AfterItems),
					}
				}
			}

		case "amend_declined":
			var p struct {
				ItemID   string `json:"item_id"`
				Revision int64  `json:"revision"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			touchItem(it)
			closeRun(it.lastRunID, runs)
			closeRun(it.activePlanRunID, runs)
			it.activePlanRunID = ""
			if it.pendingAmend != nil && (p.Revision == 0 || p.Revision == it.pendingAmend.seq) {
				idx, err := finalizeProposal(it, it.pendingAmend, "send_back", ev.Seq, ev.At)
				if err != nil {
					return nil, err
				}
				records[idx].hasDeclineReasonSlot = true
				records[idx].statedReason = p.Reason
				it.pendingAmend = nil
			}
			if reason := trimBlank(p.Reason); reason != "" {
				it.priorSendBacks = append(it.priorSendBacks, priorSendBack{
					seq:    ev.Seq,
					kind:   "amend_declined",
					reason: reason,
				})
			}

		case "plan_dropped", "item_parked":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.ItemID != "" {
				if it := items[p.ItemID]; it != nil {
					closeRun(it.lastRunID, runs)
					closeRun(it.activePlanRunID, runs)
					closeRun(it.activeRefineRunID, runs)
					it.activePlanRunID = ""
					it.activeRefineRunID = ""
					it.pendingPlan = nil
					touchItem(it)
					it.done = false
					if ev.Type == "plan_dropped" {
						it.status = "dropped"
						it.terminalAtSeq = ev.Seq
					} else {
						it.status = "ready"
						it.terminalAtSeq = 0
					}
				}
			}

		case "amend_cancelled", "amend_parked":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.ItemID != "" {
				if it := items[p.ItemID]; it != nil {
					touchItem(it)
					closeRun(it.lastRunID, runs)
					closeRun(it.activePlanRunID, runs)
					it.activePlanRunID = ""
					it.pendingAmend = nil
					it.queuedAmendChanges = nil
					it.queuedAmendAffected = nil
				}
			}

		case "slice_claimed":
			var p struct {
				RunID   string `json:"run_id"`
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				observePlanClaim(records, items[sl.itemID], sl, ev.At)
				if sl.status != "running" {
					sl.status = "running"
					touchSliceItem(sl)
				}
				sl.parkedHeld = false
				if trimBlank(p.RunID) != "" {
					closeRun(sl.lastRunID, runs)
					sl.lastRunID = p.RunID
					runs[p.RunID] = &runState{id: p.RunID, stage: "execute", itemID: sl.itemID, sliceID: sl.id}
				}
			}

		case "plan_claimed", "refine_claimed", "release_claimed", "deploy_claimed":
			var p struct {
				RunID   string `json:"run_id"`
				ItemID  string `json:"item_id"`
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.RunID) != "" {
				stage, _, _ := strings.Cut(ev.Type, "_")
				runs[p.RunID] = &runState{id: p.RunID, stage: stage, itemID: p.ItemID, sliceID: p.SliceID}
				if trimBlank(p.SliceID) != "" {
					sl := ensureSlice(p.SliceID, p.ItemID)
					closeRun(sl.lastRunID, runs)
					sl.lastRunID = p.RunID
				} else if trimBlank(p.ItemID) != "" {
					it := ensureItem(p.ItemID)
					prevStatus := it.status
					closeRun(it.lastRunID, runs)
					it.lastRunID = p.RunID
					if stage == "plan" {
						it.status = "planning"
						it.activePlanRunID = p.RunID
					} else if stage == "refine" {
						it.status = "refining"
						it.activeRefineRunID = p.RunID
					}
					if it.status != prevStatus {
						touchItem(it)
					}
				}
			}

		case "heartbeat":
			var p struct {
				RunID string `json:"run_id"`
				Note  string `json:"note"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.RunID) != "" {
				if r := runs[p.RunID]; r != nil && trimBlank(p.Note) != "" {
					r.lastNote = trimBlank(p.Note)
				}
			}

		case "run_closed":
			var p struct {
				RunID        string `json:"run_id"`
				Reason       string `json:"reason"`
				Branch       string `json:"branch"`
				Note         string `json:"note"`
				GiveUpReason string `json:"give_up_reason"`
				ActNext      string `json:"act_next"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.RunID) != "" {
				r := runs[p.RunID]
				if r == nil {
					r = &runState{id: p.RunID}
					runs[p.RunID] = r
				}
				r.closed = true
				r.closedReason = trimBlank(p.Reason)
				r.closedNote = trimBlank(p.Note)
				r.giveUpReason = trimBlank(p.GiveUpReason)
				r.actNext = trimBlank(p.ActNext)
				if r.itemID != "" {
					if it := items[r.itemID]; it != nil {
						if it.activePlanRunID == r.id {
							it.activePlanRunID = ""
						}
						if it.activeRefineRunID == r.id {
							it.activeRefineRunID = ""
						}
					}
				}
				if r.sliceID != "" {
					if sl := slicesByID[r.sliceID]; sl != nil {
						prevStatus := sl.status
						if b := trimBlank(p.Branch); b != "" {
							sl.branch = b
						}
						switch p.Reason {
						case "submitted":
							if sl.status == "running" || sl.status == "queued" {
								sl.status = "submitted"
							}
						case "flagged":
							sl.status = "flagged"
						}
						if sl.status != prevStatus {
							touchSliceItem(sl)
						}
					}
				}
			}

		case "slice_parked", "slice_parked_held":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				closeRun(sl.lastRunID, runs)
				sl.parkedHeld = true
				if sl.status != "flagged" {
					sl.status = "flagged"
					touchSliceItem(sl)
				}
			}

		case "slice_retried":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				sl.parkedHeld = false
				if sl.status == "flagged" {
					sl.status = "queued"
					touchSliceItem(sl)
				}
			}

		case "slice_dropped":
			var p struct {
				SliceID string `json:"slice_id"`
				Reason  string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				closeRun(sl.lastRunID, runs)
				sl.status = "dropped"
				sl.droppedReason = trimBlank(p.Reason)
				sl.droppedAtSeq = ev.Seq
			}

		case "pr_opened":
			var p struct {
				SliceID string `json:"slice_id"`
				Repo    string `json:"repo"`
				Number  int    `json:"number"`
				HeadSHA string `json:"head_sha"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				recordTrackedPR(sl.itemID, p.Repo, p.Number)
				touchSliceItem(sl)
				closeRun(sl.lastRunID, runs)
				sl.status = "pr_open"
				if trimBlank(sl.repo) == "" {
					sl.repo = p.Repo
				}
				sameHead := sl.review != nil &&
					strings.EqualFold(trimBlank(sl.review.repo), trimBlank(p.Repo)) &&
					sl.review.number == p.Number &&
					trimBlank(sl.review.headSHA) == trimBlank(p.HeadSHA)
				withdrawn := sameHead && sl.review.approvalWithdrawn
				var keptComments []reviewCommentPayload
				var keptNotes []reviewCommentPayload
				var keptTrigger string
				var keptOverflow int
				if sameHead {
					keptComments = sl.review.comments
					keptNotes = sl.review.runnerNotes
					keptTrigger = sl.review.reworkTrigger
					keptOverflow = sl.review.overflowOmitted
				}
				sl.review = &sliceReviewState{
					lastSeq:           ev.Seq,
					repo:              p.Repo,
					number:            p.Number,
					headSHA:           p.HeadSHA,
					status:            "open",
					approvalWithdrawn: withdrawn,
					reworkTrigger:     keptTrigger,
					comments:          keptComments,
					runnerNotes:       keptNotes,
					overflowOmitted:   keptOverflow,
				}
			}

		case "checks_completed":
			var p struct {
				SliceID string                `json:"slice_id"`
				HeadSHA string                `json:"head_sha"`
				Success bool                  `json:"success"`
				Ready   bool                  `json:"ready"`
				Detail  string                `json:"detail"`
				Failing *failingChecksPayload `json:"failing"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				prevStatus := sl.status
				rv := ensureSliceReview(sl, ev.Seq)
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
				rv.checksRecorded = true
				rv.checksGreen = p.Success
				rv.checksDetail = p.Detail
				if p.Success {
					rv.failingChecks = nil
					rv.failingSignature = ""
					if p.Ready && sl.status == "pr_open" {
						sl.status = "in_review"
						rv.status = "in_review"
					}
				} else {
					if p.Failing != nil {
						rv.failingChecks = cleanList(p.Failing.Checks)
						rv.failingSignature = trimBlank(p.Failing.Signature)
					}
					if sl.status == "pr_open" || sl.status == "submitted" || sl.status == "in_review" {
						sl.status = "stalled"
					}
				}
				if sl.status != prevStatus {
					touchSliceItem(sl)
				}
			}

		case "pr_ready_for_review":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "in_review"
				rv := ensureSliceReview(sl, ev.Seq)
				rv.readyForReview = true
				rv.status = "in_review"
			}

		case "pr_approved":
			var p struct {
				ApprovedKind string `json:"approved_kind"`
				SliceID      string `json:"slice_id"`
				HeadSHA      string `json:"head_sha"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "approved"
				rv := ensureSliceReview(sl, ev.Seq)
				rv.approvedSHA = p.HeadSHA
				rv.approvedKind = p.ApprovedKind
				rv.approvalWithdrawn = false
				rv.status = "approved"
			}

		case "pr_approvals_recorded":
			var p struct {
				SliceID        string   `json:"slice_id"`
				Approvals      []string `json:"approvals"`
				ReviewDecision string   `json:"review_decision"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				rv := ensureSliceReview(sl, ev.Seq)
				rv.approvalCount = len(p.Approvals)
				rv.reviewDecision = trimBlank(p.ReviewDecision)
			}

		case "approval_withdrawn":
			var p struct {
				ClearApproved bool   `json:"clear_approved"`
				SliceID       string `json:"slice_id"`
				HeadSHA       string `json:"head_sha"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				if sl.status == "approved" {
					sl.status = "pr_open"
				}
				rv := ensureSliceReview(sl, ev.Seq)
				rv.approvalWithdrawn = true
				rv.reviewDecision = ""
				rv.approvalCount = 0
				if p.ClearApproved {
					rv.approvedSHA = ""
					rv.approvedKind = ""
				}
				if p.ClearApproved || rv.status == "approved" {
					rv.status = "withdrawn"
				}
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
			}

		case "pr_rework_requested":
			var p struct {
				SliceID string `json:"slice_id"`
				HeadSHA string `json:"head_sha"`
				Reason  string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "queued"
				rv := ensureSliceReview(sl, ev.Seq)
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
				rv.reviewDecision = ""
				rv.approvalCount = 0
				rv.approvedSHA = ""
				rv.approvedKind = ""
				rv.reworkTrigger = trimBlank(p.Reason)
				rv.comments = nil
				rv.runnerNotes = nil
				rv.overflowOmitted = 0
				rv.status = "rework_requested"
			}

		case "pr_changes_requested", "review_rework_requested":
			var p struct {
				SliceID         string                 `json:"slice_id"`
				HeadSHA         string                 `json:"head_sha"`
				Trigger         string                 `json:"trigger"`
				Comments        []reviewCommentPayload `json:"comments"`
				RunnerNotes     []reviewCommentPayload `json:"runner_notes"`
				OverflowOmitted int                    `json:"overflow_omitted"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "queued"
				rv := ensureSliceReview(sl, ev.Seq)
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
				rv.reviewDecision = ""
				rv.approvalCount = 0
				rv.approvedSHA = ""
				rv.approvedKind = ""
				trig := trimBlank(p.Trigger)
				if trig == "" {
					trig = "changes_requested"
				}
				rv.reworkTrigger = trig
				rv.status = "changes_requested"
				rv.comments = slices.Clone(p.Comments)
				rv.runnerNotes = slices.Clone(p.RunnerNotes)
				rv.overflowOmitted = p.OverflowOmitted
			}

		case "rework_cleared":
			var p struct {
				SliceID string `json:"slice_id"`
				HeadSHA string `json:"head_sha"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "pr_open"
				rv := ensureSliceReview(sl, ev.Seq)
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
				rv.checksRecorded = false
				rv.checksGreen = false
				rv.checksDetail = ""
				rv.failingChecks = nil
				rv.failingSignature = ""
				rv.reviewDecision = ""
				rv.approvalCount = 0
				rv.approvedSHA = ""
				rv.approvedKind = ""
				rv.reworkTrigger = ""
				rv.comments = nil
				rv.runnerNotes = nil
				rv.overflowOmitted = 0
				rv.status = "open"
			}

		case "rework_fixed", "rework_merged":
			var p struct {
				SliceID string `json:"slice_id"`
				HeadSHA string `json:"head_sha"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				sl.status = "in_review"
				rv := ensureSliceReview(sl, ev.Seq)
				if trimBlank(p.HeadSHA) != "" {
					rv.headSHA = p.HeadSHA
				}
				rv.checksRecorded = false
				rv.checksGreen = false
				rv.checksDetail = ""
				rv.failingChecks = nil
				rv.failingSignature = ""
				rv.reviewDecision = ""
				rv.approvalCount = 0
				rv.approvedSHA = ""
				rv.approvedKind = ""
				rv.reworkTrigger = ""
				rv.comments = nil
				rv.runnerNotes = nil
				rv.overflowOmitted = 0
				rv.status = "in_review"
			}

		case "pr_merged":
			var p struct {
				SliceID     string `json:"slice_id"`
				MergeCommit string `json:"merge_commit"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				closeRun(sl.lastRunID, runs)
				sl.status = "merged"
				rv := ensureSliceReview(sl, ev.Seq)
				rv.status = "merged"
				rv.mergeCommit = p.MergeCommit
			}

		case "slice_release_pending", "slice_release_done":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				closeRun(sl.lastRunID, runs)
				if ev.Type == "slice_release_pending" {
					sl.status = "release_pending"
				} else {
					sl.status = "merged"
				}
			}

		case "pr_ended":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.SliceID) != "" {
				sl := ensureSlice(p.SliceID, "")
				touchSliceItem(sl)
				closeRun(sl.lastRunID, runs)
				if sl.status == "pr_open" || sl.status == "in_review" || sl.status == "approved" || sl.status == "stalled" {
					sl.status = "queued"
				}
				rv := ensureSliceReview(sl, ev.Seq)
				rv.status = "closed"
			}

		case "deploy_started":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				dp := ensureDeploy(it, ev.Seq)
				dp.started = true
				dp.recordedDone = false
			}

		case "deploy_reported":
			var p struct {
				Items         []string            `json:"items"`
				ItemID        string              `json:"item_id"`
				Result        deployResultPayload `json:"result"`
				FailedRepeats json.RawMessage     `json:"failed_repeats"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			targets := cleanList(p.Items)
			if len(targets) == 0 && trimBlank(p.ItemID) != "" {
				targets = []string{trimBlank(p.ItemID)}
			}
			for _, id := range targets {
				it := ensureItem(id)
				touchItem(it)
				closeRun(it.lastRunID, runs)
				dp := ensureDeploy(it, ev.Seq)
				v := strings.ToLower(trimBlank(p.Result.Verdict))
				dp.started = v == "failed" || v == "error" || v == "blocked"
				dp.recordedDone = false
				dp.hasReport = true
				dp.result = p.Result
				dp.failedRepeats = decodeFailedRepeatsForItem(p.FailedRepeats, id)
			}

		case "item_awaits_release":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				closeRun(it.lastRunID, runs)
				if it.deploy != nil {
					it.deploy.started = false
				}
				rel := ensureRelease(it, ev.Seq)
				rel.awaiting = true
				rel.done = false
			}

		case "release_reported":
			var p struct {
				ItemID   string `json:"item_id"`
				SliceID  string `json:"slice_id"`
				Outcome  string `json:"outcome"`
				Summary  string `json:"summary"`
				Evidence string `json:"evidence"`
				Reason   string `json:"reason"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				closeRun(it.lastRunID, runs)
				if it.deploy != nil {
					it.deploy.started = false
				}
				rel := ensureRelease(it, ev.Seq)
				rel.awaiting = true
				rel.done = false
				rel.hasReport = true
				rel.sliceID = trimBlank(p.SliceID)
				rel.outcome = trimBlank(p.Outcome)
				rel.summary = trimBlank(p.Summary)
				rel.evidence = trimBlank(p.Evidence)
				rel.reason = trimBlank(p.Reason)
			}

		case "planned_release_created":
			var p struct {
				ReleaseID string                        `json:"release_id"`
				Name      string                        `json:"name"`
				Members   []plannedReleaseMemberPayload `json:"members"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ReleaseID) != "" {
				pr := &plannedReleaseState{
					id:   trimBlank(p.ReleaseID),
					name: trimBlank(p.Name),
				}
				label := "planned"
				if pr.name != "" {
					label = pr.name + " (planned)"
				}
				for _, m := range p.Members {
					if id := trimBlank(m.ItemID); id != "" {
						if !slices.Contains(pr.members, id) {
							pr.members = append(pr.members, id)
						}
						ensureRelease(ensureItem(id), ev.Seq).plannedStatus = label
					}
				}
				plannedReleases[pr.id] = pr
			}

		case "planned_release_joined":
			var p struct {
				ReleaseID string `json:"release_id"`
				ItemID    string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				relID := trimBlank(p.ReleaseID)
				itemID := trimBlank(p.ItemID)
				label := "planned"
				if pr := plannedReleases[relID]; pr != nil {
					if !slices.Contains(pr.members, itemID) {
						pr.members = append(pr.members, itemID)
					}
					if pr.name != "" {
						label = pr.name + " (planned)"
					}
				}
				ensureRelease(ensureItem(itemID), ev.Seq).plannedStatus = label
			}

		case "planned_release_started", "planned_release_signed_off", "planned_release_abandoned":
			var p struct {
				ReleaseID string   `json:"release_id"`
				ItemID    string   `json:"item_id"`
				ItemIDs   []string `json:"item_ids"`
				Finished  []string `json:"finished"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil {
				status := strings.TrimPrefix(ev.Type, "planned_release_")
				relID := trimBlank(p.ReleaseID)
				var ids []string
				name := ""
				if pr := plannedReleases[relID]; pr != nil {
					name = pr.name
					ids = append(ids, pr.members...)
				}
				ids = append(ids, cleanList(p.ItemIDs)...)
				if trimBlank(p.ItemID) != "" {
					ids = append(ids, trimBlank(p.ItemID))
				}
				label := status
				if name != "" {
					label = fmt.Sprintf("%s (%s)", name, status)
				}
				for _, id := range ids {
					ensureRelease(ensureItem(id), ev.Seq).plannedStatus = label
				}
				if ev.Type == "planned_release_signed_off" {
					for _, fin := range cleanList(p.Finished) {
						it := ensureItem(fin)
						touchItem(it)
						it.done = true
						it.terminalAtSeq = ev.Seq
						closeRun(it.lastRunID, runs)
						rel := ensureRelease(it, ev.Seq)
						rel.done = true
						rel.awaiting = false
						if it.deploy != nil {
							it.deploy.started = false
						}
						markItemOutcome(fin, ev.Seq, ev.At, "", "clean", true)
					}
				}
			}

		case "flag_raised":
			var p struct {
				CriteriaRevision int64          `json:"criteria_revision"`
				FlagID           string         `json:"flag_id"`
				Subject          subjectPayload `json:"subject"`
				Ask              string         `json:"ask"`
				Question         string         `json:"question"`
				Owner            string         `json:"owner"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.FlagID) == "" || autoNoticeFlags[p.FlagID] {
				continue
			}
			if p.Ask == "approve" && p.Subject.Kind == "item" {
				if it := items[p.Subject.ID]; it != nil {
					if collectOutcomes && it.workstreamKnown {
						askWorkstream[p.FlagID] = it.workstream
					}
					if it.pendingAmend != nil && it.pendingAmend.flagID == "" {
						it.pendingAmend.flagID = p.FlagID
						if q := trimBlank(p.Question); q != "" {
							it.pendingAmend.question = q
							if collectCodeHost {
								it.pendingAmend.targets.scanAdditionalText(q)
							}
						}
						if it.pendingAmend.askedOwner == "" {
							it.pendingAmend.askedOwner = trimBlank(p.Owner)
						}
						pairedApprovalFlags[p.FlagID] = true
						continue
					}
					if it.pendingPlan != nil && it.pendingPlan.flagID == "" {
						it.pendingPlan.flagID = p.FlagID
						if q := trimBlank(p.Question); q != "" {
							it.pendingPlan.question = q
							if collectCodeHost {
								it.pendingPlan.targets.scanAdditionalText(q)
							}
						}
						if it.pendingPlan.askedOwner == "" {
							it.pendingPlan.askedOwner = trimBlank(p.Owner)
						}
						pairedApprovalFlags[p.FlagID] = true
						continue
					}
				}
			}

			var it *itemState
			var sl *sliceState
			rawWorkstream := ""
			itemID := ""
			subjectLabel := ""
			switch p.Subject.Kind {
			case "item":
				it = items[p.Subject.ID]
				itemID = p.Subject.ID
				subjectLabel = "item " + p.Subject.ID
			case "slice":
				sl = slicesByID[p.Subject.ID]
				subjectLabel = "slice " + p.Subject.ID
				if sl != nil {
					itemID = sl.itemID
					it = items[sl.itemID]
				} else if prefix, _, ok := strings.Cut(p.Subject.ID, "."); ok {
					itemID = prefix
					it = items[prefix]
				}
			case "workstream":
				rawWorkstream = trimBlank(p.Subject.ID)
				subjectLabel = "workstream " + rawWorkstream
			}
			if it != nil && it.workstreamKnown {
				rawWorkstream = it.workstream
			}
			if rawWorkstream == "" {
				return nil, fmt.Errorf("event seq %d (flag_raised): missing item context for %s %q; export full /v1/events history", ev.Seq, p.Subject.Kind, p.Subject.ID)
			}
			if collectOutcomes {
				askWorkstream[p.FlagID] = rawWorkstream
			}

			rawQuestion := trimBlank(p.Question)
			if rawQuestion == "" {
				rawQuestion = "Question " + dig.safeSlug(p.FlagID)
			}
			question := rawQuestion
			if redact {
				question = dig.placeholder("question", rawQuestion)
			}
			askKind := trimBlank(p.Ask)
			if askKind == "" {
				askKind = "answer"
			}
			decisionKind := "ask_" + dig.safeSlug(askKind)
			scope := formatScope(rawWorkstream, redact, dig)
			caseID := formatCaseID("ask", p.FlagID, redact, dig)
			revision := fmt.Sprintf("seq-%d", ev.Seq)
			askedOwner := trimBlank(p.Owner)
			if askedOwner == "" && it != nil {
				askedOwner = trimBlank(it.owner)
			}

			isRefine := it != nil && it.refinement != nil && it.refinement.flagID != "" && it.refinement.flagID == p.FlagID
			stage := determineAskStage(it, sl, slicesByID, runs, askKind, isRefine)
			askEvidence := buildAskEvidence(workstreams[rawWorkstream], rawWorkstream, it, sl, items, slicesByID, runs, repoRenames, p.Subject, ev.Seq, stage, includeRelated, redact, dig)
			var askTargets codeHostTargets
			if collectCodeHost {
				unredacted := askEvidence
				if redact {
					unredacted = buildAskEvidence(workstreams[rawWorkstream], rawWorkstream, it, sl, items, slicesByID, runs, repoRenames, p.Subject, ev.Seq, stage, includeRelated, false, dig)
				}
				askTargets = snapshotCodeHostTargets(chScope, it, sl, slicesByID, nil, rawQuestion, unredacted)
			}
			c := format.Case{
				SchemaVersion: format.SchemaVersionV1,
				ID:            caseID,
				Revision:      revision,
				DecisionKind:  decisionKind,
				Question:      question,
				Scope:         scope,
				AskedAt:       ev.At.UTC().Format(time.RFC3339Nano),
				Evidence:      askEvidence,
			}
			open := &openAsk{
				seq:              ev.Seq,
				criteriaRevision: p.CriteriaRevision,
				askedAt:          ev.At,
				rawWorkstream:    rawWorkstream,
				itemID:           itemID,
				subject:          p.Subject,
				subjectLabel:     subjectLabel,
				flagID:           p.FlagID,
				askKind:          askKind,
				askedOwner:       askedOwner,
				rawQuestion:      rawQuestion,
				isRefineFlag:     isRefine,
				caseDoc:          c,
				targets:          askTargets,
			}
			openFlags[p.FlagID] = open
			if isRefine {
				it.pendingRefineAsk = open
			}

		case "flag_resolved":
			var p struct {
				flagSettlement
				FlagID     string `json:"flag_id"`
				Owner      string `json:"owner"`
				Answer     string `json:"answer"`
				Resolution string `json:"resolution"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if p.FlagID != "" {
				if !closedFlags[p.FlagID] && (p.Resolution == "answered" || p.Resolution == "") && p.flagSettlement != (flagSettlement{}) {
					settlements[p.FlagID] = p.flagSettlement
				}
				closedFlags[p.FlagID] = true
			}
			if pairedApprovalFlags[p.FlagID] || autoNoticeFlags[p.FlagID] {
				delete(openFlags, p.FlagID)
				continue
			}
			open := openFlags[p.FlagID]
			delete(openFlags, p.FlagID)
			if open == nil {
				continue
			}
			if p.Resolution == "closed_without_answer" {
				closedAsks = append(closedAsks, closedAsk{rawWorkstream: open.rawWorkstream, rawFlagID: open.flagID, caseDoc: open.caseDoc})
				if open.isRefineFlag && open.itemID != "" {
					it := items[open.itemID]
					if it != nil && it.refinement != nil && it.refinement.flagID != "" && open.flagID == it.refinement.flagID {
						open.closedSeq = ev.Seq
						open.closedWithoutAnswer = true
						it.pendingRefineAsk = open
					} else if it != nil && it.pendingRefineAsk != nil && it.pendingRefineAsk.flagID == p.FlagID {
						it.pendingRefineAsk = nil
					}
				}
				continue
			}
			if open.isRefineFlag && open.itemID != "" {
				if it := items[open.itemID]; it != nil && it.pendingRefineAsk != nil && it.pendingRefineAsk.flagID == p.FlagID {
					it.pendingRefineAsk = nil
				}
			}
			trimmedAnswer := trimBlank(p.Answer)
			if trimmedAnswer == "" || (p.Resolution == "" && trimmedAnswer == "item parked") {
				continue
			}
			if p.Resolution != "" && p.Resolution != "answered" {
				continue
			}
			if _, err := finalizeAskDecision(open, trimmedAnswer, p.Owner, true, ev.Seq, ev.At); err != nil {
				return nil, err
			}

		case "deploy_run_again_accepted":
			var p struct {
				ItemID string `json:"item_id"`
				FlagID string `json:"flag_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if idx, ok := resolvedAskIdx[p.FlagID]; ok {
				records[idx].decision.Source = "automatic"
				records[idx].decision.AskedPersonID = ""
				records[idx].decision.HumanWait = ""
				records[idx].decision.Holds = nil
			}
			if it := items[p.ItemID]; it != nil && p.FlagID != "" {
				it.priorAsks = slices.DeleteFunc(it.priorAsks, func(a priorAnsweredAsk) bool {
					return a.flagID == p.FlagID
				})
			}

		case "flag_timed_out":
			var p struct {
				FlagID string `json:"flag_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil {
				if p.FlagID != "" {
					closedFlags[p.FlagID] = true
				}
				if open := openFlags[p.FlagID]; open != nil {
					closedAsks = append(closedAsks, closedAsk{rawWorkstream: open.rawWorkstream, rawFlagID: open.flagID, caseDoc: open.caseDoc})
				}
				if open := openFlags[p.FlagID]; open != nil && open.isRefineFlag && open.itemID != "" {
					if it := items[open.itemID]; it != nil && it.pendingRefineAsk != nil && it.pendingRefineAsk.flagID == p.FlagID {
						it.pendingRefineAsk = nil
					}
				}
				delete(openFlags, p.FlagID)
			}

		case "item_dropped":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && trimBlank(p.ItemID) != "" {
				if it := items[p.ItemID]; it != nil {
					touchItem(it)
					it.status = "dropped"
					it.done = false
					it.terminalAtSeq = ev.Seq
					closeRun(it.lastRunID, runs)
					closeRun(it.activePlanRunID, runs)
					closeRun(it.activeRefineRunID, runs)
					it.activePlanRunID = ""
					it.activeRefineRunID = ""
					it.pendingRefineAsk = nil
					it.pendingPlan = nil
					it.pendingAmend = nil
				}
			}

		case "pr_reopened":
			var p struct {
				SliceID string `json:"slice_id"`
				PR      string `json:"pr"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil {
				if p.SliceID != "" {
					if sl := slicesByID[p.SliceID]; sl != nil {
						sl.status = "pr_open"
						ensureSliceReview(sl, ev.Seq).status = "reopened"
						if it := items[sl.itemID]; it != nil {
							touchItem(it)
							it.done = false
							closeRun(it.lastRunID, runs)
							if it.deploy != nil {
								it.deploy.started = false
							}
							if it.release != nil {
								it.release.awaiting = false
							}
						}
						markItemOutcome(sl.itemID, ev.Seq, ev.At, "", "reopened", false)
					} else if prefix, _, ok := strings.Cut(p.SliceID, "."); ok {
						markItemOutcome(prefix, ev.Seq, ev.At, "", "reopened", false)
					}
				} else if collectOutcomes && trimBlank(p.PR) != "" {
					if reopenedKey := canonicalPRKey(p.PR, "", repoRenames); reopenedKey != "" {
						seenItems := map[string]bool{}
						for _, tr := range trackedPRs {
							if fmt.Sprintf("%s#%d", resolveRenamedRepo(tr.repo, repoRenames), tr.number) == reopenedKey && !seenItems[tr.itemID] {
								seenItems[tr.itemID] = true
								recordItemOutcomeSignal(tr.itemID, ev.Seq, ev.At, "", "reopened")
							}
						}
					}
				}
			}

		case "deploy_revert":
			var p struct {
				ItemID string `json:"item_id"`
				FlagID string `json:"flag_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				it.done = false
				closeRun(it.lastRunID, runs)
				dp := ensureDeploy(it, ev.Seq)
				dp.reverts++
				dp.started = false
				if it.release != nil {
					it.release.awaiting = false
				}
				markItemOutcome(p.ItemID, ev.Seq, ev.At, p.FlagID, "reverted", false)
			}

		case "deploy_fix_forward", "release_fix_forward":
			var p struct {
				ItemID string `json:"item_id"`
				FlagID string `json:"flag_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				it.done = false
				closeRun(it.lastRunID, runs)
				if ev.Type == "deploy_fix_forward" {
					dp := ensureDeploy(it, ev.Seq)
					dp.fixForwards++
					dp.started = false
					if it.release != nil {
						it.release.awaiting = false
					}
				} else {
					rel := ensureRelease(it, ev.Seq)
					rel.fixForwards++
					rel.awaiting = false
					if it.deploy != nil {
						it.deploy.started = false
					}
				}
				markItemOutcome(p.ItemID, ev.Seq, ev.At, p.FlagID, "reopened", false)
			}

		case "item_done", "release_done", "deploy_recorded":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.ItemID != "" {
				it := ensureItem(p.ItemID)
				touchItem(it)
				closeRun(it.lastRunID, runs)
				if ev.Type == "release_done" {
					it.done = true
					rel := ensureRelease(it, ev.Seq)
					rel.done = true
					rel.awaiting = false
					if it.deploy != nil {
						it.deploy.started = false
					}
				} else if ev.Type == "deploy_recorded" {
					dp := ensureDeploy(it, ev.Seq)
					dp.recordedDone = true
					dp.started = false
				} else if ev.Type == "item_done" {
					it.done = true
					it.terminalAtSeq = ev.Seq
					if it.deploy != nil {
						it.deploy.started = false
					}
					if it.release != nil {
						it.release.awaiting = false
					}
				}
				markItemOutcome(p.ItemID, ev.Seq, ev.At, "", "clean", true)
			}

		case "flow_wait_annotated":
			var p struct {
				Subject subjectPayload `json:"subject"`
				Wait    *struct {
					At        time.Time `json:"at"`
					RevisitAt time.Time `json:"revisit_at"`
				} `json:"wait"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if p.Wait == nil || p.Wait.RevisitAt.IsZero() {
				return nil, fmt.Errorf("event seq %d (%s): missing wait or revisit_at", ev.Seq, ev.Type)
			}
			since := p.Wait.At
			if since.IsZero() {
				since = ev.At
			}
			targetID := trimBlank(p.Subject.ID)
			if targetID == "" {
				continue
			}
			switch p.Subject.Kind {
			case "item":
				it := ensureItem(targetID)
				it.waits = appendTrackedWait(it.waits, since, p.Wait.RevisitAt)
			case "slice":
				sl := ensureSlice(targetID, "")
				sl.waits = appendTrackedWait(sl.waits, since, p.Wait.RevisitAt)
			}

		case "flow_wait_cleared":
			var p struct {
				Subject subjectPayload `json:"subject"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			targetID := trimBlank(p.Subject.ID)
			if targetID == "" {
				continue
			}
			switch p.Subject.Kind {
			case "item":
				if it := items[targetID]; it != nil {
					it.waits = clearTrackedWait(it.waits, ev.At)
				}
			case "slice":
				if sl := slicesByID[targetID]; sl != nil {
					sl.waits = clearTrackedWait(sl.waits, ev.At)
				}
			}

		case "repo_renamed":
			var p struct {
				From string `json:"from"`
				To   string `json:"to"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil {
				from := canonicalRepoKey(p.From)
				to := canonicalRepoKey(p.To)
				if from != "" && to != "" && from != to {
					for k, v := range repoRenames {
						if v == from {
							repoRenames[k] = to
						}
					}
					repoRenames[from] = to
					for i := range trackedPRs {
						if trackedPRs[i].repo == from {
							trackedPRs[i].repo = to
						}
					}
				}
			}
		}
	}

	var pending []pendingExportedRecord
	for _, it := range items {
		if it == nil {
			continue
		}
		for _, prop := range []*pendingProposal{it.pendingPlan, it.pendingAmend} {
			if prop == nil {
				continue
			}
			if prop.flagID != "" && closedFlags[prop.flagID] {
				continue
			}
			if it.terminalAtSeq > 0 && prop.seq <= it.terminalAtSeq {
				continue
			}
			evidence := buildProposalEvidence(workstreams[it.workstream], it, items, slicesByID, runs, repoRenames, prop.kind, prop.seq, prop.slices, prop.decisions, includeRelated, redact, dig)
			var targets codeHostTargets
			if collectCodeHost {
				unredacted := evidence
				if redact {
					unredacted = buildProposalEvidence(workstreams[it.workstream], it, items, slicesByID, runs, repoRenames, prop.kind, prop.seq, prop.slices, prop.decisions, includeRelated, false, dig)
				}
				var targetItem *itemState
				if prop.kind == "amend" {
					targetItem = it
				} else {
					cp := *it
					cp.sliceIDs = nil
					targetItem = &cp
				}
				targets = snapshotCodeHostTargets(chScope, targetItem, nil, slicesByID, prop.slices, prop.question, unredacted)
			}
			scope := formatScope(prop.rawWorkstream, redact, dig)
			caseID := formatCaseID(prop.kind, prop.itemID, redact, dig)
			revision := fmt.Sprintf("seq-%d", prop.seq)
			question := prop.question
			if redact {
				question = dig.placeholder("question", question)
			}
			askedOwner := prop.askedOwner
			if askedOwner == "" {
				askedOwner = trimBlank(it.owner)
			}
			pending = append(pending, pendingExportedRecord{
				seq:           prop.seq,
				rawWorkstream: prop.rawWorkstream,
				itemID:        prop.itemID,
				rawFlagID:     prop.flagID,
				askedOwner:    askedOwner,
				stage:         stagePlan,
				caseDoc: format.Case{
					SchemaVersion: format.SchemaVersionV1,
					ID:            caseID,
					Revision:      revision,
					DecisionKind:  "plan_approval",
					Question:      question,
					Scope:         scope,
					AskedAt:       prop.askedAt.UTC().Format(time.RFC3339Nano),
					Options:       proposalApprovalOptions(prop.canSendBack),
					Evidence:      evidence,
				},
				targets: targets,
				waits:   coalesceWaitIntervals(it.waits),
			})
		}
	}

	for _, open := range openFlags {
		if open == nil || closedFlags[open.flagID] || open.closedWithoutAnswer {
			continue
		}
		var it *itemState
		var sl *sliceState
		switch open.subject.Kind {
		case "item":
			it = items[open.subject.ID]
		case "slice":
			sl = slicesByID[open.subject.ID]
			if sl != nil {
				it = items[sl.itemID]
			} else if prefix, _, ok := strings.Cut(open.subject.ID, "."); ok {
				it = items[prefix]
			}
		}
		if it == nil && trimBlank(open.itemID) != "" {
			it = items[open.itemID]
		}
		if it != nil && it.terminalAtSeq > 0 && open.seq <= it.terminalAtSeq {
			continue
		}
		if open.subject.Kind == "slice" && sl != nil && sl.droppedAtSeq > 0 && open.seq <= sl.droppedAtSeq {
			continue
		}
		if open.isRefineFlag {
			if it == nil || it.refinement == nil || it.refinement.status != "pending" || it.refinement.flagID != open.flagID {
				continue
			}
		}
		stage := determineAskStage(it, sl, slicesByID, runs, open.askKind, open.isRefineFlag)
		askEvidence := buildAskEvidence(workstreams[open.rawWorkstream], open.rawWorkstream, it, sl, items, slicesByID, runs, repoRenames, open.subject, open.seq, stage, includeRelated, redact, dig)
		var askTargets codeHostTargets
		if collectCodeHost {
			unredacted := askEvidence
			if redact {
				unredacted = buildAskEvidence(workstreams[open.rawWorkstream], open.rawWorkstream, it, sl, items, slicesByID, runs, repoRenames, open.subject, open.seq, stage, includeRelated, false, dig)
			}
			askTargets = snapshotCodeHostTargets(chScope, it, sl, slicesByID, nil, open.rawQuestion, unredacted)
		}
		caseDoc := open.caseDoc
		caseDoc.Evidence = askEvidence
		askedOwner := open.askedOwner
		if askedOwner == "" && it != nil {
			askedOwner = trimBlank(it.owner)
		}
		var pendingWaitGroups [][]trackedWaitInterval
		if it != nil && len(it.waits) > 0 {
			pendingWaitGroups = append(pendingWaitGroups, it.waits)
		}
		if sl != nil && len(sl.waits) > 0 {
			pendingWaitGroups = append(pendingWaitGroups, sl.waits)
		}
		pending = append(pending, pendingExportedRecord{
			seq:           open.seq,
			rawWorkstream: open.rawWorkstream,
			itemID:        open.itemID,
			rawFlagID:     open.flagID,
			askKind:       open.askKind,
			askedOwner:    askedOwner,
			stage:         stage,
			caseDoc:       caseDoc,
			targets:       askTargets,
			waits:         coalesceWaitIntervals(pendingWaitGroups...),
		})
	}

	slices.SortFunc(pending, func(a, b pendingExportedRecord) int {
		if a.seq != b.seq {
			if a.seq < b.seq {
				return -1
			}
			return 1
		}
		if a.caseDoc.ID != b.caseDoc.ID {
			return strings.Compare(a.caseDoc.ID, b.caseDoc.ID)
		}
		return strings.Compare(a.caseDoc.Revision, b.caseDoc.Revision)
	})
	populatePendingBlockerMetadata(events, pending, items, slicesByID, repoRenames, redact, dig)
	if len(settlements) > 0 {
		for i := range records {
			rec := &records[i]
			flag := rec.rawFlagID
			if rec.isProposal {
				flag = rec.proposalFlagID
			}
			if s, ok := settlements[flag]; ok {
				if err := s.apply(rec, dig); err != nil {
					rec.routingErr = fmt.Errorf("decision at seq %d: %w", rec.decidedSeq, err)
				}
			}
		}
	}

	return &replayOutcome{
		resolved:     records,
		pending:      pending,
		closed:       closedAsks,
		outcomeLinks: observedLinks,
	}, nil
}

func buildProposalEvidence(ws *workstreamState, it *itemState, items map[string]*itemState, slicesByID map[string]*sliceState, runs map[string]*runState, repoRenames map[string]string, kind string, seq int64, specs []sliceSpecPayload, planDecisions []planDecisionPayload, includeRelated, redact bool, dig digester) []format.Evidence {
	var evidence []format.Evidence
	if ev, ok := buildItemRole(it, true, runs, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildTierPolicyRole(ws, it.workstream, it, stagePlan, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildRefinementRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if kind == "amend" {
		if ev, ok := buildApprovedPlanRole(it, slicesByID, redact, dig); ok {
			evidence = append(evidence, ev)
		}
	}
	var amendChanges []decisionChangePayload
	var amendAffected []int
	if kind == "amend" && it != nil {
		amendChanges = it.queuedAmendChanges
		amendAffected = it.queuedAmendAffected
	}
	if ev, ok := buildProposalRole(it, kind, seq, specs, planDecisions, amendChanges, amendAffected, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildReviewRole(it, nil, slicesByID, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildDeployRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildReleaseRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildHistoryRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if includeRelated {
		if ev, ok := buildRelatedItemsRole(it, nil, kind, specs, items, slicesByID, repoRenames, seq, redact, dig); ok {
			evidence = append(evidence, ev)
		}
	}
	return evidence
}

func closeRun(runID string, runs map[string]*runState) {
	if runID == "" {
		return
	}
	if r := runs[runID]; r != nil {
		r.closed = true
	}
}

func activeRunStage(runID string, runs map[string]*runState) string {
	if runID == "" {
		return ""
	}
	r := runs[runID]
	if r == nil || r.closed || r.closedReason != "" {
		return ""
	}
	return trimBlank(r.stage)
}

func determineAskStage(it *itemState, sl *sliceState, slicesByID map[string]*sliceState, runs map[string]*runState, askKind string, isRefine bool) questionStage {
	if it == nil && sl == nil {
		return stageWorkstream
	}
	if isRefine {
		return stageRefine
	}
	if sl != nil {
		switch activeRunStage(sl.lastRunID, runs) {
		case "release":
			return stageRelease
		case "deploy":
			return stageDeploy
		case "review":
			return stageMerge
		case "execute":
			return stageExecute
		}
		if sl.status == "release_pending" {
			return stageRelease
		}
		if sl.review != nil && sl.review.status != "" && sl.review.status != "merged" && sl.review.status != "closed" {
			return stageMerge
		}
		if sl.status == "merged" || (sl.review != nil && sl.review.status == "merged") {
			if it != nil {
				itemOpen := activeRunStage(it.lastRunID, runs)
				relNow := (it.release != nil && it.release.awaiting && !it.release.done) || itemOpen == "release"
				dpNow := (it.deploy != nil && it.deploy.started && !it.deploy.recordedDone) || itemOpen == "deploy"
				if dpNow && (!relNow || (it.release != nil && it.deploy != nil && it.release.lastSeq < it.deploy.lastSeq)) {
					return stageDeploy
				}
			}
			return stageRelease
		}
		return stageExecute
	}

	itemOpenStage := activeRunStage(it.lastRunID, runs)
	if !it.hasApprovedPlan && (it.status == "refining" || it.activeRefineRunID != "" || itemOpenStage == "refine") {
		return stageRefine
	}
	if it.pendingPlan != nil || it.pendingAmend != nil || (!it.hasApprovedPlan && it.status == "planning") || it.activePlanRunID != "" {
		return stagePlan
	}

	hasUnmergedPR := false
	hasOpenSlice := false
	mergedSlices := 0
	for _, sid := range it.sliceIDs {
		child := slicesByID[sid]
		if child == nil {
			continue
		}
		if child.status == "release_pending" {
			return stageRelease
		}
		if child.review != nil && child.review.status != "" && child.review.status != "merged" && child.review.status != "closed" {
			hasUnmergedPR = true
		}
		switch child.status {
		case "merged":
			mergedSlices++
		case "dropped":
		default:
			hasOpenSlice = true
		}
	}
	if hasUnmergedPR || itemOpenStage == "review" {
		return stageMerge
	}
	if hasOpenSlice || itemOpenStage == "execute" {
		return stageExecute
	}

	relNow := (it.release != nil && it.release.awaiting && !it.release.done) || itemOpenStage == "release"
	dpNow := (it.deploy != nil && it.deploy.started && !it.deploy.recordedDone) || itemOpenStage == "deploy"
	switch {
	case relNow && dpNow:
		if it.release != nil && it.deploy != nil && it.release.lastSeq < it.deploy.lastSeq {
			return stageDeploy
		}
		return stageRelease
	case relNow:
		return stageRelease
	case dpNow:
		return stageDeploy
	}
	if askKind == "verify" && (it.hasApprovedPlan || (it.release != nil && (it.release.awaiting || it.release.hasReport || it.release.done))) {
		return stageRelease
	}
	if it.release != nil && (it.release.hasReport || it.release.done || (it.hasApprovedPlan && trimBlank(it.release.plannedStatus) != "")) {
		return stageRelease
	}
	if len(it.sliceIDs) > 0 && mergedSlices > 0 {
		return stageRelease
	}
	if it.deploy != nil && (it.deploy.hasReport || it.deploy.recordedDone) {
		return stageRelease
	}
	if it.hasApprovedPlan || len(it.sliceIDs) > 0 {
		return stageExecute
	}
	if it.refinement != nil && it.refinement.status == "pending" {
		return stageRefine
	}
	return stagePlan
}

func buildAskEvidence(ws *workstreamState, rawWorkstream string, it *itemState, sl *sliceState, items map[string]*itemState, slicesByID map[string]*sliceState, runs map[string]*runState, repoRenames map[string]string, subject subjectPayload, seq int64, stage questionStage, includeRelated, redact bool, dig digester) []format.Evidence {
	var evidence []format.Evidence
	if ev, ok := buildItemRole(it, sl == nil, runs, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildTierPolicyRole(ws, rawWorkstream, it, stage, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildRefinementRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildApprovedPlanRole(it, slicesByID, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if it != nil {
		var pending *pendingProposal
		if it.pendingAmend != nil {
			pending = it.pendingAmend
		} else if it.pendingPlan != nil {
			pending = it.pendingPlan
		}
		if pending != nil {
			if ev, ok := buildProposalRole(it, pending.kind, pending.seq, pending.slices, pending.decisions, it.queuedAmendChanges, it.queuedAmendAffected, redact, dig); ok {
				evidence = append(evidence, ev)
			}
		}
	}
	if ev, ok := buildSliceRole(sl, runs, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildReviewRole(it, sl, slicesByID, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildDeployRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildReleaseRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if ev, ok := buildHistoryRole(it, redact, dig); ok {
		evidence = append(evidence, ev)
	}
	if includeRelated {
		if ev, ok := buildRelatedItemsRole(it, sl, "", nil, items, slicesByID, repoRenames, seq, redact, dig); ok {
			evidence = append(evidence, ev)
		}
	}
	if len(evidence) == 0 {
		ref := fmt.Sprintf("urn:metronome:event:%d", seq)
		if trimBlank(subject.ID) != "" {
			ref = fmt.Sprintf("urn:metronome:%s:%s", dig.safeSlug(subject.Kind), dig.safeSlug(subject.ID))
		}
		summary := "Tracked subject: " + dig.safeSlug(subject.Kind)
		if ev, ok := finalizeEvidenceRole("subject", "Tracked subject", ref, summary, redact, dig); ok {
			evidence = append(evidence, ev)
		}
	}
	return evidence
}

func trimBlank(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\ufeff'
	})
}

func cleanList(values []string) []string {
	var out []string
	for _, v := range values {
		if t := trimBlank(v); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func formatScope(rawWorkstream string, redact bool, dig digester) string {
	ws := trimBlank(rawWorkstream)
	if ws == "" {
		ws = defaultWorkstream
	}
	if redact {
		return "scope-" + dig.short("scope", ws, 12)
	}
	return dig.safeSlug(ws)
}

func formatCaseID(prefix, rawID string, redact bool, dig digester) string {
	if redact {
		return prefix + "-" + dig.short(prefix, rawID, 12)
	}
	return prefix + "-" + dig.safeSlug(rawID)
}

func caseFilename(caseID, revision string, dig digester) string {
	return dig.safeSlug(caseID) + "-" + dig.safeSlug(revision) + ".case.json"
}

type digester struct {
	key             []byte
	advisorOwnerIDs bool
}

func newDigester(key []byte) (digester, error) {
	if len(key) > 0 {
		return digester{key: slices.Clone(key)}, nil
	}
	var generated [32]byte
	if _, err := rand.Read(generated[:]); err != nil {
		return digester{}, fmt.Errorf("generate export digest key: %w", err)
	}
	return digester{key: generated[:]}, nil
}

func (d digester) safeSlug(raw string) string {
	trimmed := trimBlank(raw)
	if trimmed != "" && len(trimmed) <= 64 && isCleanSlug(trimmed) {
		return trimmed
	}
	var b strings.Builder
	for _, r := range trimmed {
		if b.Len() >= 32 {
			break
		}
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	cleaned := strings.Trim(b.String(), "_-")
	digest := d.short("id", raw, 10)
	if cleaned == "" {
		return "id-" + digest
	}
	return cleaned + "-" + digest
}

func isCleanSlug(s string) bool {
	if strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.'
		if !ok {
			return false
		}
	}
	return s != "."
}

func (d digester) formatAskedPersonID(rawWorkstream, rawOwner string) string {
	if d.advisorOwnerIDs {
		return AdvisorOwnerID(rawWorkstream, rawOwner)
	}
	return d.opaquePersonID(rawOwner)
}

func (d digester) opaquePersonID(raw string) string {
	normalized := strings.ToLower(trimBlank(raw))
	if normalized == "" {
		return ""
	}
	return "person-" + d.short("person", normalized, 16)
}

func (d digester) placeholder(kind, value string) string {
	return fmt.Sprintf("[redacted %s %s]", kind, d.short(kind, value, 12))
}

func (d digester) redactedRef(raw string) string {
	return "https://example.invalid/redacted/" + d.short("ref", raw, 12)
}

func (d digester) short(domain, value string, hexChars int) string {
	mac := hmac.New(sha256.New, d.key)
	_, _ = mac.Write([]byte("dramaturg:" + domain + ":" + value))
	encoded := hex.EncodeToString(mac.Sum(nil))
	if hexChars > len(encoded) {
		return encoded
	}
	return encoded[:hexChars]
}
