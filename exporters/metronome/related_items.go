package metronome

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const (
	maxRelatedItems             = 5
	maxRelatedSlicesPerItem     = 6
	maxRelatedGapEntries        = 16
	maxRelatedItemsSummaryBytes = 12 << 10
	maxRelatedSnippetRunes      = 200
)

type relatedLinkPriority int

const (
	linkPriorityDirectAfter relatedLinkPriority = iota + 1
	linkPriorityDependedOnBy
	linkPrioritySharedRefOrPR
	linkPrioritySharedLabel
	linkPrioritySharedRepo
)

type relatedCandidate struct {
	item         *itemState
	status       string
	bestPriority relatedLinkPriority
	minLabelFreq int
	links        []string
}

type outgoingDependency struct {
	kind     string
	raw      string
	canonRef string
}

func buildRelatedItemsRole(
	it *itemState,
	targetSlice *sliceState,
	propKind string,
	propSpecs []sliceSpecPayload,
	items map[string]*itemState,
	slicesByID map[string]*sliceState,
	repoRenames map[string]string,
	seq int64,
	redact bool,
	dig digester,
) (format.Evidence, bool) {
	if it == nil || !it.workstreamKnown {
		return format.Evidence{}, false
	}
	targetWS := normalizedWorkstream(it.workstream)
	targetCanonRef := canonicalStructuredRef(it.ref, repoRenames)

	var sameWSItems []*itemState
	otherWSRefs := map[string]bool{}
	otherWSIDs := map[string]bool{}
	labelFreq := map[string]int{}

	for _, candidate := range items {
		if candidate == nil || !candidate.workstreamKnown {
			continue
		}
		if normalizedWorkstream(candidate.workstream) != targetWS {
			if id := trimBlank(candidate.id); id != "" {
				otherWSIDs[id] = true
			}
			if cr := canonicalStructuredRef(candidate.ref, repoRenames); cr != "" {
				otherWSRefs[cr] = true
			}
			continue
		}
		for _, lbl := range uniqueLowerMap(candidate.labels) {
			labelFreq[lbl]++
		}
		if candidate.id != it.id {
			sameWSItems = append(sameWSItems, candidate)
		}
	}
	slices.SortFunc(sameWSItems, func(a, b *itemState) int {
		return strings.Compare(a.id, b.id)
	})

	targetOutgoing := collectOutgoingDependencies(it, targetSlice, propKind, propSpecs, slicesByID, repoRenames)
	targetPRs := collectExplicitItemPRs(it, propKind, propSpecs, slicesByID, repoRenames)
	targetLabels := collectDisplayLabels(it.labels)
	targetRepos := collectDeclaredItemRepos(it, targetSlice, propKind, propSpecs, slicesByID, repoRenames)

	bySibling := make(map[string]*relatedCandidate, len(sameWSItems))
	addLink := func(sib *itemState, prio relatedLinkPriority, label string, freq int) {
		entry := bySibling[sib.id]
		if entry == nil {
			entry = &relatedCandidate{
				item:         sib,
				status:       effectiveSiblingStatus(sib, slicesByID),
				bestPriority: prio,
				minLabelFreq: freq,
			}
			bySibling[sib.id] = entry
		} else {
			if prio < entry.bestPriority {
				entry.bestPriority = prio
			}
			if freq > 0 && (entry.minLabelFreq == 0 || freq < entry.minLabelFreq) {
				entry.minLabelFreq = freq
			}
		}
		if !slices.Contains(entry.links, label) {
			entry.links = append(entry.links, label)
		}
	}

	var gaps []string
	appendGap := func(msg string) {
		if msg != "" && !slices.Contains(gaps, msg) {
			gaps = append(gaps, msg)
		}
	}

	for _, dep := range targetOutgoing {
		matched := false
		for _, sib := range sameWSItems {
			if matchesItemReference(sib, dep.raw, dep.canonRef, repoRenames) {
				matched = true
				addLink(sib, linkPriorityDirectAfter, dep.kind+":"+dep.raw, 0)
			}
		}
		if !matched {
			if otherWSIDs[dep.raw] || (dep.canonRef != "" && otherWSRefs[dep.canonRef]) {
				appendGap(fmt.Sprintf("dependency %s belongs to another workstream and was excluded", dep.raw))
			} else {
				appendGap(fmt.Sprintf("dependency %s is not recorded in this workstream as of this question", dep.raw))
			}
		}
	}

	for _, sib := range sameWSItems {
		sibDeps := collectOutgoingDependencies(sib, nil, "", nil, slicesByID, repoRenames)
		for _, dep := range sibDeps {
			if matchesItemReference(it, dep.raw, dep.canonRef, repoRenames) {
				addLink(sib, linkPriorityDependedOnBy, "depended_on_by", 0)
				break
			}
		}

		sibPRs := collectExplicitItemPRs(sib, "", nil, slicesByID, repoRenames)
		for _, pr := range sortedSharedKeys(targetPRs, sibPRs) {
			addLink(sib, linkPrioritySharedRefOrPR, "shared_pr:"+pr, 0)
		}
		if targetCanonRef != "" && canonicalStructuredRef(sib.ref, repoRenames) == targetCanonRef && trimBlank(it.ref) != "" {
			addLink(sib, linkPrioritySharedRefOrPR, "shared_ref:"+trimBlank(it.ref), 0)
		}

		sibLabels := collectDisplayLabels(sib.labels)
		for _, lower := range sortedSharedLabelKeys(targetLabels, sibLabels, labelFreq) {
			addLink(sib, linkPrioritySharedLabel, "shared_label:"+targetLabels[lower], labelFreq[lower])
		}

		sibRepos := collectDeclaredItemRepos(sib, nil, "", nil, slicesByID, repoRenames)
		for _, repo := range sortedSharedKeys(targetRepos, sibRepos) {
			addLink(sib, linkPrioritySharedRepo, "shared_repo:"+repo, 0)
		}
	}

	if len(bySibling) == 0 && len(gaps) == 0 {
		return format.Evidence{}, false
	}

	candidates := make([]*relatedCandidate, 0, len(bySibling))
	for _, c := range bySibling {
		candidates = append(candidates, c)
	}
	slices.SortFunc(candidates, compareRelatedCandidates)

	selected := candidates
	if len(candidates) > maxRelatedItems {
		selected = candidates[:maxRelatedItems]
		appendGap(fmt.Sprintf("omitted %d lower-ranked linked sibling item(s)", len(candidates)-maxRelatedItems))
	}

	var blocks []string
	for _, cand := range selected {
		block, itemGaps := formatRelatedSiblingBlock(cand, slicesByID)
		blocks = append(blocks, block)
		for _, g := range itemGaps {
			appendGap(g)
		}
	}

	summary := assembleBoundedRelatedSummary(blocks, gaps, maxRelatedItemsSummaryBytes)
	ref := "urn:metronome:workstream:" + dig.safeSlug(targetWS)
	if seq > 0 {
		ref = fmt.Sprintf("urn:metronome:event:%d", seq)
	}
	return finalizeEvidenceRole(EvidenceRelatedItems, "Related workstream items", ref, summary, redact, dig)
}

