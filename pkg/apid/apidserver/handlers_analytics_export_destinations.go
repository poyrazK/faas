package apidserver

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/analyticsexport"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// Analytics export destinations (ADR 20261205221000 §5): daily files to
// the customer's S3-compatible bucket and a webhook stream. Their secrets
// are sealed to the alerting domain; meterd delivers.

// analyticsExportSecretMaxBytes bounds a sealed destination secret.
const analyticsExportSecretMaxBytes = 1024

var (
	analyticsBucketName   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	analyticsBucketPrefix = regexp.MustCompile(`^[A-Za-z0-9!_.*'()/-]{0,200}$`)
)

func (s *server) listAnalyticsExportDestinations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	rows, err := sc.sources.ListAnalyticsExportDestinations(r.Context(), sc.env.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics export destinations unavailable"))
		return
	}
	out := api.AnalyticsExportDestinationList{Destinations: make([]api.AnalyticsExportDestination, 0, len(rows))}
	for _, d := range rows {
		out.Destinations = append(out.Destinations, analyticsExportDestinationResponse(d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createAnalyticsExportDestination(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	var req api.CreateAnalyticsExportDestinationRequest
	if !decodeJSONLimit(w, r, &req, 16<<10) {
		return
	}
	in, signing, problem := s.analyticsExportDestinationCreate(r, req, time.Now().UTC())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	in.Scope, in.MaxDestinations = sc.flagScope(), api.AnalyticsExportDestinationsPerEnvironment
	// Bucket keys and webhook batches name the environment by slug.
	in.Config["environment"] = sc.env.Slug
	d, err := sc.sources.CreateAnalyticsExportDestination(r.Context(), in)
	switch {
	case errors.Is(err, state.ErrAnalyticsExportDestinationLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_export_destination_limit", "Export destination limit reached",
			"the environment already holds the maximum of export destinations; delete one first").
			WithLimit(api.AnalyticsExportDestinationsPerEnvironment, api.AnalyticsExportDestinationsPerEnvironment))
		return
	case errors.Is(err, state.ErrAnalyticsExportDestinationExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Export destination exists",
			"the environment already has an export destination with that name"))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("analytics export destinations unavailable"))
		return
	}
	s.audit.Emit(r.Context(), "insights.export_destination_created", &acct.ID, map[string]any{"environment_id": sc.env.ID, "destination_id": d.ID, "kind": d.Kind, "name": d.Name})
	out := analyticsExportDestinationResponse(d)
	out.SigningSecret = signing
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) deleteAnalyticsExportDestination(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	deleted, err := sc.sources.DeleteAnalyticsExportDestination(r.Context(), sc.env.ID, r.PathValue("name"))
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics export destinations unavailable"))
		return
	}
	if !deleted {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Export destination not found", "no export destination has that name in this environment"))
		return
	}
	s.audit.Emit(r.Context(), "insights.export_destination_deleted", &acct.ID, map[string]any{"environment_id": sc.env.ID, "name": r.PathValue("name")})
	w.WriteHeader(http.StatusNoContent)
}

// analyticsExportDestinationCreate validates a request, checks the
// target's egress and seals its secret. A webhook gets a new signing
// secret, returned once.
func (s *server) analyticsExportDestinationCreate(r *http.Request, req api.CreateAnalyticsExportDestinationRequest, now time.Time) (state.AnalyticsExportDestinationCreate, string, *api.Problem) {
	in := state.AnalyticsExportDestinationCreate{Kind: req.Kind, Name: req.Name}
	if !flags.ValidEventName(req.Name) {
		return in, "", api.ErrValidation("name must start with a lowercase letter, then up to 63 of a-z 0-9 _ . -")
	}
	var secret, signing, target string
	switch req.Kind {
	case state.AnalyticsExportBucket:
		config, problem := analyticsBucketConfig(req)
		if problem != nil {
			return in, "", problem
		}
		in.Config, secret, target = config, req.SecretAccessKey, req.Endpoint
		// The first file is yesterday's, the last complete UTC day.
		through := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
		in.ExportedThroughDay = &through
	case state.AnalyticsExportWebhook:
		u, err := url.Parse(req.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return in, "", api.ErrValidation("url must be an https URL")
		}
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		signing = "whsec_" + base64.RawURLEncoding.EncodeToString(b)
		in.Config, secret, target = map[string]string{"url": req.URL}, signing, req.URL
	default:
		return in, "", api.ErrValidation("kind must be bucket or webhook")
	}
	if problem := resolveAndCheckEgress(r.Context(), target); problem != nil {
		return in, "", problem
	}
	recipients, err := alertingCredentialRecipients()
	if err != nil {
		return in, "", api.ErrCapacity("alerting recipient not loaded — refusing to seal the export destination")
	}
	if in.SecretSealed, err = secretbox.SealBytesTo(recipients, analyticsexport.SealNamespace, []byte(secret), analyticsExportSecretMaxBytes); err != nil {
		return in, "", api.ErrCapacity("could not seal the export destination")
	}
	return in, signing, nil
}

// analyticsBucketConfig validates a bucket request and returns its
// non-secret config.
func analyticsBucketConfig(req api.CreateAnalyticsExportDestinationRequest) (map[string]string, *api.Problem) {
	u, err := url.Parse(req.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") {
		return nil, api.ErrValidation("endpoint must be the bucket service's https URL, such as https://s3.us-east-1.amazonaws.com")
	}
	if !analyticsBucketName.MatchString(req.Bucket) {
		return nil, api.ErrValidation("bucket must be an S3 bucket name")
	}
	prefix := strings.Trim(req.Prefix, "/")
	if !analyticsBucketPrefix.MatchString(prefix) {
		return nil, api.ErrValidation("prefix may hold letters, digits and ! _ . * ' ( ) / -, up to 200 characters")
	}
	if req.AccessKeyID == "" || len(req.AccessKeyID) > 128 || req.SecretAccessKey == "" || len(req.SecretAccessKey) > 512 {
		return nil, api.ErrValidation("a bucket needs access_key_id and secret_access_key")
	}
	region := req.Region
	if region == "" {
		region = "auto"
	}
	return map[string]string{"endpoint": strings.TrimSuffix(req.Endpoint, "/"), "region": region, "bucket": req.Bucket,
		"prefix": prefix, "access_key_id": req.AccessKeyID}, nil
}

func analyticsExportDestinationResponse(d state.AnalyticsExportDestination) api.AnalyticsExportDestination {
	out := api.AnalyticsExportDestination{ID: d.ID, Kind: d.Kind, Name: d.Name, Config: d.Config, Enabled: d.Enabled,
		CursorEventID: d.CursorEventID, NextAttemptAt: d.NextAttemptAt, LastSuccessAt: d.LastSuccessAt, LastError: d.LastError, CreatedAt: d.CreatedAt}
	if d.ExportedThroughDay != nil {
		out.ExportedThroughDay = d.ExportedThroughDay.Format(time.DateOnly)
	}
	return out
}
