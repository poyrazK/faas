// adr: 570
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/lruutil"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type PublicRoutingInputs struct {
	Scope, RequestedReleaseID, RequestedRevisionID, HostDeploymentID, HostScope, VersionKey string
	Valid, ResolveRelease, ReleasePresent, RevisionPresent, Async, Smoke                    bool
}

type PublicRoutingSnapshot struct {
	CacheStageID                                                     string `json:",omitempty"`
	CacheStageRevision                                               int64  `json:",omitempty"`
	ReleaseExclusive                                                 bool   `json:",omitempty"`
	AppID, AccountID, Scope                                          string
	ReleaseRequested, ReleaseID, ReleaseDeploymentID, ReleaseVerdict string
	ReleaseResolved                                                  bool
	RevisionID                                                       string
	RevisionChecked, RevisionAllowed                                 bool
	HostDeploymentID, HostScope                                      string
	HostChecked, HostAllowed, Async                                  bool
	Weights                                                          []DeploymentWeightsRow
	// Audiences are in-flight canaries that serve chosen customers first
	// (ADR-20261224150000), read with the roster.
	Audiences []state.CanaryAudienceTarget `json:",omitempty"`
	// RosterScope is set when the production lane's roster came from the
	// other production scope (a project app still on the legacy default
	// scope); the selected deployment is admitted there.
	RosterScope          string `json:",omitempty"`
	SelectedDeploymentID string `json:"-"`
	SelectionReason      string `json:"-"`
}

type PublicRoutingPinner func(context.Context, App, PublicRoutingInputs) (PublicRoutingSnapshot, error)
type publicRoutingSnapshotKey struct{}

func (h *Handler) WithPublicRoutingPolicy(pin PublicRoutingPinner) *Handler {
	h.publicRoutingPolicy = pin
	return h
}

// Parse on a private header copy. The existing public pin gate owns error
// contracts, forwarded headers and browser cookie mutations after this read.
func publicRoutingInputs(r *http.Request, app App, versionKey, smoke string, async bool) PublicRoutingInputs {
	scope := app.Scope
	if scope == "" && app.ProjectID != "" && !app.IsPreview {
		scope = "production"
	}
	inputs := PublicRoutingInputs{Scope: scope, VersionKey: versionKey, Valid: true, Async: async,
		HostDeploymentID: app.PinnedDeploymentID, HostScope: app.PinnedDeploymentScope, Smoke: smoke != ""}
	if inputs.Smoke {
		inputs.HostDeploymentID, inputs.HostScope = smoke, app.Scope
		return inputs
	}
	copyRequest := r.Clone(r.Context())
	_, revisionPresent := copyRequest.Header[http.CanonicalHeaderKey(api.RevisionHeader)]
	_, releasePresent := copyRequest.Header[http.CanonicalHeaderKey(api.ReleaseHeader)]
	if isWebSocketHandshake(copyRequest) {
		protocol, present, invalid := consumeManagedReleaseSubprotocol(copyRequest)
		if invalid || present && (revisionPresent || releasePresent) {
			inputs.Valid = false
			return inputs
		}
		if present {
			copyRequest.Header.Set(api.ReleaseHeader, protocol)
			releasePresent = true
		}
		if app.ProjectID != "" && !app.IsPreview && app.PinnedDeploymentID == "" && !revisionPresent && !releasePresent {
			cookie, present, duplicate := managedReleaseContextCookieValue(copyRequest)
			if duplicate {
				inputs.Valid = false
				return inputs
			}
			if present {
				copyRequest.Header.Set(api.ReleaseHeader, cookie)
				releasePresent = true
			}
		}
	}
	inputs.ReleasePresent, inputs.RevisionPresent = releasePresent, revisionPresent
	if releasePresent && revisionPresent {
		inputs.Valid = false
		return inputs
	}
	if releasePresent {
		inputs.RequestedReleaseID, inputs.Valid = publicRoutingUUID(copyRequest.Header.Values(api.ReleaseHeader))
		if app.IsPreview || app.PinnedDeploymentID != "" {
			inputs.Valid = false
		}
	}
	if revisionPresent {
		inputs.RequestedRevisionID, inputs.Valid = publicRoutingUUID(copyRequest.Header.Values(api.RevisionHeader))
		if app.RevisionPinTTLSeconds <= 0 || app.PinnedDeploymentID != "" {
			inputs.Valid = false
		}
	}
	inputs.ResolveRelease = inputs.Valid && app.PinnedDeploymentID == "" && !app.IsPreview &&
		(releasePresent || app.ProjectID != "" && !revisionPresent && !async)
	return inputs
}

