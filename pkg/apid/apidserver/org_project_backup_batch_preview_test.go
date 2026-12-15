package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/sessioncookie"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestOrganizationBackupBatchBrowserPreview(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "batch-browser@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkAccountEmailVerified(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	makeOrgProject := func(slug string) state.Org {
		t.Helper()
		org, err := store.CreateOrg(ctx, state.Org{Slug: slug, Name: slug, Plan: api.PlanPro})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, org.ID, acct.ID, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, OrgID: org.ID, Slug: slug}); err != nil {
			t.Fatal(err)
		}
		return org
	}
	preview := makeOrgProject("batch-preview")
	other := makeOrgProject("batch-other")
	sessions, err := session.NewEphemeralManager(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.NewString()
	if _, err := store.CreateSession(ctx, sid, acct.ID, "192.0.2.10", "batch-browser-test"); err != nil {
		t.Fatal(err)
	}
	token, err := sessions.IssueWithSession(sid, acct.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	flag, _ := platformflags.CapabilityFlag(nativePostgresOperationsCapability)
	enabled := true
	flags := platformflags.NewSet(map[string]platformflags.Definition{flag: {
		Enabled: true, Rules: []platformflags.Rule{{ID: "team-preview", Orgs: []string{preview.ID}, Value: &enabled}},
	}})
	s := &server{
		store: store, capGate: capgate.New(catalog, flags.Snapshot),
		authMw: &authmw.Middleware{Authn: store, Sessions: sessions, Lookups: store, Limiter: middleware.NewLimiter(middleware.AuthLimitConfig{})},
	}
	mux := http.NewServeMux()
	s.registerOrganizationProjectRoutes(mux)
	batchID := uuid.NewString()
	for _, route := range []struct{ name, method, suffix string }{
		{"plan", http.MethodGet, "plan"},
		{"status", http.MethodGet, batchID},
		{"start", http.MethodPost, batchID},
	} {
		for _, tc := range []struct {
			org  state.Org
			want int
		}{
			// A handler reached without backup services reports 503.
			{preview, http.StatusServiceUnavailable},
			{other, http.StatusNotFound},
		} {
			t.Run(route.name+"/"+tc.org.Slug, func(t *testing.T) {
				path := "/v1/orgs/" + tc.org.Slug + "/projects/" + tc.org.Slug + "/environments/production/backup-refreshes/" + route.suffix
				req := httptest.NewRequest(route.method, path, nil)
				req.AddCookie(&http.Cookie{Name: sessioncookie.LegacyName, Value: token})
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != tc.want {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
				}
				if tc.want == http.StatusServiceUnavailable && rec.Header().Get(api.ErrorCodeHeader) != "managed_postgres_unavailable" {
					t.Fatalf("request did not reach the backup batch handler: %s", rec.Body.String())
				}
			})
		}
	}
}
