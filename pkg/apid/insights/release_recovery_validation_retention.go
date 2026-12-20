package insights

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type ReleaseRecoveryValidationRetentionRequest struct {
	ActivationID string
	SegmentIndex int
	FollowUpDays int
	After        string
	AsOf         time.Time
}

type ReleaseRecoveryRetentionEvidence struct {
	ReleaseID          string                         `json:"release_id,omitempty"`
	Segment            api.InsightFunnelSegmentFilter `json:"segment"`
	Path               string                         `json:"path"`
	Return             api.InsightStepRequest         `json:"return"`
	FollowUpDays       int                            `json:"follow_up_days"`
	AsOf               time.Time                      `json:"as_of"`
	Before             ReleaseRecoveryRetentionGroup  `json:"before"`
	After              ReleaseRecoveryRetentionGroup  `json:"after"`
	Overlap            int                            `json:"overlap"`
	GapPP              *float64                       `json:"gap_pp,omitempty"`
	BeforeCrossesFix   bool                           `json:"before_crosses_fix"`
	FullPreFixBaseline bool                           `json:"full_pre_fix_baseline,omitempty"`
}

type ReleaseRecoveryValidationRetention struct {
	ReleaseRecoveryRetentionEvidence
	ReadyAt              time.Time                       `json:"-"`
	OverlapAccounts      []ReleaseRecoveryOverlapAccount `json:"overlap_accounts"`
	NextOverlapCursor    string                          `json:"next_overlap_cursor,omitempty"`
	SaveHash             string                          `json:"save_hash,omitempty"`
	CapturedAt           *time.Time                      `json:"captured_at,omitempty"`
	SavedBaselineDiffers bool                            `json:"saved_baseline_differs,omitempty"`
}

type ReleaseRecoveryRetentionSnapshot struct {
	ReleaseRecoveryRetentionEvidence
	CapturedAt time.Time                         `json:"captured_at"`
	Target     *state.ReleaseRetentionTarget     `json:"target,omitempty"`
	Assessment *state.ReleaseRetentionAssessment `json:"assessment,omitempty"`
}

type ReleaseRecoveryRetentionStore interface {
	ReleaseRecoveryValidationStore
	state.ReleaseRecoveryRetentionSnapshotStore
}

var ErrReleaseRecoveryRetentionChanged = errors.New("the release recovery retention comparison changed")

var ErrReleaseRecoveryRetentionBaselineArchived = fmt.Errorf("%w: the fully pre-fix baseline is no longer available in retained events", ErrArchived)

type ReleaseRecoveryOverlapAccount struct {
	CustomerID  string `json:"customer_id"`
	Name        string `json:"name,omitempty"`
	ExternalRef string `json:"external_ref,omitempty"`
}

type ReleaseRecoveryRetentionGroup struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	Affected int       `json:"affected"`
	Eligible int       `json:"eligible"`
	Returned int       `json:"returned"`
	Rate     *float64  `json:"rate,omitempty"`
}

