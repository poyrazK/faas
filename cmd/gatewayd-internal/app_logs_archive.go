// cmd/gatewayd-internal/app_logs_archive.go — log-archive read-back
// handler (issue #562 PR-B). Companion to cmd/gatewayd-internal/
// app_logs.go (the live-stream handler); together they own
// `GET /v1/apps/{slug}/logs`. The two handlers split on
// `?archive=1`:
//
//   - ?archive=1 (PR-B, this file)  → serve historical lines from
//     s3://{bucket}/faas-logs/{instance}/{YYYY}/{MM}/{DD}.jsonl.gz.
//     Customer picks the (instance, day) tuple; gatewayd-internal fetches
//     the gzipped object, decompresses, and emits the same
//     `event: log` SSE envelope the live stream emits so the SDK
//     decoder (pkg/api/sse.go) treats the two paths interchangeably.
//   - ?archive unset                  → live stream (PR-2, app_logs.go).
//
// Why two handlers split on a query param (instead of a separate
// route):
//
//   - The customer-facing API surface is one URL, not two. The
//     live-stream + archive surfaces compose naturally on the
//     client: "follow tail for 60s, then ?archive=1 to walk back
//     the history". Splitting into /logs (live) + /logs/archive
//     (history) would force the client to pick a mount point up
//     front and bolt on cross-URL correlation by hand.
//   - The auth chain is identical. Both paths need the bearer /
//     session / MFA / scope gate (api.ScopesReadSurface), the
//     IDOR-safe LoadApp (the customer's account owns the app
//     regardless of archive mode), and the per-IP AuthLimit
//     bucket (the spec §11 10/min/IP rule applies to read-back
//     just as much as live).
//   - The plan-gate is identical too. Plan.LogArchiveEnabled()
//     is the only archive-specific check — and it sits at the top
//     of this handler, before S3 is touched, so a plan without
//     archive entitlement gets a 402 the same way it would for any
//     other plan-gated surface.
//
// Wire shape (issue #562 AC3): the read-back stream emits the
// exact `event: log` envelope apislogs.RenderAppLogEvent writes,
// frame-for-frame. A consumer that follows the live stream can
// transparently swap to ?archive=1 by reconnecting with the new
// query string — same event names, same payload keys, same flush
// cadence. Terminal frames:
//
//	event: end  data: {"reason":"archive_complete"}    (success)
//	event: end  data: {"reason":"archive_missing"}     (S3 404)
//	event: end  data: {"reason":"archive_degraded"}    (gzip / S3 5xx)
//
// The three reason strings are the stable vocabulary the SDK
// branches on; renaming any is a breaking change to
// `pkg/api/sse.go::IsArchiveTerminatedReason`.
//
// Auth chain: bearer / session / MFA / scope / IDOR-safe LoadApp
// via pkg/auth.Middleware (ADR-046) — same surface the live
// handler uses (cmd/gatewayd-internal/app_logs.go::ServeHTTP).
// The carrier here is ServeHTTP; stream() does the plan-gate +
// query validation + S3 fetch + SSE pump.

package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apislogs"
	mwauth "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/logarchive"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/wire"
)

// archiveQueryDateLayout is the canonical ?date= format. The
// archive bucket key is YYYY/MM/DD; ?date= accepts the same shape
// the customer sees in the live-stream UI (YYYY-MM-DD). Lifted
// into a const so the validation regex below has a single source
// of truth and goconst stops nagging on the literal.
const archiveQueryDateLayout = "2006-01-02"

// Archive-end-reason vocabulary. Stable wire contract (issue #562
// AC3 / Wire shape comment above) — the SDK branches on these
// strings, so renaming is a breaking change. Pinning them here is
// also the goconst enforcement: the three-terminal frame names
// appear in renderArchiveTerminal's call sites + the test corpus
// + the doc-comment block above.
const (
	archiveReasonComplete = "archive_complete"
	archiveReasonMissing  = "archive_missing"
	archiveReasonDegraded = "archive_degraded"
)

