package metronome

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/playlist-tech/dramaturg/internal/format"
)

const maxPlainBlockerTokenLength = 128

var plainBlockerToken = regexp.MustCompile(`^[A-Za-z0-9._:/+-]+$`)

type encodedPendingCase struct {
	filename        string
	data            []byte
	entry           PendingEntry
	hasBlockedItems bool
	blockedItemIDs  []string
}

type pendingDeployReportWindow struct {
	key       string
	reqPrefix string
	remaining map[string]bool
}

type activeDeployFlagCandidate struct {
	flagID string
	runID  string
	itemID string
	ask    string
}

type baseRedBlocker struct {
	sliceID string
	baseSHA string
}

type activeReleaseTracker struct {
	id      string
	active  bool
	members []string
}

type sharedPendingBlockerScan struct {
	explicitByFlag      map[string]string
	deployByFlag        map[string]string
	baseRedByFlag       map[string]baseRedBlocker
	activeReleaseByItem map[string]string
}

func scanSharedPendingBlockers(ordered []Event) sharedPendingBlockerScan {
	scan := sharedPendingBlockerScan{
		explicitByFlag:      map[string]string{},
		deployByFlag:        map[string]string{},
		baseRedByFlag:       map[string]baseRedBlocker{},
		activeReleaseByItem: map[string]string{},
	}
	activeDeployRunByItem := map[string]string{}
	runDeployItems := map[string][]string{}
	var reportWindow *pendingDeployReportWindow
	txDeployFlags := map[string][]activeDeployFlagCandidate{}
	releases := map[string]*activeReleaseTracker{}

	for _, ev := range ordered {
		if reportWindow != nil && reportWindow.reqPrefix == "" && ev.Type != "run_closed" && ev.Type != "flag_raised" {
			reportWindow = nil
		} else if reportWindow != nil && reportWindow.reqPrefix != "" && eventRequestPrefix(ev.ID) != reportWindow.reqPrefix {
			reportWindow = nil
		}

		switch ev.Type {
		case "deploy_claimed":
			var p struct {
				RunID  string   `json:"run_id"`
				ItemID string   `json:"item_id"`
				Items  []string `json:"items"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.RunID) != "" {
				runID := trimBlank(p.RunID)
				ids := cleanList(p.Items)
				if lead := trimBlank(p.ItemID); lead != "" && !slices.Contains(ids, lead) {
					ids = append(ids, lead)
				}
				runDeployItems[runID] = ids
				for _, id := range ids {
					activeDeployRunByItem[id] = runID
				}
			}

		case "deploy_reported":
			var p struct {
				RunID  string              `json:"run_id"`
				Items  []string            `json:"items"`
				ItemID string              `json:"item_id"`
				Result deployResultPayload `json:"result"`
			}
			reportWindow = nil
			if json.Unmarshal(ev.Data, &p) == nil {
				targets := cleanList(p.Items)
				if len(targets) == 0 && trimBlank(p.ItemID) != "" {
					targets = []string{trimBlank(p.ItemID)}
				}
				key := trimBlank(p.RunID)
				if key == "" {
					if b := trimBlank(p.Result.Build); b != "" {
						key = "build-" + b
					} else {
						key = fmt.Sprintf("seq-%d", ev.Seq)
					}
				}
				v := strings.ToLower(trimBlank(p.Result.Verdict))
				needsPerson := v == "failed" || v == "error" || v == "blocked" || v == "needs_person"
				if needsPerson && len(targets) > 1 {
					rem := make(map[string]bool, len(targets))
					for _, id := range targets {
						rem[id] = true
					}
					if len(rem) > 1 {
						reportWindow = &pendingDeployReportWindow{
							key:       key,
							reqPrefix: eventRequestPrefix(ev.ID),
							remaining: rem,
						}
					}
				}
			}

		case "run_closed":
			var p struct {
				RunID string `json:"run_id"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.RunID) != "" {
				runID := trimBlank(p.RunID)
				for _, id := range runDeployItems[runID] {
					if activeDeployRunByItem[id] == runID {
						delete(activeDeployRunByItem, id)
					}
				}
			}

		case "deploy_started", "deploy_recorded", "deploy_revert", "deploy_fix_forward",
			"item_awaits_release", "release_claimed", "release_reported", "release_fix_forward",
			"item_done", "release_done", "item_dropped", "plan_sent_back", "plan_proposed", "amend_proposed":
			var p struct {
				ItemID string `json:"item_id"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.ItemID) != "" {
				id := trimBlank(p.ItemID)
				delete(activeDeployRunByItem, id)
			}

		case "base_red_raised":
			var p struct {
				SliceID string `json:"slice_id"`
				BaseSHA string `json:"base_sha"`
				FlagID  string `json:"flag_id"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.FlagID) != "" && trimBlank(p.BaseSHA) != "" {
				scan.baseRedByFlag[trimBlank(p.FlagID)] = baseRedBlocker{
					sliceID: trimBlank(p.SliceID),
					baseSHA: trimBlank(p.BaseSHA),
				}
			}

		case "base_red_cleared":
			var p struct {
				SliceID string `json:"slice_id"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.SliceID) != "" {
				sid := trimBlank(p.SliceID)
				for fid, br := range scan.baseRedByFlag {
					if br.sliceID == sid {
						delete(scan.baseRedByFlag, fid)
					}
				}
			}

		case "planned_release_created":
			var p struct {
				ReleaseID string                        `json:"release_id"`
				Members   []plannedReleaseMemberPayload `json:"members"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.ReleaseID) != "" {
				relID := trimBlank(p.ReleaseID)
				tr := &activeReleaseTracker{id: relID, active: true}
				for _, m := range p.Members {
					if id := trimBlank(m.ItemID); id != "" && !slices.Contains(tr.members, id) {
						tr.members = append(tr.members, id)
					}
				}
				releases[relID] = tr
			}

		case "planned_release_joined":
			var p struct {
				ReleaseID string `json:"release_id"`
				ItemID    string `json:"item_id"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.ReleaseID) != "" && trimBlank(p.ItemID) != "" {
				relID := trimBlank(p.ReleaseID)
				itemID := trimBlank(p.ItemID)
				tr := releases[relID]
				if tr == nil {
					tr = &activeReleaseTracker{id: relID, active: true}
					releases[relID] = tr
				}
				if !slices.Contains(tr.members, itemID) {
					tr.members = append(tr.members, itemID)
				}
			}

		case "planned_release_started", "planned_release_signed_off", "planned_release_abandoned":
			var p struct {
				ReleaseID string   `json:"release_id"`
				ItemID    string   `json:"item_id"`
				ItemIDs   []string `json:"item_ids"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.ReleaseID) != "" {
				relID := trimBlank(p.ReleaseID)
				tr := releases[relID]
				if tr == nil {
					tr = &activeReleaseTracker{id: relID}
					releases[relID] = tr
				}
				for _, id := range cleanList(p.ItemIDs) {
					if !slices.Contains(tr.members, id) {
						tr.members = append(tr.members, id)
					}
				}
				if single := trimBlank(p.ItemID); single != "" && !slices.Contains(tr.members, single) {
					tr.members = append(tr.members, single)
				}
				tr.active = ev.Type == "planned_release_started"
			}

		case "flag_raised":
			var p struct {
				FlagID     string         `json:"flag_id"`
				Subject    subjectPayload `json:"subject"`
				Ask        string         `json:"ask"`
				BlockerKey string         `json:"blocker_key"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && trimBlank(p.FlagID) != "" {
				fid := trimBlank(p.FlagID)
				if explicit := trimBlank(p.BlockerKey); explicit != "" {
					scan.explicitByFlag[fid] = explicit
				}
				askKind := trimBlank(p.Ask)
				if p.Subject.Kind == "item" && askKind != "approve" {
					itemID := trimBlank(p.Subject.ID)
					reqPrefix := eventRequestPrefix(ev.ID)
					if reportWindow != nil && askKind == "decide" && reportWindow.remaining[itemID] {
						delete(reportWindow.remaining, itemID)
						scan.deployByFlag[fid] = reportWindow.key
						if len(reportWindow.remaining) == 0 && reportWindow.reqPrefix == "" {
							reportWindow = nil
						}
					} else {
						if reportWindow != nil && reportWindow.reqPrefix == "" {
							reportWindow = nil
						}
						if runID := activeDeployRunByItem[itemID]; runID != "" && reqPrefix != "" {
							txKey := runID + "\x00" + reqPrefix + "\x00" + askKind
							txDeployFlags[txKey] = append(txDeployFlags[txKey], activeDeployFlagCandidate{
								flagID: fid,
								runID:  runID,
								itemID: itemID,
								ask:    askKind,
							})
						}
					}
				} else if reportWindow != nil && reportWindow.reqPrefix == "" {
					reportWindow = nil
				}
			}
		}
	}

	for _, batch := range txDeployFlags {
		itemsSeen := map[string]bool{}
		for _, c := range batch {
			itemsSeen[c.itemID] = true
		}
		if len(itemsSeen) > 1 {
			for _, c := range batch {
				scan.deployByFlag[c.flagID] = c.runID
			}
		}
	}

	var activeReleaseIDs []string
	for id, tr := range releases {
		if tr != nil && tr.active && len(tr.members) > 1 {
			activeReleaseIDs = append(activeReleaseIDs, id)
		}
	}
	slices.Sort(activeReleaseIDs)
	for _, relID := range activeReleaseIDs {
		for _, memberID := range releases[relID].members {
			if _, exists := scan.activeReleaseByItem[memberID]; !exists {
				scan.activeReleaseByItem[memberID] = relID
			}
		}
	}
	return scan
}

func populatePendingBlockerMetadata(
	ordered []Event,
	pending []pendingExportedRecord,
	items map[string]*itemState,
	slicesByID map[string]*sliceState,
	repoRenames map[string]string,
	redact bool,
	dig digester,
) {
	if len(pending) == 0 {
		return
	}
	scan := scanSharedPendingBlockers(ordered)
	dependentsByWS := buildActiveDependentsByWorkstream(items, slicesByID, repoRenames)

	for i := range pending {
		rec := &pending[i]
		if rec.itemID != "" {
			if it := items[rec.itemID]; it != nil && it.workstreamKnown {
				rec.hasBlockedItems = true
				rec.blockedItemIDs = reachableBlockedItems(it, dependentsByWS[normalizedWorkstream(it.workstream)])
			}
		}
		rec.blockerKey = resolvePendingBlockerKey(*rec, scan, slicesByID, repoRenames, redact, dig)
	}
}

func resolvePendingBlockerKey(
	rec pendingExportedRecord,
	scan sharedPendingBlockerScan,
	slicesByID map[string]*sliceState,
	repoRenames map[string]string,
	redact bool,
	dig digester,
) string {
	ws := normalizedWorkstream(rec.rawWorkstream)
	fid := trimBlank(rec.rawFlagID)
	if fid != "" {
		if explicit := scan.explicitByFlag[fid]; explicit != "" {
			return formatExplicitBlockerKey(ws, explicit, redact, dig)
		}
		if br, ok := scan.baseRedByFlag[fid]; ok {
			repo := ""
			if sl := slicesByID[br.sliceID]; sl != nil {
				if sl.review != nil && trimBlank(sl.review.repo) != "" {
					repo = resolveRenamedRepo(canonicalRepoKey(sl.review.repo), repoRenames)
				}
				if repo == "" {
					repo = resolveRenamedRepo(canonicalRepoKey(sl.repo), repoRenames)
				}
			}
			return formatBaseRedBlockerKey(ws, repo, br.baseSHA, redact, dig)
		}
		if depKey := scan.deployByFlag[fid]; depKey != "" {
			return formatKindBlockerKey(ws, "deploy", depKey, redact, dig)
		}
	}
	if rec.stage == stageRelease && fid != "" && rec.askKind == "verify" && rec.itemID != "" {
		if relID := scan.activeReleaseByItem[rec.itemID]; relID != "" {
			return formatKindBlockerKey(ws, "release", relID, redact, dig)
		}
	}
	return ""
}

func isPlainBlockerToken(s string, maxLen int) bool {
	return s != "" && len(s) <= maxLen && plainBlockerToken.MatchString(s)
}

func formatExplicitBlockerKey(ws, raw string, redact bool, dig digester) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	if redact || !isPlainBlockerToken(trimmed, maxPlainBlockerTokenLength) {
		return "blocker-" + dig.short("blocker:explicit", ws+"\x00"+trimmed, 12)
	}
	return trimmed
}

func formatKindBlockerKey(ws, kind, raw string, redact bool, dig digester) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	candidate := kind + ":" + trimmed
	if redact || !isPlainBlockerToken(candidate, maxPlainBlockerTokenLength) {
		return "blocker-" + dig.short("blocker:"+kind, ws+"\x00"+trimmed, 12)
	}
	return candidate
}

func formatBaseRedBlockerKey(ws, canonicalRepo, baseSHA string, redact bool, dig digester) string {
	sha := trimBlank(baseSHA)
	if sha == "" {
		return ""
	}
	candidate := "base-red:" + sha
	if canonicalRepo != "" {
		candidate = "base-red:" + canonicalRepo + ":" + sha
	}
	if redact || !isPlainBlockerToken(candidate, maxPlainBlockerTokenLength) {
		return "blocker-" + dig.short("blocker:base-red", ws+"\x00"+canonicalRepo+"\x00"+sha, 12)
	}
	return candidate
}

func isActivePendingWorkItem(it *itemState) bool {
	return it != nil && it.workstreamKnown && !it.done && it.status != "dropped" && it.status != "shelved"
}

func buildActiveDependentsByWorkstream(
	items map[string]*itemState,
	slicesByID map[string]*sliceState,
	repoRenames map[string]string,
) map[string]map[string][]string {
	allByWS := map[string][]*itemState{}
	for _, it := range items {
		if it != nil && it.workstreamKnown {
			ws := normalizedWorkstream(it.workstream)
			allByWS[ws] = append(allByWS[ws], it)
		}
	}
	out := make(map[string]map[string][]string, len(allByWS))
	for ws, wsItems := range allByWS {
		slices.SortFunc(wsItems, func(a, b *itemState) int { return strings.Compare(a.id, b.id) })
		byCanonRef := make(map[string][]*itemState, len(wsItems))
		byID := make(map[string]*itemState, len(wsItems))
		for _, it := range wsItems {
			if id := trimBlank(it.id); id != "" {
				byID[id] = it
			}
			if canon := canonicalStructuredRef(it.ref, repoRenames); canon != "" {
				byCanonRef[canon] = append(byCanonRef[canon], it)
			}
		}

		dependents := make(map[string][]string, len(wsItems))
		for _, cand := range wsItems {
			if !isActivePendingWorkItem(cand) {
				continue
			}
			deps := activeBlockingDependencies(cand, slicesByID, repoRenames)
			for _, dep := range deps {
				var targets []*itemState
				if dep.canonRef != "" {
					targets = byCanonRef[dep.canonRef]
				}
				if len(targets) == 0 {
					if byFallbackID := byID[dep.raw]; byFallbackID != nil {
						targets = []*itemState{byFallbackID}
					}
				}
				for _, target := range targets {
					if target.id == cand.id || !isActivePendingWorkItem(target) {
						continue
					}
					if !slices.Contains(dependents[target.id], cand.id) {
						dependents[target.id] = append(dependents[target.id], cand.id)
					}
				}
			}
		}
		out[ws] = dependents
	}
	return out
}

func activeBlockingDependencies(it *itemState, slicesByID map[string]*sliceState, repoRenames map[string]string) []outgoingDependency {
	if it == nil {
		return nil
	}
	var out []outgoingDependency
	seen := map[string]bool{}
	add := func(raw string) {
		trimmed := trimBlank(raw)
		if trimmed == "" {
			return
		}
		canon := canonicalStructuredRef(trimmed, repoRenames)
		key := canon + "\x00" + trimmed
		if canon != "" {
			key = canon
		}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, outgoingDependency{kind: "after", raw: trimmed, canonRef: canon})
	}

	for _, dep := range it.after {
		add(dep)
	}
	switch {
	case it.pendingAmend != nil:
		replaced := amendReplacedPositions(it.pendingAmend.slices)
		for _, sp := range it.pendingAmend.slices {
			for _, dep := range sp.AfterItems {
				add(dep)
			}
		}
		for idx, sid := range it.sliceIDs {
			if replaced[idx+1] {
				continue
			}
			if sl := slicesByID[sid]; sl != nil && sl.status != "dropped" && sl.status != "merged" {
				for _, dep := range sl.afterItems {
					add(dep)
				}
			}
		}
	case it.pendingPlan != nil && !it.hasApprovedPlan:
		for _, sp := range it.pendingPlan.slices {
			for _, dep := range sp.AfterItems {
				add(dep)
			}
		}
	case len(it.sliceIDs) > 0:
		for _, sid := range it.sliceIDs {
			if sl := slicesByID[sid]; sl != nil && sl.status != "dropped" && sl.status != "merged" {
				for _, dep := range sl.afterItems {
					add(dep)
				}
			}
		}
	case len(it.plannedSlices) > 0:
		for _, sp := range it.plannedSlices {
			for _, dep := range sp.AfterItems {
				add(dep)
			}
		}
	}
	return out
}

func reachableBlockedItems(it *itemState, dependents map[string][]string) []string {
	if !isActivePendingWorkItem(it) {
		return nil
	}
	visited := map[string]bool{it.id: true}
	queue := []string{it.id}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range dependents[cur] {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	ids := make([]string, 0, len(visited))
	for id := range visited {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func pendingHoldSpansAt(askedAt string, asOf time.Time, merged []trackedWaitInterval) []PendingHoldSpan {
	if trimBlank(askedAt) == "" || asOf.IsZero() || len(merged) == 0 {
		return nil
	}
	askedTime, err := format.ParseRFC3339DateTime(askedAt)
	if err != nil {
		return nil
	}
	clipped := resolvedHoldIntervals(askedTime, asOf, merged)
	if len(clipped) == 0 {
		return nil
	}
	out := make([]PendingHoldSpan, len(clipped))
	for i, h := range clipped {
		out[i] = PendingHoldSpan{
			Since: h.SinceRFC3339(),
			Until: h.UntilRFC3339(),
		}
	}
	return out
}

func assignPendingBlockedItemCounts(encoded []encodedPendingCase) {
	type partitionKey struct {
		scope      string
		held       bool
		blockerKey string
	}
	groups := map[partitionKey][]int{}
	for i := range encoded {
		ec := &encoded[i]
		if !ec.hasBlockedItems {
			continue
		}
		if ec.entry.BlockerKey == "" {
			n := len(ec.blockedItemIDs)
			ec.entry.BlockedItems = &n
			continue
		}
		pk := partitionKey{
			scope:      ec.entry.Scope,
			held:       ec.entry.Hold != nil,
			blockerKey: ec.entry.BlockerKey,
		}
		groups[pk] = append(groups[pk], i)
	}

	for _, idxs := range groups {
		union := map[string]bool{}
		for _, idx := range idxs {
			for _, id := range encoded[idx].blockedItemIDs {
				union[id] = true
			}
		}
		n := len(union)
		for _, idx := range idxs {
			count := n
			encoded[idx].entry.BlockedItems = &count
		}
	}
}
