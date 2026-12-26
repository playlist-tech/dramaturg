package metronome

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	EvidenceCodeHost              = "code-host"
	DefaultGitHubAPIURL           = "https://api.github.com"
	DefaultGitHubTokenVariable    = "GITHUB_TOKEN"
	DefaultCodeHostRequestTimeout = 15 * time.Second
	DefaultCodeHostTotalTimeout   = 2 * time.Minute
	MaxCodeHostResponseBytes      = 8 << 20

	maxCodeHostPages      = 10
	codeHostPageSize      = 100
	maxIssuePRRefsPerCase = 16
	maxComparesPerCase    = 16
	maxCodeHostBodyBytes  = 4096
)

var (
	githubIssueOrPRURLPattern = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/(?:issues|pull)/([1-9][0-9]{0,8})\b`)
	githubCompareURLPattern   = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/compare/([0-9a-fA-F]{7,40})\.\.\.?([0-9a-fA-F]{7,40})\b`)
	repoNumberRefPattern      = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])([A-Za-z0-9][A-Za-z0-9_.-]{0,99})/([A-Za-z0-9][A-Za-z0-9_.-]{0,99})#([1-9][0-9]{0,8})\b`)
	qualifiedBareRefPattern   = regexp.MustCompile(`(?i)\b(?:issue|pull\s+request|pr)\s+#([1-9][0-9]{0,6})\b`)
	structuredPRNumberPattern = regexp.MustCompile(`^#?([1-9][0-9]{0,6})$`)
	ghCLIViewRefPattern       = regexp.MustCompile(`\bgh\s+(?:issue|pr)\s+view\s+([1-9][0-9]{0,6})\b`)
	mainBuildCommitPattern    = regexp.MustCompile(`\bmain-([0-9a-fA-F]{7,40})\b`)
	validRepoPartPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	hexCommitPattern          = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
)

type CodeHostOptions struct {
	Enabled           bool
	BaseURL           string
	Token             string
	AllowedRepos      []string
	RepoAliases       []string
	RequestTimeout    time.Duration
	TotalTimeout      time.Duration
	AllowInsecureHTTP bool
	Client            *http.Client
}

func ValidateAllowedRepoSlug(raw string) error {
	if _, ok := parseRepoSlug(raw); !ok {
		return fmt.Errorf("invalid allowed repository %q; expected owner/repo", raw)
	}
	return nil
}

func ValidateRepoAliases(aliases, allowedRepos []string) error {
	allowedByKey, _, err := parseAllowedRepos(allowedRepos)
	if err != nil {
		return err
	}
	_, err = parseRepoAliases(aliases, allowedByKey)
	return err
}

func parseAllowedRepos(allowedRepos []string) (map[string]repoID, []repoID, error) {
	allowedByKey := make(map[string]repoID, len(allowedRepos))
	var allowedList []repoID
	for _, raw := range allowedRepos {
		r, ok := parseRepoSlug(raw)
		if !ok {
			return nil, nil, errors.New("invalid allowed repository; expected owner/repo")
		}
		if _, dup := allowedByKey[r.key()]; !dup {
			allowedByKey[r.key()] = r
			allowedList = append(allowedList, r)
		}
	}
	return allowedByKey, allowedList, nil
}

func parseRepoAliases(aliases []string, allowedByKey map[string]repoID) (map[string]repoID, error) {
	if len(aliases) == 0 {
		return nil, nil
	}
	aliasByKey := make(map[string]repoID, len(aliases))
	targetKeys := make(map[string]bool, len(aliases))
	for _, raw := range aliases {
		trimmed := trimBlank(raw)
		oldPart, newPart, ok := strings.Cut(trimmed, "=")
		if !ok || strings.Contains(newPart, "=") {
			return nil, errors.New("invalid repository alias; expected OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO")
		}
		oldRepo, okOld := parseRepoSlug(oldPart)
		newRepo, okNew := parseRepoSlug(newPart)
		if !okOld || !okNew {
			return nil, errors.New("invalid repository alias; expected OLD_OWNER/OLD_REPO=NEW_OWNER/NEW_REPO")
		}
		oldKey := oldRepo.key()
		newKey := newRepo.key()
		if oldKey == newKey {
			return nil, errors.New("repository alias must not map a repository to itself")
		}
		canonicalTarget, allowed := allowedByKey[newKey]
		if !allowed {
			return nil, errors.New("repository alias destination must be listed in allowed repositories (--github-repo)")
		}
		if _, dup := aliasByKey[oldKey]; dup {
			return nil, errors.New("duplicate or conflicting repository alias mapping")
		}
		aliasByKey[oldKey] = canonicalTarget
		targetKeys[newKey] = true
	}
	for oldKey := range aliasByKey {
		if targetKeys[oldKey] {
			return nil, errors.New("chained or cyclic repository aliases are not permitted")
		}
	}
	return aliasByKey, nil
}

func ValidateCodeHostBaseURL(raw string) error {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("invalid code host base URL %q", raw)
	}
	return nil
}

type repoID struct {
	owner string
	repo  string
}

func (r repoID) slug() string {
	return r.owner + "/" + r.repo
}