func publicRoutingUUID(values []string) (string, bool) {
	if len(values) != 1 || len(values[0]) != 36 {
		return "", false
	}
	id, err := uuid.Parse(values[0])
	if err != nil {
		return "", false
	}
	return id.String(), true
}

func (h *Handler) pinPublicRoutingPolicy(w http.ResponseWriter, r *http.Request, app App, inputs PublicRoutingInputs) bool {
	if h.publicRoutingPolicy == nil || !inputs.Valid {
		return false
	}
	defer measureTrafficPhase(r.Context(), trafficPolicy)()
	// A warm view answers from memory. A cold read keeps the routing read
	// bound for its first attempt and may retry within the cold bound
	// (ADR-20261027085556 amendment 1).
	bounded, cancel := context.WithTimeout(r.Context(), api.TrafficPublicRoutingColdReadTimeout)
	defer cancel()
	source, err := h.publicRoutingPolicy(bounded, app, inputs)
	if err == nil {
		err = bounded.Err()
	}
	readErr := err != nil
	if err == nil {
		err = validatePublicRoutingSnapshot(source, app, inputs)
	}
	if err != nil {
		if handleForwardRequestCancellation(w, r, true) {
			return true
		}
		return h.refusePublicRouting(w, r, app, publicRoutingReadStage(err, readErr), err, nil)
	}
	encoded, err := json.Marshal(source)
	if err != nil {
		return h.refusePublicRouting(w, r, app, "routing_encode", err, nil)
	}
	sealed, err := h.publicRoutingFreezes.seal(encoded)
	if err != nil {
		return h.refusePublicRouting(w, r, app, "routing_encode", err, nil)
	}
	frozen := sealed.frozen
	h.selectPublicRoutingDeployment(r, app, inputs, &frozen)
	if frozen.SelectedDeploymentID == "" && !inputs.Async && frozen.ReleaseVerdict != "gone" && frozen.ReleaseVerdict != "conflict" &&
		(!frozen.RevisionChecked || frozen.RevisionAllowed) {
		// A verified empty deployment roster is an availability condition,
		// including a newly created app. It must not be mistaken for an
		// unverified policy or fall through to mutable backend selection.
		// A project app resolves its release first; with no release member
		// it reads the same roster, so an empty one is the same condition
		// (prod 2026-11-15: a project app whose deploys all failed answered
		// "could not verify this route's traffic policy" for its lifetime).
		if len(frozen.Weights) == 0 && inputs.HostDeploymentID == "" && !inputs.RevisionPresent {
			recordTrafficPolicyStage(r.Context(), "routing_empty_roster")
			markTrafficPhase(r.Context(), trafficCapacity)
			recordTrafficRefusal(r.Context(), "capacity")
			w.Header().Set("Retry-After", "1")
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
				"No deployment available", "The app has no routable deployment. Retry after a deployment is available."))
			return true
		}
		// A verified refusal of an alias pin is the target's lifecycle, not an
		// unverified policy: after a rollback superseded the alias target it
		// answered 503 traffic_policy_unavailable instead of hunt #8's 409.
		if frozen.HostChecked && !frozen.HostAllowed {
			if notServing := h.pinnedDeploymentNotServing(r.Context(), app, inputs.HostDeploymentID); notServing != nil {
				recordTrafficPolicyStage(r.Context(), publicRoutingSelectionStage(frozen))
				api.WriteProblem(w, notServing)
				return true
			}
		}
		return h.refusePublicRouting(w, r, app, publicRoutingSelectionStage(frozen), nil, &frozen)
	}
	proof, err := sealed.proof(TrafficPolicyRevision(r.Context()))
	if err != nil {
		return h.refusePublicRouting(w, r, app, "routing_encode", err, nil)
	}
	ctx := context.WithValue(r.Context(), publicRoutingSnapshotKey{}, frozen)
	*r = *r.WithContext(context.WithValue(ctx, effectiveTrafficPolicyKey{}, proof))
	return false
}

