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
	"slices"
	"strconv"
	"strings"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	EvidenceCodeHost           = "code-host"
	DefaultGitHubAPIURL        = "https://api.github.com"
	DefaultGitHubTokenVariable = "GITHUB_TOKEN"
	MaxCodeHostResponseBytes   = 8 << 20

	maxCodeHostPages      = 10
	codeHostPageSize      = 100
	maxIssuePRRefsPerCase = 16
	maxComparesPerCase    = 16
)

var (
	githubIssueOrPRURLPattern = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/(?:issues|pull)/([1-9][0-9]{0,8})\b`)
	githubCompareURLPattern   = regexp.MustCompile(`https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/compare/([0-9a-fA-F]{7,40})\.\.\.?([0-9a-fA-F]{7,40})\b`)
	repoNumberRefPattern      = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./-])([A-Za-z0-9][A-Za-z0-9_.-]{0,99})/([A-Za-z0-9][A-Za-z0-9_.-]{0,99})#([1-9][0-9]{0,8})\b`)
	bareNumberRefPattern      = regexp.MustCompile(`(?:^|[^A-Za-z0-9_&/])#([1-9][0-9]{0,6})\b`)
	ghCLIViewRefPattern       = regexp.MustCompile(`\bgh\s+(?:issue|pr)\s+view\s+([1-9][0-9]{0,6})\b`)
	mainBuildCommitPattern    = regexp.MustCompile(`\bmain-([0-9a-fA-F]{7,40})\b`)
	validRepoPartPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	hexCommitPattern          = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
)

type CodeHostOptions struct {
	Enabled           bool
	BaseURL           string
	Token             string
	AllowInsecureHTTP bool
	Client            *http.Client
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

type codeHostTargets struct {
	knownRepos     []repoID
	refs           []repoNumber
	compares       []compareTarget
	releaseCommits []releaseCommitTarget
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

func (t *codeHostTargets) addKnownRepo(r repoID) {
	for _, existing := range t.knownRepos {
		if existing.key() == r.key() {
			return
		}
	}
	t.knownRepos = append(t.knownRepos, r)
}

func (t *codeHostTargets) soleRepo() (repoID, bool) {
	if len(t.knownRepos) != 1 {
		return repoID{}, false
	}
	return t.knownRepos[0], true
}

func (t *codeHostTargets) addRef(ref repoNumber) {
	if ref.number <= 0 || len(t.refs) >= maxIssuePRRefsPerCase {
		return
	}
	t.addKnownRepo(ref.repoID)
	for _, existing := range t.refs {
		if existing.key() == ref.key() {
			return
		}
	}
	t.refs = append(t.refs, ref)
}

func (t *codeHostTargets) addCompare(c compareTarget) {
	c.base = trimBlank(c.base)
	c.head = trimBlank(c.head)
	if !isHexCommit(c.base) || !isHexCommit(c.head) || len(t.compares) >= maxComparesPerCase {
		return
	}
	t.addKnownRepo(c.repoID)
	t.addReleaseCommit(c.repoID, c.head)
	for _, existing := range t.compares {
		if existing.key() == c.key() {
			return
		}
	}
	t.compares = append(t.compares, c)
}

func (t *codeHostTargets) addReleaseCommit(r repoID, sha string) {
	sha = trimBlank(sha)
	if !isHexCommit(sha) {
		return
	}
	for _, existing := range t.releaseCommits {
		if existing.repoID.key() == r.key() && strings.EqualFold(existing.sha, sha) {
			return
		}
	}
	t.releaseCommits = append(t.releaseCommits, releaseCommitTarget{repoID: r, sha: sha})
}

func (t *codeHostTargets) scanExplicitRefs(text string) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range githubIssueOrPRURLPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
				t.addRef(repoNumber{repoID: r, number: n})
			}
		}
	}
	for _, m := range githubCompareURLPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			t.addCompare(compareTarget{repoID: r, base: m[3], head: m[4]})
		}
	}
	for _, m := range repoNumberRefPattern.FindAllStringSubmatch(text, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			if n, err := strconv.Atoi(m[3]); err == nil && n > 0 {
				t.addRef(repoNumber{repoID: r, number: n})
			}
		}
	}
}

func (t *codeHostTargets) scanBareRefs(text string, fallback repoID) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range bareNumberRefPattern.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			t.addRef(repoNumber{repoID: fallback, number: n})
		}
	}
	for _, m := range ghCLIViewRefPattern.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			t.addRef(repoNumber{repoID: fallback, number: n})
		}
	}
}

func (t *codeHostTargets) scanReleaseCommits(text string, fallback repoID) {
	if trimBlank(text) == "" {
		return
	}
	for _, m := range mainBuildCommitPattern.FindAllStringSubmatch(text, -1) {
		t.addReleaseCommit(fallback, m[1])
	}
}