func normalizedWorkstream(raw string) string {
	ws := trimBlank(raw)
	if ws == "" {
		return defaultWorkstream
	}
	return ws
}

func compareRelatedCandidates(a, b *relatedCandidate) int {
	if a.bestPriority != b.bestPriority {
		if a.bestPriority < b.bestPriority {
			return -1
		}
		return 1
	}
	if a.bestPriority == linkPrioritySharedLabel && a.minLabelFreq != b.minLabelFreq {
		if a.minLabelFreq < b.minLabelFreq {
			return -1
		}
		return 1
	}
	if len(a.links) != len(b.links) {
		if len(a.links) > len(b.links) {
			return -1
		}
		return 1
	}
	bucketA := siblingLifecycleBucket(a.status)
	bucketB := siblingLifecycleBucket(b.status)
	if bucketA != bucketB {
		if bucketA < bucketB {
			return -1
		}
		return 1
	}
	if a.item.lastSeq != b.item.lastSeq {
		if a.item.lastSeq > b.item.lastSeq {
			return -1
		}
		return 1
	}
	return strings.Compare(a.item.id, b.item.id)
}

func siblingLifecycleBucket(status string) int {
	switch status {
	case "dropped", "shelved", "slices_dropped":
		return 2
	case "ready":
		return 1
	default:
		return 0
	}
}