// archiveDateRegex pins the ?date= format to YYYY-MM-DD. Defends
// against path-traversal-shaped strings ("..", "2025-01-01/",
// "2025/01/01") before they reach the S3 key — the bucket proxy
// is a single-purpose handler that has no business surfacing
// arbitrary key shapes. The regex is anchored on both ends and
// rejects anything that isn't a four-digit year + two-digit
// month + two-digit day.
var archiveDateRegex = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// archiveInstanceRegex caps ?instance= to a safe character set.
// Firecracker instance ids are normally UUIDs (36 chars, hex +
// dashes) but the spool accepts any string up to
// logarchive.MaxInstanceIDLen (128) — the bucket-proxy uses the
// same lenient shape and rejects anything outside
// [A-Za-z0-9._-]. The character class forecloses the
// path-traversal surface (no slashes, no backslashes, no NUL) at
// the handler boundary, not at S3.
var archiveInstanceRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ArchiveLogsHandler owns the ?archive=1 branch of
// `GET /v1/apps/{slug}/logs`. The handler composes four services:
//
//   - *mwauth.Middleware — shared with AppLogsHandler. Same bearer
//     / session / MFA / scope / IDOR-safe LoadApp, same per-IP
//     AuthLimit bucket. Per the spec §11 single-public-listener
//     invariant (ADR-011), this handler sits behind the
//     gatewayd-public → gatewayd-internal unix-socket hop and
//     runs only after the auth chain.
//   - *logarchive.S3Client — hand-rolled PUT/GET client (PR-A).
//     The handler uses GetObject only; PUTs are owned by the
//     shipper on apid. nil-safe so unit tests + dev boxes that
//     haven't unsealed the creds envelope still boot — the
//     handler returns a 503 + a stable code in that branch
//     instead of crashing on a nil deref.
//   - state.Store — backs the IDOR-safe LoadApp. The same
//     *state.PgStore pointer satisfies both the live and
//     archive handlers.
//   - *wire.OpsMetrics — apid_logs_emitted_total{app=<slug>}
//     counter, one increment per rendered frame so the per-app
//     log volume is observable regardless of the source (live
//     vs archive). nil-safe so tests that don't wire metrics
//     keep working.
//
// Backstop mirrors the live handler's — the archive read-back is
// a finite stream (one .jsonl.gz per day) but the S3 round-trip
// can stall on a transient network blip, and a 10-minute idle
// cap is the same envelope the live stream enforces. The
// production default matches defaultAppLogsBackstop.
type ArchiveLogsHandler struct {
	Auth *mwauth.Middleware
	S3   *logarchive.S3Client
	// Bucket is the destination bucket the shipper writes
	// into (FAAS_LOG_ARCHIVE_BUCKET). Carried on the
	// handler rather than read from S3.Bucket so tests
	// can swap it without rebuilding the client.
	Bucket string
	Store  state.Store
	// Scope proves an instance's archive belongs to the requested app.
	// Archive objects are keyed by instance alone, so a nil Scope refuses
	// every read.
	Scope state.LogArchiveScopeStore
	Log   *slog.Logger
	Ops   *wire.OpsMetrics
	// Traffic enrolls the read under the app's security scopes
	// (admitPlatformTraffic); nil only in legacy fixtures.
	Traffic *trafficrevocation.Registry
	// Streams bounds an account's open log streams, shared with the live
	// handler; nil admits every stream.
	Streams *logStreamSlots
	// CapabilityAllowed hides the route while the logs capability is off
	// for the caller's account (logsReleased); nil releases it.
	CapabilityAllowed func(capability, accountID string) bool

	// Backstop is the SSE stream idle timeout. 0 = use the
	// production default (10 minutes, mirroring
	// AppLogsHandler).
	Backstop time.Duration
	// Heartbeat is the comment-frame interval while the bucket read is
	// slow. 0 = the production default (15 s, mirroring AppLogsHandler).
	Heartbeat time.Duration
}

