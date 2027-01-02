package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type gitHubLabelWire struct {
	Name string `json:"name"`
}

type gitHubIssueUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// gitHubIssueWire is the part of an issues delivery an automation event
// carries.
type gitHubIssueWire struct {
	Action       string              `json:"action"`
	Installation InstallationPayload `json:"installation"`
	Sender       gitHubIssueUser     `json:"sender"`
	Label        gitHubLabelWire     `json:"label"`
	Repository   struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	} `json:"repository"`
	Issue struct {
		Number      int               `json:"number"`
		Title       string            `json:"title"`
		Body        string            `json:"body"`
		State       string            `json:"state"`
		HTMLURL     string            `json:"html_url"`
		User        gitHubIssueUser   `json:"user"`
		Association string            `json:"author_association"`
		Labels      []gitHubLabelWire `json:"labels"`
	} `json:"issue"`
}

// IssueAutomationEvent builds the bounded event for an issues delivery. It
// reports false for actions that start no automation.
func IssueAutomationEvent(body []byte) (api.GitHubIssueEvent, bool, error) {
	var wire gitHubIssueWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return api.GitHubIssueEvent{}, false, fmt.Errorf("githubd: decode issues: %w", err)
	}
	if !api.GitHubIssueEventAction(wire.Action) {
		return api.GitHubIssueEvent{}, false, nil
	}
	issue := wire.Issue
	event := api.GitHubIssueEvent{Action: wire.Action, InstallationID: wire.Installation.ID, Sender: wire.Sender.Login,
		Repository: api.GitHubEventRepository{ID: wire.Repository.ID, FullName: wire.Repository.FullName, DefaultBranch: wire.Repository.DefaultBranch, Private: wire.Repository.Private},
		Issue: api.GitHubEventIssue{Number: issue.Number, Title: truncateUTF8(issue.Title, api.GitHubEventTitleMaxBytes), Body: truncateUTF8(issue.Body, api.GitHubEventRequestMaxBytes),
			State: issue.State, Author: issue.User.Login, URL: issue.HTMLURL, Labels: eventLabels(issue.Labels)}}
	// Authors may reopen their own issues, so then their role counts too.
	// GitHub also sends labeled for the labels that an issue template or an app
	// puts on an outsider's issue. Only a person who adds one vouches for it.
	event.NewLabels, event.ByMember = event.Issue.Labels, repositoryMember(issue.Association)
	if wire.Action == "labeled" {
		event.NewLabels = eventLabels([]gitHubLabelWire{wire.Label})
		event.ByMember = event.ByMember || wire.Sender.Type == "User" && !strings.EqualFold(wire.Sender.Login, issue.User.Login)
	}
	return event, true, nil
}

// repositoryMember reads GitHub's author_association.
func repositoryMember(association string) bool {
	return association == "OWNER" || association == "MEMBER" || association == "COLLABORATOR"
}

func eventLabels(labels []gitHubLabelWire) []string {
	var out []string
	for _, label := range labels {
		if len(out) == api.GitHubEventLabelsMax {
			break
		}
		if name := truncateUTF8(label.Name, api.GitHubEventLabelMaxBytes); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// forwardIssue hands apid an issues delivery as an automation event.
func (s *Service) forwardIssue(ctx context.Context, body []byte) error {
	event, ok, err := IssueAutomationEvent(body)
	if err == nil && ok {
		err = event.Validate()
	}
	if !ok && err == nil {
		return nil
	}
	return s.forwardAutomation(ctx, event.InstallationID, event.Type(), event, err)
}

// forwardAutomationPush hands apid a branch's new head commit for workflows.
// Sandbox jobs get theirs from forwardSandboxJobPush, which has its own
// switch.
func (s *Service) forwardAutomationPush(ctx context.Context, push PushEvent) error {
	branch, ok := strings.CutPrefix(push.Ref, "refs/heads/")
	if !ok || push.Deleted {
		return nil
	}
	event := api.GitHubPushEvent{InstallationID: push.Installation.ID, Branch: branch, HeadSHA: strings.ToLower(push.After),
		Repository: api.GitHubEventRepository{ID: push.Repository.ID, FullName: push.Repository.FullName}}
	return s.forwardAutomation(ctx, event.InstallationID, api.GitHubPushAutomationEventType, event, event.Validate())
}

// forwardAutomation publishes one event. Only a failure a retry may fix fails
// the delivery; invalid is why the event cannot be published at all.
func (s *Service) forwardAutomation(ctx context.Context, installation int64, eventType string, event any, invalid error) error {
	deliveryID := strings.ToLower(webhookDeliveryID(ctx))
	if s.AutomationEvents == nil || deliveryID == "" {
		return nil
	}
	dropped := invalid
	if invalid == nil {
		data, err := json.Marshal(event)
		if err != nil {
			return fmt.Errorf("githubd: encode %s: %w", eventType, err)
		}
		err = s.AutomationEvents.PublishAutomationEvent(ctx, AutomationEvent{DeliveryID: deliveryID, InstallationID: installation, Type: eventType, Data: data})
		if err != nil && !errors.Is(err, ErrAutomationEventRejected) {
			return fmt.Errorf("githubd: forward %s to automations: %w", eventType, err)
		}
		dropped = err
	}
	if dropped != nil {
		s.Log.Warn("githubd: delivery not forwarded to automations", "delivery_id", deliveryID, "type", eventType, "err", dropped)
	}
	return nil
}