// CompareReleaseRecoveryValidationRetention replays the saved post-fix window
// and uses an equally long baseline with complete follow-up before activation.
func CompareReleaseRecoveryValidationRetention(ctx context.Context, store ReleaseRecoveryValidationStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, req ReleaseRecoveryValidationRetentionRequest, retentionDays int, now time.Time) (ReleaseRecoveryValidationRetention, error) {
	var out ReleaseRecoveryValidationRetention
	if req.FollowUpDays != 1 && req.FollowUpDays != 3 && req.FollowUpDays != 7 {
		return out, invalid("follow_up_days must be 1, 3, or 7")
	}
	cursor, err := accountCursor(req.After)
	if err != nil {
		return out, err
	}
	now = now.UTC().Truncate(time.Microsecond)
	replay, err := prepareReleaseRecoveryValidationReplay(environmentID, review, recovery, req.ActivationID, req.SegmentIndex)
	if err != nil {
		return out, err
	}
	asOf := req.AsOf.UTC()
	if asOf.IsZero() {
		asOf = now
	}
	if asOf.After(now) || asOf.Before(replay.validation.ObservationUntil) {
		return out, invalid("use the as_of timestamp from the retention comparison")
	}
	current, afterCount, err := replay.postFixPeriod(retentionDays, now)
	if err != nil {
		return out, err
	}
	span := time.Duration(req.FollowUpDays) * 24 * time.Hour
	// The entry window is exclusive at its end. Even the last entrant's
	// conversion deadline plus follow-up therefore precedes the activation.
	baselineEnd := current.From.Add(-replay.window - span)
	basis := Range{From: baselineEnd.Add(-current.Until.Sub(current.From)), Until: baselineEnd}
	if !ReleaseRecoveryWindowRetained(basis.From, now, retentionDays) {
		return out, ErrReleaseRecoveryRetentionBaselineArchived
	}
	if err := replay.resolveMembership(ctx, store, review, recovery, retentionDays, now); err != nil {
		return out, err
	}
	before, err := replay.affectedAccounts(ctx, store, basis)
	if err != nil {
		return out, err
	}
	after, err := replay.accounts(ctx, store, current, afterCount)
	if err != nil {
		return out, err
	}
	step := replay.query.Request.Steps[recovery.Step]
	beforeSteps := recoveryRetentionSteps(before, span)
	afterSteps := recoveryRetentionSteps(after, span)
	match := state.AnalyticsMatch{EnvironmentID: environmentID, Name: step.Event, Properties: step.Where}
	out.Before, err = countRecoveryRetention(ctx, store, match, basis, beforeSteps, asOf)
	if err != nil {
		return ReleaseRecoveryValidationRetention{}, err
	}
	out.After, err = countRecoveryRetention(ctx, store, match, current, afterSteps, asOf)
	if err != nil {
		return ReleaseRecoveryValidationRetention{}, err
	}
	if out.Before.Rate != nil && out.After.Rate != nil && out.Before.Eligible == out.Before.Affected && out.After.Eligible == out.After.Affected {
		gap := 100 * (*out.After.Rate - *out.Before.Rate)
		out.GapPP = &gap
	}
	beforeIDs := make(map[string]struct{}, len(beforeSteps))
	for _, step := range beforeSteps {
		beforeIDs[step.Unit.CustomerID] = struct{}{}
		if step.Deadline.After(out.ReadyAt) {
			out.ReadyAt = step.Deadline
		}
	}
	overlap := make([]string, 0)
	for _, step := range afterSteps {
		if step.Deadline.After(out.ReadyAt) {
			out.ReadyAt = step.Deadline
		}
		if _, ok := beforeIDs[step.Unit.CustomerID]; ok {
			overlap = append(overlap, step.Unit.CustomerID)
		}
	}
	slices.Sort(overlap)
	out.Overlap = len(overlap)
	out.OverlapAccounts = make([]ReleaseRecoveryOverlapAccount, 0, min(len(overlap), analyticsAccountsPageSize))
	for _, id := range overlap {
		if id <= cursor {
			continue
		}
		if len(out.OverlapAccounts) == analyticsAccountsPageSize {
			out.NextOverlapCursor = out.OverlapAccounts[len(out.OverlapAccounts)-1].CustomerID
			break
		}
		out.OverlapAccounts = append(out.OverlapAccounts, ReleaseRecoveryOverlapAccount{CustomerID: id})
	}
	out.ReleaseID, out.Segment, out.Path, out.Return = replay.validation.ReleaseID, replay.segment.Filter, replay.path, step
	out.FollowUpDays, out.AsOf = req.FollowUpDays, asOf
	out.FullPreFixBaseline = true
	if snapshot, ok := recovery.RetentionSnapshot(req); ok {
		out.CapturedAt = &snapshot.CapturedAt
		out.SavedBaselineDiffers = !snapshot.Before.From.Equal(basis.From) || !snapshot.Before.Until.Equal(basis.Until)
	} else if out.canSave() {
		out.SaveHash, err = out.evidenceHash()
		if err != nil {
			return ReleaseRecoveryValidationRetention{}, err
		}
	}
	return out, nil
}

