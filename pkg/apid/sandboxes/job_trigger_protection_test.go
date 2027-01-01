// adr: 20261223224611
package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestTriggerSecretsReportUnprotectedBranches(t *testing.T) {
	f, _, _, _ := newDeployTest(t)
	f.h.JobSecrets.Authorize = func(*http.Request) *api.Problem { return nil }
	f.h.TriggerRepository = func(_ context.Context, _ state.Account, req api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, int64, *api.Problem) {
		return api.SandboxCheckoutRequest{Repository: "Acme/API", InstallationID: 7}, 42, nil
	}
	lookup := func(_ context.Context, owner string, installation int64, repository, branch string) (bool, bool, error) {
		if owner != account || installation != 7 || repository != "Acme/API" {
			t.Errorf("read %s of %s with %d for %s", branch, repository, installation, owner)
		}
		switch branch {
		case "main":
			return true, true, nil
		case "gone":
			return false, false, nil
		case "broken":
			return false, false, errors.New("GitHub is down")
		}
		return false, true, nil
	}
	trigger := api.SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main", "open", "gone", "broken"}, SkipPullRequests: true, AllowSecrets: true,
		Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "nightly"}}
	put := func(name string, unprotected, unchecked []string) {
		t.Helper()
		f.s.trigger = nil
		got, err := f.client.PutSandboxJobTrigger(t.Context(), "ci", trigger)
		if err != nil || f.s.trigger == nil || !slices.Equal(got.UnprotectedBranches, unprotected) || !slices.Equal(got.UncheckedBranches, unchecked) {
			t.Errorf("%s: %+v, stored %t, %v", name, got, f.s.trigger != nil, err)
		}
	}
	f.h.BranchProtection = lookup
	put("with secrets", []string{"open", "nightly"}, []string{"gone", "broken"})
	f.h.BranchProtection = nil
	put("no lookup", nil, []string{"main", "open", "gone", "broken", "nightly"})

	f.h.BranchProtection = func(context.Context, string, int64, string, string) (bool, bool, error) {
		t.Error("read a branch of a trigger without secrets")
		return false, false, nil
	}
	trigger.AllowSecrets, f.s.defs[0].Spec.Secrets = false, nil
	put("without secrets", nil, nil)
}
