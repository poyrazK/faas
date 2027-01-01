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

const (
	httpTimeout = api.AgentOutcomeCheckHTTPTimeoutSec * time.Second
	httpSlow    = api.AgentOutcomeCheckHTTPSlowSec * time.Second
)

// Apps finds the deployment that serves an app and the instances it runs;
// state.Store implements it.
type Apps interface {
	state.AppInstanceLister
	AppByID(ctx context.Context, id string) (state.App, error)
	LiveDeployments(ctx context.Context, appID string) ([]state.Deployment, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
}

// HTTP sends a check's request to the deployment that serves its agent's app.
// The platform challenge pins it there, past the caches and most access rules
// of the app. The gateway says when one of the other rules answered instead.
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
	var rule *apihostingreceipt.GatewayAnswerError
	var none *noAnswerError
	switch {
	case errors.As(err, &rule):
		return a.unmet(api.AgentOutcomeCodeAnsweredByRule, ruleMessage(rule))
	case errors.As(err, &none) && (none.answering || h.asked(ctx, app.ID, deployment.ID, none.sent)):
		return a.notMet(fmt.Sprintf("the app did not answer within %s", httpTimeout))
	case err != nil:
		return a.unavailable("the app's live deployment could not be reached")
	}
	return a.judged(outcomecheck.EvaluateHTTP(check, response))
}

func ruleMessage(rule *apihostingreceipt.GatewayAnswerError) string {
	code := ""
	if rule.Code != "" {
		code = " (" + rule.Code + ")"
	}
	return fmt.Sprintf("a rule or setting of the app answered with status %d%s, so the app was not asked", rule.StatusCode, code)
}

// asked reports whether a running instance of the deployment had the request,
// sent last at sent, for httpSlow. The gateway holds a request while the app
// wakes and says nothing meanwhile, so no answer alone does not tell a slow app
// from one that Gregale could not start.
func (h *HTTP) asked(ctx context.Context, appID, deploymentID string, sent time.Time) bool {
	instances, err := state.ListLiveInstancesForApp(ctx, h.Apps, appID)
	if err != nil {
		return false
	}
	latest := time.Now().Add(-httpSlow)
	if sent.After(latest) {
		return false
	}
	for _, instance := range instances {
		if instance.DeploymentID == deploymentID && instance.State == string(state.StateRunning) && !instance.StartedAt.After(latest) {
			return true
		}
	}
	return false
}

// noAnswerError: no complete answer came in time.
type noAnswerError struct {
	sent      time.Time // when the last request went out; a refused one is sent again
	answering bool      // the app's answer had started
}

func (*noAnswerError) Error() string { return "no answer in time" }

// lastSent remembers when the last request went out.
type lastSent struct {
	next http.RoundTripper
	at   time.Time
}

func (l *lastSent) RoundTrip(r *http.Request) (*http.Response, error) {
	l.at = time.Now()
	return l.next.RoundTrip(r)
}

func (h *HTTP) send(ctx context.Context, app state.App, deploymentID, method, path string) (verifycontract.HTTPResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	last := &lastSent{next: h.transport}
	if last.next == nil {
		last.next = http.DefaultTransport
	}
	// ctx ends a request first, so a slow app is told from a lost gateway.
	verifier := apihostingreceipt.Verifier{Client: &http.Client{Transport: last}, BaseURL: h.URL(app.Slug), RequestTimeout: httpTimeout + 5*time.Second,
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
	timedOut := func(err error) bool {
		return errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, apihostingreceipt.ErrCandidateUnproven)
	}
	response, err := session.Client().Do(request)
	if err != nil {
		if timedOut(err) {
			err = &noAnswerError{sent: last.at}
		}
		return verifycontract.HTTPResponse{}, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, verifycontract.MaxResponseBytes+1))
	if err != nil {
		if timedOut(err) {
			err = &noAnswerError{answering: true}
		}
		return verifycontract.HTTPResponse{}, err
	}
	truncated := len(body) > verifycontract.MaxResponseBytes
	return verifycontract.HTTPResponse{StatusCode: response.StatusCode, Header: response.Header,
		Body: body[:min(len(body), verifycontract.MaxResponseBytes)], BodyTruncated: truncated}, nil
}