// ServeHTTP is the http.Handler entry point. The auth chain is
// composed with the same RequireLimited → RequireMFA → RequireScope
// shape AppLogsHandler uses (issue #254 / Move 4 PR-2). When
// ?archive=1 is absent the handler delegates to AppLogsHandler
// (the live-stream sibling) so the URL is owned end-to-end here.
func (h *ArchiveLogsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	archive := r.URL.Query().Get("archive")
	if archive != "1" && archive != "latest" {
		// Hand off to the live handler. The mux that wires this
		// handler is responsible for mounting both — see
		// cmd/gatewayd-internal/run.go (PR-B-3). Bailout returns
		// to the mux, which routes the request to the live
		// sibling.
		api.WriteProblem(w, api.ErrAppLogsUnavailable())
		return
	}
	slug := r.PathValue("slug")
	if slug == "" {
		// r.PathValue is not bound when the mux registers this
		// handler directly; the wrapping mux (run.go::logsMux)
		// extracts the slug via r.PathValue and threads it
		// through. Tests that mount the handler bare must pass
		// the slug explicitly via ?slug=. The "no slug" branch
		// here is the fail-closed default.
		slug = r.URL.Query().Get("slug")
	}
	inner := mwauth.AccountHandler(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		h.stream(w, r, acct, slug)
	})
	scopes := api.ScopesReadSurface
	if archive == "latest" {
		scopes = []string{api.ScopeLogsRead}
	}
	chain := h.Auth.RequireScope(scopes...)(h.Auth.RequireMFA(logsReleased(h.CapabilityAllowed, appaccess.Wrap(h.Store, h.Auth.Audit, inner))))
	h.Auth.RequireLimited(chain)(w, r)
}

// stream is the inner handler: IDOR-safe LoadApp, plan-gate,
// query-param validation, then the S3 fetch + SSE pump.
//
// The S3 client nil-check surfaces as 503 + a stable code
// (`log_archive_unconfigured`) with customer-safe retry guidance. Wiring
// details stay in daemon logs rather than leaking through the public API.
func (h *ArchiveLogsHandler) stream(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) {
	app, ok := h.Auth.LoadApp(w, r, acct, slug)
	if !ok {
		return
	}
	ctx, release, ok := admitPlatformTraffic(r.Context(), w, r, h.Traffic, w.Header(), acct.ID, app.ID)
	if !ok {
		return
	}
	defer release()
	releaseSlot, ok := h.Streams.admit(w, acct)
	if !ok {
		return
	}
	defer releaseSlot()
	// Plan gate (issue #562 AC3). Unknown/off-plan customers get a
	// clean 402 + CodePlanLogArchiveNotAllowed; Free is entitled to
	// the one-day demo window.
	if !acct.Plan.LogArchiveEnabled() {
		api.WriteProblem(w, api.ErrPlanLogArchiveNotAllowed(acct.Plan))
		return
	}
	if h.S3 == nil || h.Bucket == "" {
		api.WriteProblem(w, api.ErrLogArchiveUnavailable())
		return
	}
	instance := r.URL.Query().Get("instance")
	day := r.URL.Query().Get("date")
	if r.URL.Query().Get("archive") == "latest" {
		// Choose the archive from the resolved app server-side. A logs-only
		// holder may not enumerate instances or supply instance/date selectors.
		latest, err := h.Store.ListLatestInstancesForApp(ctx, app.ID, 1)
		if err != nil {
			api.WriteProblem(w, api.ErrLogArchiveUnavailable())
			return
		}
		if len(latest) == 0 || latest[0].StartedAt.IsZero() {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "runtime_logs_unavailable",
				"No retained runtime logs", "The app has no recent instance; retry while it is serving."))
			return
		}
		ins := latest[0]
		lastActive := ins.StartedAt
		for _, at := range []time.Time{ins.LastRequestAt, ins.ParkedAt} {
			if at.After(lastActive) {
				lastActive = at
			}
		}
		instance, day = ins.ID, lastActive.UTC().Format("2006-01-02")
	}
	if instance == "" || day == "" {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery("Both instance and date are required for archived logs."))
		return
	}
	if !archiveInstanceRegex.MatchString(instance) {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery(
			fmt.Sprintf("Instance %q must contain only letters, numbers, dots, underscores, or dashes.", instance)))
		return
	}
	if !archiveDateRegex.MatchString(day) {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery(fmt.Sprintf("Date %q must use YYYY-MM-DD format.", day)))
		return
	}
	// Per-plan retention cap (issue #562 risk #7): a Hobby
	// customer with a 7-day cap should not be able to fetch day
	// 30 via the S3 key. The shipper has already purged the
	// local spool beyond the cap; the bucket object may still
	// exist if the operator provisioned the bucket with a
	// longer lifecycle than the per-plan cap. We refuse here
	// before touching S3 — a free-form `?date=` lets a
	// malicious or curious customer probe history the plan
	// doesn't cover.
	if !h.withinRetention(acct.Plan, day) {
		api.WriteProblem(w, api.ErrLogArchiveRetentionExceeded(acct.Plan, day))
		return
	}
	bounds, ok := parseRuntimeLogTimeBounds(r.URL.Query())
	if !ok {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery("since and until must be ordered RFC3339 timestamps."))
		return
	}
	apislogs.StartSSE(w)
	flusher, _ := w.(http.Flusher)
	h.serveArchiveWithAccount(ctx, w, flusher, app.ID, acct.ID, instance, day, bounds)
}