func (r ReleaseRecoveryRetentionEvidence) canSave() bool {
	return r.Before.Affected+r.After.Affected > 0 && r.Before.Eligible == r.Before.Affected && r.After.Eligible == r.After.Affected
}

func (result ReleaseRecoveryRetentionEvidence) Snapshot(now time.Time) *ReleaseRecoveryRetentionSnapshot {
	if !result.canSave() {
		return nil
	}
	return &ReleaseRecoveryRetentionSnapshot{
		ReleaseRecoveryRetentionEvidence: result,
		CapturedAt:                       now.UTC().Truncate(time.Microsecond),
	}
}

// The hash ties a save to the aggregates displayed by the live report. It
// excludes account identities and the pagination state of the account list.
func (r ReleaseRecoveryRetentionEvidence) evidenceHash() (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func (recovery ReleaseRecovery) RetentionSnapshot(req ReleaseRecoveryValidationRetentionRequest) (ReleaseRecoveryRetentionSnapshot, bool) {
	if recovery.validationSettings == nil {
		return ReleaseRecoveryRetentionSnapshot{}, false
	}
	validation := recovery.validationSettings.Validations[req.ActivationID]
	snapshot, ok := validation.RetentionSnapshots[req.SegmentIndex][req.FollowUpDays]
	return snapshot, ok
}

func SaveReleaseRecoveryValidationRetention(ctx context.Context, store ReleaseRecoveryRetentionStore, environmentID string, review api.AnalyticsReleaseReview, recovery ReleaseRecovery, req ReleaseRecoveryValidationRetentionRequest, expectedHash string, retentionDays int, now time.Time) (ReleaseRecoveryRetentionSnapshot, error) {
	if snapshot, ok := recovery.RetentionSnapshot(req); ok {
		return snapshot, nil
	}
	var snapshot ReleaseRecoveryRetentionSnapshot
	if req.AsOf.IsZero() || len(expectedHash) != sha256.Size*2 {
		return snapshot, invalid("use the as_of timestamp and save_hash from the retention comparison")
	}
	result, err := CompareReleaseRecoveryValidationRetention(ctx, store, environmentID, review, recovery, req, retentionDays, now)
	if err != nil {
		return snapshot, err
	}
	capture := result.Snapshot(now)
	if capture == nil || result.SaveHash != expectedHash {
		return snapshot, ErrReleaseRecoveryRetentionChanged
	}
	raw, err := json.Marshal(capture)
	if err != nil {
		return snapshot, err
	}
	stored, err := store.SaveReleaseRecoveryRetentionSnapshot(ctx, environmentID, review.ID, recovery.ID, req.ActivationID, req.SegmentIndex, req.FollowUpDays, raw)
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal(stored, &snapshot)
	return snapshot, err
}

func recoveryRetentionSteps(group releaseRecoveryValidationAccountSet, span time.Duration) []state.AnalyticsStep {
	steps := make([]state.AnalyticsStep, 0, len(group.matches))
	for _, account := range group.matches {
		anchor := account.first.Add(group.sample.run.window)
		if event, ok := group.sample.events[account.ref.CustomerID]; ok {
			anchor = event.At
		}
		steps = append(steps, state.AnalyticsStep{Unit: account.ref, After: anchor, Deadline: anchor.Add(span)})
	}
	return steps
}

func countRecoveryRetention(ctx context.Context, store Store, match state.AnalyticsMatch, entry Range, steps []state.AnalyticsStep, now time.Time) (ReleaseRecoveryRetentionGroup, error) {
	group := ReleaseRecoveryRetentionGroup{From: entry.From, Until: entry.Until, Affected: len(steps)}
	eligible := make([]state.AnalyticsStep, 0, len(steps))
	for _, step := range steps {
		if !step.Deadline.After(now) {
			eligible = append(eligible, step)
		}
	}
	if len(eligible) == 0 {
		return group, nil
	}
	returned, err := store.AnalyticsNextSteps(ctx, match, state.AnalyticsUnitCustomer, eligible)
	if err != nil {
		return group, err
	}
	group.Eligible, group.Returned = len(eligible), len(returned)
	rate := float64(group.Returned) / float64(group.Eligible)
	group.Rate = &rate
	return group, nil
}