func effectiveSiblingStatus(it *itemState, slicesByID map[string]*sliceState) string {
	if it == nil {
		return "unknown"
	}
	if it.status == "dropped" || it.status == "shelved" {
		return it.status
	}
	if it.done {
		return "done"
	}
	if it.release != nil && it.release.awaiting {
		return "releasing"
	}
	if it.deploy != nil && it.deploy.started && !it.deploy.recordedDone {
		return "deploying"
	}
	if it.pendingAmend != nil || it.pendingPlan != nil {
		return "planning"
	}
	if it.hasApprovedPlan && len(it.sliceIDs) > 0 {
		hasReview := false
		hasOpen := false
		allTerminal := true
		mergedCount := 0
		droppedCount := 0
		for _, sid := range it.sliceIDs {
			sl := slicesByID[sid]
			if sl == nil {
				allTerminal = false
				hasOpen = true
				continue
			}
			switch sl.status {
			case "merged":
				mergedCount++
			case "dropped":
				droppedCount++
			case "in_review", "pr_open", "approved":
				hasReview = true
				allTerminal = false
			default:
				hasOpen = true
				allTerminal = false
			}
		}
		switch {
		case hasReview:
			return "in_review"
		case hasOpen:
			return "executing"
		case allTerminal:
			if mergedCount == 0 {
				return "slices_dropped"
			}
			if it.deploy != nil && it.deploy.recordedDone {
				return "deployed"
			}
			if droppedCount > 0 {
				return "slices_terminal"
			}
			return "slices_merged"
		}
	}
	if s := trimBlank(it.status); s != "" {
		return s
	}
	return "ready"
}

