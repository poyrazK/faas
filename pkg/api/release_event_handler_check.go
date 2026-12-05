package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const CodeReleaseEventHandlerCheckRequired = "release_event_handler_check_required"

// ReleaseEventHandlerFixtureInvocationHeader associates a contained publish
// with the X-Faas-Invocation-Id received by the fixture handler.
const ReleaseEventHandlerFixtureInvocationHeader = "X-Gregale-Fixture-Invocation-Id"

type ReleaseEventHandlerCheckPolicy struct {
	TimeoutSeconds int                            `json:"timeout_seconds,omitempty" yaml:"timeout_seconds" toml:"timeout_seconds"`
	Subscriber     *ReleaseEventHandlerSubscriber `json:"subscriber,omitempty" yaml:"subscriber" toml:"subscriber"`
	Fixtures       []ReleaseEventHandlerFixture   `json:"fixtures" yaml:"fixtures" toml:"fixtures"`
}

// ReleaseEventHandlerSubscriber pins the second workload and its release-owned
// subscription declarations in a one-hop rehearsal.
type ReleaseEventHandlerSubscriber struct {
	App          string `json:"app" yaml:"app" toml:"app"`
	DeploymentID string `json:"deployment_id" yaml:"deployment_id" toml:"deployment_id"`
}

type ReleaseEventHandlerFixture struct {
	Name         string                            `json:"name" yaml:"name" toml:"name"`
	Source       string                            `json:"source" yaml:"source" toml:"source"`
	Type         string                            `json:"type" yaml:"type" toml:"type"`
	Data         string                            `json:"data" yaml:"data" toml:"data"`
	ExpectResult string                            `json:"expect_result,omitempty" yaml:"expect_result" toml:"expect_result"`
	RequireAck   bool                              `json:"require_ack,omitempty" yaml:"require_ack" toml:"require_ack"`
	ExpectEvent  *ReleaseEventHandlerExpectedEvent `json:"expect_event,omitempty" yaml:"expect_event" toml:"expect_event"`
}

// ReleaseEventHandlerExpectedEvent requires one accepted event of this source
// and type whose JSON data contains the declared object.
type ReleaseEventHandlerExpectedEvent struct {
	Source string `json:"source" yaml:"source" toml:"source"`
	Type   string `json:"type" yaml:"type" toml:"type"`
	Data   string `json:"data" yaml:"data" toml:"data"`
}

func (e ReleaseEventHandlerExpectedEvent) validate() error {
	if e.Source == "" || strings.TrimSpace(e.Source) != e.Source || len(e.Source) > 256 ||
		e.Type == "" || strings.TrimSpace(e.Type) != e.Type || len(e.Type) > 256 {
		return errors.New("expect_event requires an exact event source and type")
	}
	var object map[string]json.RawMessage
	if len(e.Data) > ReleaseEventHandlerCheckJSONMaxBytes || json.Unmarshal([]byte(e.Data), &object) != nil || len(object) == 0 {
		return fmt.Errorf("expect_event data must be a nonempty JSON object within %d bytes", ReleaseEventHandlerCheckJSONMaxBytes)
	}
	return nil
}

