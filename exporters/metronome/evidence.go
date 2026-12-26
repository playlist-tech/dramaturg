package metronome

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	EvidenceItem       = "item"
	EvidenceTierPolicy = "tier-policy"
	EvidenceRefinement = "refinement"
	EvidenceProposal   = "proposal"
	EvidencePlan       = "plan"
	EvidenceSlice      = "slice"
	EvidenceReview     = "review"
	EvidenceDeploy     = "deploy"
	EvidenceRelease    = "release"
	EvidenceHistory    = "history"

	maxEvidenceSummaryBytes = 64 << 10
)

type workstreamState struct {
	name                    string
	lastSeq                 int64
	ownStages               bool
	stages                  []string
	stageSkips              []stageSkipPayload
	ownPlanGate             bool
	planGateApproval        string
	planGateHumanFromTier   int
	ownRefineConfirm        bool
	refineConfirmAbove      int
	ownRankConfirm          bool
	rankConfirmAbove        int
	ownMergeAutoTiers       bool
	mergeAutoTiers          []int
	ownReleaseClaimTiers    bool
	releaseClaimTiers       string
	ownReleaseDeploy        bool
	releaseDeploy           bool
	ownReleaseRetryLimit    bool
	releaseDeployRetryLimit int
	structuredRepos         []repoID
}

func (ws *workstreamState) addStructuredRepo(r repoID) {
	for _, existing := range ws.structuredRepos {
		if existing.key() == r.key() {
			return
		}
	}
	ws.structuredRepos = append(ws.structuredRepos, r)
}

func (ws *workstreamState) addStructuredRefText(raw string) {
	if trimBlank(raw) == "" {
		return
	}
	for _, m := range githubIssueOrPRURLPattern.FindAllStringSubmatch(raw, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			ws.addStructuredRepo(r)
		}
	}
	for _, m := range repoNumberRefPattern.FindAllStringSubmatch(raw, -1) {
		if r, ok := normalizeRepoID(m[1], m[2]); ok {
			ws.addStructuredRepo(r)
		}
	}
}

func newWorkstreamState(name string) *workstreamState {
	return &workstreamState{
		name:               name,
		stages:             []string{"plan", "execute", "review", "release"},
		refineConfirmAbove: 1,
		rankConfirmAbove:   1,
	}
}

type stageSkipPayload struct {
	Stage    string `json:"stage"`
	MaxTier  *int   `json:"max_tier"`
	Label    string `json:"label"`
	Criteria string `json:"criteria"`
}

func (r stageSkipPayload) summary() string {
	var conds []string
	if r.MaxTier != nil {
		conds = append(conds, fmt.Sprintf("max_tier<=%d", *r.MaxTier))
	}
	if lbl := trimBlank(r.Label); lbl != "" {
		conds = append(conds, "label="+lbl)
	}
	if c := trimBlank(r.Criteria); c != "" {
		conds = append(conds, "criteria="+c)
	}
	if len(conds) == 0 {
		return trimBlank(r.Stage)
	}
	return fmt.Sprintf("%s (%s)", trimBlank(r.Stage), strings.Join(conds, ", "))
}

type rolloutPayload struct {
	Flag        string   `json:"flag"`
	Audiences   []string `json:"audiences"`
	HealthCheck string   `json:"health_check"`
	Observation string   `json:"observation"`
	Rollback    string   `json:"rollback"`
}

type refinementState struct {
	seq      int64
	runID    string
	flagID   string
	outcome  string
	reason   string
	tier     *int
	criteria []string
	evidence []string
	status   string
}

type approvedDecisionState struct {
	question   string
	options    []string
	assumed    string
	answer     string
	overridden bool
	affects    []int
}

type runState struct {
	id           string
	stage        string
	itemID       string
	sliceID      string
	lastNote     string
	closed       bool
	closedReason string
	closedNote   string
	giveUpReason string
	actNext      string
}

type reviewCommentPayload struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Outdated bool   `json:"outdated"`
	Text     string `json:"text"`
}

type failingChecksPayload struct {
	Checks    []string `json:"checks"`
	Signature string   `json:"signature"`
}

