package apidserver_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func ingressProxy(port int) api.Sidecars {
	return api.Sidecars{{Name: "proxy", Image: imageRef('f'), Type: api.SidecarTypeSidecar, Port: port, PrimaryIngress: true}}
}

const storedIngressProxy = `[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true}]`

// staged stores a live release that has no traffic yet.
func (f scheduleFixture) staged(t *testing.T, digest byte, sidecars string) state.Deployment {
	t.Helper()
	ctx, store := context.Background(), *f.e.Store()
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindImage, ImageDigest: imageRef(digest),
		Status: state.DeployPending, TrafficPercentExplicit: true, Sidecars: []byte(sidecars)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	return d
}

// The gateway answers nothing while serving releases disagree on the public
// proxy, so no path may let two such releases share traffic.
func TestReleasesWithDifferentProxiesNeverShareTraffic(t *testing.T) {
	f := newScheduleFixture(t, "ingress-app")
	deploy := func(digest byte, req api.CreateDeploymentRequest) (api.DeploymentResponse, int, string) {
		t.Helper()
		req.Image = imageRef(digest)
		var dep api.DeploymentResponse
		rec := guardDo(t, f.e, http.MethodPost, "/v1/apps/ingress-app/deployments", req, &dep)
		if rec.Code >= 300 {
			return dep, rec.Code, decodeProblem(t, rec.Body.Bytes()).Code
		}
		return dep, rec.Code, ""
	}
	split := 20
	for name, req := range map[string]api.CreateDeploymentRequest{
		"default canary":  {Sidecars: ingressProxy(8081)},
		"explicit canary": {Sidecars: ingressProxy(8081), Canary: &api.CanaryPresetSpec{Preset: "slow"}},
		"traffic split":   {Sidecars: ingressProxy(8081), TrafficPercent: &split},
		"scheduled canary": {Sidecars: ingressProxy(8081),
			ReleaseAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339)},
	} {
		if _, status, code := deploy('a', req); status != http.StatusConflict || code != api.CodeReleaseIngressMismatch {
			t.Errorf("%s adding a proxy = %d %s", name, status, code)
		}
	}

	// A waiting release may take all the traffic, but not part of it.
	dark := f.staged(t, 'b', storedIngressProxy)
	rec := f.e.Do(t, http.MethodPatch, "/v1/deployments/"+dark.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 20}, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeReleaseIngressMismatch)
	rec = f.e.Do(t, http.MethodPut, "/v1/deployments/"+dark.ID+"/schedule", api.ScheduleReleaseRequest{ReleaseAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339)}, nil)
	apidserver.AssertProblem(t, rec, http.StatusConflict, api.CodeReleaseIngressMismatch)
	if rec := f.e.Do(t, http.MethodPatch, "/v1/deployments/"+dark.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 100}, nil); rec.Code >= 300 {
		t.Fatalf("moving all traffic = %d %s", rec.Code, rec.Body)
	}

	// The proxy serves now: the same one may share traffic, dropping it may not.
	same := f.staged(t, 'c', storedIngressProxy)
	if rec := f.e.Do(t, http.MethodPatch, "/v1/deployments/"+same.ID+"/traffic", api.UpdateDeploymentTrafficRequest{TrafficPercent: 20}, nil); rec.Code >= 300 {
		t.Fatalf("splitting traffic behind one proxy = %d %s", rec.Code, rec.Body)
	}
	if _, status, code := deploy('d', api.CreateDeploymentRequest{}); status != http.StatusConflict || code != api.CodeReleaseIngressMismatch {
		t.Fatalf("dropping the proxy = %d %s", status, code)
	}
	if _, status, code := deploy('e', api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "none"}}); status != http.StatusAccepted {
		t.Fatalf("dropping the proxy at once = %d %s", status, code)
	}
}

// The serving release can change its proxy after a canary was scheduled.
func TestScheduledCanaryRechecksTheProxyWhenItStarts(t *testing.T) {
	ctx := context.Background()
	f := newScheduleFixture(t, "ingress-sched")
	store := *f.e.Store()
	proxied := f.staged(t, 'b', storedIngressProxy)
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	var dep api.DeploymentResponse
	if rec := guardDo(t, f.e, http.MethodPost, "/v1/apps/ingress-sched/deployments",
		api.CreateDeploymentRequest{Image: imageRef('a'), ReleaseAt: at.Format(time.RFC3339)}, &dep); rec.Code != http.StatusAccepted {
		t.Fatalf("scheduled deploy = %d %s", rec.Code, rec.Body)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, proxied.ID, 100); err != nil {
		t.Fatal(err)
	}
	(*f.e.S()).StartDueScheduledReleases(ctx, at.Add(time.Second))
	if got := f.read(t, dep.ID); got.CanaryServes() {
		t.Fatalf("release behind another proxy started at %d%%", got.TrafficPercent)
	}
	if sr := f.schedule(t, dep.ID); sr.OutcomeCode != api.CodeReleaseIngressMismatch {
		t.Fatalf("schedule = %+v", sr)
	}
}