// streamUnauth is the whitebox seam. Mirrors stream()'s body
// verbatim (LoadApp is replaced by the test's appID; everything
// else is identical) so the receive-pump / plan-gate /
// query-validation / S3-error paths are pinned in isolation.
// The production ServeHTTP path stays through stream() so the
// auth chain (RequireLimited → RequireMFA → RequireScope →
// LoadApp) runs unchanged. The method exists only because
// pkg/auth.Middleware.LoadApp requires a real Auth field;
// nil-Auth would nil-deref. Mirrors the cmd/gatewayd-internal/
// app_logs_test.go pattern (the live handler exposes
// serveAppLogs as the seam; the auth chain runs in stream).
func (h *ArchiveLogsHandler) streamUnauth(w http.ResponseWriter, r *http.Request, acct state.Account, appID string) {
	// Plan gate (issue #562 AC3). Free is entitled to the one-day
	// demo window; unknown/off-plan plans fail closed.
	if !acct.Plan.LogArchiveEnabled() {
		api.WriteProblem(w, api.ErrPlanLogArchiveNotAllowed(acct.Plan))
		return
	}
	if h.S3 == nil || h.Bucket == "" {
		api.WriteProblem(w, api.ErrLogArchiveUnavailable())
		return
	}
	instance := r.URL.Query().Get("instance")
	day := r.URL.Query().Get("date")
	if instance == "" || day == "" {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery("Both instance and date are required for archived logs."))
		return
	}
	if !archiveInstanceRegex.MatchString(instance) {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery(
			fmt.Sprintf("Instance %q must contain only letters, numbers, dots, underscores, or dashes.", instance)))
		return
	}
	if !archiveDateRegex.MatchString(day) {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery(fmt.Sprintf("Date %q must use YYYY-MM-DD format.", day)))
		return
	}
	if !h.withinRetention(acct.Plan, day) {
		api.WriteProblem(w, api.ErrLogArchiveRetentionExceeded(acct.Plan, day))
		return
	}
	bounds, ok := parseRuntimeLogTimeBounds(r.URL.Query())
	if !ok {
		api.WriteProblem(w, api.ErrLogArchiveInvalidQuery("since and until must be ordered RFC3339 timestamps."))
		return
	}
	apislogs.StartSSE(w)
	flusher, _ := w.(http.Flusher)
	h.serveArchiveWithAccount(r.Context(), w, flusher, appID, acct.ID, instance, day, bounds)
}

