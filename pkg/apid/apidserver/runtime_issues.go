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
	released := func() bool { return s.platformFlagOn(platformflags.IssueRuntimeFailures) }
	p.Released = released
	go p.Run(ctx)
	// Slice 2: the instance's last archived log lines, on a second pass.
	evidence, ok := s.store.(state.IssueRuntimeLogEvidenceStore)
	if !ok {
		return
	}
	var archive runtimeissues.ArchiveReader
	if reader, ok := s.logArchive.(runtimeissues.ArchiveReader); ok && s.logArchive != nil {
		archive = reader
	}
	a := runtimeissues.NewAttacher(evidence, archive, time.Now, reg, log)
	a.Released = released
	go a.Run(ctx)
}
