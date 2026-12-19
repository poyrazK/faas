package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

const (
	ManagedPostgresRestoreDrillScheduleMinSeconds = 3600
	ManagedPostgresRestoreDrillScheduleMaxSeconds = 30 * 24 * 3600
)

// SetManagedPostgresRestoreDrillScheduleRequest enables or updates a database's
// recurring restore check. Omitted checks preserve the saved checks. An
// identical request preserves the next run.
type SetManagedPostgresRestoreDrillScheduleRequest struct {
	EverySeconds int                                   `json:"every_seconds"`
	ExpectTable  string                                `json:"expect_table,omitempty"`
	Checks       []ManagedPostgresRestoreDrillRowCheck `json:"checks,omitempty"`
	CreateOnly   bool                                  `json:"create_only,omitempty"`
}

// ParseManagedPostgresRestoreDrillScheduleCadence validates the cadence used by schedules.
func ParseManagedPostgresRestoreDrillScheduleCadence(value string) (int, error) {
	duration, err := ParseManagedPostgresRestoreDrillMaxAge(value)
	if err != nil || duration%time.Second != 0 || duration < ManagedPostgresRestoreDrillScheduleMinSeconds*time.Second ||
		duration > ManagedPostgresRestoreDrillScheduleMaxSeconds*time.Second {
		return 0, ErrValidation("the schedule cadence must be a whole-second duration from 1h to 30d")
	}
	return int(duration / time.Second), nil
}

// UpdateManagedPostgresRestoreDrillScheduleRequest edits an active schedule.
// A missing cadence preserves it. Clearing saved row checks is explicit.
type UpdateManagedPostgresRestoreDrillScheduleRequest struct {
	EverySeconds     *int                                  `json:"every_seconds,omitempty"`
	ClearChecks      bool                                  `json:"clear_checks,omitempty"`
	Checks           []ManagedPostgresRestoreDrillRowCheck `json:"checks,omitempty"`
	ScheduleRevision string                                `json:"schedule_revision,omitempty"`
	ReviewDigest     string                                `json:"review_digest,omitempty"`
}

// PreviewManagedPostgresRestoreDrillScheduleUpdateRequest contains only the
// proposed replacement checks and optional cadence. The server reads the
// active revision while preparing the review.
type PreviewManagedPostgresRestoreDrillScheduleUpdateRequest struct {
	EverySeconds *int                                  `json:"every_seconds,omitempty"`
	Checks       []ManagedPostgresRestoreDrillRowCheck `json:"checks"`
}

func (r UpdateManagedPostgresRestoreDrillScheduleRequest) Validate() error {
	if r.EverySeconds == nil && !r.ClearChecks && len(r.Checks) == 0 {
		return ErrValidation("supply a cadence, replacement row checks, or explicitly clear the saved row checks")
	}
	if r.Checks != nil && (len(r.Checks) == 0 || r.ClearChecks) {
		return ErrValidation("supply at least one replacement row check and omit clear_checks")
	}
	if err := ValidateManagedPostgresRestoreDrillChecks(r.Checks); err != nil {
		return err
	}
	if r.ReviewDigest != "" && (len(r.Checks) == 0 || len(r.ReviewDigest) != 64 ||
		strings.Trim(r.ReviewDigest, "0123456789abcdef") != "") {
		return ErrValidation("review_digest must be a lowercase SHA-256 digest for replacement checks")
	}
	if r.EverySeconds != nil && (*r.EverySeconds < ManagedPostgresRestoreDrillScheduleMinSeconds ||
		*r.EverySeconds > ManagedPostgresRestoreDrillScheduleMaxSeconds) {
		return ErrValidation("every_seconds must be a cadence from 1h to 30d")
	}
	if r.ScheduleRevision != "" {
		if id, err := uuid.Parse(r.ScheduleRevision); err != nil || id == uuid.Nil || id.String() != r.ScheduleRevision {
			return ErrValidation("schedule_revision must be a canonical UUID")
		}
	}
	return nil
}