func (r repoID) key() string {
	return strings.ToLower(r.owner) + "/" + strings.ToLower(r.repo)
}

type repoNumber struct {
	repoID
	number int
}

func (r repoNumber) key() string {
	return fmt.Sprintf("%s#%d", r.repoID.key(), r.number)
}

type compareTarget struct {
	repoID
	base string
	head string
}

func (c compareTarget) key() string {
	return fmt.Sprintf("%s:%s...%s", c.repoID.key(), strings.ToLower(c.base), strings.ToLower(c.head))
}

type releaseCommitTarget struct {
	repoID
	sha string
}

type codeHostScope struct {
	allowedRepos []repoID
	allowedByKey map[string]repoID
	aliases      map[string]repoID
}

func (s codeHostScope) enabled() bool {
	return len(s.allowedRepos) > 0
}

func (s codeHostScope) resolveRepo(r repoID) repoID {
	if mapped, ok := s.aliases[r.key()]; ok {
		return mapped
	}
	if canonical, ok := s.allowedByKey[r.key()]; ok {
		return canonical
	}
	return r
}

func (s codeHostScope) allowsRepo(r repoID) bool {
	r = s.resolveRepo(r)
	if len(s.allowedByKey) > 0 {
		_, ok := s.allowedByKey[r.key()]
		return ok
	}
	for _, existing := range s.allowedRepos {
		if existing.key() == r.key() {
			return true
		}
	}
	return false
}

type codeHostTargets struct {
	scope           codeHostScope
	candidateRepos  []repoID
	refs            []repoNumber
	compares        []compareTarget
	releaseCommits  []releaseCommitTarget
	overflowRefKeys map[string]bool
	overflowCmpKeys map[string]bool
	outOfScopeKeys  map[string]bool
}

func parseRepoSlug(raw string) (repoID, bool) {
	trimmed := trimBlank(raw)
	owner, repo, ok := strings.Cut(trimmed, "/")
	if !ok || strings.Contains(repo, "/") {
		return repoID{}, false
	}
	return normalizeRepoID(owner, repo)
}

func normalizeRepoID(owner, repo string) (repoID, bool) {
	owner = trimBlank(owner)
	repo = strings.TrimSuffix(trimBlank(repo), ".git")
	if !isValidRepoPart(owner) || !isValidRepoPart(repo) {
		return repoID{}, false
	}
	if strings.EqualFold(owner, "github.com") {
		return repoID{}, false
	}
	return repoID{owner: owner, repo: repo}, true
}

func isValidRepoPart(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	return validRepoPartPattern.MatchString(s)
}

func isHexCommit(s string) bool {
	return hexCommitPattern.MatchString(trimBlank(s))
}

func (t *codeHostTargets) resolveRepo(r repoID) repoID {
	return t.scope.resolveRepo(r)
}

func (t *codeHostTargets) allowsRepo(r repoID) bool {
	return t.scope.allowsRepo(r)
}

func (t *codeHostTargets) addCandidateRepo(r repoID) {
	r = t.resolveRepo(r)
	if !t.allowsRepo(r) {
		return
	}
	for _, existing := range t.candidateRepos {
		if existing.key() == r.key() {
			return
		}
	}
	t.candidateRepos = append(t.candidateRepos, r)
}

func (t *codeHostTargets) soleRepo() (repoID, bool) {
	if len(t.candidateRepos) == 1 {
		return t.candidateRepos[0], true
	}
	if len(t.candidateRepos) == 0 {
		var distinct []repoID
		for _, r := range t.scope.allowedRepos {
			resolved := t.resolveRepo(r)
			seen := false
			for _, existing := range distinct {
				if existing.key() == resolved.key() {
					seen = true
					break
				}
			}
			if !seen {
				distinct = append(distinct, resolved)
			}
		}
		if len(distinct) == 1 {
			return distinct[0], true
		}
	}
	return repoID{}, false
}

func (t *codeHostTargets) recordOutOfScope(key string) {
	if t.outOfScopeKeys == nil {
		t.outOfScopeKeys = map[string]bool{}
	}
	t.outOfScopeKeys[key] = true
}

func (t *codeHostTargets) addScopedRef(ref repoNumber) {
	if ref.number <= 0 {
		return
	}
	ref.repoID = t.resolveRepo(ref.repoID)
	key := ref.key()
	if !t.allowsRepo(ref.repoID) {
		t.recordOutOfScope("ref:" + key)
		return
	}
	t.addCandidateRepo(ref.repoID)
	for _, existing := range t.refs {
		if existing.key() == key {
			return
		}
	}
	if len(t.refs) >= maxIssuePRRefsPerCase {
		if t.overflowRefKeys == nil {
			t.overflowRefKeys = map[string]bool{}
		}
		t.overflowRefKeys[key] = true
		return
	}
	t.refs = append(t.refs, ref)
}