type sliceReviewState struct {
	lastSeq           int64
	repo              string
	number            int
	headSHA           string
	status            string
	readyForReview    bool
	checksRecorded    bool
	checksGreen       bool
	checksDetail      string
	failingChecks     []string
	failingSignature  string
	reviewDecision    string
	approvalCount     int
	approvedSHA       string
	approvedKind      string
	approvalWithdrawn bool
	reworkTrigger     string
	comments          []reviewCommentPayload
	runnerNotes       []reviewCommentPayload
	overflowOmitted   int
	mergeCommit       string
}

type deployFollowUpPayload struct {
	Title  string `json:"title"`
	Intent string `json:"intent"`
}

type deployResultPayload struct {
	Verdict   string                  `json:"verdict"`
	Summary   string                  `json:"summary"`
	Build     string                  `json:"build"`
	Link      string                  `json:"link"`
	Evidence  []string                `json:"evidence"`
	Ask       string                  `json:"ask"`
	FollowUps []deployFollowUpPayload `json:"follow_ups"`
}

type itemDeployState struct {
	lastSeq       int64
	started       bool
	hasReport     bool
	result        deployResultPayload
	failedRepeats int
	recordedDone  bool
	fixForwards   int
	reverts       int
}

type itemReleaseState struct {
	lastSeq       int64
	awaiting      bool
	hasReport     bool
	sliceID       string
	outcome       string
	summary       string
	evidence      string
	reason        string
	done          bool
	fixForwards   int
	plannedStatus string
}