// withinRetention reports whether day is inside the per-plan
// retention cap. The cap is in days-from-now (inclusive); day is
// YYYY-MM-DD in UTC. day > today is rejected (no future
// archives). The helper lifts the comparison out of stream() so
// the whitebox tests can pin the boundary without spinning up
// the full Auth + Store chain.
func (h *ArchiveLogsHandler) withinRetention(plan api.Plan, day string) bool {
	maxDays := plan.LogArchiveRetentionDaysMax()
	if maxDays <= 0 {
		// A zero retention cap is an off-plan/unknown shape; the
		// upstream LogArchiveEnabled() gate should already refuse it.
		// Keep the defensive return false so it never silently passes.
		return false
	}
	d, err := time.Parse(archiveQueryDateLayout, day)
	if err != nil {
		return false
	}
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if d.After(today) {
		return false
	}
	cutoff := today.AddDate(0, 0, -maxDays+1) // +1: cap is inclusive
	return !d.Before(cutoff)
}

// archiveMaxLineBytes bounds one archived JSONL record. A log line is at
// most logbuf.MaxPartialLineBytes (1 MiB), and JSON escaping can grow it up
// to six times (`<` becomes `<`), so the record bound is larger.
const archiveMaxLineBytes = 8 << 20

// archiveScan is one result from the archive reader goroutine: a record, or
// the scan's end (err nil on a clean end).
type archiveScan struct {
	line []byte
	err  error
	done bool
}

