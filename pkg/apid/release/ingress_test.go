package release

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type liveReleases struct {
	items []state.Deployment
	err   error
}

func (l liveReleases) LiveDeployments(context.Context, string) ([]state.Deployment, error) {
	return l.items, l.err
}

const proxy8081 = `[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true},{"name":"metrics","type":"sidecar","port":9090}]`

func TestIngressMismatch(t *testing.T) {
	proxy := Ingress{Name: "proxy", Port: 8081}
	serving := func(sidecars, scope string, percent int) state.Deployment {
		return state.Deployment{ID: "serving", Scope: scope, Status: state.DeployLive, TrafficPercent: percent, Sidecars: json.RawMessage(sidecars)}
	}
	for name, tc := range map[string]struct {
		live      []state.Deployment
		exclude   string
		candidate Ingress
		want      bool
		serving   Ingress
	}{
		"first release":                 {candidate: proxy},
		"same proxy":                    {live: []state.Deployment{serving(proxy8081, "", 100)}, candidate: proxy},
		"no proxy on either":            {live: []state.Deployment{serving(`[{"name":"metrics","type":"sidecar","port":9090}]`, "", 100)}},
		"empty and null companions":     {live: []state.Deployment{serving("[]", "", 50), serving("null", "", 50), serving("", "", 0)}},
		"proxy added":                   {live: []state.Deployment{serving("[]", "default", 100)}, candidate: proxy, want: true},
		"proxy dropped":                 {live: []state.Deployment{serving(proxy8081, "", 100)}, want: true, serving: proxy},
		"proxy port changed":            {live: []state.Deployment{serving(proxy8081, "", 100)}, candidate: Ingress{Name: "proxy", Port: 8082}, want: true, serving: proxy},
		"other scope is ignored":        {live: []state.Deployment{serving(proxy8081, "staging", 100)}},
		"release without traffic":       {live: []state.Deployment{serving(proxy8081, "", 0)}},
		"the release itself is ignored": {live: []state.Deployment{serving(proxy8081, "", 100)}, exclude: "serving"},
	} {
		t.Run(name, func(t *testing.T) {
			got, differs, err := IngressMismatch(t.Context(), liveReleases{items: tc.live}, "app", "", tc.exclude, tc.candidate)
			if err != nil || differs != tc.want || got != tc.serving {
				t.Fatalf("IngressMismatch = %+v %v %v, want %+v %v", got, differs, err, tc.serving, tc.want)
			}
		})
	}
	if _, _, err := IngressMismatch(t.Context(), liveReleases{err: errors.New("db down")}, "app", "", "", proxy); err == nil {
		t.Fatal("a failed read passed the check")
	}
}

func TestSharesTraffic(t *testing.T) {
	percent := func(v int) *int { return &v }
	for name, tc := range map[string]struct {
		req  api.CreateDeploymentRequest
		want bool
	}{
		"immediate":   {},
		"canary none": {req: api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "none"}}},
		"canary":      {req: api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "adaptive"}}, want: true},
		"no traffic":  {req: api.CreateDeploymentRequest{TrafficPercent: percent(0)}},
		"split":       {req: api.CreateDeploymentRequest{TrafficPercent: percent(20)}, want: true},
		"all traffic": {req: api.CreateDeploymentRequest{TrafficPercent: percent(100)}},
	} {
		if got := SharesTraffic(&tc.req); got != tc.want {
			t.Errorf("%s: SharesTraffic = %v, want %v", name, got, tc.want)
		}
	}
}

func TestIngressOfMatchesStoredIngress(t *testing.T) {
	var sidecars api.Sidecars
	if err := json.Unmarshal([]byte(proxy8081), &sidecars); err != nil {
		t.Fatal(err)
	}
	stored, err := StoredIngress(json.RawMessage(proxy8081))
	if err != nil || stored != IngressOf(sidecars) || stored != (Ingress{Name: "proxy", Port: 8081}) {
		t.Fatalf("stored %+v, request %+v, err %v", stored, IngressOf(sidecars), err)
	}
	if _, err := StoredIngress(json.RawMessage(`{`)); err == nil {
		t.Fatal("unreadable companions passed")
	}
}
