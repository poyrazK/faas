package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
)

// sandboxJobCheckPrefix starts the external ID of every sandbox job Check. The
// run's ID and the Check's number follow.
const sandboxJobCheckPrefix = "gregale-sandbox-job:"

const checkRerequested = "rerequested"

func sandboxJobCheckExternalID(runID string, number int) string {
	return sandboxJobCheckPrefix + runID + ":" + strconv.Itoa(number)
}

type gitHubCheckRerunWire struct {
	Action       string              `json:"action"`
	Installation InstallationPayload `json:"installation"`
	Repository   struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
	CheckRun struct {
		HeadSHA    string `json:"head_sha"`
		ExternalID string `json:"external_id"`
	} `json:"check_run"`
	CheckSuite struct {
		HeadSHA string `json:"head_sha"`
	} `json:"check_suite"`
}

// sandboxJobRerunEvent reads a check_run or check_suite delivery. It reports
// false for every action but a re-run, and for Checks of other features.
func sandboxJobRerunEvent(eventType string, body []byte) (api.GitHubCheckRerunEvent, bool, error) {
	var wire gitHubCheckRerunWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return api.GitHubCheckRerunEvent{}, false, fmt.Errorf("githubd: decode %s: %w", eventType, err)
	}
	if wire.Action != checkRerequested {
		return api.GitHubCheckRerunEvent{}, false, nil
	}
	event := api.GitHubCheckRerunEvent{InstallationID: wire.Installation.ID, HeadSHA: strings.ToLower(wire.CheckSuite.HeadSHA),
		Repository: api.GitHubEventRepository{ID: wire.Repository.ID, FullName: wire.Repository.FullName}}
	if eventType == "check_run" {
		id, ok := strings.CutPrefix(wire.CheckRun.ExternalID, sandboxJobCheckPrefix)
		if !ok {
			return api.GitHubCheckRerunEvent{}, false, nil
		}
		run, number, _ := strings.Cut(id, ":")
		event.HeadSHA, event.RunID = strings.ToLower(wire.CheckRun.HeadSHA), run
		var err error
		if event.CheckNumber, err = strconv.Atoi(number); err != nil {
			return api.GitHubCheckRerunEvent{}, false, fmt.Errorf("githubd: sandbox job Check number: %w", err)
		}
	}
	return event, true, event.Validate()
}

// handleCheckEvent answers check_run and check_suite deliveries. GitHub sends
// them for every push and Check, so only a re-run leaves the process, and none
// is stored: when apid does not take one, the 503 makes the delivery monitor
// ask GitHub for it again.
func (s *Server) handleCheckEvent(w http.ResponseWriter, r *http.Request, eventType string, body []byte, start time.Time) {
	answer := func(status, code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"` + status + `"}`))
		if s.Ops != nil {
			s.Ops.ObserveCode("webhook_push", code, time.Since(start))
		}
	}
	// Only the App's own secret proves which installation a delivery is for.
	if s.Service == nil || s.Service.SandboxJobEvents == nil || len(s.WebhookSecret) == 0 {
		answer("ignored", webhookCodeIgnored)
		return
	}
	event, ok, err := sandboxJobRerunEvent(eventType, body)
	if err != nil {
		s.rejectWebhook(w, r, start, http.StatusBadRequest, webhookRejectInvalidPayload, "invalid check event")
		return
	}
	if !ok {
		answer("ignored", webhookCodeIgnored)
		return
	}
	err = s.Service.publishSandboxJobRerun(r.Context(), strings.ToLower(r.Header.Get("X-GitHub-Delivery")), event)
	if errors.Is(err, ErrAutomationEventRejected) {
		s.Log.Warn("githubd: apid refused a Check re-run", "delivery_id", logsanitize.Field(r.Header.Get("X-GitHub-Delivery")), "err", err)
		answer("ignored", webhookCodeIgnored)
		return
	}
	if err != nil {
		s.Log.Error("githubd: Check re-run", "delivery_id", logsanitize.Field(r.Header.Get("X-GitHub-Delivery")), "err", err)
		s.rejectWebhook(w, r, start, http.StatusServiceUnavailable, webhookRejectCheckRerun, "check re-run unavailable")
		return
	}
	answer("accepted", "ok")
}

// forwardSandboxJobPush hands apid a branch's new head commit. Only a failure
// a retry may fix fails the delivery.
func (s *Service) forwardSandboxJobPush(ctx context.Context, push PushEvent) error {
	branch, ok := strings.CutPrefix(push.Ref, "refs/heads/")
	deliveryID := strings.ToLower(webhookDeliveryID(ctx))
	if s.SandboxJobEvents == nil || !ok || push.Deleted || deliveryID == "" {
		return nil
	}
	event := api.GitHubPushEvent{InstallationID: push.Installation.ID, Branch: branch, HeadSHA: strings.ToLower(push.After),
		Repository: api.GitHubEventRepository{ID: push.Repository.ID, FullName: push.Repository.FullName}}
	err := event.Validate()
	if err == nil {
		var data []byte
		if data, err = json.Marshal(event); err != nil {
			return fmt.Errorf("githubd: encode push: %w", err)
		}
		err = s.SandboxJobEvents.PublishAutomationEvent(ctx, AutomationEvent{DeliveryID: deliveryID,
			InstallationID: event.InstallationID, Type: api.GitHubPushEventType, Data: data})
	}
	if errors.Is(err, api.ErrGitHubEventInvalid) || errors.Is(err, ErrAutomationEventRejected) {
		s.Log.Warn("githubd: push not handed to sandbox jobs", "delivery_id", deliveryID, "err", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("githubd: hand push to sandbox jobs: %w", err)
	}
	return nil
}

func (s *Service) publishSandboxJobRerun(ctx context.Context, deliveryID string, event api.GitHubCheckRerunEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("githubd: encode Check re-run: %w", err)
	}
	// GitHub gives up on a delivery after ten seconds.
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	return s.SandboxJobEvents.PublishAutomationEvent(ctx, AutomationEvent{DeliveryID: deliveryID,
		InstallationID: event.InstallationID, Type: api.GitHubCheckRerunEventType, Data: data})
}