func formatRelatedSiblingBlock(cand *relatedCandidate, slicesByID map[string]*sliceState) (string, []string) {
	sib := cand.item
	var lines []string
	var gaps []string

	title := singleLineSnippet(sib.title, maxRelatedSnippetRunes)
	header := fmt.Sprintf("Sibling %s", sib.id)
	if title != "" {
		header += ": " + title
	}
	if ref := trimBlank(sib.ref); ref != "" {
		header += fmt.Sprintf(" [ref: %s]", ref)
	}
	header += fmt.Sprintf(" (status: %s; links: %s)", cand.status, strings.Join(cand.links, ", "))
	lines = append(lines, header)

	if sib.hasApprovedPlan && len(sib.sliceIDs) > 0 {
		tierDesc := "unconfirmed tier"
		if sib.tierConfirmed {
			tierDesc = fmt.Sprintf("tier %d", sib.confirmedTier)
		} else if sib.predictedTier > 0 {
			tierDesc = fmt.Sprintf("predicted tier %d", sib.predictedTier)
		}
		limit := min(len(sib.sliceIDs), maxRelatedSlicesPerItem)
		sliceSummaries := make([]string, 0, limit)
		for i := range limit {
			sid := sib.sliceIDs[i]
			sl := slicesByID[sid]
			if sl == nil {
				sliceSummaries = append(sliceSummaries, sid)
				continue
			}
			st := trimBlank(sl.status)
			if st == "" {
				st = "queued"
			}
			part := fmt.Sprintf("%s %s", sid, singleLineSnippet(sl.title, 100))
			if repo := trimBlank(sl.repo); repo != "" {
				part += fmt.Sprintf(" [%s]", repo)
			}
			meta := st
			if sl.review != nil && trimBlank(sl.review.repo) != "" && sl.review.number > 0 {
				prDesc := fmt.Sprintf("PR %s#%d", trimBlank(sl.review.repo), sl.review.number)
				if rvStatus := trimBlank(sl.review.status); rvStatus != "" {
					prDesc += " " + rvStatus
				}
				meta += ", " + prDesc
			}
			part += " (" + meta + ")"
			sliceSummaries = append(sliceSummaries, strings.TrimSpace(part))
		}
		lines = append(lines, fmt.Sprintf("Approved plan (%s, %d slice(s)): %s", tierDesc, len(sib.sliceIDs), strings.Join(sliceSummaries, "; ")))
		if len(sib.sliceIDs) > maxRelatedSlicesPerItem {
			gaps = append(gaps, fmt.Sprintf("omitted %d additional slice(s) on %s", len(sib.sliceIDs)-maxRelatedSlicesPerItem, sib.id))
		}
	} else if pending := activeSiblingProposal(sib); pending != nil && len(pending.slices) > 0 {
		limit := min(len(pending.slices), maxRelatedSlicesPerItem)
		propSummaries := make([]string, 0, limit)
		for i := range limit {
			sp := pending.slices[i]
			part := fmt.Sprintf("#%d %s", i+1, singleLineSnippet(sp.Title, 100))
			if repo := trimBlank(sp.Repo); repo != "" {
				part += fmt.Sprintf(" [%s]", repo)
			}
			propSummaries = append(propSummaries, strings.TrimSpace(part))
		}
		lines = append(lines, fmt.Sprintf("Pending proposal (unapproved, %d slice(s)): %s", len(pending.slices), strings.Join(propSummaries, "; ")))
		gaps = append(gaps, fmt.Sprintf("%s has a proposed plan awaiting approval (no approved plan yet)", sib.id))
	} else {
		lines = append(lines, "Owned slices: none (no approved or proposed plan yet)")
		gaps = append(gaps, fmt.Sprintf("%s has no approved plan yet", sib.id))
	}

	if len(sib.approvedDecisions) > 0 {
		limit := min(len(sib.approvedDecisions), 4)
		decs := make([]string, 0, limit)
		for i := range limit {
			d := sib.approvedDecisions[i]
			decs = append(decs, fmt.Sprintf("%s -> %s", singleLineSnippet(d.question, 100), singleLineSnippet(d.answer, 100)))
		}
		lines = append(lines, "Settled decisions: "+strings.Join(decs, "; "))
		if len(sib.approvedDecisions) > limit {
			gaps = append(gaps, fmt.Sprintf("omitted %d additional settled decision(s) on %s", len(sib.approvedDecisions)-limit, sib.id))
		}
	} else if sib.refinement != nil && trimBlank(sib.refinement.outcome) != "" {
		refLine := "Refinement: " + trimBlank(sib.refinement.outcome)
		if r := singleLineSnippet(sib.refinement.reason, maxRelatedSnippetRunes); r != "" {
			refLine += " - " + r
		}
		lines = append(lines, refLine)
	}

	if sib.release != nil && sib.release.hasReport {
		relLine := "Latest release report: outcome=" + trimBlank(sib.release.outcome)
		if s := singleLineSnippet(sib.release.summary, maxRelatedSnippetRunes); s != "" {
			relLine += " - " + s
		}
		lines = append(lines, relLine)
	} else if sib.deploy != nil && sib.deploy.hasReport {
		dpLine := "Latest deploy report: verdict=" + trimBlank(sib.deploy.result.Verdict)
		if s := singleLineSnippet(sib.deploy.result.Summary, maxRelatedSnippetRunes); s != "" {
			dpLine += " - " + s
		}
		lines = append(lines, dpLine)
	}

	return strings.Join(lines, "\n"), gaps
}

func formatBoundedGapsBlock(gaps []string) string {
	if len(gaps) == 0 {
		return ""
	}
	capped := make([]string, 0, min(len(gaps), maxRelatedGapEntries)+1)
	limit := min(len(gaps), maxRelatedGapEntries)
	for i := range limit {
		if msg := singleLineSnippet(gaps[i], maxRelatedSnippetRunes); msg != "" {
			capped = append(capped, msg)
		}
	}
	if len(gaps) > maxRelatedGapEntries {
		capped = append(capped, fmt.Sprintf("omitted %d additional gap notice(s)", len(gaps)-maxRelatedGapEntries))
	}
	if len(capped) == 0 {
		return ""
	}
	return "Gaps:\n- " + strings.Join(capped, "\n- ")
}