func (t *codeHostTargets) addScopedCompare(c compareTarget) {
	c.base = trimBlank(c.base)
	c.head = trimBlank(c.head)
	if !isHexCommit(c.base) || !isHexCommit(c.head) {
		return
	}
	c.repoID = t.resolveRepo(c.repoID)
	key := c.key()
	if !t.allowsRepo(c.repoID) {
		t.recordOutOfScope("cmp:" + key)
		return
	}
	t.addCandidateRepo(c.repoID)
	for _, existing := range t.compares {
		if existing.key() == key {
			return
		}
	}
	if len(t.compares) >= maxComparesPerCase {
		if t.overflowCmpKeys == nil {
			t.overflowCmpKeys = map[string]bool{}
		}
		t.overflowCmpKeys[key] = true
		return
	}
	t.compares = append(t.compares, c)
}

func (t *codeHostTargets) addReleaseCommit(r repoID, sha string) {
	sha = trimBlank(sha)
	r = t.resolveRepo(r)
	if !isHexCommit(sha) || !t.allowsRepo(r) {
		return
	}
	for _, existing := range t.releaseCommits {
		if existing.repoID.key() == r.key() && strings.EqualFold(existing.sha, sha) {
			return
		}
	}
	t.releaseCommits = append(t.releaseCommits, releaseCommitTarget{repoID: r, sha: sha})
}

func (t *codeHostTargets) scanRefsAndCompares(text string) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range githubIssueOrPRURLPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
				t.addScopedRef(repoNumber{repoID: r, number: n})
			}
		}
	}
	for _, m := range githubCompareURLPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			t.addScopedCompare(compareTarget{repoID: r, base: m[3], head: m[4]})
		}
	}
	for _, m := range repoNumberRefPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
				t.addScopedRef(repoNumber{repoID: r, number: n})
			}
		}
	}
}

func (t *codeHostTargets) scanQualifiedRefs(text string, fallback repoID) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range qualifiedBareRefPattern.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			t.addScopedRef(repoNumber{repoID: fallback, number: n})
		}
	}
	for _, m := range ghCLIViewRefPattern.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			t.addScopedRef(repoNumber{repoID: fallback, number: n})
		}
	}
}

func (t *codeHostTargets) scanStructuredPRField(raw string, fallback repoID) {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return
	}
	if m := structuredPRNumberPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			t.addScopedRef(repoNumber{repoID: fallback, number: n})
		}
	}
}

func (t *codeHostTargets) scanReleaseText(text string) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range githubCompareURLPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			r = t.resolveRepo(r)
			if t.allowsRepo(r) {
				t.addReleaseCommit(r, m[4])
			}
		}
	}
	if sole, ok := t.soleRepo(); ok {
		for _, m := range mainBuildCommitPattern.FindAllStringSubmatch(text, -1) {
			t.addReleaseCommit(sole, m[1])
		}
	}
}

func (t *codeHostTargets) scanAdditionalText(text string) {
	if trimBlank(text) == "" {
		return
	}
	t.scanRefsAndCompares(text)
	if sole, ok := t.soleRepo(); ok {
		t.scanQualifiedRefs(text, sole)
	}
}

func (t *codeHostTargets) recordRepoField(rawSlug string) {
	if r, ok := parseRepoSlug(rawSlug); ok {
		r = t.resolveRepo(r)
		if t.allowsRepo(r) {
			t.addCandidateRepo(r)
		} else {
			t.recordOutOfScope("repo:" + r.key())
		}
	}
}

func snapshotCodeHostTargets(scope codeHostScope, it *itemState, sl *sliceState, slicesByID map[string]*sliceState, propSlices []sliceSpecPayload, rawQuestion string, unredactedEvidence []format.Evidence) codeHostTargets {
	targets := codeHostTargets{
		scope: scope,
	}
	if it != nil {
		targets.scanRefsAndCompares(it.ref)
		for _, prRef := range it.prs {
			targets.scanRefsAndCompares(prRef)
		}
		for _, sid := range it.sliceIDs {
			child := slicesByID[sid]
			if child == nil {
				continue
			}
			targets.recordRepoField(child.repo)
			if child.review != nil {
				if r, ok := parseRepoSlug(child.review.repo); ok && child.review.number > 0 {
					targets.addScopedRef(repoNumber{repoID: r, number: child.review.number})
				}
			}
		}
	}
	if sl != nil {
		targets.recordRepoField(sl.repo)
		if sl.review != nil {
			if r, ok := parseRepoSlug(sl.review.repo); ok && sl.review.number > 0 {
				targets.addScopedRef(repoNumber{repoID: r, number: sl.review.number})
			}
		}
	}
	for _, sp := range propSlices {
		targets.recordRepoField(sp.Repo)
	}

	var freeTexts []string
	if trimBlank(rawQuestion) != "" {
		freeTexts = append(freeTexts, rawQuestion)
	}
	for _, ev := range unredactedEvidence {
		if ev.ID == EvidenceRelatedItems {
			continue
		}
		freeTexts = append(freeTexts, ev.Ref, ev.Summary)
	}
	for _, txt := range freeTexts {
		targets.scanRefsAndCompares(txt)
	}
	if sole, ok := targets.soleRepo(); ok {
		if it != nil {
			for _, prRef := range it.prs {
				targets.scanStructuredPRField(prRef, sole)
			}
		}
		for _, txt := range freeTexts {
			targets.scanQualifiedRefs(txt, sole)
		}
	}

	if it != nil {
		if it.deploy != nil && it.deploy.hasReport {
			if b := trimBlank(it.deploy.result.Build); b != "" {
				targets.scanReleaseText(b)
			}
		}
		if it.release != nil && it.release.hasReport {
			targets.scanReleaseText(it.release.summary)
			targets.scanReleaseText(it.release.evidence)
		}
	}
	return targets
}

