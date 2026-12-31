package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/jobvolumes"
	"github.com/onebox-faas/faas/pkg/state"
)

// jobVolumes serves the named volumes jobs attach (ADR-20261228093500 §4),
// behind the switches of the volumes apps read.
func (s *server) jobVolumes() *jobvolumes.Handler {
	h := &jobvolumes.Handler{Enabled: s.appVolumesOn(), Log: s.log,
		Job: s.jobOfRequest, Run: s.jobRunOfRequest,
		FansOut: func(ctx context.Context, job state.Job) bool {
			st, ok := s.jobPrefixStore()
			if !ok {
				return false
			}
			_, err := st.JobInputPrefix(ctx, job.AccountID, job.ID)
			return err == nil
		},
		Allowed: func(acct state.Account) bool {
			return s.capabilityEnabledFor(appVolumesCapability, acct, state.App{})
		}}
	if store, ok := s.agentStore(); ok {
		h.Store = store
	}
	if s.sandboxAPI != nil {
		h.Audit = s.sandboxAPI.Audit
	}
	return h
}

func (s *server) jobVolumesRoute(next func(*jobvolumes.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) { next(s.jobVolumes(), w, r, acct) }
}

func (s *server) jobOfRequest(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Job, bool) {
	job, ok, err := s.resolveJob(r.Context(), r.PathValue("name"), acct)
	switch {
	case err != nil:
		logCustomerFailure(s.log, "resolve job", err)
		api.WriteProblem(w, api.ErrCapacity("could not get job"))
		return state.Job{}, false
	case !ok:
		s.notFound(w, "no such job")
		return state.Job{}, false
	}
	return job, true
}

func (s *server) jobRunOfRequest(w http.ResponseWriter, r *http.Request, acct state.Account) (state.JobRun, bool) {
	_, run, ok, err := s.resolveJobRunRead(r.Context(), r.PathValue("id"), acct)
	switch {
	case err != nil:
		logCustomerFailure(s.log, "resolve job run", err)
		api.WriteProblem(w, api.ErrCapacity("could not get run"))
		return state.JobRun{}, false
	case !ok:
		s.notFound(w, "no such run")
		return state.JobRun{}, false
	}
	return run, true
}
