package outcomechecks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

const httpTimeout = api.AgentOutcomeCheckHTTPTimeoutSec * time.Second

// Apps finds the deployment that serves an app; state.Store implements it.
type Apps interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	LiveDeployments(ctx context.Context, appID string) ([]state.Deployment, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
}

// HTTP sends a check's request to the deployment that serves its agent's app.
// The platform challenge pins it there, so a cache, an access rule or another
// deployment cannot answer in its place.
type HTTP struct {
	Apps Apps
	// URL is an app's public origin.
	URL func(slug string) string
	// Authorize publishes a challenge to the gateways.
	Authorize func(ctx context.Context, appID, deploymentID, token string, expires time.Time) error

	transport http.RoundTripper // nil is the default; tests replace it
}

func (h *HTTP) try(ctx context.Context, a attempt, check api.AgentOutcomeHTTPCheck) (agentstore.OutcomeCheckVerdict, string) {
	if len(a.c.Params) == 0 {
		return a.unavailable("the check's path was lost")
	}
	app, err := h.Apps.AppByID(ctx, a.c.AppID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return a.unavailable("the app could not be looked up")
	}
	if api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityInternal {
		return a.refused(api.AgentOutcomeCodeAppNotPublic, "the agent's app is internal and has no URL")
	}
	const notLive = "the agent's app has no live deployment"
	if err != nil || app.Status == state.AppDeleted {
		return a.notMet(notLive)
	}
	deployment, err := state.ResolveProductionDeployment(ctx, h.Apps, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return a.notMet(notLive)
	}
	if err != nil {
		return a.unavailable("the app's live deployment could not be looked up")
	}
	response, err := h.send(ctx, app, deployment.ID, outcomecheck.Method(check), a.c.Params[0])
	switch {
	case errors.Is(err, errSlow):
		return a.notMet(fmt.Sprintf("the app did not answer within %s", httpTimeout))
	case err != nil:
		return a.unavailable("the app's live deployment could not be reached")
	}
	return a.judged(outcomecheck.EvaluateHTTP(check, response))
}

// errSlow: the request was sent, and no complete answer came in time.
var errSlow = errors.New("no answer in time")

func (h *HTTP) send(ctx context.Context, app state.App, deploymentID, method, path string) (verifycontract.HTTPResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	// ctx ends a request first, so a slow app is told from a lost gateway.
	verifier := apihostingreceipt.Verifier{Client: &http.Client{Transport: h.transport}, BaseURL: h.URL(app.Slug), RequestTimeout: httpTimeout + 5*time.Second,
		Authorize: func(ctx context.Context, deploymentID, token string, expires time.Time) error {
			return h.Authorize(ctx, app.ID, deploymentID, token, expires)
		}}
	session, err := verifier.OpenReadSession(ctx, app.Slug, deploymentID, httpTimeout+5*time.Second)
	if err != nil {
		return verifycontract.HTTPResponse{}, err
	}
	request, err := http.NewRequestWithContext(ctx, method, session.URL(path), nil)
	if err != nil {
		return verifycontract.HTTPResponse{}, err
	}
	response, err := session.Client().Do(request)
	if err != nil {
		return verifycontract.HTTPResponse{}, slow(ctx, err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, verifycontract.MaxResponseBytes+1))
	if err != nil {
		return verifycontract.HTTPResponse{}, slow(ctx, err)
	}
	truncated := len(body) > verifycontract.MaxResponseBytes
	return verifycontract.HTTPResponse{StatusCode: response.StatusCode, Header: response.Header,
		Body: body[:min(len(body), verifycontract.MaxResponseBytes)], BodyTruncated: truncated}, nil
}

// slow tells an app that did not answer in time from a gateway that never
// passed the request on, which says nothing about the app.
func slow(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, apihostingreceipt.ErrCandidateUnproven) {
		return errSlow
	}
	return err
}