type ghPullResponse struct {
	Number         int    `json:"number"`
	Merged         bool   `json:"merged"`
	MergedAt       string `json:"merged_at"`
	MergeCommitSHA string `json:"merge_commit_sha"`
}

type ghIssueCommentResponse struct {
	ID        int64  `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type ghPullReviewResponse struct {
	ID          int64  `json:"id"`
	State       string `json:"state"`
	Body        string `json:"body"`
	CommitID    string `json:"commit_id"`
	SubmittedAt string `json:"submitted_at"`
	UpdatedAt   string `json:"updated_at"`
}

type ghPullReviewCommentResponse struct {
	ID                  int64  `json:"id"`
	PullRequestReviewID *int64 `json:"pull_request_review_id"`
	Path                string `json:"path"`
	Line                *int   `json:"line"`
	OriginalLine        *int   `json:"original_line"`
	CommitID            string `json:"commit_id"`
	Body                string `json:"body"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

type ghCompareResponse struct {
	Status   *string `json:"status"`
	AheadBy  *int    `json:"ahead_by"`
	BehindBy *int    `json:"behind_by"`
}

type cachedRepoNumberData struct {
	found                  bool
	notFound               bool
	isPR                   bool
	pr                     ghPullResponse
	issueComments          []ghIssueCommentResponse
	issueCommentsTruncated bool
	reviews                []ghPullReviewResponse
	reviewsTruncated       bool
	diffComments           []ghPullReviewCommentResponse
	diffCommentsTruncated  bool
	unavailableGaps        []string
}

type cachedCompareData struct {
	found          bool
	notFound       bool
	unavailableGap string
	compare        ghCompareResponse
}

type caseCodeHostStats struct {
	notFound    int
	unavailable int
	outOfScope  int
	capped      int
}

type codeHostFetcher struct {
	baseURL        *url.URL
	token          string
	scope          codeHostScope
	requestTimeout time.Duration
	totalTimeout   time.Duration
	client         *http.Client
	refs           map[string]cachedRepoNumberData
	cmp            map[string]cachedCompareData
}

func newCodeHostFetcher(opts CodeHostOptions) (*codeHostFetcher, error) {
	rawURL := trimBlank(opts.BaseURL)
	if rawURL == "" {
		rawURL = DefaultGitHubAPIURL
	}
	token := trimBlank(opts.Token)
	if hasHeaderControl(token) {
		return nil, errors.New("code host API token contains invalid control characters")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("invalid code host base URL")
	}
	if parsed.User != nil {
		return nil, errors.New("code host base URL must not embed credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("code host base URL must not carry query parameters or a fragment")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, errors.New("code host base URL must include a host")
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if !opts.AllowInsecureHTTP && !isLoopbackHost(host) {
			return nil, errors.New("refusing cleartext http code host URL for non-loopback host")
		}
	default:
		return nil, errors.New("unsupported code host URL scheme; use https (or http for loopback)")
	}

	if len(opts.AllowedRepos) == 0 {
		return nil, errors.New("at least one allowed repository (owner/repo) is required when code host enrichment is enabled")
	}
	allowedByKey, allowedList, err := parseAllowedRepos(opts.AllowedRepos)
	if err != nil {
		return nil, err
	}
	aliases, err := parseRepoAliases(opts.RepoAliases, allowedByKey)
	if err != nil {
		return nil, err
	}

	reqTimeout := opts.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = DefaultCodeHostRequestTimeout
	}
	totTimeout := opts.TotalTimeout
	if totTimeout <= 0 {
		totTimeout = DefaultCodeHostTotalTimeout
	}

	var client http.Client
	if opts.Client != nil {
		client = *opts.Client
	} else {
		client.Timeout = reqTimeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &codeHostFetcher{
		baseURL: parsed,
		token:   token,
		scope: codeHostScope{
			allowedRepos: allowedList,
			allowedByKey: allowedByKey,
			aliases:      aliases,
		},
		requestTimeout: reqTimeout,
		totalTimeout:   totTimeout,
		client:         &client,
		refs:           map[string]cachedRepoNumberData{},
		cmp:            map[string]cachedCompareData{},
	}, nil
}

func (f *codeHostFetcher) isRepoPermitted(r repoID) bool {
	return f.scope.allowsRepo(r)
}

type fetchJSONResult struct {
	found       bool
	notFound    bool
	hasNextLink bool
	unavailable string
}

func hasNextPageLink(linkHeader string) bool {
	for _, part := range strings.Split(linkHeader, ",") {
		if strings.Contains(part, `rel="next"`) {
			return true
		}
	}
	return false
}

func (f *codeHostFetcher) getJSON(ctx context.Context, query url.Values, dst any, segments ...string) (fetchJSONResult, error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fetchJSONResult{}, errors.New("code host request cancelled")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fetchJSONResult{unavailable: "request deadline exceeded"}, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, f.requestTimeout)
	defer cancel()

	escaped := make([]string, len(segments))
	for i, seg := range segments {
		escaped[i] = url.PathEscape(seg)
	}
	endpoint := f.baseURL.JoinPath(escaped...)
	if len(query) > 0 {
		endpoint.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fetchJSONResult{}, errors.New("build code host request failed")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return fetchJSONResult{}, errors.New("code host request cancelled")
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fetchJSONResult{unavailable: "request timed out"}, nil
		}
		return fetchJSONResult{unavailable: "transport failure"}, nil
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxCodeHostResponseBytes+1))
	closeErr := resp.Body.Close()
	if readErr != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return fetchJSONResult{}, errors.New("code host request cancelled")
		}
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fetchJSONResult{unavailable: "request timed out"}, nil
		}
		return fetchJSONResult{unavailable: "response read failure"}, nil
	}
	if closeErr != nil {
		return fetchJSONResult{unavailable: "response close failure"}, nil
	}
	if len(body) > MaxCodeHostResponseBytes {
		return fetchJSONResult{unavailable: fmt.Sprintf("response exceeded %d byte limit", MaxCodeHostResponseBytes)}, nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return fetchJSONResult{}, errors.New("code host API rejected credentials (HTTP 401)")
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fetchJSONResult{unavailable: fmt.Sprintf("redirect refused (HTTP %d)", resp.StatusCode)}, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return fetchJSONResult{notFound: true}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return fetchJSONResult{unavailable: fmt.Sprintf("HTTP %d", resp.StatusCode)}, nil
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return fetchJSONResult{unavailable: "empty JSON response"}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return fetchJSONResult{unavailable: "malformed JSON response"}, nil
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fetchJSONResult{unavailable: "trailing JSON data"}, nil
	}
	return fetchJSONResult{
		found:       true,
		hasNextLink: hasNextPageLink(resp.Header.Get("Link")),
	}, nil
}

