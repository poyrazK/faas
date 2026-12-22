package apidserver

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/apid/runtimeissues"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// runtimeIssuesCapability is the capability runtime failure occurrences
// count under: issue ingest, beneath issues (ADR-20261215205834 decision 6).
const runtimeIssuesCapability = "issue-ingest"

// runtimeIssuesReleased decides whether an app's runtime failures open
// issues: the ingest capability and its parents, and the
// issue_runtime_failures sub-feature flag.
func (s *server) runtimeIssuesReleased(acct state.Account, app state.App) bool {
	return s.capabilityEnabledFor(runtimeIssuesCapability, acct, app) &&
		s.platformFlagFor(platformflags.IssueRuntimeFailures, appFlagSubject(acct, app))
}

// startRuntimeIssueProjector runs the runtime failure projector
// (ADR-20261215205834) when the store can read the failure events. While the
// flag's kill switch is off the projector only advances its cursor, so
// turning it on never replays a backlog.
func (s *server) startRuntimeIssueProjector(ctx context.Context, reg prometheus.Registerer, log *slog.Logger) {
	store, ok := s.store.(runtimeissues.Store)
	if !ok {
		log.Warn("runtime issue projector not started: the store cannot read runtime failure events")
		return
	}
	p := runtimeissues.NewProjector(store, s.runtimeIssuesReleased, time.Now, reg, log)
	p.Released = func() bool { return s.platformFlagOn(platformflags.IssueRuntimeFailures) }
	go p.Run(ctx)
}

// startRuntimeIssueEvidence runs the second pass that attaches an instance's
// last archived log lines to its occurrence (ADR-20261215205834 slice 2). It
// starts after the log archive client is set: an attacher built before that
// sees no archive and records that no lines were archived.
func (s *server) startRuntimeIssueEvidence(ctx context.Context, reg prometheus.Registerer, log *slog.Logger) {
	evidence, ok := s.store.(state.IssueRuntimeLogEvidenceStore)
	if !ok {
		return
	}
	var archive runtimeissues.ArchiveReader
	if reader, ok := s.logArchive.(runtimeissues.ArchiveReader); ok && s.logArchive != nil {
		archive = reader
	}
	a := runtimeissues.NewAttacher(evidence, archive, time.Now, reg, log)
	a.Released = func() bool { return s.platformFlagOn(platformflags.IssueRuntimeFailures) }
	go a.Run(ctx)
}

// startRuntimeIssueEvidence is the production-run hook: it registers the
// attacher's metrics on the ops registry when there is one.
func startRuntimeIssueEvidence(ctx context.Context, srv *server, log *slog.Logger) {
	var reg prometheus.Registerer
	if srv.ops != nil {
		reg = srv.ops.Registry()
	}
	srv.startRuntimeIssueEvidence(ctx, reg, log)
}