// ChecksReviewDigest identifies the proposed configuration, database and
// revision. It hashes the parsed checks in evaluation order, independent of
// whitespace and object key ordering in the input manifest.
func (r UpdateManagedPostgresRestoreDrillScheduleRequest) ChecksReviewDigest(databaseID, revision string) string {
	body, _ := json.Marshal(struct {
		Database string
		Revision string
		Cadence  *int
		Checks   []ManagedPostgresRestoreDrillRowCheck
	}{strings.ToLower(databaseID), revision, r.EverySeconds, r.Checks})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// CommandArgs pins the requested update to the revision shown in the preview.
func (r UpdateManagedPostgresRestoreDrillScheduleRequest) CommandArgs(databaseID, organization, revision string) []string {
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	args = append(args, "postgres", "drill", "schedule", "update", databaseID, "--schedule-revision", revision)
	if r.EverySeconds != nil {
		args = append(args, "--every", (time.Duration(*r.EverySeconds) * time.Second).String())
	}
	if r.ClearChecks {
		args = append(args, "--clear-checks")
	}
	if len(r.Checks) > 0 {
		args = append(args, "--checks", "<CHECKS_FILE>", "--review-digest", r.ChecksReviewDigest(databaseID, revision))
	}
	return append(args, "--json")
}

// ManagedPostgresRestoreDrillCheckChanges exposes check names and relative order.
type ManagedPostgresRestoreDrillCheckChanges struct {
	Added        []string `json:"added"`
	Removed      []string `json:"removed"`
	Modified     []string `json:"modified"`
	OrderChanged bool     `json:"order_changed"`
}

// ManagedPostgresRestoreDrillScheduleUpdatePreview describes the configuration
// that a revision-pinned update would produce.
type ManagedPostgresRestoreDrillScheduleUpdatePreview struct {
	EverySeconds     int                                      `json:"every_seconds"`
	NextDueAt        time.Time                                `json:"next_due_at"`
	CheckNames       []string                                 `json:"check_names"`
	ChangesRevision  bool                                     `json:"changes_revision"`
	StrictEvidence   string                                   `json:"strict_evidence"`
	ApplyCommandArgs []string                                 `json:"apply_command_args"`
	ReviewDigest     string                                   `json:"review_digest,omitempty"`
	CheckChanges     *ManagedPostgresRestoreDrillCheckChanges `json:"check_changes,omitempty"`
}

// WithChecksFile replaces the local manifest placeholder in the verified apply command.
func (p *ManagedPostgresRestoreDrillScheduleUpdatePreview) WithChecksFile(path string) error {
	if path == "" {
		return nil
	}
	if strings.IndexFunc(path, unicode.IsControl) >= 0 || p == nil || p.CheckChanges == nil {
		return ErrValidation("checks_file requires a replacement preview and a path without control characters")
	}
	i := slices.Index(p.ApplyCommandArgs, "--checks")
	if i < 0 || i+1 >= len(p.ApplyCommandArgs) || p.ApplyCommandArgs[i+1] != "<CHECKS_FILE>" {
		return ErrValidation("the update preview did not contain a manifest placeholder")
	}
	p.ApplyCommandArgs[i+1] = path
	return nil
}

// ManagedPostgresRestoreDrillScheduleVerification contains the follow-up after changing row checks.
type ManagedPostgresRestoreDrillScheduleVerification struct {
	RunNowCommandArgs          []string `json:"run_now_command_args"`
	StrictCheckCommandTemplate []string `json:"strict_check_command_args_template"`
	PinnedCheckCommandTemplate []string `json:"pinned_check_command_args_template,omitempty"`
}

func (s ManagedPostgresRestoreDrillSchedule) VerifyReplacementChecksArgs(organization string) *ManagedPostgresRestoreDrillScheduleVerification {
	prefix := []string{"gregale"}
	if organization != "" {
		prefix = append(prefix, "--org", organization)
	}
	prefix = append(prefix, "postgres", "drill")
	strict := append(slices.Clone(prefix), "check", s.SourceDatabaseID, "--max-age", "<MAX_AGE>", "--require-scheduled-checks", "--json")
	return &ManagedPostgresRestoreDrillScheduleVerification{
		RunNowCommandArgs:          append(prefix, "schedule", "run-now", s.SourceDatabaseID, "--schedule-revision", s.ScheduleRevision, "--wait", "--json"),
		StrictCheckCommandTemplate: strict,
		PinnedCheckCommandTemplate: slices.Insert(slices.Clone(strict), len(strict)-1, "--schedule-revision", s.ScheduleRevision),
	}
}

// RunManagedPostgresRestoreDrillScheduleRequest starts one run of the active schedule.
type RunManagedPostgresRestoreDrillScheduleRequest struct {
	RequestID        string `json:"request_id"`
	ScheduleRevision string `json:"schedule_revision,omitempty"`
}

func (r RunManagedPostgresRestoreDrillScheduleRequest) Validate() error {
	if id, err := uuid.Parse(r.RequestID); err != nil || id == uuid.Nil || id.String() != r.RequestID {
		return ErrValidation("request_id must be a canonical UUID")
	}
	if r.ScheduleRevision != "" {
		if id, err := uuid.Parse(r.ScheduleRevision); err != nil || id == uuid.Nil || id.String() != r.ScheduleRevision {
			return ErrValidation("schedule_revision must be a canonical UUID")
		}
	}
	return nil
}

// RunID returns the isolated run UUID used for this retryable scheduled start.
func (r RunManagedPostgresRestoreDrillScheduleRequest) RunID(databaseID string) string {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-restore-drill-run-now:"+strings.ToLower(databaseID)+":"+r.RequestID)).String()
}

func (c *Client) RunManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string, req RunManagedPostgresRestoreDrillScheduleRequest) (ManagedPostgresRestoreDrillRun, error) {
	var out ManagedPostgresRestoreDrillRun
	if err := req.Validate(); err != nil {
		return out, err
	}
	if err := c.do(ctx, http.MethodPost, managedPostgresRestoreDrillPath(organization, databaseID)+"/schedule/run-now", req, &out); err != nil {
		return out, err
	}
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || out.RunID != req.RunID(databaseID) ||
		out.ScheduleRevision == "" || req.ScheduleRevision != "" && out.ScheduleRevision != req.ScheduleRevision ||
		!out.RestoreDrillRowChecksConsistent() {
		return ManagedPostgresRestoreDrillRun{}, ErrValidation("the scheduled drill receipt did not match the request")
	}
	return out, nil
}