func fetchPaginated[T any](ctx context.Context, f *codeHostFetcher, segments ...string) ([]T, fetchJSONResult, bool, error) {
	var all []T
	var firstRes fetchJSONResult
	for page := 1; page <= maxCodeHostPages; page++ {
		q := url.Values{}
		q.Set("per_page", strconv.Itoa(codeHostPageSize))
		q.Set("page", strconv.Itoa(page))
		var chunk []T
		res, err := f.getJSON(ctx, q, &chunk, segments...)
		if err != nil {
			return nil, fetchJSONResult{}, false, err
		}
		if page == 1 {
			firstRes = res
		}
		if res.unavailable != "" {
			if page == 1 {
				return nil, res, false, nil
			}
			return all, fetchJSONResult{found: true, unavailable: res.unavailable}, false, nil
		}
		if !res.found {
			if page == 1 {
				return nil, res, false, nil
			}
			break
		}
		all = append(all, chunk...)
		if len(chunk) == 0 || (len(chunk) < codeHostPageSize && !res.hasNextLink) {
			break
		}
		if page == maxCodeHostPages && res.hasNextLink {
			return all, fetchJSONResult{found: true}, true, nil
		}
	}
	return all, firstRes, false, nil
}

func (f *codeHostFetcher) loadRepoNumber(ctx context.Context, ref repoNumber) (cachedRepoNumberData, error) {
	key := ref.key()
	if cached, ok := f.refs[key]; ok {
		return cached, nil
	}
	numStr := strconv.Itoa(ref.number)
	var data cachedRepoNumberData

	var pr ghPullResponse
	prRes, err := f.getJSON(ctx, nil, &pr, "repos", ref.owner, ref.repo, "pulls", numStr)
	if err != nil {
		return cachedRepoNumberData{}, err
	}
	if prRes.unavailable != "" {
		data.unavailableGaps = append(data.unavailableGaps, fmt.Sprintf("%s#%d pull request metadata unavailable (%s)", ref.slug(), ref.number, prRes.unavailable))
	} else if prRes.found {
		data.found = true
		data.isPR = true
		data.pr = pr
	}

	issueComments, commentsRes, commentsTruncated, err := fetchPaginated[ghIssueCommentResponse](ctx, f, "repos", ref.owner, ref.repo, "issues", numStr, "comments")
	if err != nil {
		return cachedRepoNumberData{}, err
	}
	if commentsRes.unavailable != "" {
		data.unavailableGaps = append(data.unavailableGaps, fmt.Sprintf("%s#%d issue comments unavailable (%s)", ref.slug(), ref.number, commentsRes.unavailable))
	}
	if commentsRes.found {
		data.found = true
		data.issueComments = issueComments
		data.issueCommentsTruncated = commentsTruncated
	}

	if prRes.notFound && commentsRes.notFound {
		data.notFound = true
	}

	if data.isPR {
		reviews, reviewsRes, reviewsTruncated, err := fetchPaginated[ghPullReviewResponse](ctx, f, "repos", ref.owner, ref.repo, "pulls", numStr, "reviews")
		if err != nil {
			return cachedRepoNumberData{}, err
		}
		if reviewsRes.unavailable != "" {
			data.unavailableGaps = append(data.unavailableGaps, fmt.Sprintf("%s#%d reviews unavailable (%s)", ref.slug(), ref.number, reviewsRes.unavailable))
		}
		data.reviews = reviews
		data.reviewsTruncated = reviewsTruncated

		diffComments, diffRes, diffTruncated, err := fetchPaginated[ghPullReviewCommentResponse](ctx, f, "repos", ref.owner, ref.repo, "pulls", numStr, "comments")
		if err != nil {
			return cachedRepoNumberData{}, err
		}
		if diffRes.unavailable != "" {
			data.unavailableGaps = append(data.unavailableGaps, fmt.Sprintf("%s#%d review diff comments unavailable (%s)", ref.slug(), ref.number, diffRes.unavailable))
		}
		data.diffComments = diffComments
		data.diffCommentsTruncated = diffTruncated
	}

	f.refs[key] = data
	return data, nil
}