func finalizeEvidenceRole(id, label, ref, summary string, redact bool, dig digester) (format.Evidence, bool) {
	cleanLabel := trimBlank(label)
	cleanRef := trimBlank(ref)
	cleanSummary := truncateUTF8(trimBlank(summary), maxEvidenceSummaryBytes)
	if cleanLabel == "" || cleanRef == "" || cleanSummary == "" {
		return format.Evidence{}, false
	}
	if redact {
		cleanLabel = dig.placeholder("label", cleanLabel)
		cleanRef = dig.redactedRef(cleanRef)
		cleanSummary = dig.placeholder("summary", cleanSummary)
	}
	return format.Evidence{
		ID:      id,
		Label:   cleanLabel,
		Ref:     cleanRef,
		Summary: cleanSummary,
	}, true
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	suffix := fmt.Sprintf("\n[shortened: exceeded %d-byte evidence summary limit]", maxBytes)
	limit := maxBytes - len(suffix)
	if limit <= 0 {
		return s[:maxBytes]
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return trimBlank(s[:cut]) + suffix
}

func buildItemRole(it *itemState, includeItemRun bool, runs map[string]*runState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil {
		return format.Evidence{}, false
	}
	title := trimBlank(it.title)
	label := title
	if label == "" {
		label = "Work item " + dig.safeSlug(it.id)
	}
	ref := trimBlank(it.ref)
	if ref == "" {
		ref = "urn:metronome:item:" + dig.safeSlug(it.id)
	}
	var parts []string
	if title != "" {
		parts = append(parts, "Title: "+title)
	}
	if intent := trimBlank(it.intent); intent != "" {
		parts = append(parts, "Intent: "+intent)
	}
	if details := trimBlank(it.details); details != "" {
		parts = append(parts, "Details: "+details)
	}
	if len(it.criteria) > 0 {
		parts = append(parts, "Acceptance criteria: "+strings.Join(it.criteria, "; "))
	}
	if len(it.labels) > 0 {
		parts = append(parts, "Labels: "+strings.Join(it.labels, ", "))
	}
	if len(it.after) > 0 {
		parts = append(parts, "Depends on items: "+strings.Join(it.after, ", "))
	}
	if len(it.prs) > 0 {
		parts = append(parts, "Linked PRs: "+strings.Join(it.prs, ", "))
	}
	if it.rollout != nil {
		if r := formatRollout(it.rollout); r != "" {
			parts = append(parts, "Rollout: "+r)
		}
	}
	if len(it.skippedStages) > 0 {
		parts = append(parts, "Skipped stages: "+strings.Join(it.skippedStages, "; "))
	}
	if includeItemRun && it.lastRunID != "" {
		if r := runs[it.lastRunID]; r != nil {
			if line := formatRunSummary(r); line != "" {
				parts = append(parts, line)
			}
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "Work item "+dig.safeSlug(it.id))
	}
	return finalizeEvidenceRole(EvidenceItem, label, ref, strings.Join(parts, "\n"), redact, dig)
}

func formatRollout(r *rolloutPayload) string {
	var parts []string
	if f := trimBlank(r.Flag); f != "" {
		parts = append(parts, "flag="+f)
	}
	if aud := cleanList(r.Audiences); len(aud) > 0 {
		parts = append(parts, "audiences="+strings.Join(aud, ","))
	}
	if hc := trimBlank(r.HealthCheck); hc != "" {
		parts = append(parts, "health_check="+hc)
	}
	if obs := trimBlank(r.Observation); obs != "" {
		parts = append(parts, "observation="+obs)
	}
	if rb := trimBlank(r.Rollback); rb != "" {
		parts = append(parts, "rollback="+rb)
	}
	return strings.Join(parts, "; ")
}

type questionStage int

const (
	stageWorkstream questionStage = iota
	stageRefine
	stagePlan
	stageExecute
	stageMerge
	stageDeploy
	stageRelease
)

func buildTierPolicyRole(ws *workstreamState, rawWorkstream string, it *itemState, stage questionStage, redact bool, dig digester) (format.Evidence, bool) {
	if ws == nil {
		ws = newWorkstreamState(rawWorkstream)
	}
	var lines []string
	lines = append(lines, "Risk tiers run 0 (lowest) to 3 (highest); defaulted tiers require explicit confirmation.")
	if it != nil {
		tierLine := fmt.Sprintf("Item predicted tier: %d", it.predictedTier)
		if it.tierDefaulted {
			tierLine += " (defaulted)"
		}
		if it.tierConfirmed {
			tierLine += fmt.Sprintf("; confirmed tier: %d", it.confirmedTier)
		}
		lines = append(lines, tierLine)
	}
	stageLine := "Workstream stages: plan, execute, review, release (built-in default)"
	if ws.ownStages && len(ws.stages) > 0 {
		stageLine = "Workstream stages: " + strings.Join(ws.stages, ", ")
		if len(ws.stageSkips) > 0 {
			skips := make([]string, 0, len(ws.stageSkips))
			for _, sk := range ws.stageSkips {
				skips = append(skips, sk.summary())
			}
			stageLine += " (skip rules: " + strings.Join(skips, "; ") + ")"
		}
	}
	lines = append(lines, stageLine)

	governsPlan := stage == stageWorkstream || stage == stageRefine || stage == stagePlan
	governsMerge := stage == stageWorkstream || stage == stageMerge
	governsRelease := stage == stageWorkstream || stage == stageRelease
	governsDeploy := stage == stageWorkstream || stage == stageDeploy || stage == stageRelease

	var planParts []string
	if ws.ownPlanGate || governsPlan {
		planGate := "unknown (inherited from instance defaults)"
		if ws.ownPlanGate {
			planGate = ws.planGateApproval
			if planGate == "human_from_tier" {
				planGate = fmt.Sprintf("human-from-tier:%d", ws.planGateHumanFromTier)
			} else if planGate == "" {
				planGate = "always"
			}
		}
		planParts = append(planParts, "plan gate: "+planGate)
	}
	if ws.ownRefineConfirm || governsPlan {
		planParts = append(planParts, fmt.Sprintf("refine confirm above tier: %d", ws.refineConfirmAbove))
	}
	if ws.ownRankConfirm || governsPlan {
		planParts = append(planParts, fmt.Sprintf("rank confirm above tier: %d", ws.rankConfirmAbove))
	}
	if len(planParts) > 0 {
		planParts[0] = strings.ToUpper(planParts[0][:1]) + planParts[0][1:]
		lines = append(lines, strings.Join(planParts, "; "))
	}

	var downstream []string
	if ws.ownMergeAutoTiers || governsMerge {
		autoTiers := "unknown (inherited from instance defaults)"
		if ws.ownMergeAutoTiers {
			if len(ws.mergeAutoTiers) == 0 {
				autoTiers = "none"
			} else {
				strs := make([]string, len(ws.mergeAutoTiers))
				for i, t := range ws.mergeAutoTiers {
					strs[i] = strconv.Itoa(t)
				}
				autoTiers = strings.Join(strs, ", ")
			}
		}
		downstream = append(downstream, "auto-merge tiers: "+autoTiers)
	}
	if (ws.ownReleaseClaimTiers && ws.releaseClaimTiers != "") || governsRelease {
		claimTiers := "unknown (inherited from instance defaults)"
		if ws.ownReleaseClaimTiers && ws.releaseClaimTiers != "" {
			claimTiers = ws.releaseClaimTiers
		}
		downstream = append(downstream, "release claim tiers: "+claimTiers)
	}
	if ws.ownReleaseDeploy || governsDeploy {
		deployMode := "unknown (inherited from instance defaults)"
		if ws.ownReleaseDeploy {
			if ws.releaseDeploy {
				if ws.ownReleaseRetryLimit {
					deployMode = fmt.Sprintf("on (retry limit %d)", ws.releaseDeployRetryLimit)
				} else if governsDeploy {
					deployMode = "on (retry limit inherited)"
				} else {
					deployMode = "on"
				}
			} else {
				deployMode = "off"
			}
		}
		downstream = append(downstream, "deploy stage: "+deployMode)
	}
	if len(downstream) > 0 {
		downstream[0] = strings.ToUpper(downstream[0][:1]) + downstream[0][1:]
		lines = append(lines, strings.Join(downstream, "; "))
	}

	wsName := trimBlank(rawWorkstream)
	if wsName == "" {
		wsName = defaultWorkstream
	}
	ref := "urn:metronome:workstream:" + dig.safeSlug(wsName)
	if ws.lastSeq > 0 {
		ref = fmt.Sprintf("urn:metronome:event:%d", ws.lastSeq)
	}
	return finalizeEvidenceRole(EvidenceTierPolicy, "Tier and gate policy", ref, strings.Join(lines, "\n"), redact, dig)
}

func buildRefinementRole(it *itemState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil || it.refinement == nil {
		return format.Evidence{}, false
	}
	ref := it.refinement
	var lines []string
	header := fmt.Sprintf("Outcome: %s (status: %s)", ref.outcome, ref.status)
	if ref.tier != nil {
		header += fmt.Sprintf(", reported tier: %d", *ref.tier)
	}
	lines = append(lines, header)
	if r := trimBlank(ref.reason); r != "" {
		lines = append(lines, "Reason: "+r)
	}
	if len(ref.criteria) > 0 {
		lines = append(lines, "Proposed criteria: "+strings.Join(ref.criteria, "; "))
	}
	if len(ref.evidence) > 0 {
		lines = append(lines, "Evidence links: "+strings.Join(ref.evidence, ", "))
	}
	evRef := fmt.Sprintf("urn:metronome:event:%d", ref.seq)
	return finalizeEvidenceRole(EvidenceRefinement, "Refinement decision", evRef, strings.Join(lines, "\n"), redact, dig)
}

func buildProposalRole(it *itemState, kind string, seq int64, specs []sliceSpecPayload, planDecisions []planDecisionPayload, amendChanges []decisionChangePayload, amendAffected []int, redact bool, dig digester) (format.Evidence, bool) {
	var b strings.Builder
	if it != nil {
		fmt.Fprintf(&b, "Predicted tier: %d", it.predictedTier)
		if it.tierDefaulted {
			b.WriteString(" (defaulted)")
		}
	}
	if kind == "amend" && len(amendAffected) > 0 {
		pos := make([]string, len(amendAffected))
		for i, p := range amendAffected {
			pos[i] = strconv.Itoa(p)
		}
		fmt.Fprintf(&b, "\nAmendment affected slice positions: %s", strings.Join(pos, ", "))
	}
	for _, ch := range amendChanges {
		fmt.Fprintf(&b, "\nChanged decision %d: %q -> %q", ch.Decision, trimBlank(ch.Previous), trimBlank(ch.Answer))
	}
	for i, sl := range specs {
		prefix := fmt.Sprintf("Slice %d", i+1)
		if sl.Replaces > 0 {
			prefix = fmt.Sprintf("Patch slice %d (replaces position %d)", i+1, sl.Replaces)
		}
		fmt.Fprintf(&b, "\n%s: %s", prefix, trimBlank(sl.Title))
		if repo := trimBlank(sl.Repo); repo != "" {
			fmt.Fprintf(&b, " [%s]", repo)
		}
		if len(sl.After) > 0 {
			after := make([]string, len(sl.After))
			for j, a := range sl.After {
				after[j] = strconv.Itoa(a)
			}
			fmt.Fprintf(&b, " (after slices: %s)", strings.Join(after, ", "))
		}
		if deps := cleanList(sl.AfterItems); len(deps) > 0 {
			fmt.Fprintf(&b, " (after items: %s)", strings.Join(deps, ", "))
		}
		if sl.Release {
			b.WriteString(" (slice release required)")
		}
		if notes := trimBlank(sl.Notes); notes != "" {
			fmt.Fprintf(&b, " - %s", notes)
		}
		if crit := cleanList(sl.Criteria); len(crit) > 0 {
			fmt.Fprintf(&b, " (criteria: %s)", strings.Join(crit, "; "))
		}
	}
	for i, d := range planDecisions {
		fmt.Fprintf(&b, "\nDecision %d: %s", i+1, trimBlank(d.Question))
		if opts := cleanList(d.Options); len(opts) > 0 {
			fmt.Fprintf(&b, " [options: %s]", strings.Join(opts, " | "))
		}
		fmt.Fprintf(&b, " (assumed: %s)", trimBlank(d.Assumed))
		if len(d.Affects) > 0 {
			aff := make([]string, len(d.Affects))
			for j, a := range d.Affects {
				aff[j] = strconv.Itoa(a)
			}
			fmt.Fprintf(&b, " [affects slices: %s]", strings.Join(aff, ", "))
		}
	}
	label := "Proposed plan"
	if kind == "amend" {
		label = "Proposed plan amendment"
	}
	ref := fmt.Sprintf("urn:metronome:event:%d", seq)
	return finalizeEvidenceRole(EvidenceProposal, label, ref, b.String(), redact, dig)
}

func buildApprovedPlanRole(it *itemState, slicesByID map[string]*sliceState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil || !it.hasApprovedPlan || len(it.sliceIDs) == 0 {
		return format.Evidence{}, false
	}
	var lines []string
	label := "Approved plan"
	if it.tierConfirmed {
		lines = append(lines, fmt.Sprintf("Confirmed tier: %d (%d slices)", it.confirmedTier, len(it.sliceIDs)))
	} else {
		label = "Adopted slices"
		tierNote := fmt.Sprintf("predicted tier %d", it.predictedTier)
		if it.tierDefaulted {
			tierNote += " defaulted"
		}
		lines = append(lines, fmt.Sprintf("Tier: unconfirmed (%s; %d slices)", tierNote, len(it.sliceIDs)))
	}
	for i, sid := range it.sliceIDs {
		sl := slicesByID[sid]
		if sl == nil {
			lines = append(lines, fmt.Sprintf("Slice %d (%s)", i+1, sid))
			continue
		}
		status := sl.status
		if status == "" {
			status = "queued"
		}
		line := fmt.Sprintf("Slice %d (%s): %s", i+1, sid, trimBlank(sl.title))
		if repo := trimBlank(sl.repo); repo != "" {
			line += fmt.Sprintf(" [%s]", repo)
		}
		line += fmt.Sprintf(" (status: %s)", status)
		if notes := trimBlank(sl.notes); notes != "" {
			line += " - " + notes
		}
		if len(sl.criteria) > 0 {
			line += " (criteria: " + strings.Join(sl.criteria, "; ") + ")"
		}
		lines = append(lines, line)
	}
	for i, d := range it.approvedDecisions {
		mode := "assumed"
		if d.overridden {
			mode = fmt.Sprintf("overridden from %q", d.assumed)
		}
		lines = append(lines, fmt.Sprintf("Decision %d: %s -> %s (%s)", i+1, d.question, d.answer, mode))
	}
	ref := fmt.Sprintf("urn:metronome:event:%d", it.approvedPlanSeq)
	return finalizeEvidenceRole(EvidencePlan, label, ref, strings.Join(lines, "\n"), redact, dig)
}

func buildSliceRole(sl *sliceState, runs map[string]*runState, redact bool, dig digester) (format.Evidence, bool) {
	if sl == nil {
		return format.Evidence{}, false
	}
	var lines []string
	if title := trimBlank(sl.title); title != "" {
		lines = append(lines, "Title: "+title)
	}
	status := sl.status
	if status == "" {
		status = "queued"
	}
	statusLine := "Status: " + status
	if repo := trimBlank(sl.repo); repo != "" {
		statusLine += "; Repo: " + repo
	}
	if branch := trimBlank(sl.branch); branch != "" {
		statusLine += "; Branch: " + branch
	}
	lines = append(lines, statusLine)
	if notes := trimBlank(sl.notes); notes != "" {
		lines = append(lines, "Notes: "+notes)
	}
	if len(sl.criteria) > 0 {
		lines = append(lines, "Criteria: "+strings.Join(sl.criteria, "; "))
	}
	if sl.parkedHeld {
		lines = append(lines, "Held: slice parked waiting on open ask")
	}
	if reason := trimBlank(sl.droppedReason); reason != "" {
		lines = append(lines, "Dropped reason: "+reason)
	}
	if sl.lastRunID != "" {
		if r := runs[sl.lastRunID]; r != nil {
			if line := formatRunSummary(r); line != "" {
				lines = append(lines, line)
			}
		}
	}
	label := trimBlank(sl.title)
	if label == "" {
		label = "Slice " + dig.safeSlug(sl.id)
	}
	ref := "urn:metronome:slice:" + dig.safeSlug(sl.id)
	return finalizeEvidenceRole(EvidenceSlice, label, ref, strings.Join(lines, "\n"), redact, dig)
}

func formatRunSummary(r *runState) string {
	if r == nil {
		return ""
	}
	var parts []string
	stage := trimBlank(r.stage)
	if stage == "" {
		stage = "execute"
	}
	parts = append(parts, "Latest run stage: "+stage)
	if cr := trimBlank(r.closedReason); cr != "" {
		parts = append(parts, "close="+cr)
	}
	if gu := trimBlank(r.giveUpReason); gu != "" {
		parts = append(parts, "give_up="+gu)
	}
	if an := trimBlank(r.actNext); an != "" {
		parts = append(parts, "act_next="+an)
	}
	if cn := trimBlank(r.closedNote); cn != "" {
		parts = append(parts, "note="+cn)
	} else if hb := trimBlank(r.lastNote); hb != "" {
		parts = append(parts, "heartbeat="+hb)
	}
	return strings.Join(parts, "; ")
}

func buildReviewRole(it *itemState, targetSlice *sliceState, slicesByID map[string]*sliceState, redact bool, dig digester) (format.Evidence, bool) {
	var targets []*sliceState
	if targetSlice != nil {
		if targetSlice.review != nil {
			targets = append(targets, targetSlice)
		}
	} else if it != nil {
		for _, sid := range it.sliceIDs {
			if sl := slicesByID[sid]; sl != nil && sl.review != nil {
				targets = append(targets, sl)
			}
		}
	}
	if len(targets) == 0 {
		return format.Evidence{}, false
	}

	var blocks []string
	var maxSeq int64
	for _, sl := range targets {
		rv := sl.review
		if rv.lastSeq > maxSeq {
			maxSeq = rv.lastSeq
		}
		var lines []string
		header := fmt.Sprintf("Slice %s PR: %s#%d", sl.id, trimBlank(rv.repo), rv.number)
		if rv.status != "" {
			header += fmt.Sprintf(" (status: %s)", rv.status)
		}
		if sha := trimBlank(rv.headSHA); sha != "" {
			header += fmt.Sprintf(" head=%s", sha)
		}
		lines = append(lines, header)

		if rv.checksRecorded {
			if rv.checksGreen {
				chk := "Checks: green"
				if d := trimBlank(rv.checksDetail); d != "" {
					chk += " (" + d + ")"
				}
				lines = append(lines, chk)
			} else {
				chk := "Checks: failing"
				if len(rv.failingChecks) > 0 {
					chk += " [" + strings.Join(rv.failingChecks, ", ") + "]"
				}
				if sig := trimBlank(rv.failingSignature); sig != "" {
					chk += " signature=" + sig
				}
				if d := trimBlank(rv.checksDetail); d != "" {
					chk += " (" + d + ")"
				}
				lines = append(lines, chk)
			}
		}

		var approvalParts []string
		if rd := trimBlank(rv.reviewDecision); rd != "" {
			approvalParts = append(approvalParts, "review_decision="+rd)
		}
		if rv.approvedSHA != "" {
			kind := trimBlank(rv.approvedKind)
			if kind == "" {
				kind = "kind not recorded"
			}
			approvalParts = append(approvalParts, fmt.Sprintf("approved_head=%s (%s)", trimBlank(rv.approvedSHA), kind))
		} else if rv.approvalCount > 0 {
			approvalParts = append(approvalParts, fmt.Sprintf("eligible_approvals=%d", rv.approvalCount))
		}
		if rv.approvalWithdrawn {
			approvalParts = append(approvalParts, "prior_approval_withdrawn=true")
		}
		if trig := trimBlank(rv.reworkTrigger); trig != "" {
			approvalParts = append(approvalParts, "rework_trigger="+trig)
		}
		if len(approvalParts) > 0 {
			lines = append(lines, "Review state: "+strings.Join(approvalParts, "; "))
		}

		for _, c := range rv.comments {
			lines = append(lines, "Review comment: "+formatReviewComment(c))
		}
		for _, n := range rv.runnerNotes {
			lines = append(lines, "Reviewer summary: "+formatReviewComment(n))
		}
		if rv.overflowOmitted > 0 {
			lines = append(lines, fmt.Sprintf("Overflow comments omitted by tracker event: %d", rv.overflowOmitted))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}

	ref := fmt.Sprintf("urn:metronome:event:%d", maxSeq)
	return finalizeEvidenceRole(EvidenceReview, "Pull request and review state", ref, strings.Join(blocks, "\n\n"), redact, dig)
}

func formatReviewComment(c reviewCommentPayload) string {
	loc := trimBlank(c.Path)
	if loc != "" && c.Line > 0 {
		loc = fmt.Sprintf("%s:%d", loc, c.Line)
	}
	var prefix string
	if loc != "" {
		prefix = "[" + loc + "] "
	}
	if c.Outdated {
		prefix += "(outdated) "
	}
	return prefix + trimBlank(c.Text)
}

func buildDeployRole(it *itemState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil || it.deploy == nil {
		return format.Evidence{}, false
	}
	dp := it.deploy
	var lines []string
	if dp.hasReport {
		line := "Latest deploy verdict: " + trimBlank(dp.result.Verdict)
		if b := trimBlank(dp.result.Build); b != "" {
			line += " (build: " + b + ")"
		}
		if dp.failedRepeats > 0 {
			line += fmt.Sprintf(" [consecutive identical failures: %d]", dp.failedRepeats)
		}
		lines = append(lines, line)
		if s := trimBlank(dp.result.Summary); s != "" {
			lines = append(lines, "Summary: "+s)
		}
		if a := trimBlank(dp.result.Ask); a != "" {
			lines = append(lines, "Adapter ask: "+a)
		}
		if l := trimBlank(dp.result.Link); l != "" {
			lines = append(lines, "Link: "+l)
		}
		if ev := cleanList(dp.result.Evidence); len(ev) > 0 {
			lines = append(lines, "Evidence: "+strings.Join(ev, ", "))
		}
		for _, fu := range dp.result.FollowUps {
			if t := trimBlank(fu.Title); t != "" {
				lines = append(lines, "Suggested follow-up: "+t)
			}
		}
	} else if dp.started && !dp.recordedDone {
		lines = append(lines, "Deploy stage active: waiting for deploy report")
	}
	if dp.recordedDone {
		lines = append(lines, "Manual deploy recorded: yes")
	}
	if dp.fixForwards > 0 || dp.reverts > 0 {
		lines = append(lines, fmt.Sprintf("Prior deploy recoveries: fix_forwards=%d, reverts=%d", dp.fixForwards, dp.reverts))
	}
	ref := fmt.Sprintf("urn:metronome:event:%d", dp.lastSeq)
	return finalizeEvidenceRole(EvidenceDeploy, "Deploy state", ref, strings.Join(lines, "\n"), redact, dig)
}

func buildReleaseRole(it *itemState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil || it.release == nil {
		return format.Evidence{}, false
	}
	rel := it.release
	var lines []string
	if rel.hasReport {
		target := "item"
		if rel.sliceID != "" {
			target = "slice " + rel.sliceID
		}
		lines = append(lines, fmt.Sprintf("Latest release report (%s): outcome=%s", target, trimBlank(rel.outcome)))
		if s := trimBlank(rel.summary); s != "" {
			lines = append(lines, "Summary: "+s)
		}
		if r := trimBlank(rel.reason); r != "" {
			lines = append(lines, "Failure reason: "+r)
		}
		if ev := trimBlank(rel.evidence); ev != "" {
			lines = append(lines, "Evidence: "+ev)
		}
	} else if rel.awaiting && !rel.done {
		lines = append(lines, "Release stage: awaiting release verification")
	}
	if ps := trimBlank(rel.plannedStatus); ps != "" {
		lines = append(lines, "Planned release: "+ps)
	}
	if rel.done {
		lines = append(lines, "Release status: signed off / done")
	}
	if rel.fixForwards > 0 {
		lines = append(lines, fmt.Sprintf("Prior release fix-forwards: %d", rel.fixForwards))
	}
	ref := fmt.Sprintf("urn:metronome:event:%d", rel.lastSeq)
	return finalizeEvidenceRole(EvidenceRelease, "Release state", ref, strings.Join(lines, "\n"), redact, dig)
}

func buildHistoryRole(it *itemState, redact bool, dig digester) (format.Evidence, bool) {
	if it == nil || (len(it.priorSendBacks) == 0 && len(it.priorAsks) == 0) {
		return format.Evidence{}, false
	}
	var lines []string
	var maxSeq int64
	for i, sb := range it.priorSendBacks {
		if sb.seq > maxSeq {
			maxSeq = sb.seq
		}
		lines = append(lines, fmt.Sprintf("Send-back %d (%s): %s", i+1, sb.kind, sb.reason))
	}
	for i, ask := range it.priorAsks {
		if ask.seq > maxSeq {
			maxSeq = ask.seq
		}
		prefix := fmt.Sprintf("Prior ask %d", i+1)
		if subj := trimBlank(ask.subject); subj != "" {
			prefix += " [" + subj + "]"
		}
		lines = append(lines, fmt.Sprintf("%s Q: %s\n%s A: %s", prefix, ask.question, prefix, ask.answer))
	}
	ref := fmt.Sprintf("urn:metronome:event:%d", maxSeq)
	return finalizeEvidenceRole(EvidenceHistory, "Prior send-backs and answered asks", ref, strings.Join(lines, "\n"), redact, dig)
}

func decodeFailedRepeatsForItem(raw json.RawMessage, itemID string) int {
	if len(raw) == 0 || trimBlank(itemID) == "" {
		return 0
	}
	var byItem map[string]int
	if err := json.Unmarshal(raw, &byItem); err != nil {
		return 0
	}
	return byItem[itemID]
}

func applyDecisionOverrides(base []planDecisionPayload, overrides []decisionOverridePayload) []approvedDecisionState {
	byPos := make(map[int]string, len(overrides))
	for _, ov := range overrides {
		if ov.Decision >= 1 && ov.Decision <= len(base) && trimBlank(ov.Answer) != "" {
			byPos[ov.Decision] = trimBlank(ov.Answer)
		}
	}
	out := make([]approvedDecisionState, 0, len(base))
	for i, d := range base {
		assumed := trimBlank(d.Assumed)
		ans := assumed
		overridden := false
		if ov, ok := byPos[i+1]; ok && ov != assumed {
			ans = ov
			overridden = true
		}
		out = append(out, approvedDecisionState{
			question:   trimBlank(d.Question),
			options:    cleanList(d.Options),
			assumed:    assumed,
			answer:     ans,
			overridden: overridden,
			affects:    slices.Clone(d.Affects),
		})
	}
	return out
}

func applyDecisionChanges(decisions []approvedDecisionState, changes []decisionChangePayload) {
	for _, ch := range changes {
		if ch.Decision >= 1 && ch.Decision <= len(decisions) && trimBlank(ch.Answer) != "" {
			ans := trimBlank(ch.Answer)
			d := &decisions[ch.Decision-1]
			d.answer = ans
			d.overridden = ans != d.assumed
		}
	}
}
