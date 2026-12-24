package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CanaryAudienceTarget is an in-flight canary that starts with chosen
// customers (ADR-20261224150000): Audience's customers get DeploymentID until
// the rollout ends.
type CanaryAudienceTarget struct {
	DeploymentID string
	Audience     canary.Audience
}

// PublicCanaryAudienceReader reads audiences in the routing snapshot.
type PublicCanaryAudienceReader interface {
	PublicCanaryAudiences(ctx context.Context, app, scope string) ([]CanaryAudienceTarget, error)
}

var _ PublicCanaryAudienceReader = servicePolicyReader{}

// PublicCanaryAudiences lists the scope's in-flight canaries with an audience.
func (s servicePolicyReader) PublicCanaryAudiences(ctx context.Context, app, scope string) ([]CanaryAudienceTarget, error) {
	rows, err := sqlc.New().ReadPublicRoutingAudiences(ctx, s.tx, sqlc.ReadPublicRoutingAudiencesParams{
		AppID: uuidToPgtype(app), Scope: normalizedDeploymentScope(scope)})
	if err != nil {
		return nil, fmt.Errorf("read canary audiences: %w", err)
	}
	var out []CanaryAudienceTarget
	for _, row := range rows {
		if out, err = appendCanaryAudience(out, pgUUIDString(row.ID), row.Audience); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (v publicRoutingViewRows) audiences(app, scope string) ([]CanaryAudienceTarget, error) {
	var out []CanaryAudienceTarget
	var err error
	for _, row := range v.live[app] {
		if row.Scope != scope {
			continue
		}
		if out, err = appendCanaryAudience(out, pgUUIDString(row.ID), row.Audience); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func appendCanaryAudience(out []CanaryAudienceTarget, deployment string, raw json.RawMessage) ([]CanaryAudienceTarget, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return out, nil
	}
	target := CanaryAudienceTarget{DeploymentID: deployment}
	if err := json.Unmarshal(raw, &target.Audience); err != nil {
		return nil, fmt.Errorf("decode canary audience of deployment %s: %w", deployment, err)
	}
	return append(out, target), nil
}

// publicRoutingRosterScope is the scope a roster was read from: lane for a
// production lane that carries traffic, else the request's own scope.
func publicRoutingRosterScope(scope, lane string) string {
	if lane != "" {
		return lane
	}
	return normalizedDeploymentScope(scope)
}

// PublicRoutingRosterScope is publicRoutingRosterScope for the gateway's
// exact read.
func PublicRoutingRosterScope(scope, lane string) string {
	return publicRoutingRosterScope(scope, lane)
}

// CanaryAudience returns the customer stage a deployment's ladder starts
// with, and whether it has one. It stays set after the stage ended.
func (d Deployment) CanaryAudience() (canary.CustomStage, bool) {
	if d.CanaryPreset != "custom" || len(d.CanaryStages) == 0 {
		return canary.CustomStage{}, false
	}
	var stages []canary.CustomStage
	if json.Unmarshal(d.CanaryStages, &stages) != nil || len(stages) == 0 || stages[0].Audience == nil {
		return canary.CustomStage{}, false
	}
	return stages[0], true
}

// InCanaryAudienceStage reports whether an in-flight canary currently serves
// only chosen customers.
func (d Deployment) InCanaryAudienceStage() bool {
	_, ok := d.CanaryAudience()
	return ok && d.CanaryStep == 0 && d.CanaryStep < d.CanaryTotalSteps && rolloutInFlight(d)
}

// CanaryServes reports whether an in-flight canary has customers on it: a
// share of general traffic, or a customer stage.
func (d Deployment) CanaryServes() bool {
	return d.TrafficPercent > 0 || d.InCanaryAudienceStage()
}

// CanaryAudienceDeadline is when a customer stage without enough requests is
// aborted: its set time plus api.CanaryAudienceMaxWait. ok is false outside a
// customer stage.
func (d Deployment) CanaryAudienceDeadline() (time.Time, bool) {
	stage, _ := d.CanaryAudience()
	duration, err := time.ParseDuration(stage.Duration)
	if err != nil || !d.InCanaryAudienceStage() || d.CanaryStepStartedAt == nil {
		return time.Time{}, false
	}
	return d.CanaryStepStartedAt.Add(duration + api.CanaryAudienceMaxWait), true
}