func (f *codeHostFetcher) loadCompare(ctx context.Context, c compareTarget) (cachedCompareData, error) {
	key := c.key()
	if cached, ok := f.cmp[key]; ok {
		return cached, nil
	}
	var resp ghCompareResponse
	res, err := f.getJSON(ctx, nil, &resp, "repos", c.owner, c.repo, "compare", c.base+"..."+c.head)
	if err != nil {
		return cachedCompareData{}, err
	}
	data := cachedCompareData{
		found:          res.found,
		notFound:       res.notFound,
		unavailableGap: res.unavailable,
		compare:        resp,
	}
	f.cmp[key] = data
	return data, nil
}

type codeHostCutoff struct {
	askedAt     string
	secondStart string
}

func (c codeHostCutoff) includes(stamp string) bool {
	return c.permits(stamp, true)
}

func (c codeHostCutoff) permitsMerge(stamp string) bool {
	return c.permits(stamp, false)
}

func (c codeHostCutoff) permits(stamp string, inclusive bool) bool {
	stamp = trimBlank(stamp)
	limit := c.askedAt
	if c.secondStart != "" && !strings.Contains(stamp, ".") {
		limit = c.secondStart
		inclusive = false
	}
	cmp, err := format.CompareRFC3339(stamp, limit)
	return err == nil && (cmp < 0 || inclusive && cmp == 0)
}

func truncateCodeHostBody(raw string) string {
	trimmed := trimBlank(raw)
	if len(trimmed) <= maxCodeHostBodyBytes {
		return trimmed
	}
	cut := maxCodeHostBodyBytes
	for cut > 0 && !utf8.RuneStart(trimmed[cut]) {
		cut--
	}
	return strings.TrimSpace(trimmed[:cut]) + " ... [comment shortened]"
}

func classifyCompareContainment(resp ghCompareResponse) (verdict, status string, ahead, behind int, valid bool) {
	if resp.Status == nil || resp.AheadBy == nil || resp.BehindBy == nil {
		return "", "", 0, 0, false
	}
	status = strings.ToLower(trimBlank(*resp.Status))
	ahead = *resp.AheadBy
	behind = *resp.BehindBy
	if ahead < 0 || behind < 0 {
		return "", "", 0, 0, false
	}
	switch status {
	case "identical":
		if ahead == 0 && behind == 0 {
			return "contains", status, ahead, behind, true
		}
	case "ahead":
		if ahead > 0 && behind == 0 {
			return "contains", status, ahead, behind, true
		}
	case "behind":
		if ahead == 0 && behind > 0 {
			return "does not contain", status, ahead, behind, true
		}
	case "diverged":
		if ahead > 0 && behind > 0 {
			return "does not contain", status, ahead, behind, true
		}
	}
	return "", "", 0, 0, false
}

