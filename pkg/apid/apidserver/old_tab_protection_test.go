package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// adr: 20261225160000
func TestOldTabProtectionSetting(t *testing.T) {
	f := newScheduleFixture(t, "tab-app")
	srv := *f.e.S()
	patch := func(req api.UpdateAppRequest) (int, api.Problem, api.AppResponse) {
		t.Helper()
		var app api.AppResponse
		rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/tab-app", req, &app)
		if rec.Code >= 300 {
			return rec.Code, decodeProblem(t, rec.Body.Bytes()), app
		}
		return rec.Code, api.Problem{}, app
	}
	on, off, one, two, zero, week := true, false, 1, 2, 0, api.RevisionPinMaxTTLSeconds
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	flag := capabilityFlag(t, "old-tab-protection")
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: false})
	if code, p, _ := patch(api.UpdateAppRequest{OldTabProtection: &on, MaxConcurrency: &two}); code != http.StatusForbidden || p.Code != api.CodeCapabilityNotReleased {
		t.Fatalf("with the preview off = %d %+v", code, p)
	}
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: true})
	if code, p, _ := patch(api.UpdateAppRequest{OldTabProtection: &on, MaxConcurrency: &one}); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "max_concurrency") {
		t.Fatalf("with one instance = %d %+v", code, p)
	}
	if code, p, app := patch(api.UpdateAppRequest{OldTabProtection: &on, MaxConcurrency: &two}); code != http.StatusOK || !app.OldTabProtection || app.RevisionPinTTLSeconds != api.OldTabProtectionTTLSeconds {
		t.Fatalf("turned on = %d %+v, protection %v window %d", code, p, app.OldTabProtection, app.RevisionPinTTLSeconds)
	}
	if code, p, _ := patch(api.UpdateAppRequest{MaxConcurrency: &one}); code != http.StatusUnprocessableEntity || !strings.Contains(p.Detail, "max_concurrency") {
		t.Fatalf("lowered to one instance while on = %d %+v", code, p)
	}
	if code, _, _ := patch(api.UpdateAppRequest{RevisionPinTTLSeconds: &zero}); code != http.StatusUnprocessableEntity {
		t.Fatalf("no window while on = %d", code)
	}
	if code, p, app := patch(api.UpdateAppRequest{RevisionPinTTLSeconds: &week}); code != http.StatusOK || !app.OldTabProtection || app.RevisionPinTTLSeconds != week {
		t.Fatalf("a week = %d %+v, protection %v window %d", code, p, app.OldTabProtection, app.RevisionPinTTLSeconds)
	}
	if code, p, app := patch(api.UpdateAppRequest{OldTabProtection: &off, RevisionPinTTLSeconds: &zero}); code != http.StatusOK || app.OldTabProtection || app.RevisionPinTTLSeconds != 0 {
		t.Fatalf("turned off = %d %+v, protection %v window %d", code, p, app.OldTabProtection, app.RevisionPinTTLSeconds)
	}
}
