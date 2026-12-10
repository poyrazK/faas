package githubd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type VerifiedProductionEvent struct {
	GitHubDeploymentID  int64
	VerificationAttempt string
}

// DeliverVerifiedProduction uses a dedicated GitHub Deployment for the event.
// Its stable marker and success status let a retry adopt a write whose response
// was lost. The generated workflow also gets the event ID for deduplication.
func (c *ChecksAPI) DeliverVerifiedProduction(ctx context.Context, update state.GitHubProductionCheck) (VerifiedProductionEvent, error) {
	proof, delivery := update.Proof, update.WorkflowDelivery
	if delivery == nil || proof == nil ||
		proof.Status != api.PromotionServingVerified || !proof.MatchesExpectedDeployment(update.DeploymentID) ||
		!proof.VerifiesExpectedDeployment() || proof.CheckedAt.IsZero() || !api.ValidDeploymentAttemptID(update.AttemptID) {
		return VerifiedProductionEvent{}, fmt.Errorf("githubd: verified production event requires an exact serving receipt")
	}
	canonical, err := url.Parse(proof.URL)
	if err != nil || canonical.Scheme != "https" || canonical.Host != update.AppSlug+"."+AppsDomain() ||
		canonical.User != nil || canonical.Fragment != "" || !api.ValidProbePath(canonical.RequestURI()) {
		return VerifiedProductionEvent{}, fmt.Errorf("githubd: verified production event requires a canonical app URL")
	}
	token, err := c.installationToken(ctx, update.InstallationID)
	if err != nil {
		return VerifiedProductionEvent{}, err
	}
	canPublish := update.Status == api.ReleaseGitHubCheckVerified
	task := api.GitHubTaskProductionVerified
	environment := api.GitHubProductionVerifiedEnvironment(update.AppSlug)
	marker := "Production verified (" + delivery.EventID + ")"
	deploymentsURL := fmt.Sprintf("%s/repos/%s/deployments", GitHubAPI, update.Repository)
	query := url.Values{"sha": {update.CommitSHA}, "environment": {environment}, "task": {task}, "per_page": {"100"}}
	var found []githubDeploymentResponse
	if err := c.readVerificationPage(ctx, token, deploymentsURL+"?"+query.Encode(), &found); err != nil {
		return VerifiedProductionEvent{}, err
	}
	event := VerifiedProductionEvent{VerificationAttempt: update.AttemptID}
	for _, d := range found {
		if d.ID > 0 && d.Description == marker && d.Environment == environment && d.Task == task && d.SHA == update.CommitSHA {
			event.GitHubDeploymentID = d.ID
			payload := d.Payload
			if len(payload) > 0 && payload[0] == '"' {
				var raw string
				if err := json.Unmarshal(payload, &raw); err != nil {
					return VerifiedProductionEvent{}, err
				}
				payload = json.RawMessage(raw)
			}
			var bound struct {
				EventID string `json:"gregale_event_id"`
				Attempt string `json:"gregale_verification_attempt_id"`
			}
			if json.Unmarshal(payload, &bound) != nil || bound.EventID != delivery.EventID || !api.ValidDeploymentAttemptID(bound.Attempt) {
				return VerifiedProductionEvent{}, fmt.Errorf("githubd: invalid recovered production workflow event")
			}
			event.VerificationAttempt = bound.Attempt
			break
		}
	}
	if event.GitHubDeploymentID > 0 {
		// Skip the status POST if GitHub accepted it before the local commit.
		statusesURL := fmt.Sprintf("%s/%d/statuses?per_page=100", deploymentsURL, event.GitHubDeploymentID)
		var statuses []struct {
			State       string `json:"state"`
			Description string `json:"description"`
		}
		if err := c.readVerificationPage(ctx, token, statusesURL, &statuses); err != nil {
			return VerifiedProductionEvent{}, err
		}
		for _, status := range statuses {
			if status.State == "success" && status.Description == marker {
				return event, nil
			}
		}
		if len(statuses) >= 100 {
			return VerifiedProductionEvent{}, fmt.Errorf("githubd: incomplete verified production status history")
		}
	} else {
		if !canPublish {
			return VerifiedProductionEvent{}, nil
		}
		if len(found) >= 100 {
			return VerifiedProductionEvent{}, fmt.Errorf("githubd: incomplete verified production deployment history")
		}
		event.GitHubDeploymentID, err = c.postGitHubDeployment(ctx, token, update.Repository, githubDeploymentRequest{
			Ref: update.CommitSHA, Task: task, Environment: environment, Description: marker, RequiredContexts: []string{},
			Payload: map[string]string{
				"gregale_event_id": delivery.EventID, "gregale_deployment_id": update.DeploymentID,
				"gregale_commit_sha": update.CommitSHA, "gregale_verification_attempt_id": update.AttemptID,
				"gregale_production_url": proof.URL, "gregale_http_status": strconv.Itoa(proof.HTTPStatus),
				"gregale_verified_at": proof.CheckedAt.UTC().Format(time.RFC3339Nano),
			},
		})
		if err != nil {
			return VerifiedProductionEvent{}, err
		}
	}
	if !canPublish {
		return VerifiedProductionEvent{}, nil
	}
	err = c.postGitHubDeploymentStatus(ctx, token, update.Repository, event.GitHubDeploymentID, githubDeploymentStatusRequest{
		State: "success", Environment: environment, Description: marker, EnvironmentURL: proof.URL,
		TargetURL: DashboardDeploymentURL(update.AppSlug, update.DeploymentID),
	})
	return event, err
}

func (c *ChecksAPI) readVerificationPage(ctx context.Context, token, endpoint string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("githubd: look up verified production event: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return githubDeploymentsResponseError("look up verified production event", resp)
	}
	if err := decodeGitHubJSON(resp.Body, result); err != nil {
		return fmt.Errorf("githubd: decode verified production event history: %w", err)
	}
	return nil
}