func (f *codeHostFetcher) buildRoleForCase(ctx context.Context, askedAt string, targets codeHostTargets, redact bool, dig digester) (format.Evidence, caseCodeHostStats, bool, error) {
	var stats caseCodeHostStats
	stats.outOfScope = len(targets.outOfScopeKeys)
	overflowRefs := len(targets.overflowRefKeys)

	askedAt = trimBlank(askedAt)
	if askedAt == "" {
		return format.Evidence{}, stats, false, errors.New("cannot attach as-of code host evidence to a case without asked_at")
	}
	if len(targets.refs) == 0 && len(targets.compares) == 0 && stats.outOfScope == 0 && overflowRefs == 0 && len(targets.overflowCmpKeys) == 0 {
		return format.Evidence{}, stats, false, nil
	}

	asked, err := format.ParseRFC3339DateTime(askedAt)
	if err != nil {
		return format.Evidence{}, stats, false, fmt.Errorf("invalid code host cutoff: %w", err)
	}
	cutoff := codeHostCutoff{askedAt: askedAt}
	if strings.Contains(askedAt, ".") {
		cutoff.secondStart = asked.UTC().Format(time.RFC3339)
	}

	var gapLines []string
	var proseSections []string
	var firstRef string
	type eligibleMerge struct {
		repoID
		sha string
	}
	var preAskMerges []eligibleMerge

	for _, ref := range targets.refs {
		if !f.isRepoPermitted(ref.repoID) {
			stats.outOfScope++
			continue
		}
		data, err := f.loadRepoNumber(ctx, ref)
		if err != nil {
			return format.Evidence{}, stats, false, err
		}
		if len(data.unavailableGaps) > 0 {
			stats.unavailable += len(data.unavailableGaps)
			for _, g := range data.unavailableGaps {
				gapLines = append(gapLines, "Code host gap: "+g)
			}
		}
		if data.notFound {
			stats.notFound++
			if firstRef == "" {
				firstRef = fmt.Sprintf("https://github.com/%s/%s/issues/%d", ref.owner, ref.repo, ref.number)
			}
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: %s#%d not found or inaccessible (HTTP 404)", ref.slug(), ref.number))
			continue
		}
		if !data.found {
			continue
		}

		if data.issueCommentsTruncated {
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: %s#%d issue comments truncated after %d entries; later pre-question comments may be omitted", ref.slug(), ref.number, len(data.issueComments)))
		}
		if data.reviewsTruncated {
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: %s#%d pull request reviews truncated after %d entries; later pre-question reviews may be omitted", ref.slug(), ref.number, len(data.reviews)))
		}
		if data.diffCommentsTruncated {
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: %s#%d review diff comments truncated after %d entries; later pre-question comments may be omitted", ref.slug(), ref.number, len(data.diffComments)))
		}

		var lines []string
		if data.isPR && data.pr.Merged && isHexCommit(data.pr.MergeCommitSHA) && cutoff.permitsMerge(data.pr.MergedAt) {
			sha := trimBlank(data.pr.MergeCommitSHA)
			lines = append(lines, fmt.Sprintf("Merge commit: %s (merged_at=%s)", sha, trimBlank(data.pr.MergedAt)))
			preAskMerges = append(preAskMerges, eligibleMerge{repoID: ref.repoID, sha: sha})
		}

		for _, c := range data.issueComments {
			body := truncateCodeHostBody(c.Body)
			if body == "" || !cutoff.includes(c.CreatedAt) || !cutoff.includes(c.UpdatedAt) {
				continue
			}
			lines = append(lines, fmt.Sprintf("Comment [issuecomment-%d at %s]: %s", c.ID, trimBlank(c.CreatedAt), body))
		}

		if data.isPR {
			reviewsByID := make(map[int64]ghPullReviewResponse, len(data.reviews))
			for _, rv := range data.reviews {
				reviewsByID[rv.ID] = rv
				if !cutoff.includes(rv.SubmittedAt) {
					continue
				}
				state := strings.ToUpper(trimBlank(rv.State))
				if state == "PENDING" {
					continue
				}
				rawBody := trimBlank(rv.Body)
				hasEditTime := trimBlank(rv.UpdatedAt) != ""
				if hasEditTime && !cutoff.includes(rv.UpdatedAt) {
					continue
				}
				if state == "DISMISSED" && !hasEditTime {
					continue
				}
				if rawBody == "" && state == "" {
					continue
				}
				var meta []string
				meta = append(meta, fmt.Sprintf("review-%d", rv.ID))
				if state != "" {
					meta = append(meta, "state="+state)
				}
				if cid := trimBlank(rv.CommitID); cid != "" {
					meta = append(meta, "commit="+cid)
				}
				meta = append(meta, "at "+trimBlank(rv.SubmittedAt))
				if rawBody != "" {
					if hasEditTime {
						lines = append(lines, fmt.Sprintf("Review [%s]: %s", strings.Join(meta, " "), truncateCodeHostBody(rawBody)))
					} else {
						lines = append(lines, fmt.Sprintf("Review [%s]: [summary omitted: review edit timestamp unavailable]", strings.Join(meta, " ")))
					}
				} else {
					lines = append(lines, fmt.Sprintf("Review [%s]", strings.Join(meta, " ")))
				}
			}

			for _, dc := range data.diffComments {
				body := truncateCodeHostBody(dc.Body)
				if body == "" || !cutoff.includes(dc.CreatedAt) || !cutoff.includes(dc.UpdatedAt) {
					continue
				}
				if dc.PullRequestReviewID != nil && *dc.PullRequestReviewID != 0 {
					parent, exists := reviewsByID[*dc.PullRequestReviewID]
					if !exists {
						gapLines = append(gapLines, fmt.Sprintf("Code host gap: %s#%d inline comment discussion_r%d omitted (parent review submission time unverified)", ref.slug(), ref.number, dc.ID))
						continue
					}
					if strings.ToUpper(trimBlank(parent.State)) == "PENDING" || !cutoff.includes(parent.SubmittedAt) {
						continue
					}
				}
				loc := trimBlank(dc.Path)
				lineNum := 0
				if dc.Line != nil && *dc.Line > 0 {
					lineNum = *dc.Line
				} else if dc.OriginalLine != nil && *dc.OriginalLine > 0 {
					lineNum = *dc.OriginalLine
				}
				if loc != "" && lineNum > 0 {
					loc = fmt.Sprintf("%s:%d", loc, lineNum)
				}
				var meta []string
				meta = append(meta, fmt.Sprintf("discussion_r%d", dc.ID))
				if loc != "" {
					meta = append(meta, loc)
				}
				if cid := trimBlank(dc.CommitID); cid != "" {
					meta = append(meta, "commit="+cid)
				}
				meta = append(meta, "at "+trimBlank(dc.CreatedAt))
				lines = append(lines, fmt.Sprintf("Review comment [%s]: %s", strings.Join(meta, " "), body))
			}
		}

		if len(lines) > 0 {
			kindLabel := "Issue"
			urlSegment := "issues"
			if data.isPR {
				kindLabel = "Pull request"
				urlSegment = "pull"
			}
			if firstRef == "" {
				firstRef = fmt.Sprintf("https://github.com/%s/%s/%s/%d", ref.owner, ref.repo, urlSegment, ref.number)
			}
			header := fmt.Sprintf("%s %s#%d:", kindLabel, ref.slug(), ref.number)
			proseSections = append(proseSections, header+"\n"+strings.Join(lines, "\n"))
		}
	}

	var compares []compareTarget
	overflowCompares := map[string]bool{}
	for k := range targets.overflowCmpKeys {
		overflowCompares[k] = true
	}
	appendUniqueCompare := func(cand compareTarget) {
		if !f.isRepoPermitted(cand.repoID) {
			stats.outOfScope++
			return
		}
		for _, existing := range compares {
			if existing.repoID.key() != cand.repoID.key() || !strings.EqualFold(existing.head, cand.head) {
				continue
			}
			lb := strings.ToLower(existing.base)
			lc := strings.ToLower(cand.base)
			if lb == lc || strings.HasPrefix(lc, lb) || strings.HasPrefix(lb, lc) {
				return
			}
		}
		if len(compares) >= maxComparesPerCase {
			overflowCompares[cand.key()] = true
			return
		}
		delete(overflowCompares, cand.key())
		compares = append(compares, cand)
	}
	for _, m := range preAskMerges {
		for _, rel := range targets.releaseCommits {
			if m.repoID.key() != rel.repoID.key() {
				continue
			}
			appendUniqueCompare(compareTarget{repoID: m.repoID, base: m.sha, head: rel.sha})
		}
	}
	for _, explicit := range targets.compares {
		appendUniqueCompare(explicit)
	}

	var compareLines []string
	for _, cmpTarget := range compares {
		res, err := f.loadCompare(ctx, cmpTarget)
		if err != nil {
			return format.Evidence{}, stats, false, err
		}
		if res.unavailableGap != "" {
			stats.unavailable++
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: compare %s %s...%s unavailable (%s)", cmpTarget.slug(), cmpTarget.base, cmpTarget.head, res.unavailableGap))
			continue
		}
		if res.notFound {
			stats.notFound++
			if firstRef == "" {
				firstRef = fmt.Sprintf("https://github.com/%s/%s/compare/%s...%s", cmpTarget.owner, cmpTarget.repo, cmpTarget.base, cmpTarget.head)
			}
			gapLines = append(gapLines, fmt.Sprintf("Code host gap: compare %s %s...%s not found or inaccessible (HTTP 404)", cmpTarget.slug(), cmpTarget.base, cmpTarget.head))
			continue
		}
		if !res.found {
			continue
		}
		if firstRef == "" {
			firstRef = fmt.Sprintf("https://github.com/%s/%s/compare/%s...%s", cmpTarget.owner, cmpTarget.repo, cmpTarget.base, cmpTarget.head)
		}
		verdict, status, ahead, behind, valid := classifyCompareContainment(res.compare)
		if !valid {
			compareLines = append(compareLines, fmt.Sprintf(
				"Commit check %s %s...%s: containment unknown (incomplete or inconsistent compare response)",
				cmpTarget.slug(), cmpTarget.base, cmpTarget.head,
			))
			continue
		}
		compareLines = append(compareLines, fmt.Sprintf(
			"Commit check %s %s...%s: %s %s %s (status=%s, ahead_by=%d, behind_by=%d)",
			cmpTarget.slug(), cmpTarget.base, cmpTarget.head, cmpTarget.head, verdict, cmpTarget.base,
			status, ahead, behind,
		))
	}

	stats.capped = overflowRefs + len(overflowCompares)
	if overflowRefs > 0 {
		gapLines = append(gapLines, fmt.Sprintf("Code host gap: %d additional issue/pull request reference(s) omitted after %d-reference per-case limit", overflowRefs, maxIssuePRRefsPerCase))
	}
	if len(overflowCompares) > 0 {
		gapLines = append(gapLines, fmt.Sprintf("Code host gap: %d additional commit comparison(s) omitted after %d-comparison per-case limit", len(overflowCompares), maxComparesPerCase))
	}
	if stats.outOfScope > 0 {
		gapLines = append(gapLines, fmt.Sprintf("Code host gap: %d reference(s) outside allowed repositories skipped", stats.outOfScope))
	}

	var sections []string
	if len(compareLines) > 0 {
		sections = append(sections, strings.Join(compareLines, "\n"))
	}
	if len(gapLines) > 0 {
		sections = append(sections, strings.Join(gapLines, "\n"))
	}
	sections = append(sections, proseSections...)

	if len(sections) == 0 {
		return format.Evidence{}, stats, false, nil
	}
	if firstRef == "" {
		firstRef = "urn:code-host:as-of"
	}
	ev, ok := finalizeEvidenceRole(EvidenceCodeHost, "Code host context", firstRef, strings.Join(sections, "\n\n"), redact, dig)
	return ev, stats, ok, nil
}