// serveArchiveWithAccount streams one archived (instance, day) object to the
// client as SSE `event: log` frames. The object is read from the bucket,
// inflated and split into records as the client consumes them, so a large
// day never sits in gatewayd-internal's memory: at most a few records are
// in flight. A goroutine does the blocking reads; this loop keeps the
// heartbeat and backstop running while the bucket is slow (the same shape
// AppLogsHandler.serveAppLogs uses).
func (h *ArchiveLogsHandler) serveArchiveWithAccount(ctx_ context.Context, w http.ResponseWriter, flusher http.Flusher, appID, accountID, instance, day string, bounds runtimeLogTimeBounds) {
	switch owned, err := h.instanceInScope(ctx_, accountID, appID, instance, day); {
	case err != nil:
		if h.Log != nil {
			h.Log.Warn("logarchive.readback.scope_error", "app", appID, "err", err)
		}
		renderArchiveTerminal(w, flusher, archiveReasonDegraded)
		return
	case !owned:
		// Same terminal as an absent object, so the route cannot be used
		// to learn which instance IDs exist.
		renderArchiveTerminal(w, flusher, archiveReasonMissing)
		return
	}
	identity := resolveRuntimeLogIdentity(ctx_, h.Store, scheddgrpc.LogFrame{InstanceID: instance}, accountID, appID, "", make(map[string]api.PlatformIdentity))
	backstop := h.Backstop
	if backstop <= 0 {
		backstop = defaultAppLogsBackstop
	}
	heartbeat := h.Heartbeat
	if heartbeat <= 0 {
		heartbeat = defaultAppLogsHeartbeat
	}
	backstopTimer := time.NewTimer(backstop)
	defer backstopTimer.Stop()
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()

	// Cancelling streamCtx ends the bucket read and the reader goroutine
	// whenever this handler returns.
	streamCtx, cancel := context.WithCancel(ctx_)
	defer cancel()
	// The whole-day object, then the day's part objects (ADR-20261028110000).
	body, err := h.S3.OpenDay(streamCtx, instance, day)
	if err != nil {
		// 4xx → archive_missing; 5xx / network → archive_degraded.
		h.logArchiveReadError(appID, instance, day, err)
		renderArchiveTerminal(w, flusher, archiveTerminalForError(err))
		return
	}
	defer func() { _ = body.Close() }()

	records := make(chan archiveScan, 16)
	go scanArchive(streamCtx, body, records)
	for {
		select {
		case <-ctx_.Done():
			return
		case <-backstopTimer.C:
			renderArchiveTerminal(w, flusher, archiveReasonDegraded)
			return
		case <-ticker.C:
			// A comment frame keeps a slow read from looking like a dead
			// connection.
			_, _ = fmt.Fprint(w, ":\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case rec := <-records:
			if rec.done {
				if rec.err != nil {
					// A gzip header error means the object exists but is not
					// a readable archive; a read error mid-stream means the
					// client saw only part of the day. Both are degraded, not
					// a clean success.
					if h.Log != nil {
						h.Log.Warn("logarchive.readback.scan_error",
							"app", appID, "instance", instance, "day", day, "err", rec.err)
					}
					renderArchiveTerminal(w, flusher, archiveReasonDegraded)
					return
				}
				renderArchiveTerminal(w, flusher, archiveReasonComplete)
				return
			}
			if !renderArchiveLineWithIdentity(w, flusher, appID, instance, rec.line, identity, h.Ops, bounds) {
				// Malformed JSON line — the producer side shouldn't
				// generate these, but a third-party tool writing into
				// the bucket could.
				renderArchiveTerminal(w, flusher, archiveReasonDegraded)
				return
			}
			// The backstop is an idle timeout: a large day that keeps
			// delivering lines must not be cut off at a fixed total time.
			backstopTimer.Reset(backstop)
		}
	}
}

// scanArchive inflates the gzip JSONL body and sends each record, then one
// done result. It stops when ctx is cancelled.
func scanArchive(ctx context.Context, body io.Reader, out chan<- archiveScan) {
	send := func(rec archiveScan) bool {
		select {
		case out <- rec:
			return true
		case <-ctx.Done():
			return false
		}
	}
	gz, err := gzip.NewReader(body)
	if err != nil {
		send(archiveScan{done: true, err: fmt.Errorf("open gzip: %w", err)})
		return
	}
	defer func() { _ = gz.Close() }()
	scanner := bufio.NewScanner(gz)
	scanner.Buffer(make([]byte, 0, 64*1024), archiveMaxLineBytes)
	for scanner.Scan() {
		// The scanner reuses its buffer; the handler renders the copy.
		if !send(archiveScan{line: append([]byte(nil), scanner.Bytes()...)}) {
			return
		}
	}
	err = scanner.Err()
	if errors.Is(err, io.EOF) {
		err = nil
	}
	send(archiveScan{done: true, err: err})
}

// instanceInScope reports whether the instance's archived logs for day belong
// to the app. The billing window spans the day before and after so lines
// spooled near midnight still match.
func (h *ArchiveLogsHandler) instanceInScope(ctx context.Context, accountID, appID, instance, day string) (bool, error) {
	if h.Scope == nil {
		return false, nil
	}
	start, err := time.Parse("2006-01-02", day)
	if err != nil {
		return false, fmt.Errorf("parse archive date %q: %w", day, err)
	}
	return h.Scope.InstanceLogsOwnedByApp(ctx, accountID, appID, instance, start.AddDate(0, 0, -1), start.AddDate(0, 0, 2))
}

// renderArchiveLine parses one spoolLine JSON blob and renders
// the `event: log` SSE frame. The wire shape matches
// apislogs.RenderAppLogEvent's payload keys
// ({seq, instance, stream, line, level, written_at}) so a downstream
// consumer reading live + archive streams sees a uniform
// envelope. The wire-arg here is the raw JSON bytes the spool
// wrote (spoolLine shape) — we re-marshal into the consumer
// shape because the on-disk format is the producer's contract,
// not the consumer's, and renaming spoolLine would be a
// breaking change for any future bulk-import tooling.
//
// Returns false on a malformed JSON line so the caller can
// surface a degraded terminal.
func renderArchiveLineWithIdentity(w http.ResponseWriter, flusher http.Flusher, appID, instance string, raw []byte, identity api.PlatformIdentity, ops *wire.OpsMetrics, bounds runtimeLogTimeBounds) bool {
	var line struct {
		Seq       int64     `json:"seq"`
		Stream    string    `json:"stream"`
		WrittenAt time.Time `json:"ts"`
		Line      string    `json:"msg"`
		Level     string    `json:"level"`
	}
	if err := json.Unmarshal(raw, &line); err != nil {
		return false
	}
	if !bounds.includes(line.WrittenAt) {
		return true
	}
	payloadMap := map[string]any{
		"seq":        line.Seq,
		"instance":   instance,
		"stream":     line.Stream,
		"line":       line.Line,
		"written_at": line.WrittenAt.UTC().Format(time.RFC3339Nano),
	}
	if line.Level != "" {
		payloadMap["level"] = line.Level
	}
	if identity.DeploymentID != "" {
		payloadMap["deployment_id"] = identity.DeploymentID
	}
	if identity.NodeID != "" {
		payloadMap["node_id"] = identity.NodeID
	}
	if identity.Region != "" {
		payloadMap["region"] = identity.Region
	}
	if identity.CommitSHA != "" {
		payloadMap["commit_sha"] = identity.CommitSHA
	}
	if identity.DeploymentTag != "" {
		payloadMap["deployment_tag"] = identity.DeploymentTag
	}
	if identity.DeploymentCreatedAt != "" {
		payloadMap["deployment_created_at"] = identity.DeploymentCreatedAt
	}
	if identity.ImageDigest != "" {
		payloadMap["image_digest"] = identity.ImageDigest
	}
	payload, _ := json.Marshal(payloadMap)
	_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", payload)
	if flusher != nil {
		flusher.Flush()
	}
	if ops != nil {
		ops.ObserveLogEmitted(appID)
	}
	return true
}

// renderArchiveTerminal writes the terminal `event: end`
// sentinel. Reason is one of the stable vocabulary documented
// at the top of this file (archive_complete / archive_missing /
// archive_degraded). The helper centralises the SSE plumbing so
// the success / 404 / 5xx branches in serveArchive all share
// the same write path.
func renderArchiveTerminal(w http.ResponseWriter, flusher http.Flusher, reason string) {
	reasonJSON, _ := json.Marshal(map[string]any{"reason": reason})
	_, _ = fmt.Fprintf(w, "event: end\ndata: %s\n\n", reasonJSON)
	if flusher != nil {
		flusher.Flush()
	}
}

// logArchiveReadError records why an archived day could not be read. The
// SSE terminal folds NoSuchKey and AccessDenied into archive_missing on
// purpose, so this line is the only place an operator can tell a real gap
// (404) from credentials or bucket-policy drift (403). Hunt #11 (H11-8) found
// every parked instance's archive reported as a gap with nothing logged.
func (h *ArchiveLogsHandler) logArchiveReadError(appID, instance, day string, err error) {
	if h.Log == nil {
		return
	}
	var p *logarchive.Permanent
	switch {
	case errors.As(err, &p) && p.StatusCode == http.StatusNotFound:
		h.Log.Info("logarchive.readback.missing", "app", appID, "instance", instance, "day", day,
			"status", p.StatusCode, "code", p.Code)
	case errors.As(err, &p):
		h.Log.Warn("logarchive.readback.rejected", "app", appID, "instance", instance, "day", day,
			"status", p.StatusCode, "code", p.Code, "err", err)
	default:
		h.Log.Warn("logarchive.readback.unavailable", "app", appID, "instance", instance, "day", day,
			"err", err)
	}
}

// archiveTerminalForError maps an S3 GetObject error into the
// terminal reason vocabulary. nil → archive_complete.
// logarchive.IsPermanent → archive_missing (S3 returned 4xx —
// either NoSuchKey for a real archive gap, or AccessDenied for
// a credentials drift; either way the customer can't fix it
// client-side, so we surface it as missing rather than a
// degraded retry storm). Anything else → archive_degraded
// (5xx, network, gzip pipe error).
//
// The full error chain lives in
// /var/log/faas/gatewayd-internal.log under the same code the
// operator greps for; the SSE wire envelope carries only the
// reason vocabulary so the SDK decoder can branch on a closed
// set.
func archiveTerminalForError(err error) string {
	if err == nil {
		return archiveReasonComplete
	}
	if logarchive.IsPermanent(err) {
		return archiveReasonMissing
	}
	return archiveReasonDegraded
}