func assembleBoundedRelatedSummary(blocks, gaps []string, maxBytes int) string {
	gapsText := formatBoundedGapsBlock(gaps)
	bodyText := strings.Join(blocks, "\n\n")
	switch {
	case bodyText == "":
		return truncateUTF8(gapsText, maxBytes)
	case gapsText == "":
		return truncateUTF8(bodyText, maxBytes)
	}
	combined := bodyText + "\n\n" + gapsText
	if len(combined) <= maxBytes {
		return combined
	}
	notice := fmt.Sprintf("\n[shortened: exceeded %d-byte related-items summary limit]\n\n", maxBytes)
	if len(notice)+len(gapsText) >= maxBytes {
		return truncateUTF8(gapsText, maxBytes)
	}
	bodyBudget := maxBytes - len(notice) - len(gapsText)
	cut := bodyBudget
	if cut > len(bodyText) {
		cut = len(bodyText)
	}
	for cut > 0 && !utf8.RuneStart(bodyText[cut]) {
		cut--
	}
	return trimBlank(bodyText[:cut]) + notice + gapsText
}

func activeSiblingProposal(it *itemState) *pendingProposal {
	if it == nil {
		return nil
	}
	if it.pendingAmend != nil {
		return it.pendingAmend
	}
	return it.pendingPlan
}

func singleLineSnippet(raw string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(trimBlank(raw)), " ")
	if cleaned == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	var b strings.Builder
	count := 0
	for _, r := range cleaned {
		if count >= maxRunes-3 {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String()) + "..."
}

func collectOutgoingDependencies(it *itemState, targetSlice *sliceState, propKind string, propSpecs []sliceSpecPayload, slicesByID map[string]*sliceState, repoRenames map[string]string) []outgoingDependency {
	if it == nil {
		return nil
	}
	var out []outgoingDependency
	seen := map[string]bool{}
	add := func(kind, raw string) {
		trimmed := trimBlank(raw)
		if trimmed == "" {
			return
		}
		canon := canonicalStructuredRef(trimmed, repoRenames)
		if matchesItemReference(it, trimmed, canon, repoRenames) {
			return
		}
		dedupKey := kind + "\x00" + canon + "\x00" + trimmed
		if canon != "" {
			dedupKey = kind + "\x00" + canon
		}
		if seen[dedupKey] {
			return
		}
		seen[dedupKey] = true
		out = append(out, outgoingDependency{
			kind:     kind,
			raw:      trimmed,
			canonRef: canon,
		})
	}

	for _, dep := range it.after {
		add("after", dep)
	}
	if targetSlice != nil {
		for _, dep := range targetSlice.afterItems {
			add("slice_after", dep)
		}
	}
	switch propKind {
	case "plan":
		for _, sp := range propSpecs {
			for _, dep := range sp.AfterItems {
				add("slice_after", dep)
			}
		}
	case "amend":
		replaced := amendReplacedPositions(propSpecs)
		for _, sp := range propSpecs {
			for _, dep := range sp.AfterItems {
				add("slice_after", dep)
			}
		}
		for idx, sid := range it.sliceIDs {
			if replaced[idx+1] {
				continue
			}
			if sl := slicesByID[sid]; sl != nil {
				for _, dep := range sl.afterItems {
					add("slice_after", dep)
				}
			}
		}
	default:
		if pending := activeSiblingProposal(it); pending != nil {
			for _, sp := range pending.slices {
				for _, dep := range sp.AfterItems {
					add("slice_after", dep)
				}
			}
		}
		for _, sid := range it.sliceIDs {
			if sl := slicesByID[sid]; sl != nil {
				for _, dep := range sl.afterItems {
					add("slice_after", dep)
				}
			}
		}
	}
	return out
}

func matchesItemReference(candidate *itemState, rawDep, canonDep string, repoRenames map[string]string) bool {
	if candidate == nil {
		return false
	}
	trimmedDep := trimBlank(rawDep)
	if trimmedDep == "" {
		return false
	}
	if trimBlank(candidate.id) == trimmedDep {
		return true
	}
	candCanon := canonicalStructuredRef(candidate.ref, repoRenames)
	return canonDep != "" && candCanon != "" && candCanon == canonDep
}

