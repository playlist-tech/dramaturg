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

var plainBlockerToken = regexp.MustCompile(`^[A-Za-z0-9._:/+-]+$`)

type encodedPendingCase struct {
	filename        string
	data            []byte
	entry           PendingEntry
	hasBlockedItems bool
	blockedItemIDs  []string
}

type deployReportBlocker struct {
	key       string
	reqPrefix string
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
	deploySameTxByFlag  map[string]bool
	baseRedByFlag       map[string]baseRedBlocker
	activeReleaseByItem map[string]string
}

func scanSharedPendingBlockers(ordered []Event) sharedPendingBlockerScan {
	scan := sharedPendingBlockerScan{
		explicitByFlag:      map[string]string{},
		deployByFlag:        map[string]string{},
		deploySameTxByFlag:  map[string]bool{},
		baseRedByFlag:       map[string]baseRedBlocker{},
		activeReleaseByItem: map[string]string{},
	}
	activeDeployRunByItem := map[string]string{}
	lastDeployReportByItem := map[string]deployReportBlocker{}
	runDeployItems := map[string][]string{}
	releases := map[string]*activeReleaseTracker{}

	for _, ev := range ordered {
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
					delete(lastDeployReportByItem, id)
				}
			}

		case "deploy_reported":
			var p struct {
				RunID  string              `json:"run_id"`
				Items  []string            `json:"items"`
				ItemID string              `json:"item_id"`
				Result deployResultPayload `json:"result"`
			}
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
				reqPrefix := eventRequestPrefix(ev.ID)
				for _, id := range targets {
					if needsPerson {
						lastDeployReportByItem[id] = deployReportBlocker{key: key, reqPrefix: reqPrefix}
					} else {
						delete(lastDeployReportByItem, id)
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
				delete(lastDeployReportByItem, id)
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
				if p.Subject.Kind == "item" && trimBlank(p.Ask) != "approve" {
					itemID := trimBlank(p.Subject.ID)
					if runID := activeDeployRunByItem[itemID]; runID != "" {
						scan.deployByFlag[fid] = runID
						scan.deploySameTxByFlag[fid] = true
					} else if rep, ok := lastDeployReportByItem[itemID]; ok {
						reqPrefix := eventRequestPrefix(ev.ID)
						sameTx := reqPrefix != "" && reqPrefix == rep.reqPrefix
						if sameTx || trimBlank(p.Ask) == "decide" {
							scan.deployByFlag[fid] = rep.key
							scan.deploySameTxByFlag[fid] = sameTx
						}
					}
				}
			}
		}
	}

	var activeReleaseIDs []string
	for id, tr := range releases {
		if tr != nil && tr.active {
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
		if depKey := scan.deployByFlag[fid]; depKey != "" && (rec.stage == stageDeploy || scan.deploySameTxByFlag[fid]) {
			return formatKindBlockerKey(ws, "deploy", depKey, redact, dig)
		}
	}
	if rec.stage == stageRelease && fid != "" && rec.caseDoc.DecisionKind != "plan_approval" && rec.itemID != "" {
		if relID := scan.activeReleaseByItem[rec.itemID]; relID != "" {
			return formatKindBlockerKey(ws, "release", relID, redact, dig)
		}
	}
	return ""
}

func formatExplicitBlockerKey(ws, raw string, redact bool, dig digester) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	if redact {
		return "blocker-" + dig.short("blocker:explicit", ws+"\x00"+trimmed, 12)
	}
	if len(trimmed) <= 120 && plainBlockerToken.MatchString(trimmed) {
		return trimmed
	}
	return dig.safeSlug(trimmed)
}

func formatKindBlockerKey(ws, kind, raw string, redact bool, dig digester) string {
	trimmed := trimBlank(raw)
	if trimmed == "" {
		return ""
	}
	if redact {
		return "blocker-" + dig.short("blocker:"+kind, ws+"\x00"+trimmed, 12)
	}
	return kind + ":" + dig.safeSlug(trimmed)
}

func formatBaseRedBlockerKey(ws, canonicalRepo, baseSHA string, redact bool, dig digester) string {
	sha := trimBlank(baseSHA)
	if sha == "" {
		return ""
	}
	if redact {
		return "blocker-" + dig.short("blocker:base-red", ws+"\x00"+canonicalRepo+"\x00"+sha, 12)
	}
	shaSlug := dig.safeSlug(sha)
	if canonicalRepo == "" {
		return "base-red:" + shaSlug
	}
	return "base-red:" + canonicalRepo + ":" + shaSlug
}

func isActivePendingWorkItem(it *itemState) bool {
	return it != nil && it.workstreamKnown && !it.done && it.status != "dropped" && it.status != "shelved" && it.terminalAtSeq == 0
}

func buildActiveDependentsByWorkstream(
	items map[string]*itemState,
	slicesByID map[string]*sliceState,
	repoRenames map[string]string,
) map[string]map[string][]string {
	activeByWS := map[string][]*itemState{}
	for _, it := range items {
		if isActivePendingWorkItem(it) {
			ws := normalizedWorkstream(it.workstream)
			activeByWS[ws] = append(activeByWS[ws], it)
		}
	}
	out := make(map[string]map[string][]string, len(activeByWS))
	for ws, wsItems := range activeByWS {
		slices.SortFunc(wsItems, func(a, b *itemState) int { return strings.Compare(a.id, b.id) })
		dependents := make(map[string][]string, len(wsItems))
		for _, cand := range wsItems {
			deps := activeBlockingDependencies(cand, slicesByID, repoRenames)
			for _, dep := range deps {
				for _, target := range wsItems {
					if target.id == cand.id {
						continue
					}
					if matchesItemReference(target, dep.raw, dep.canonRef, repoRenames) {
						if !slices.Contains(dependents[target.id], cand.id) {
							dependents[target.id] = append(dependents[target.id], cand.id)
						}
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
		if matchesItemReference(it, trimmed, canon, repoRenames) {
			return
		}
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
		if ec.entry.BlockerKey == "" {
			if ec.hasBlockedItems {
				n := len(ec.blockedItemIDs)
				ec.entry.BlockedItems = &n
			}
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
		allKnown := true
		union := map[string]bool{}
		for _, idx := range idxs {
			if !encoded[idx].hasBlockedItems {
				allKnown = false
				continue
			}
			for _, id := range encoded[idx].blockedItemIDs {
				union[id] = true
			}
		}
		if allKnown {
			n := len(union)
			for _, idx := range idxs {
				count := n
				encoded[idx].entry.BlockedItems = &count
			}
			continue
		}
		for _, idx := range idxs {
			if encoded[idx].hasBlockedItems {
				n := len(encoded[idx].blockedItemIDs)
				encoded[idx].entry.BlockedItems = &n
			}
		}
	}
}
