package release

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Ingress is the workload that receives an app's public traffic: a companion
// with primary_ingress, or the app itself (the zero value).
type Ingress struct {
	Name string
	Port int
}

func (i Ingress) String() string {
	if i.Name == "" {
		return "the app itself"
	}
	return "companion " + strconv.Quote(i.Name) + " on port " + strconv.Itoa(i.Port)
}

type ingressSpec struct {
	Name           string          `json:"name"`
	Type           api.SidecarType `json:"type"`
	Port           int             `json:"port"`
	PrimaryIngress bool            `json:"primary_ingress"`
}

func (s ingressSpec) primary() bool {
	return s.Type == api.SidecarTypeSidecar && s.Port > 0 && s.PrimaryIngress
}

// IngressOf is the public ingress of the companions a request deploys.
func IngressOf(sidecars api.Sidecars) Ingress {
	for _, s := range sidecars {
		if (ingressSpec{Name: s.Name, Type: s.Type, Port: s.Port, PrimaryIngress: s.PrimaryIngress}).primary() {
			return Ingress{Name: s.Name, Port: s.Port}
		}
	}
	return Ingress{}
}

// StoredIngress is the public ingress of a deployment's stored companions.
// It reads them the way the gateway does (gatewayCompanionRoutes).
func StoredIngress(raw json.RawMessage) (Ingress, error) {
	if len(raw) == 0 {
		return Ingress{}, nil
	}
	var specs []ingressSpec
	if err := json.Unmarshal(raw, &specs); err != nil {
		return Ingress{}, fmt.Errorf("decode companions: %w", err)
	}
	for _, s := range specs {
		if s.primary() {
			return Ingress{Name: s.Name, Port: s.Port}, nil
		}
	}
	return Ingress{}, nil
}

// SharesTraffic reports whether a deploy request would serve beside the
// release that serves now: through a canary, or with part of the traffic.
func SharesTraffic(req *api.CreateDeploymentRequest) bool {
	if req.Canary != nil && req.Canary.Preset != "none" {
		return true
	}
	return req.TrafficPercent != nil && *req.TrafficPercent > 0 && *req.TrafficPercent < 100
}

// IngressMismatch returns the public ingress of a release that serves appID's
// scope when it differs from candidate. The gateway answers no request of an
// app whose serving releases disagree on it, so such releases must never
// share traffic. excludeID is the candidate's own deployment, if it exists.
func IngressMismatch(ctx context.Context, store interface {
	LiveDeployments(context.Context, string) ([]state.Deployment, error)
}, appID, scope, excludeID string, candidate Ingress) (Ingress, bool, error) {
	live, err := store.LiveDeployments(ctx, appID)
	if err != nil {
		return Ingress{}, false, fmt.Errorf("read serving releases: %w", err)
	}
	for _, d := range live {
		if d.ID == excludeID || scopeOrDefault(d.Scope) != scopeOrDefault(scope) || !d.CanaryServes() {
			continue
		}
		serving, err := StoredIngress(d.Sidecars)
		if err != nil {
			return Ingress{}, false, fmt.Errorf("deployment %s: %w", d.ID, err)
		}
		if serving != candidate {
			return serving, true, nil
		}
	}
	return Ingress{}, false, nil
}

func scopeOrDefault(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}