// ManagedPostgresRestoreDrillSchedule reports configuration, the most recent
// scheduled attempt, and the latest passing check for the current source.
type ManagedPostgresRestoreDrillSchedule struct {
	SourceDatabaseID     string                                            `json:"source_database_id"`
	Enabled              bool                                              `json:"enabled"`
	Status               string                                            `json:"status"`
	Code                 string                                            `json:"code"`
	NextAction           string                                            `json:"next_action"`
	Billing              string                                            `json:"billing"`
	EverySeconds         int                                               `json:"every_seconds,omitempty"`
	ExpectTable          string                                            `json:"expect_table,omitempty"`
	NextDueAt            *time.Time                                        `json:"next_due_at,omitempty"`
	RetryAt              *time.Time                                        `json:"retry_at,omitempty"`
	LastRunID            string                                            `json:"last_run_id,omitempty"`
	LastSuccess          *ManagedPostgresRestoreDrillRun                   `json:"last_success,omitempty"`
	ScheduleRevision     string                                            `json:"schedule_revision,omitempty"`
	CheckNames           []string                                          `json:"check_names,omitempty"`
	LastScheduledAttempt *ManagedPostgresRestoreDrillRun                   `json:"last_scheduled_attempt,omitempty"`
	UpdatePreview        *ManagedPostgresRestoreDrillScheduleUpdatePreview `json:"update_preview,omitempty"`
	UpdateVerification   *ManagedPostgresRestoreDrillScheduleVerification  `json:"update_verification,omitempty"`
}

func (c *Client) GetManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.managedPostgresRestoreDrillSchedule(ctx, http.MethodGet, organization, databaseID, nil)
}

func (c *Client) SetManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string, req SetManagedPostgresRestoreDrillScheduleRequest) (ManagedPostgresRestoreDrillSchedule, error) {
	if err := ValidateManagedPostgresRestoreDrillChecks(req.Checks); err != nil {
		return ManagedPostgresRestoreDrillSchedule{}, err
	}
	out, err := c.managedPostgresRestoreDrillSchedule(ctx, http.MethodPut, organization, databaseID, req)
	if err != nil {
		return out, err
	}
	if !slices.EqualFunc(req.Checks, out.CheckNames, func(check ManagedPostgresRestoreDrillRowCheck, name string) bool {
		return check.Name == name
	}) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the schedule did not confirm the requested row checks")
	}
	return out, nil
}

