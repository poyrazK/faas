package state

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
)

// platformEventEnvelope mirrors the envelope publish_platform_event builds
// (ADR-20261207230000 §3). Each transition is a new event with a fresh ID.
type platformEventEnvelope struct {
	SpecVersion     string    `json:"specversion"`
	ID              string    `json:"id"`
	Source          string    `json:"source"`
	Type            string    `json:"type"`
	Time            time.Time `json:"time"`
	DataContentType string    `json:"datacontenttype"`
	AccountID       string    `json:"accountid"`
	Producer        string    `json:"producer,omitempty"`
	EnvironmentID   string    `json:"environmentid,omitempty"`
	Data            any       `json:"data"`
}

// publishPlatformEventLocked mirrors the SQL publish_platform_event: it
// appends the event.published row the fanout routes, in the caller's
// mutation. Callers hold m.mu.
func (m *MemStore) publishPlatformEventLocked(accountID, source, typ, environmentID, producer string, data any, now time.Time) error {
	payload, err := json.Marshal(platformEventEnvelope{SpecVersion: "1.0", ID: uuid.NewString(),
		Source: source, Type: typ, Time: now.UTC(), DataContentType: "application/json",
		AccountID: accountID, Producer: producer, EnvironmentID: environmentID, Data: data})
	if err != nil {
		return err
	}
	return m.appendEventLocked("platform", "event.published", &accountID, payload, nil, now)
}

// publishDeploymentPlatformEventLocked mirrors the deployments_platform_events
// trigger: the deployment's stage is its event environment, as for an
// in-guest publish (DeploymentEventEnvironment).
func (m *MemStore) publishDeploymentPlatformEventLocked(app App, dep Deployment, typ string, data api.DeploymentPlatformEvent, now time.Time) {
	environmentID := ""
	data.Environment = "production"
	if !IsProductionScope(dep.Scope) {
		data.Environment = dep.Scope
		if app.ProjectID != "" {
			environmentID = m.projectEnvironmentIDLocked(app.ProjectID, dep.Scope)
		}
	}
	data.AppID, data.DeploymentID = dep.AppID, dep.ID
	// A failure here is the trigger's error; the MemStore mutation has no
	// transaction to abort, so the event is skipped.
	_ = m.publishPlatformEventLocked(app.AccountID, api.DeploymentEventSource, typ, environmentID,
		eventcontract.AppProducer(dep.AppID), data, now)
}
