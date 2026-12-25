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
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/playlist-tech/dramaturg/internal/decisions"
	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	DefaultTokenVariable = "METRONOME_TOKEN"
	DefaultPageSize      = 500
	MaxPageBytes         = 16 << 20
	MaxEventsFileBytes   = 64 << 20
	MaxTotalEvents       = 200000
	defaultHTTPTimeout   = 30 * time.Second
	defaultWorkstream    = "default"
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
	Workstream string
	Redact     bool
	Key        []byte
}

type HTTPRequest struct {
	BaseURL           string
	Token             string
	PageSize          int
	AllowInsecureHTTP bool
	Client            *http.Client
	Options           Options
}

type Summary struct {
	EventsRead       int `json:"events_read"`
	CasesWritten     int `json:"cases_written"`
	DecisionsWritten int `json:"decisions_written"`
}

func ExportHTTP(ctx context.Context, req HTTPRequest, casesDir, decisionsPath string) (Summary, error) {
	if err := checkOutputPaths(casesDir, decisionsPath); err != nil {
		return Summary{}, err
	}
	events, err := FetchEvents(ctx, req)
	if err != nil {
		return Summary{}, err
	}
	return ExportEvents(events, req.Options, casesDir, decisionsPath)
}

func FetchEvents(ctx context.Context, req HTTPRequest) ([]Event, error) {
	token := trimBlank(req.Token)
	eventsURL, err := validateEventsEndpoint(req.BaseURL, token, req.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	if hasHeaderControl(token) {
		return nil, errors.New("API token contains invalid control characters")
	}
	pageSize := req.PageSize
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}

	client := buildReadOnlyClient(req.Client)
	var all []Event
	var cursor int64
	for {
		pageURL := *eventsURL
		query := url.Values{}
		if cursor > 0 {
			query.Set("after", strconv.FormatInt(cursor, 10))
		}
		query.Set("limit", strconv.Itoa(pageSize))
		pageURL.RawQuery = query.Encode()

		page, err := fetchEventsPage(ctx, client, pageURL.String(), token)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		for _, ev := range page {
			if ev.Seq <= cursor {
				return nil, fmt.Errorf("event API pagination did not advance after seq %d (got seq %d)", cursor, ev.Seq)
			}
			cursor = ev.Seq
			all = append(all, ev)
			if len(all) > MaxTotalEvents {
				return nil, fmt.Errorf("event history exceeds %d event limit", MaxTotalEvents)
			}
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

func buildReadOnlyClient(base *http.Client) *http.Client {
	var client http.Client
	if base != nil {
		client = *base
	} else {
		client.Timeout = defaultHTTPTimeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("refusing HTTP redirect from Metronome event API")
	}
	return &client
}

func fetchEventsPage(ctx context.Context, client *http.Client, endpoint, token string) ([]Event, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build event API request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("request Metronome events: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes+1))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read Metronome events response: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close Metronome events response: %w", closeErr)
	}
	if len(body) > MaxPageBytes {
		return nil, fmt.Errorf("Metronome events page exceeds %d byte limit", MaxPageBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Metronome event API returned HTTP %d", resp.StatusCode)
	}
	return decodeEventsArray(body)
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
	if err := checkOutputPaths(casesDir, decisionsPath); err != nil {
		return Summary{}, err
	}
	ordered, err := normalizeEvents(events)
	if err != nil {
		return Summary{}, err
	}

	dig, err := newDigester(opts.Key)
	if err != nil {
		return Summary{}, err
	}

	records, err := replayHistory(ordered, opts.Redact, dig)
	if err != nil {
		return Summary{}, err
	}

	filterWorkstream := trimBlank(opts.Workstream)
	var selected []exportedRecord
	for _, rec := range records {
		if filterWorkstream != "" && rec.rawWorkstream != filterWorkstream {
			continue
		}
		selected = append(selected, rec)
	}

	type encodedCase struct {
		filename string
		data     []byte
		parsed   format.Case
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
			filename: filename,
			data:     rawCase,
			parsed:   parsedCase,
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
		if _, err := decSet.Lookup(ec.parsed); err != nil {
			return Summary{}, fmt.Errorf("cross-check exported decision for %s: %w", ec.filename, err)
		}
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

	return Summary{
		EventsRead:       len(ordered),
		CasesWritten:     len(encodedCases),
		DecisionsWritten: len(decisionList),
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
	rawWorkstream string
	itemID        string
	rawFlagID     string
	decidedSeq    int64
	caseDoc       format.Case
	decision      decisions.Decision
}

type priorSendBack struct {
	seq    int64
	kind   string
	reason string
}

type priorAnsweredAsk struct {
	flagID   string
	question string
	answer   string
}

type pendingProposal struct {
	kind          string
	seq           int64
	askedAt       time.Time
	rawWorkstream string
	itemID        string
	question      string
	askedOwner    string
	flagID        string
	slices        []sliceSpecPayload
	evidence      []format.Evidence
}

type openAsk struct {
	seq           int64
	askedAt       time.Time
	rawWorkstream string
	itemID        string
	flagID        string
	askedOwner    string
	rawQuestion   string
	caseDoc       format.Case
}

type itemState struct {
	id              string
	workstream      string
	workstreamKnown bool
	ref             string
	title           string
	intent          string
	details         string
	criteria        []string
	predictedTier   int
	tierDefaulted   bool
	owner           string
	criteriaRevised bool

	sliceIDs            []string
	priorSendBacks      []priorSendBack
	priorAsks           []priorAnsweredAsk
	pendingPlan         *pendingProposal
	pendingAmend        *pendingProposal
	lastApprovedPlanIdx int
	decisionIndices     []int
}

type sliceState struct {
	id       string
	itemID   string
	title    string
	repo     string
	notes    string
	criteria []string
}

type sliceSpecPayload struct {
	Replaces int      `json:"replaces,omitempty"`
	Title    string   `json:"title"`
	Repo     string   `json:"repo"`
	Notes    string   `json:"notes,omitempty"`
	Criteria []string `json:"criteria,omitempty"`
	After    []int    `json:"after,omitempty"`
}

type planDecisionPayload struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Assumed  string   `json:"assumed"`
}

type subjectPayload struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func replayHistory(events []Event, redact bool, dig digester) ([]exportedRecord, error) {
	items := map[string]*itemState{}
	slicesByID := map[string]*sliceState{}
	openFlags := map[string]*openAsk{}
	pairedApprovalFlags := map[string]bool{}
	autoNoticeFlags := map[string]bool{}
	resolvedAskIdx := map[string]int{}
	var records []exportedRecord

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

	markItemOutcome := func(itemID string, afterSeq int64, excludeFlagID, outcome string, onlyIfUnknown bool) {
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
			Options: []format.Option{
				{ID: "approve", Label: "Approve plan"},
				{ID: "send_back", Label: "Send plan back"},
			},
			Evidence: prop.evidence,
		}
		wait := decidedAt.Sub(prop.askedAt).String()
		dec := decisions.Decision{
			Scope:         scope,
			CaseID:        caseID,
			CaseRevision:  revision,
			Source:        "human",
			DecidedAt:     decidedAt.UTC(),
			OptionID:      optionID,
			AskedPersonID: dig.opaquePersonID(prop.askedOwner),
			HumanWait:     wait,
			Outcome:       "unknown",
		}
		idx := len(records)
		records = append(records, exportedRecord{
			rawWorkstream: prop.rawWorkstream,
			itemID:        prop.itemID,
			decidedSeq:    decidedSeq,
			caseDoc:       c,
			decision:      dec,
		})
		it.decisionIndices = append(it.decisionIndices, idx)
		return idx, nil
	}

	for _, ev := range events {
		switch ev.Type {
		case "item_added":
			var p struct {
				Workstream    string   `json:"workstream"`
				ItemID        string   `json:"item_id"`
				Ref           string   `json:"ref"`
				Title         string   `json:"title"`
				Intent        string   `json:"intent"`
				Details       string   `json:"details"`
				Criteria      []string `json:"criteria"`
				Owner         string   `json:"owner"`
				PredictedTier int      `json:"predicted_tier"`
				TierDefaulted bool     `json:"tier_defaulted"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			ws := trimBlank(p.Workstream)
			if ws == "" {
				ws = defaultWorkstream
			}
			it.workstream = ws
			it.workstreamKnown = true
			it.ref = p.Ref
			it.title = p.Title
			it.intent = p.Intent
			it.details = p.Details
			it.criteria = cleanList(p.Criteria)
			it.owner = p.Owner
			it.predictedTier = p.PredictedTier
			it.tierDefaulted = p.TierDefaulted

		case "item_updated", "item_restored":
			var p struct {
				ItemID   string   `json:"item_id"`
				Title    string   `json:"title"`
				Intent   string   `json:"intent"`
				Details  string   `json:"details"`
				Criteria []string `json:"criteria"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) == "" {
				continue
			}
			it := ensureItem(p.ItemID)
			it.title = p.Title
			it.intent = p.Intent
			it.details = p.Details
			if !it.criteriaRevised {
				it.criteria = cleanList(p.Criteria)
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
				Criteria   []string `json:"criteria"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.ItemID) != "" {
				it := ensureItem(p.ItemID)
				ws := trimBlank(p.Workstream)
				if ws == "" {
					ws = defaultWorkstream
				}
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
					slicesByID[p.SliceID] = &sliceState{
						id:       p.SliceID,
						itemID:   p.ItemID,
						title:    p.SliceTitle,
						repo:     p.Repo,
						criteria: cleanList(p.Criteria),
					}
					it.sliceIDs = append(it.sliceIDs, p.SliceID)
				}
			}

		case "plan_proposed", "amend_proposed":
			var p struct {
				ItemID    string                `json:"item_id"`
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
			kind := "plan"
			questionPrefix := "Approve the proposed plan"
			if ev.Type == "amend_proposed" {
				kind = "amend"
				questionPrefix = "Approve the proposed plan amendment"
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
			evidence := buildProposalEvidence(it, ev.Seq, p.Slices, p.Decisions, redact, dig)
			prop := &pendingProposal{
				kind:          kind,
				seq:           ev.Seq,
				askedAt:       ev.At,
				rawWorkstream: it.workstream,
				itemID:        it.id,
				question:      defaultQuestion,
				askedOwner:    askedOwner,
				slices:        slices.Clone(p.Slices),
				evidence:      evidence,
			}
			if ev.Type == "amend_proposed" {
				it.pendingAmend = prop
			} else {
				it.pendingPlan = prop
			}

		case "plan_approved":
			var p struct {
				ItemID        string   `json:"item_id"`
				Revision      int64    `json:"revision"`
				ConfirmedTier int      `json:"confirmed_tier"`
				SliceIDs      []string `json:"slice_ids"`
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
			approvedSpecs := it.pendingPlan.slices
			idx, err := finalizeProposal(it, it.pendingPlan, "approve", ev.Seq, ev.At)
			if err != nil {
				return nil, err
			}
			it.lastApprovedPlanIdx = idx
			it.pendingPlan = nil
			it.predictedTier = p.ConfirmedTier
			it.sliceIDs = slices.Clone(p.SliceIDs)
			for i, sid := range p.SliceIDs {
				sl := &sliceState{id: sid, itemID: it.id}
				if i < len(approvedSpecs) {
					sl.title = approvedSpecs[i].Title
					sl.repo = approvedSpecs[i].Repo
					sl.notes = approvedSpecs[i].Notes
					sl.criteria = cleanList(approvedSpecs[i].Criteria)
				}
				slicesByID[sid] = sl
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
				delete(openFlags, p.NoticeID)
			}
			if it := items[p.ItemID]; it != nil && it.lastApprovedPlanIdx >= 0 {
				records[it.lastApprovedPlanIdx].decision.Source = "automatic"
				records[it.lastApprovedPlanIdx].decision.AskedPersonID = ""
				records[it.lastApprovedPlanIdx].decision.HumanWait = ""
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
			if it.pendingPlan != nil && (p.Revision == 0 || p.Revision == it.pendingPlan.seq) {
				if _, err := finalizeProposal(it, it.pendingPlan, "send_back", ev.Seq, ev.At); err != nil {
					return nil, err
				}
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
			if it.lastApprovedPlanIdx >= 0 {
				records[it.lastApprovedPlanIdx].decision.Outcome = "reopened"
				it.lastApprovedPlanIdx = -1
			}
			if reason := trimBlank(p.Reason); reason != "" {
				it.priorSendBacks = append(it.priorSendBacks, priorSendBack{
					seq:    ev.Seq,
					kind:   "withdrawn",
					reason: reason,
				})
			}

		case "amend_approved":
			var p struct {
				ItemID   string `json:"item_id"`
				Revision int64  `json:"revision"`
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
			patchSpecs := it.pendingAmend.slices
			if _, err := finalizeProposal(it, it.pendingAmend, "approve", ev.Seq, ev.At); err != nil {
				return nil, err
			}
			it.pendingAmend = nil
			for _, spec := range patchSpecs {
				if spec.Replaces > 0 && spec.Replaces <= len(it.sliceIDs) {
					sid := it.sliceIDs[spec.Replaces-1]
					slicesByID[sid] = &sliceState{
						id:       sid,
						itemID:   it.id,
						title:    spec.Title,
						repo:     spec.Repo,
						notes:    spec.Notes,
						criteria: cleanList(spec.Criteria),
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
			if it.pendingAmend != nil && (p.Revision == 0 || p.Revision == it.pendingAmend.seq) {
				if _, err := finalizeProposal(it, it.pendingAmend, "send_back", ev.Seq, ev.At); err != nil {
					return nil, err
				}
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
					it.pendingPlan = nil
				}
			}

		case "amend_cancelled", "amend_parked":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.ItemID != "" {
				if it := items[p.ItemID]; it != nil {
					it.pendingAmend = nil
				}
			}

		case "flag_raised":
			var p struct {
				FlagID   string         `json:"flag_id"`
				Subject  subjectPayload `json:"subject"`
				Ask      string         `json:"ask"`
				Question string         `json:"question"`
				Owner    string         `json:"owner"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if trimBlank(p.FlagID) == "" || autoNoticeFlags[p.FlagID] {
				continue
			}
			if p.Ask == "approve" && p.Subject.Kind == "item" {
				if it := items[p.Subject.ID]; it != nil {
					if it.pendingAmend != nil && it.pendingAmend.flagID == "" {
						it.pendingAmend.flagID = p.FlagID
						if q := trimBlank(p.Question); q != "" {
							it.pendingAmend.question = q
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
			switch p.Subject.Kind {
			case "item":
				it = items[p.Subject.ID]
				itemID = p.Subject.ID
			case "slice":
				sl = slicesByID[p.Subject.ID]
				if sl != nil {
					itemID = sl.itemID
					it = items[sl.itemID]
				} else if prefix, _, ok := strings.Cut(p.Subject.ID, "."); ok {
					itemID = prefix
					it = items[prefix]
				}
			case "workstream":
				rawWorkstream = trimBlank(p.Subject.ID)
			}
			if it != nil && it.workstreamKnown {
				rawWorkstream = it.workstream
			}
			if rawWorkstream == "" {
				return nil, fmt.Errorf("event seq %d (flag_raised): missing item context for %s %q; export full /v1/events history", ev.Seq, p.Subject.Kind, p.Subject.ID)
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

			c := format.Case{
				SchemaVersion: format.SchemaVersionV1,
				ID:            caseID,
				Revision:      revision,
				DecisionKind:  decisionKind,
				Question:      question,
				Scope:         scope,
				AskedAt:       ev.At.UTC().Format(time.RFC3339Nano),
				Evidence:      buildAskEvidence(it, sl, p.Subject, ev.Seq, redact, dig),
			}
			openFlags[p.FlagID] = &openAsk{
				seq:           ev.Seq,
				askedAt:       ev.At,
				rawWorkstream: rawWorkstream,
				itemID:        itemID,
				flagID:        p.FlagID,
				askedOwner:    askedOwner,
				rawQuestion:   rawQuestion,
				caseDoc:       c,
			}

		case "flag_resolved":
			var p struct {
				FlagID     string `json:"flag_id"`
				Owner      string `json:"owner"`
				Answer     string `json:"answer"`
				Resolution string `json:"resolution"`
			}
			if err := json.Unmarshal(ev.Data, &p); err != nil {
				return nil, fmt.Errorf("event seq %d (%s): %w", ev.Seq, ev.Type, err)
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
				continue
			}
			trimmedAnswer := trimBlank(p.Answer)
			if trimmedAnswer == "" || (p.Resolution == "" && trimmedAnswer == "item parked") {
				continue
			}
			if p.Resolution != "" && p.Resolution != "answered" {
				continue
			}
			if ev.At.Before(open.askedAt) {
				return nil, fmt.Errorf("event seq %d: ask resolution timestamp %s predates ask timestamp %s", ev.Seq, ev.At.UTC().Format(time.RFC3339Nano), open.askedAt.UTC().Format(time.RFC3339Nano))
			}

			askedOwner := open.askedOwner
			if askedOwner == "" {
				askedOwner = trimBlank(p.Owner)
			}
			answerValue := trimmedAnswer
			if redact {
				answerValue = dig.placeholder("answer", answerValue)
			}
			dec := decisions.Decision{
				Scope:         open.caseDoc.Scope,
				CaseID:        open.caseDoc.ID,
				CaseRevision:  open.caseDoc.Revision,
				Source:        "human",
				DecidedAt:     ev.At.UTC(),
				Answer:        answerValue,
				AskedPersonID: dig.opaquePersonID(askedOwner),
				HumanWait:     ev.At.Sub(open.askedAt).String(),
				Outcome:       "unknown",
			}
			idx := len(records)
			records = append(records, exportedRecord{
				rawWorkstream: open.rawWorkstream,
				itemID:        open.itemID,
				rawFlagID:     p.FlagID,
				decidedSeq:    ev.Seq,
				caseDoc:       open.caseDoc,
				decision:      dec,
			})
			resolvedAskIdx[p.FlagID] = idx
			if trimBlank(open.itemID) != "" {
				it := ensureItem(open.itemID)
				it.decisionIndices = append(it.decisionIndices, idx)
				it.priorAsks = append(it.priorAsks, priorAnsweredAsk{
					flagID:   p.FlagID,
					question: open.rawQuestion,
					answer:   trimmedAnswer,
				})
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
				delete(openFlags, p.FlagID)
			}

		case "pr_reopened":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.SliceID != "" {
				if sl := slicesByID[p.SliceID]; sl != nil {
					markItemOutcome(sl.itemID, ev.Seq, "", "reopened", false)
				} else if prefix, _, ok := strings.Cut(p.SliceID, "."); ok {
					markItemOutcome(prefix, ev.Seq, "", "reopened", false)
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
				markItemOutcome(p.ItemID, ev.Seq, p.FlagID, "reverted", false)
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
				markItemOutcome(p.ItemID, ev.Seq, p.FlagID, "reopened", false)
			}

		case "item_done", "release_done", "deploy_recorded":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if err := json.Unmarshal(ev.Data, &p); err == nil && p.ItemID != "" {
				markItemOutcome(p.ItemID, ev.Seq, "", "clean", true)
			}
		}
	}

	return records, nil
}

func buildProposalEvidence(it *itemState, seq int64, specs []sliceSpecPayload, planDecisions []planDecisionPayload, redact bool, dig digester) []format.Evidence {
	var evidence []format.Evidence
	evidence = append(evidence, buildItemEvidence(it, redact, dig))

	var b strings.Builder
	fmt.Fprintf(&b, "Predicted tier: %d", it.predictedTier)
	if it.tierDefaulted {
		b.WriteString(" (defaulted)")
	}
	for i, sl := range specs {
		fmt.Fprintf(&b, "\nSlice %d: %s", i+1, trimBlank(sl.Title))
		if repo := trimBlank(sl.Repo); repo != "" {
			fmt.Fprintf(&b, " [%s]", repo)
		}
		if notes := trimBlank(sl.Notes); notes != "" {
			fmt.Fprintf(&b, " - %s", notes)
		}
		if crit := cleanList(sl.Criteria); len(crit) > 0 {
			fmt.Fprintf(&b, " (criteria: %s)", strings.Join(crit, "; "))
		}
	}
	for i, d := range planDecisions {
		fmt.Fprintf(&b, "\nDecision %d: %s (assumed: %s)", i+1, trimBlank(d.Question), trimBlank(d.Assumed))
	}
	propRef := fmt.Sprintf("urn:metronome:event:%d", seq)
	propLabel := "Proposed plan"
	propSummary := trimBlank(b.String())
	if redact {
		propLabel = dig.placeholder("label", propLabel)
		propRef = dig.redactedRef(propRef)
		propSummary = dig.placeholder("summary", propSummary)
	}
	evidence = append(evidence, format.Evidence{
		ID:      "proposal",
		Label:   propLabel,
		Ref:     propRef,
		Summary: propSummary,
	})

	evidence = append(evidence, buildHistoryEvidence(it, redact, dig)...)
	return evidence
}

func buildAskEvidence(it *itemState, sl *sliceState, subject subjectPayload, seq int64, redact bool, dig digester) []format.Evidence {
	var evidence []format.Evidence
	if it != nil {
		evidence = append(evidence, buildItemEvidence(it, redact, dig))
	}
	if sl != nil && (trimBlank(sl.title) != "" || trimBlank(sl.repo) != "" || len(sl.criteria) > 0) {
		var parts []string
		if repo := trimBlank(sl.repo); repo != "" {
			parts = append(parts, "Repo: "+repo)
		}
		if notes := trimBlank(sl.notes); notes != "" {
			parts = append(parts, notes)
		}
		if len(sl.criteria) > 0 {
			parts = append(parts, "Criteria: "+strings.Join(sl.criteria, "; "))
		}
		label := trimBlank(sl.title)
		if label == "" {
			label = "Slice " + dig.safeSlug(sl.id)
		}
		ref := "urn:metronome:slice:" + dig.safeSlug(sl.id)
		summary := trimBlank(strings.Join(parts, "\n"))
		if redact {
			label = dig.placeholder("label", label)
			ref = dig.redactedRef(ref)
			if summary != "" {
				summary = dig.placeholder("summary", summary)
			}
		}
		evidence = append(evidence, format.Evidence{
			ID:      "slice",
			Label:   label,
			Ref:     ref,
			Summary: summary,
		})
	}
	if it != nil {
		evidence = append(evidence, buildHistoryEvidence(it, redact, dig)...)
	}
	if len(evidence) == 0 {
		label := "Tracked subject"
		ref := fmt.Sprintf("urn:metronome:event:%d", seq)
		if trimBlank(subject.ID) != "" {
			ref = fmt.Sprintf("urn:metronome:%s:%s", dig.safeSlug(subject.Kind), dig.safeSlug(subject.ID))
		}
		if redact {
			label = dig.placeholder("label", label)
			ref = dig.redactedRef(ref)
		}
		evidence = append(evidence, format.Evidence{
			ID:    "subject",
			Label: label,
			Ref:   ref,
		})
	}
	return evidence
}

func buildItemEvidence(it *itemState, redact bool, dig digester) format.Evidence {
	label := trimBlank(it.title)
	if label == "" {
		label = "Work item " + dig.safeSlug(it.id)
	}
	ref := trimBlank(it.ref)
	if ref == "" {
		ref = "urn:metronome:item:" + dig.safeSlug(it.id)
	}
	var parts []string
	if intent := trimBlank(it.intent); intent != "" {
		parts = append(parts, intent)
	}
	if details := trimBlank(it.details); details != "" {
		parts = append(parts, details)
	}
	if len(it.criteria) > 0 {
		parts = append(parts, "Acceptance criteria: "+strings.Join(it.criteria, "; "))
	}
	summary := trimBlank(strings.Join(parts, "\n"))
	if redact {
		label = dig.placeholder("label", label)
		ref = dig.redactedRef(ref)
		if summary != "" {
			summary = dig.placeholder("summary", summary)
		}
	}
	return format.Evidence{
		ID:      "item",
		Label:   label,
		Ref:     ref,
		Summary: summary,
	}
}

func buildHistoryEvidence(it *itemState, redact bool, dig digester) []format.Evidence {
	var out []format.Evidence
	for i, sb := range it.priorSendBacks {
		label := fmt.Sprintf("Prior send-back %d (%s)", i+1, sb.kind)
		ref := fmt.Sprintf("urn:metronome:event:%d", sb.seq)
		summary := sb.reason
		if redact {
			label = dig.placeholder("label", label)
			ref = dig.redactedRef(ref)
			summary = dig.placeholder("summary", summary)
		}
		out = append(out, format.Evidence{
			ID:      fmt.Sprintf("prior-send-back-%d", i+1),
			Label:   label,
			Ref:     ref,
			Summary: summary,
		})
	}
	for i, ask := range it.priorAsks {
		label := fmt.Sprintf("Prior answered ask %d", i+1)
		ref := "urn:metronome:ask:" + dig.safeSlug(ask.flagID)
		summary := fmt.Sprintf("Q: %s\nA: %s", ask.question, ask.answer)
		if redact {
			label = dig.placeholder("label", label)
			ref = dig.redactedRef(ref)
			summary = dig.placeholder("summary", summary)
		}
		out = append(out, format.Evidence{
			ID:      fmt.Sprintf("prior-ask-%d", i+1),
			Label:   label,
			Ref:     ref,
			Summary: summary,
		})
	}
	return out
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
	key []byte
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