func collectExplicitItemPRs(it *itemState, propKind string, propSpecs []sliceSpecPayload, slicesByID map[string]*sliceState, repoRenames map[string]string) map[string]bool {
	if it == nil {
		return nil
	}
	soleRepo := soleRepoForItem(it, propKind, propSpecs, slicesByID, repoRenames)
	out := map[string]bool{}
	for _, rawPR := range it.prs {
		if pr := canonicalPRKey(rawPR, soleRepo, repoRenames); pr != "" {
			out[pr] = true
		}
	}
	if propKind != "plan" {
		var replaced map[int]bool
		if propKind == "amend" {
			replaced = amendReplacedPositions(propSpecs)
		}
		for idx, sid := range it.sliceIDs {
			if replaced[idx+1] {
				continue
			}
			sl := slicesByID[sid]
			if sl == nil || sl.review == nil || sl.review.number <= 0 {
				continue
			}
			if repo := resolveRenamedRepo(canonicalRepoKey(sl.review.repo), repoRenames); repo != "" {
				out[fmt.Sprintf("%s#%d", repo, sl.review.number)] = true
			}
		}
	}
	return out
}

func soleRepoForItem(it *itemState, propKind string, propSpecs []sliceSpecPayload, slicesByID map[string]*sliceState, repoRenames map[string]string) string {
	repos := map[string]bool{}
	if repo, ok := parseGitHubRepoFromCanonicalRef(canonicalStructuredRef(it.ref, repoRenames)); ok {
		repos[repo] = true
	}
	switch propKind {
	case "plan":
		for _, sp := range propSpecs {
			if norm := resolveRenamedRepo(canonicalRepoKey(sp.Repo), repoRenames); norm != "" {
				repos[norm] = true
			}
		}
	case "amend":
		replaced := amendReplacedPositions(propSpecs)
		for idx, sid := range it.sliceIDs {
			if replaced[idx+1] {
				continue
			}
			if sl := slicesByID[sid]; sl != nil {
				if norm := resolveRenamedRepo(canonicalRepoKey(sl.repo), repoRenames); norm != "" {
					repos[norm] = true
				}
			}
		}
		for _, sp := range propSpecs {
			if norm := resolveRenamedRepo(canonicalRepoKey(sp.Repo), repoRenames); norm != "" {
				repos[norm] = true
			}
		}
	default:
		for _, sid := range it.sliceIDs {
			if sl := slicesByID[sid]; sl != nil {
				if norm := resolveRenamedRepo(canonicalRepoKey(sl.repo), repoRenames); norm != "" {
					repos[norm] = true
				}
			}
		}
		if pending := activeSiblingProposal(it); pending != nil {
			for _, sp := range pending.slices {
				if norm := resolveRenamedRepo(canonicalRepoKey(sp.Repo), repoRenames); norm != "" {
					repos[norm] = true
				}
			}
		}
	}
	if len(repos) != 1 {
		return ""
	}
	for r := range repos {
		return r
	}
	return ""
}

func amendReplacedPositions(specs []sliceSpecPayload) map[int]bool {
	if len(specs) == 0 {
		return nil
	}
	var out map[int]bool
	for _, sp := range specs {
		if sp.Replaces > 0 {
			if out == nil {
				out = map[int]bool{}
			}
			out[sp.Replaces] = true
		}
	}
	return out
}

func parseGitHubRepoFromCanonicalRef(canon string) (string, bool) {
	repoPart, _, ok := strings.Cut(canon, "#")
	if !ok {
		return "", false
	}
	norm := canonicalRepoKey(repoPart)
	return norm, norm != ""
}

func collectDeclaredItemRepos(it *itemState, targetSlice *sliceState, propKind string, propSpecs []sliceSpecPayload, slicesByID map[string]*sliceState, repoRenames map[string]string) map[string]bool {
	out := map[string]bool{}
	add := func(raw string) {
		if repo := resolveRenamedRepo(canonicalRepoKey(raw), repoRenames); repo != "" {
			out[repo] = true
		}
	}
	if targetSlice != nil {
		add(targetSlice.repo)
	}
	for _, sp := range propSpecs {
		add(sp.Repo)
	}
	if it != nil {
		if propKind != "plan" {
			var replaced map[int]bool
			if propKind == "amend" {
				replaced = amendReplacedPositions(propSpecs)
			}
			for idx, sid := range it.sliceIDs {
				if replaced[idx+1] {
					continue
				}
				if sl := slicesByID[sid]; sl != nil {
					add(sl.repo)
					if sl.review != nil {
						add(sl.review.repo)
					}
				}
			}
		}
		if propKind == "" {
			if pending := activeSiblingProposal(it); pending != nil {
				for _, sp := range pending.slices {
					add(sp.Repo)
				}
			}
		}
	}
	return out
}