// PreviewManagedPostgresRestoreDrillScheduleUpdate reads the current schedule and its proposed update.
func (c *Client) PreviewManagedPostgresRestoreDrillScheduleUpdate(ctx context.Context, organization, databaseID string, req UpdateManagedPostgresRestoreDrillScheduleRequest) (ManagedPostgresRestoreDrillSchedule, error) {
	if err := req.Validate(); err != nil {
		return ManagedPostgresRestoreDrillSchedule{}, err
	}
	if req.ScheduleRevision != "" || req.ReviewDigest != "" {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("a preview reads the active schedule revision")
	}
	path := managedPostgresRestoreDrillPath(organization, databaseID) + "/schedule"
	var out ManagedPostgresRestoreDrillSchedule
	var err error
	if len(req.Checks) > 0 {
		proposed := PreviewManagedPostgresRestoreDrillScheduleUpdateRequest{EverySeconds: req.EverySeconds, Checks: req.Checks}
		out, err = c.readManagedPostgresRestoreDrillSchedule(ctx, http.MethodPost, path+"/preview-update", databaseID, proposed)
	} else {
		values := url.Values{}
		if req.EverySeconds != nil {
			values.Set("every_seconds", strconv.Itoa(*req.EverySeconds))
		}
		if req.ClearChecks {
			values.Set("clear_checks", "true")
		}
		out, err = c.readManagedPostgresRestoreDrillSchedule(ctx, http.MethodGet, path+"?"+values.Encode(), databaseID, nil)
	}
	if err != nil {
		return out, err
	}
	preview := out.UpdatePreview
	revision, revisionErr := uuid.Parse(out.ScheduleRevision)
	if !out.Enabled || revisionErr != nil || revision == uuid.Nil || revision.String() != out.ScheduleRevision || preview == nil {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the update preview did not confirm an active schedule revision")
	}
	every := out.EverySeconds
	if req.EverySeconds != nil {
		every = *req.EverySeconds
	}
	names := out.CheckNames
	if req.ClearChecks {
		names = nil
	}
	changed := every != out.EverySeconds || !slices.Equal(out.CheckNames, names)
	if len(req.Checks) > 0 {
		names = make([]string, len(req.Checks))
		for i, check := range req.Checks {
			names[i] = check.Name
		}
		changes := preview.CheckChanges
		if changes == nil || preview.ReviewDigest != req.ChecksReviewDigest(out.SourceDatabaseID, out.ScheduleRevision) {
			return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the update preview did not confirm the proposed check manifest")
		}
		changed = every != out.EverySeconds || !slices.Equal(out.CheckNames, names) || len(changes.Modified) != 0
		wantEvidence := "unchanged"
		if changed {
			wantEvidence = "fresh_run_required"
		}
		if preview.StrictEvidence != wantEvidence ||
			!validRestoreDrillCheckChanges(*changes, out.CheckNames, names) ||
			(!changed && !preview.NextDueAt.Equal(*out.NextDueAt)) {
			return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the update preview did not confirm the expected check changes")
		}
	}
	org, ok := backupReadActionOrganization(&ManagedPostgresRecoveryAction{CommandArgs: preview.ApplyCommandArgs}, organization)
	if !ok || preview.EverySeconds != every || preview.NextDueAt.IsZero() || !slices.Equal(preview.CheckNames, names) ||
		preview.ChangesRevision != changed || !slices.Equal(preview.ApplyCommandArgs, req.CommandArgs(out.SourceDatabaseID, org, out.ScheduleRevision)) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the update preview did not match the proposed schedule")
	}
	return out, nil
}

func validRestoreDrillCheckChanges(changes ManagedPostgresRestoreDrillCheckChanges, before, after []string) bool {
	var added, removed, retainedBefore, retainedAfter []string
	for _, name := range before {
		if slices.Contains(after, name) {
			retainedBefore = append(retainedBefore, name)
		} else {
			removed = append(removed, name)
		}
	}
	for _, name := range after {
		if slices.Contains(before, name) {
			retainedAfter = append(retainedAfter, name)
		} else {
			added = append(added, name)
		}
	}
	modified := make(map[string]bool, len(changes.Modified))
	for _, name := range changes.Modified {
		if modified[name] || !slices.Contains(retainedBefore, name) {
			return false
		}
		modified[name] = true
	}
	return slices.Equal(added, changes.Added) && slices.Equal(removed, changes.Removed) &&
		changes.OrderChanged == !slices.Equal(retainedBefore, retainedAfter)
}