func (t *codeHostTargets) scanAdditionalText(text string) {
	if trimBlank(text) == "" {
		return
	}
	t.scanExplicitRefs(text)
	if sole, ok := t.soleRepo(); ok {
		t.scanBareRefs(text, sole)
		t.scanReleaseCommits(text, sole)
	}
}

func snapshotCodeHostTargets(it *itemState, sl *sliceState, slicesByID map[string]*sliceState, propSlices []sliceSpecPayload, rawQuestion string, unredactedEvidence []format.Evidence) codeHostTargets {
	var targets codeHostTargets
	var texts []string
	var releaseTexts []string

	if trimBlank(rawQuestion) != "" {
		texts = append(texts, rawQuestion)
		releaseTexts = append(releaseTexts, rawQuestion)
	}
	if it != nil {
		if trimBlank(it.ref) != "" {
			texts = append(texts, it.ref)
		}
		texts = append(texts, it.prs...)
		for _, sid := range it.sliceIDs {
			child := slicesByID[sid]
			if child == nil {
				continue
			}
			if r, ok := parseRepoSlug(child.repo); ok {
				targets.addKnownRepo(r)
			}
			if child.review != nil {
				if r, ok := parseRepoSlug(child.review.repo); ok && child.review.number > 0 {
					targets.addRef(repoNumber{repoID: r, number: child.review.number})
				}
			}
		}
		if it.deploy != nil && it.deploy.hasReport {
			b := trimBlank(it.deploy.result.Build)
			if b != "" {
				releaseTexts = append(releaseTexts, b)
			}
		}
		if it.release != nil && it.release.hasReport {
			releaseTexts = append(releaseTexts, it.release.summary, it.release.evidence)
		}
	}
	if sl != nil {
		if r, ok := parseRepoSlug(sl.repo); ok {
			targets.addKnownRepo(r)
		}
		if sl.review != nil {
			if r, ok := parseRepoSlug(sl.review.repo); ok && sl.review.number > 0 {
				targets.addRef(repoNumber{repoID: r, number: sl.review.number})
			}
		}
	}
	for _, sp := range propSlices {
		if r, ok := parseRepoSlug(sp.Repo); ok {
			targets.addKnownRepo(r)
		}
	}
	for _, ev := range unredactedEvidence {
		texts = append(texts, ev.Ref, ev.Summary)
		if ev.ID == EvidenceRelease || ev.ID == EvidenceDeploy {
			releaseTexts = append(releaseTexts, ev.Summary)
		}
	}

	for _, txt := range texts {
		targets.scanExplicitRefs(txt)
	}
	if sole, ok := targets.soleRepo(); ok {
		for _, txt := range texts {
			targets.scanBareRefs(txt, sole)
		}
		for _, rtxt := range releaseTexts {
			targets.scanReleaseCommits(rtxt, sole)
		}
		if it != nil && it.deploy != nil && it.deploy.hasReport && isHexCommit(it.deploy.result.Build) {
			targets.addReleaseCommit(sole, it.deploy.result.Build)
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
	ID           int64  `json:"id"`
	Path         string `json:"path"`
	Line         *int   `json:"line"`
	OriginalLine *int   `json:"original_line"`
	CommitID     string `json:"commit_id"`
	Body         string `json:"body"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type ghCompareResponse struct {
	Status   string `json:"status"`
	AheadBy  int    `json:"ahead_by"`
	BehindBy int    `json:"behind_by"`
}

type cachedRepoNumberData struct {
	found         bool
	isPR          bool
	pr            ghPullResponse
	issueComments []ghIssueCommentResponse
	reviews       []ghPullReviewResponse
	diffComments  []ghPullReviewCommentResponse
}

type cachedCompareData struct {
	found   bool
	compare ghCompareResponse
}

type codeHostFetcher struct {
	baseURL *url.URL
	token   string
	client  *http.Client
	refs    map[string]cachedRepoNumberData
	cmp     map[string]cachedCompareData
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
			return nil, fmt.Errorf("refusing cleartext http code host URL for non-loopback host %q", host)
		}
	default:
		return nil, fmt.Errorf("unsupported code host URL scheme %q; use https (or http for loopback)", parsed.Scheme)
	}

	var client http.Client
	if opts.Client != nil {
		client = *opts.Client
	} else {
		client.Timeout = defaultHTTPTimeout
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("refusing HTTP redirect from code host API")
	}
	return &codeHostFetcher{
		baseURL: parsed,
		token:   token,
		client:  &client,
		refs:    map[string]cachedRepoNumberData{},
		cmp:     map[string]cachedCompareData{},
	}, nil
}

func (f *codeHostFetcher) getJSON(ctx context.Context, query url.Values, dst any, segments ...string) (bool, error) {
	escaped := make([]string, len(segments))
	for i, seg := range segments {
		escaped[i] = url.PathEscape(seg)
	}
	endpoint := f.baseURL.JoinPath(escaped...)
	if len(query) > 0 {
		endpoint.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return false, fmt.Errorf("build code host request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("request code host API: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxCodeHostResponseBytes+1))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return false, fmt.Errorf("read code host response: %w", readErr)
	}
	if closeErr != nil {
		return false, fmt.Errorf("close code host response: %w", closeErr)
	}
	if len(body) > MaxCodeHostResponseBytes {
		return false, fmt.Errorf("code host response exceeds %d byte limit", MaxCodeHostResponseBytes)
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("code host API %s returned HTTP %d", endpoint.Path, resp.StatusCode)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return false, fmt.Errorf("empty JSON response from code host API %s", endpoint.Path)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return false, fmt.Errorf("decode code host response %s: %w", endpoint.Path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("unexpected trailing JSON data from code host API %s", endpoint.Path)
	}
	return true, nil
}

func fetchPaginated[T any](ctx context.Context, f *codeHostFetcher, segments ...string) ([]T, bool, error) {
	var all []T
	for page := 1; page <= maxCodeHostPages; page++ {
		q := url.Values{}
		q.Set("per_page", strconv.Itoa(codeHostPageSize))
		q.Set("page", strconv.Itoa(page))
		var chunk []T
		found, err := f.getJSON(ctx, q, &chunk, segments...)
		if err != nil {
			return nil, false, err
		}
		if !found {
			if page == 1 {
				return nil, false, nil
			}
			break
		}
		all = append(all, chunk...)
		if len(chunk) < codeHostPageSize {
			break
		}
	}
	return all, true, nil
}

func (f *codeHostFetcher) loadRepoNumber(ctx context.Context, ref repoNumber) (cachedRepoNumberData, error) {
	key := ref.key()
	if cached, ok := f.refs[key]; ok {
		return cached, nil
	}
	numStr := strconv.Itoa(ref.number)
	var data cachedRepoNumberData

	var pr ghPullResponse
	isPR, err := f.getJSON(ctx, nil, &pr, "repos", ref.owner, ref.repo, "pulls", numStr)
	if err != nil {
		return cachedRepoNumberData{}, err
	}
	if isPR {
		data.found = true
		data.isPR = true
		data.pr = pr
	}

	issueComments, commentsFound, err := fetchPaginated[ghIssueCommentResponse](ctx, f, "repos", ref.owner, ref.repo, "issues", numStr, "comments")
	if err != nil {
		return cachedRepoNumberData{}, err
	}
	if commentsFound {
		data.found = true
		data.issueComments = issueComments
	}

	if isPR {
		reviews, _, err := fetchPaginated[ghPullReviewResponse](ctx, f, "repos", ref.owner, ref.repo, "pulls", numStr, "reviews")
		if err != nil {
			return cachedRepoNumberData{}, err
		}
		data.reviews = reviews

		diffComments, _, err := fetchPaginated[ghPullReviewCommentResponse](ctx, f, "repos", ref.owner, ref.repo, "pulls", numStr, "comments")
		if err != nil {
			return cachedRepoNumberData{}, err
		}
		data.diffComments = diffComments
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
	found, err := f.getJSON(ctx, nil, &resp, "repos", c.owner, c.repo, "compare", c.base+"..."+c.head)
	if err != nil {
		return cachedCompareData{}, err
	}
	data := cachedCompareData{found: found, compare: resp}
	f.cmp[key] = data
	return data, nil
}

func isCreatedAsOf(createdAt, askedAt string) bool {
	c := trimBlank(createdAt)
	if c == "" {
		return false
	}
	cmp, err := format.CompareRFC3339(c, askedAt)
	return err == nil && cmp <= 0
}

func isUneditedAfter(updatedAt, askedAt string) bool {
	u := trimBlank(updatedAt)
	if u == "" {
		return true
	}
	cmp, err := format.CompareRFC3339(u, askedAt)
	return err == nil && cmp <= 0
}

func isMergedBefore(mergedAt, askedAt string) bool {
	m := trimBlank(mergedAt)
	if m == "" {
		return false
	}
	cmp, err := format.CompareRFC3339(m, askedAt)
	return err == nil && cmp < 0
}

func (f *codeHostFetcher) buildRoleForCase(ctx context.Context, askedAt string, targets codeHostTargets, redact bool, dig digester) (format.Evidence, bool, error) {
	askedAt = trimBlank(askedAt)
	if askedAt == "" {
		return format.Evidence{}, false, errors.New("cannot attach as-of code host evidence to a case without asked_at")
	}
	if len(targets.refs) == 0 && len(targets.compares) == 0 {
		return format.Evidence{}, false, nil
	}

	var sections []string
	var firstRef string
	type eligibleMerge struct {
		repoID
		sha string
	}
	var preAskMerges []eligibleMerge

	for _, ref := range targets.refs {
		data, err := f.loadRepoNumber(ctx, ref)
		if err != nil {
			return format.Evidence{}, false, err
		}
		if !data.found {
			continue
		}

		var lines []string
		if data.isPR && data.pr.Merged && isHexCommit(data.pr.MergeCommitSHA) && isMergedBefore(data.pr.MergedAt, askedAt) {
			sha := trimBlank(data.pr.MergeCommitSHA)
			lines = append(lines, fmt.Sprintf("Merge commit: %s (merged_at=%s)", sha, trimBlank(data.pr.MergedAt)))
			preAskMerges = append(preAskMerges, eligibleMerge{repoID: ref.repoID, sha: sha})
		}

		for _, c := range data.issueComments {
			body := trimBlank(c.Body)
			if body == "" || !isCreatedAsOf(c.CreatedAt, askedAt) || !isUneditedAfter(c.UpdatedAt, askedAt) {
				continue
			}
			lines = append(lines, fmt.Sprintf("Comment [issuecomment-%d at %s]: %s", c.ID, trimBlank(c.CreatedAt), body))
		}

		if data.isPR {
			for _, rv := range data.reviews {
				if !isCreatedAsOf(rv.SubmittedAt, askedAt) || !isUneditedAfter(rv.UpdatedAt, askedAt) {
					continue
				}
				body := trimBlank(rv.Body)
				state := strings.ToUpper(trimBlank(rv.State))
				if state == "PENDING" {
					continue
				}
				if state == "DISMISSED" && trimBlank(rv.UpdatedAt) == "" {
					if body == "" {
						continue
					}
					state = ""
				}
				if body == "" && state == "" {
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
				if body != "" {
					lines = append(lines, fmt.Sprintf("Review [%s]: %s", strings.Join(meta, " "), body))
				} else {
					lines = append(lines, fmt.Sprintf("Review [%s]", strings.Join(meta, " ")))
				}
			}

			for _, dc := range data.diffComments {
				body := trimBlank(dc.Body)
				if body == "" || !isCreatedAsOf(dc.CreatedAt, askedAt) || !isUneditedAfter(dc.UpdatedAt, askedAt) {
					continue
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
			sections = append(sections, header+"\n"+strings.Join(lines, "\n"))
		}
	}

	compares := slices.Clone(targets.compares)
	for _, m := range preAskMerges {
		for _, rel := range targets.releaseCommits {
			if m.repoID.key() != rel.repoID.key() || len(compares) >= maxComparesPerCase {
				continue
			}
			alreadyCovered := false
			for _, existing := range compares {
				if existing.repoID.key() != m.repoID.key() || !strings.EqualFold(existing.head, rel.sha) {
					continue
				}
				lb := strings.ToLower(existing.base)
				lm := strings.ToLower(m.sha)
				if strings.HasPrefix(lm, lb) || strings.HasPrefix(lb, lm) {
					alreadyCovered = true
					break
				}
			}
			if !alreadyCovered {
				compares = append(compares, compareTarget{repoID: m.repoID, base: m.sha, head: rel.sha})
			}
		}
	}

	var compareLines []string
	for _, cmpTarget := range compares {
		res, err := f.loadCompare(ctx, cmpTarget)
		if err != nil {
			return format.Evidence{}, false, err
		}
		if !res.found {
			continue
		}
		status := strings.ToLower(trimBlank(res.compare.Status))
		contains := (status == "ahead" || status == "identical") && res.compare.BehindBy == 0
		verdict := "does not contain"
		if contains {
			verdict = "contains"
		}
		if firstRef == "" {
			firstRef = fmt.Sprintf("https://github.com/%s/%s/compare/%s...%s", cmpTarget.owner, cmpTarget.repo, cmpTarget.base, cmpTarget.head)
		}
		compareLines = append(compareLines, fmt.Sprintf(
			"Commit check %s %s...%s: %s %s %s (status=%s, ahead_by=%d, behind_by=%d)",
			cmpTarget.slug(), cmpTarget.base, cmpTarget.head, cmpTarget.head, verdict, cmpTarget.base,
			status, res.compare.AheadBy, res.compare.BehindBy,
		))
	}
	if len(compareLines) > 0 {
		sections = append(sections, strings.Join(compareLines, "\n"))
	}

	if len(sections) == 0 {
		return format.Evidence{}, false, nil
	}
	if firstRef == "" {
		firstRef = "urn:code-host:as-of"
	}
	ev, ok := finalizeEvidenceRole(EvidenceCodeHost, "Code host context", firstRef, strings.Join(sections, "\n\n"), redact, dig)
	return ev, ok, nil
}