// publicRoutingRefusalLogInterval bounds the refusal log to one line per
// gateway per interval; the traffic decision records every refusal's stage.
const publicRoutingRefusalLogInterval = 10 * time.Second

type publicRoutingRefusalLog struct {
	next       atomic.Int64 // unix nanoseconds before which lines are suppressed
	suppressed atomic.Int64
}

// allow reports whether a line may be written now, and how many refusals
// were not logged since the previous line.
func (l *publicRoutingRefusalLog) allow(now time.Time) (bool, int64) {
	next := l.next.Load()
	if now.UnixNano() < next || !l.next.CompareAndSwap(next, now.Add(publicRoutingRefusalLogInterval).UnixNano()) {
		l.suppressed.Add(1)
		return false, 0
	}
	return true, l.suppressed.Swap(0)
}

// refusePublicRouting refuses with policy_unavailable, records the stage on
// the traffic decision and logs the cause (rate-limited). The read error was
// previously swallowed, so rc.296's refusals could not be attributed.
func (h *Handler) refusePublicRouting(w http.ResponseWriter, r *http.Request, app App, stage string, err error, snapshot *PublicRoutingSnapshot) bool {
	recordTrafficPolicyStage(r.Context(), stage)
	if h.log != nil {
		if ok, suppressed := h.publicRoutingRefusals.allow(time.Now()); ok {
			attrs := []any{"app_id", app.ID, "stage", stage, "suppressed", suppressed}
			if err != nil {
				attrs = append(attrs, "err", err)
			}
			if snapshot != nil {
				attrs = append(attrs, "weights", len(snapshot.Weights), "release_verdict", snapshot.ReleaseVerdict,
					"host_checked", snapshot.HostChecked, "host_allowed", snapshot.HostAllowed,
					"revision_checked", snapshot.RevisionChecked, "revision_allowed", snapshot.RevisionAllowed)
			}
			h.log.Warn("gateway: public routing refused with policy_unavailable", attrs...)
		}
	}
	h.writeTrafficPolicyUnavailable(w, r)
	return true
}

// publicRoutingReadStage classifies a refused routing read for the traffic
// decision. readErr is false when the read succeeded and validation failed.
func publicRoutingReadStage(err error, readErr bool) string {
	switch {
	case !readErr:
		return "routing_snapshot_invalid"
	case errors.Is(err, context.DeadlineExceeded):
		return "routing_read_timeout"
	case errors.Is(err, state.ErrNotFound):
		return "routing_owner_unverified"
	default:
		return "routing_read_error"
	}
}

// publicRoutingSelectionStage classifies a verified snapshot that selected
// no deployment.
func publicRoutingSelectionStage(snapshot PublicRoutingSnapshot) string {
	switch {
	case snapshot.HostChecked && !snapshot.HostAllowed:
		return "routing_host_pin_denied"
	case len(snapshot.Weights) == 0:
		return "routing_empty_roster"
	default:
		return "routing_no_selection"
	}
}