func (p ReleaseEventHandlerCheckPolicy) Validate() error {
	if p.TimeoutSeconds < 0 || p.TimeoutSeconds > ReleaseEventHandlerCheckTimeoutMax {
		return fmt.Errorf("timeout_seconds must be between 1 and %d when set", ReleaseEventHandlerCheckTimeoutMax)
	}
	if len(p.Fixtures) < 1 || len(p.Fixtures) > ReleaseEventHandlerCheckMaxFixtures {
		return fmt.Errorf("fixtures must contain 1 to %d entries", ReleaseEventHandlerCheckMaxFixtures)
	}
	if p.Subscriber != nil && (p.Subscriber.App == "" || len(p.Subscriber.App) > 40 ||
		strings.TrimSpace(p.Subscriber.App) != p.Subscriber.App || uuid.Validate(p.Subscriber.DeploymentID) != nil) {
		return errors.New("subscriber requires an app slug and a deployment UUID")
	}
	seen := make(map[string]bool, len(p.Fixtures))
	hasOutput := false
	for _, f := range p.Fixtures {
		if strings.TrimSpace(f.Name) != f.Name || len(f.Name) == 0 || len(f.Name) > 63 || strings.ContainsAny(f.Name, "\r\n\t") || seen[f.Name] {
			return errors.New("fixture names must be unique and contain 1 to 63 characters on one line")
		}
		seen[f.Name] = true
		if strings.TrimSpace(f.Source) == "" || len(f.Source) > 256 || strings.TrimSpace(f.Type) == "" || len(f.Type) > 256 {
			return fmt.Errorf("fixture %q requires an event source and type", f.Name)
		}
		if len(f.Data) > ReleaseEventHandlerCheckJSONMaxBytes || !json.Valid([]byte(f.Data)) ||
			len(f.ExpectResult) > ReleaseEventHandlerCheckJSONMaxBytes || f.ExpectResult != "" && !json.Valid([]byte(f.ExpectResult)) {
			return fmt.Errorf("fixture %q data and expected result must be valid JSON within %d bytes", f.Name, ReleaseEventHandlerCheckJSONMaxBytes)
		}
		if f.ExpectEvent != nil {
			hasOutput = true
			if err := f.ExpectEvent.validate(); err != nil {
				return fmt.Errorf("fixture %q: %w", f.Name, err)
			}
		}
	}
	if p.Subscriber != nil && !hasOutput {
		return errors.New("subscriber requires at least one expect_event fixture")
	}
	return nil
}

type ReleaseEventHandlerCheck struct {
	DeploymentID   string                         `json:"deployment_id"`
	Subscriber     *ReleaseEventHandlerSubscriber `json:"subscriber,omitempty"`
	ArtifactSHA256 string                         `json:"artifact_sha256,omitempty"`
	FixturesSHA256 string                         `json:"fixtures_sha256"`
	Status         string                         `json:"status"`
	Code           string                         `json:"code,omitempty"`
	StartedAt      *time.Time                     `json:"started_at,omitempty"`
	DeadlineAt     *time.Time                     `json:"deadline_at,omitempty"`
	FinishedAt     *time.Time                     `json:"finished_at,omitempty"`
	Fixtures       []ReleaseEventHandlerResult    `json:"fixtures"`
}

type ReleaseEventHandlerResult struct {
	Name           string                               `json:"name"`
	Status         string                               `json:"status"`
	Attempts       int                                  `json:"attempts"`
	Acknowledged   bool                                 `json:"acknowledged"`
	Code           string                               `json:"code,omitempty"`
	EventAssertion *ReleaseEventHandlerEventEvidence    `json:"event_assertion,omitempty"`
	Delivery       *ReleaseEventHandlerDeliveryEvidence `json:"delivery,omitempty"`
}

type ReleaseEventHandlerDeliveryEvidence struct {
	Stage              string `json:"stage"`
	Status             string `json:"status"`
	InvocationID       string `json:"invocation_id,omitempty"`
	SubscriptionSHA256 string `json:"subscription_sha256,omitempty"`
	Attempts           int    `json:"attempts"`
	Acknowledged       bool   `json:"acknowledged"`
	Code               string `json:"code,omitempty"`
}

type ReleaseEventHandlerEventEvidence struct {
	Source        string `json:"source"`
	Type          string `json:"type"`
	AcceptedCount int    `json:"accepted_count"`
	Status        string `json:"status"`
}

func (c *Client) GetReleaseEventHandlerCheck(ctx context.Context, deploymentID string) (ReleaseEventHandlerCheck, error) {
	var out ReleaseEventHandlerCheck
	err := c.do(ctx, http.MethodGet, "/v1/deployments/"+url.PathEscape(deploymentID)+"/event-handler-check", nil, &out)
	return out, err
}

func (c *Client) StartReleaseEventHandlerCheck(ctx context.Context, deploymentID string) (ReleaseEventHandlerCheck, error) {
	var out ReleaseEventHandlerCheck
	err := c.do(ctx, http.MethodPost, "/v1/deployments/"+url.PathEscape(deploymentID)+"/event-handler-check", nil, &out)
	return out, err
}