func collectDisplayLabels(labels []string) map[string]string {
	out := map[string]string{}
	for _, raw := range labels {
		trimmed := trimBlank(raw)
		if trimmed == "" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if _, exists := out[lower]; !exists {
			out[lower] = trimmed
		}
	}
	return out
}

func uniqueLowerMap(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		lower := strings.ToLower(trimBlank(v))
		if lower != "" && !seen[lower] {
			seen[lower] = true
			out = append(out, lower)
		}
	}
	return out
}

func sortedSharedKeys(a, b map[string]bool) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	var shared []string
	for k := range a {
		if b[k] {
			shared = append(shared, k)
		}
	}
	slices.Sort(shared)
	return shared
}

func sortedSharedLabelKeys(a, b map[string]string, freq map[string]int) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	var shared []string
	for k := range a {
		if _, ok := b[k]; ok {
			shared = append(shared, k)
		}
	}
	slices.SortFunc(shared, func(x, y string) int {
		fx, fy := freq[x], freq[y]
		if fx != fy {
			if fx < fy {
				return -1
			}
			return 1
		}
		return strings.Compare(x, y)
	})
	return shared
}

func resolveRenamedRepo(repo string, repoRenames map[string]string) string {
	if repo == "" || len(repoRenames) == 0 {
		return repo
	}
	if to, ok := repoRenames[repo]; ok {
		return to
	}
	return repo
}

func canonicalRepoKey(raw string) string {
	trimmed := strings.TrimSuffix(trimBlank(raw), ".git")
	owner, repo, ok := strings.Cut(trimmed, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return ""
	}
	if !isRepoComponent(owner) || !isRepoComponent(repo) {
		return ""
	}
	return strings.ToLower(owner + "/" + repo)
}

func isRepoComponent(s string) bool {
	if s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.'
		if !ok {
			return false
		}
	}
	return s != ""
}

func canonicalPRKey(raw, soleRepo string, repoRenames map[string]string) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	if repoNum, ok := parseGitHubIssueOrPRURL(trimmed, true, repoRenames); ok {
		return repoNum
	}
	if repo, numStr, ok := strings.Cut(trimmed, "#"); ok {
		if repo == "" && soleRepo != "" {
			if n, okN := parsePositiveNumber(numStr); okN {
				return fmt.Sprintf("%s#%d", soleRepo, n)
			}
		}
		if normRepo := resolveRenamedRepo(canonicalRepoKey(repo), repoRenames); normRepo != "" {
			if n, okN := parsePositiveNumber(numStr); okN {
				return fmt.Sprintf("%s#%d", normRepo, n)
			}
		}
	}
	if soleRepo != "" {
		if n, okN := parsePositiveNumber(trimmed); okN {
			return fmt.Sprintf("%s#%d", soleRepo, n)
		}
	}
	return ""
}

func canonicalStructuredRef(raw string, repoRenames map[string]string) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	if repoNum, ok := parseGitHubIssueOrPRURL(trimmed, false, repoRenames); ok {
		return repoNum
	}
	if repo, numStr, ok := strings.Cut(trimmed, "#"); ok {
		if normRepo := resolveRenamedRepo(canonicalRepoKey(repo), repoRenames); normRepo != "" {
			if n, okN := parsePositiveNumber(numStr); okN {
				return fmt.Sprintf("%s#%d", normRepo, n)
			}
		}
	}
	return trimmed
}

func parseGitHubIssueOrPRURL(raw string, prOnly bool, repoRenames map[string]string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 {
		return "", false
	}
	kind := strings.ToLower(parts[2])
	if prOnly {
		if kind != "pull" && kind != "pulls" {
			return "", false
		}
	} else if kind != "issues" && kind != "pull" && kind != "pulls" {
		return "", false
	}
	repo := canonicalRepoKey(parts[0] + "/" + parts[1])
	num, ok := parsePositiveNumber(parts[3])
	if repo == "" || !ok {
		return "", false
	}
	if host == "github.com" {
		return fmt.Sprintf("%s#%d", resolveRenamedRepo(repo, repoRenames), num), true
	}
	return fmt.Sprintf("%s/%s#%d", host, repo, num), true
}

func parsePositiveNumber(s string) (int, bool) {
	if s == "" || len(s) > 12 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}