func validatePublicRoutingSnapshot(snapshot PublicRoutingSnapshot, app App, inputs PublicRoutingInputs) error {
	if snapshot.AppID != app.ID || snapshot.AccountID != app.AccountID || snapshot.Scope != inputs.Scope || snapshot.Async != inputs.Async ||
		snapshot.ReleaseResolved != inputs.ResolveRelease || snapshot.ReleaseRequested != inputs.RequestedReleaseID ||
		snapshot.RevisionID != inputs.RequestedRevisionID || snapshot.HostDeploymentID != inputs.HostDeploymentID || snapshot.HostScope != inputs.HostScope ||
		len(snapshot.Weights) > api.TrafficPolicyMaxDeployments {
		return errors.New("unverified public routing snapshot")
	}
	if inputs.RevisionPresent && !snapshot.RevisionChecked || inputs.HostDeploymentID != "" && !snapshot.HostChecked {
		return errors.New("missing public pin verdict")
	}
	if inputs.ResolveRelease && snapshot.ReleaseVerdict != "allowed" && snapshot.ReleaseVerdict != "gone" && snapshot.ReleaseVerdict != "conflict" {
		return errors.New("missing public release verdict")
	}
	if snapshot.RosterScope != "" && (!state.IsProductionRoutingScope(inputs.Scope) || !state.IsProductionRoutingScope(snapshot.RosterScope) ||
		snapshot.RosterScope == inputs.Scope || inputs.Scope == "" && snapshot.RosterScope == state.DefaultEnvScope) {
		return errors.New("invalid public routing roster scope")
	}
	seen := make(map[string]bool, len(snapshot.Weights))
	for _, weight := range snapshot.Weights {
		if weight.ID == "" || weight.TrafficPercent <= 0 || weight.TrafficPercent > api.TrafficPolicyMaxWeight || seen[weight.ID] {
			return errors.New("invalid public routing weights")
		}
		seen[weight.ID] = true
	}
	for _, target := range snapshot.Audiences {
		if target.DeploymentID == "" || target.Audience.Empty() {
			return errors.New("invalid public routing audience")
		}
	}
	return nil
}

func (h *Handler) selectPublicRoutingDeployment(r *http.Request, app App, inputs PublicRoutingInputs, snapshot *PublicRoutingSnapshot) {
	switch {
	case snapshot.HostAllowed:
		snapshot.SelectedDeploymentID, snapshot.SelectionReason = snapshot.HostDeploymentID, "host"
	case snapshot.ReleaseVerdict == "gone" || snapshot.ReleaseVerdict == "conflict":
		return
	case snapshot.ReleaseDeploymentID != "":
		snapshot.SelectedDeploymentID, snapshot.SelectionReason = snapshot.ReleaseDeploymentID, "release"
	case snapshot.RevisionChecked:
		if snapshot.RevisionAllowed {
			snapshot.SelectedDeploymentID, snapshot.SelectionReason = snapshot.RevisionID, "revision"
		}
	case inputs.Async:
		return
	default:
		// Chosen customers beat session and version affinity: both would keep
		// a customer on the release the canary is replacing. An empty roster
		// stays an availability refusal.
		if deployment := h.canaryAudienceDeployment(r, app, inputs, snapshot.Audiences); deployment != "" && len(snapshot.Weights) > 0 {
			snapshot.SelectedDeploymentID, snapshot.SelectionReason = deployment, "audience"
			return
		}
		if inputs.VersionKey == "" && h.sessionAffinity(app) {
			preferred := h.affinityTargetFromRequest(r, app.ID)
			if picker, ok := h.backend.(affinityPicker); ok && preferred != "" {
				candidate := picker.PickForInstance(app.ID, preferred)
				if candidate.OK && candidate.Target.InstanceID == preferred {
					for _, weight := range snapshot.Weights {
						if weight.ID == candidate.Target.DeploymentID {
							snapshot.SelectedDeploymentID, snapshot.SelectionReason = weight.ID, "session"
							return
						}
					}
				}
			}
		}
		if inputs.VersionKey != "" {
			snapshot.SelectedDeploymentID, _ = AffinityDeploymentFromWeights(app.ID, inputs.VersionKey, snapshot.Weights)
			snapshot.SelectionReason = "version"
			return
		}
		snapshot.SelectedDeploymentID, _ = h.publicRoutingStride.pick(app, inputs.Scope, snapshot.Weights)
		snapshot.SelectionReason = "weighted"
	}
}