// UpdateManagedPostgresRestoreDrillSchedule applies a partial edit to the reviewed revision.
func (c *Client) UpdateManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string, req UpdateManagedPostgresRestoreDrillScheduleRequest) (ManagedPostgresRestoreDrillSchedule, error) {
	if err := req.Validate(); err != nil {
		return ManagedPostgresRestoreDrillSchedule{}, err
	}
	if req.ScheduleRevision == "" {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("schedule_revision is required for a schedule update")
	}
	if len(req.Checks) > 0 && req.ReviewDigest != req.ChecksReviewDigest(databaseID, req.ScheduleRevision) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("replacement checks or cadence changed since the preview; review a new plan")
	}
	out, err := c.managedPostgresRestoreDrillSchedule(ctx, http.MethodPatch, organization, databaseID, req)
	if err != nil {
		return out, err
	}
	revision, revisionErr := uuid.Parse(out.ScheduleRevision)
	if !out.Enabled || revisionErr != nil || revision == uuid.Nil || revision.String() != out.ScheduleRevision ||
		(req.EverySeconds != nil && out.EverySeconds != *req.EverySeconds) || (req.ClearChecks && len(out.CheckNames) != 0) ||
		(len(req.Checks) > 0 && !slices.EqualFunc(req.Checks, out.CheckNames, func(check ManagedPostgresRestoreDrillRowCheck, name string) bool { return check.Name == name })) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the schedule did not confirm the requested update")
	}
	if len(req.Checks) > 0 && out.ScheduleRevision != req.ScheduleRevision {
		verification := out.UpdateVerification
		if verification == nil {
			return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the schedule update did not confirm follow-up verification")
		}
		org, ok := backupReadActionOrganization(&ManagedPostgresRecoveryAction{CommandArgs: verification.RunNowCommandArgs}, organization)
		want := out.VerifyReplacementChecksArgs(org)
		if !ok || !slices.Equal(want.RunNowCommandArgs, verification.RunNowCommandArgs) ||
			!slices.Equal(want.StrictCheckCommandTemplate, verification.StrictCheckCommandTemplate) ||
			(verification.PinnedCheckCommandTemplate != nil && !slices.Equal(want.PinnedCheckCommandTemplate, verification.PinnedCheckCommandTemplate)) {
			return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("the schedule update did not confirm follow-up verification")
		}
		// Derive the pin for older servers and preserve the CLI's pinned output.
		verification.PinnedCheckCommandTemplate = want.PinnedCheckCommandTemplate
		verification.StrictCheckCommandTemplate = slices.Clone(want.PinnedCheckCommandTemplate)
	}
	return out, nil
}

func (c *Client) DisableManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.managedPostgresRestoreDrillSchedule(ctx, http.MethodDelete, organization, databaseID, nil)
}

func (c *Client) managedPostgresRestoreDrillSchedule(ctx context.Context, method, organization, databaseID string, req any) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.readManagedPostgresRestoreDrillSchedule(ctx, method, managedPostgresRestoreDrillPath(organization, databaseID)+"/schedule", databaseID, req)
}

func (c *Client) readManagedPostgresRestoreDrillSchedule(ctx context.Context, method, path, databaseID string, req any) (ManagedPostgresRestoreDrillSchedule, error) {
	var out ManagedPostgresRestoreDrillSchedule
	request := c.do
	if method == http.MethodPost && strings.HasSuffix(path, "/schedule/preview-update") {
		request = c.doWithoutIdempotencyKey
	}
	if err := request(ctx, method, path, req, &out); err != nil {
		return out, err
	}
	validStatus := out.Status == "disabled" && !out.Enabled ||
		out.Enabled && (out.Status == "scheduled" || out.Status == "blocked")
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || !validStatus ||
		out.Code == "" || out.Billing != "standard_branch_usage" || out.NextAction == "" ||
		out.Enabled && (out.NextDueAt == nil || out.EverySeconds < ManagedPostgresRestoreDrillScheduleMinSeconds || out.EverySeconds > ManagedPostgresRestoreDrillScheduleMaxSeconds) ||
		(out.Status == "blocked") != (out.RetryAt != nil) ||
		len(out.CheckNames) > 0 && (!out.Enabled || out.ScheduleRevision == "") ||
		out.LastScheduledAttempt != nil && (!strings.EqualFold(out.LastScheduledAttempt.SourceDatabaseID, databaseID) ||
			out.LastScheduledAttempt.ScheduleRevision != out.ScheduleRevision || out.LastScheduledAttempt.RunID != out.LastRunID) ||
		out.LastSuccess != nil && (!strings.EqualFold(out.LastSuccess.SourceDatabaseID, databaseID) || out.LastSuccess.CheckedAt == nil) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("invalid restore drill schedule response")
	}
	return out, nil
}