// admissionScope is the scope the selected deployment is admitted in. A
// deployment picked from a roster read in the other production scope is
// admitted in that scope, as the weighted picker's wakes were.
func (s PublicRoutingSnapshot) admissionScope() string {
	switch s.SelectionReason {
	case "weighted", "version", "session", "audience":
		if s.RosterScope != "" {
			return s.RosterScope
		}
	}
	return s.Scope
}

// Only the bounded per-app cursor is retained. Every choice uses the frozen
// request roster, so refreshes, retries and cold admission cannot substitute
// the mutable backend's weights or select an unverified sibling.
type publicRoutingStride struct {
	mu      sync.Mutex
	cursors *lruutil.LRU[string, uint64]
}

func (s *publicRoutingStride) pick(app App, scope string, rows []DeploymentWeightsRow) (string, bool) {
	weights := buildDeploymentWeights(rows)
	if app.ID == "" || len(weights) == 0 {
		return "", false
	}
	if len(weights) == 1 {
		return weights[0].DeploymentID, true
	}
	cumulative := buildCumulativeWeights(weights)
	total := cumulative[len(cumulative)-1]
	if total <= 0 {
		return "", false
	}
	key := app.AccountID + "\x00" + app.ID + "\x00" + scope
	s.mu.Lock()
	if s.cursors == nil {
		s.cursors = lruutil.New[string, uint64](RouteCacheCap)
	}
	cursor, _ := s.cursors.Get(key)
	s.cursors.Put(key, cursor+1)
	s.mu.Unlock()
	slot := int(cursor % uint64(total))
	if sequence := smoothWeightSequence(weights); len(sequence) == 100 {
		return weights[sequence[slot]].DeploymentID, true
	}
	for i, upper := range cumulative {
		if slot < upper {
			return weights[i].DeploymentID, true
		}
	}
	return "", false
}

func publicRoutingSnapshot(ctx context.Context) (PublicRoutingSnapshot, bool) {
	snapshot, ok := ctx.Value(publicRoutingSnapshotKey{}).(PublicRoutingSnapshot)
	return snapshot, ok
}

func pickPublicDeployment(backend Backend, app, deployment, preferred string) PickResult {
	if picker, ok := backend.(interface {
		PickForDeploymentInstance(string, string, string) PickResult
	}); ok {
		return picker.PickForDeploymentInstance(app, deployment, preferred)
	}
	if picker, ok := backend.(deploymentTargetPicker); ok {
		return picker.PickForDeployment(app, deployment)
	}
	return PickResult{}
}

func (h *Handler) resolvePublicProjectRelease(ctx context.Context, app, scope, requested string) (string, string, error) {
	if h.publicRoutingPolicy == nil {
		return h.backend.(projectReleaseResolver).ResolveProjectRelease(ctx, app, scope, requested)
	}
	snapshot, ok := publicRoutingSnapshot(ctx)
	if !ok || snapshot.AppID != app || snapshot.Scope != scope || !snapshot.ReleaseResolved || snapshot.ReleaseRequested != requested {
		return "", "", errors.New("public release snapshot unavailable")
	}
	switch snapshot.ReleaseVerdict {
	case "gone":
		return "", "", ErrReleaseGone
	case "conflict":
		return "", "", ErrReleaseConflict
	default:
		return snapshot.ReleaseID, snapshot.ReleaseDeploymentID, nil
	}
}

func (h *Handler) resolvePublicRevisionPin(ctx context.Context, app, scope, deployment string) (bool, error) {
	if h.publicRoutingPolicy == nil {
		return h.backend.(revisionPinResolver).ResolveRevisionPin(ctx, app, scope, deployment)
	}
	snapshot, ok := publicRoutingSnapshot(ctx)
	if !ok || snapshot.AppID != app || snapshot.Scope != scope || !snapshot.RevisionChecked || snapshot.RevisionID != deployment {
		return false, errors.New("public revision snapshot unavailable")
	}
	return snapshot.RevisionAllowed, nil
}
