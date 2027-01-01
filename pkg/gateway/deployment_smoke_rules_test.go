// adr: 20261225110748
package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

type handlerTransport struct{ h *Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	in := httptest.NewRequest(r.Method, r.URL.String(), nil).WithContext(r.Context())
	in.Header = r.Header.Clone()
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, in)
	return rec.Result(), nil
}

// A verifier must tell three answers apart: the deployment's own, one that a
// rule of the app gave in its place, and one of a gateway that could not
// serve. The app is parked in each case.
func TestAuthorizedSmokeAnswers(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// An app cannot claim that a rule answered.
		w.Header().Set(apihostingreceipt.GatewayAnswerHeader, "forged")
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(upstream.Close)

	jwt := &EdgeRuleJWTResolved{ID: "rule-1", AccountID: "acct-1", AppID: "app-1"}
	redirect := &EdgeRuleRedirectResolved{ID: "rule-1", AccountID: "acct-1", AppID: "app-1", StatusCode: http.StatusFound, To: "/login"}
	maintenance := &EdgeRuleMaintenanceResolved{ID: "rule-1", AccountID: "acct-1", AppID: "app-1"}
	verifier := &countingJWTVerifier{onVerify: func(context.Context, string, *EdgeRuleJWTResolved) (*JWTClaims, error) { return &JWTClaims{}, nil }}

	for name, tc := range map[string]struct {
		method, path string
		edit         func(*fakeBackend, *Handler)
		status       int                                  // of the app's own answer
		rule         apihostingreceipt.GatewayAnswerError // of a rule's answer
	}{
		"the app":          {path: "/orders", status: http.StatusTeapot},
		"HEAD / of an app": {method: http.MethodHead, path: "/", status: http.StatusTeapot},
		"favicon":          {path: "/favicon.ico", rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusNoContent}},
		"maintenance mode": {path: "/orders", edit: func(b *fakeBackend, _ *Handler) { b.app.MaintenanceMode = true },
			rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusServiceUnavailable, Code: api.CodeAppMaintenance}},
		"maintenance rule": {path: "/orders", edit: func(_ *fakeBackend, h *Handler) { h.edgeRules = stubEdgeRuleMatcher{maintenance: maintenance} },
			rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusServiceUnavailable, Code: api.CodeEdgeRuleMaintenance}},
		"redirect rule": {path: "/orders", edit: func(_ *fakeBackend, h *Handler) { h.edgeRules = stubEdgeRuleMatcher{redirect: redirect} },
			rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusFound}},
		"JWT rule": {path: "/orders", edit: func(_ *fakeBackend, h *Handler) {
			h.edgeRules, h.jwtVerifier = stubEdgeRuleMatcher{jwt: jwt}, verifier
		}, rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusUnauthorized, Code: api.CodeUnauthorized}},
		"undeclared route": {path: "/orders", edit: func(b *fakeBackend, h *Handler) {
			b.app.OnlyAllowDeclaredRoutes, h.declaredRoutes = true, &declaredRouteMatcherStub{}
		}, rule: apihostingreceipt.GatewayAnswerError{StatusCode: http.StatusNotFound, Code: api.CodeUndeclaredRoute}},
		"JWT verifier down": {path: "/orders", edit: func(_ *fakeBackend, h *Handler) { h.edgeRules = stubEdgeRuleMatcher{jwt: jwt} }},
		"routes unknown": {path: "/orders", edit: func(b *fakeBackend, h *Handler) {
			b.app.OnlyAllowDeclaredRoutes, h.declaredRoutes = true, &declaredRouteMatcherStub{err: errors.New("down")}
		}},
		"no capacity": {path: "/orders", edit: func(b *fakeBackend, _ *Handler) { b.wakeErr = errors.New("schedd unreachable") }},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeBackend{host: "demo.apps.dom", upstream: upstream.Listener.Addr().String(),
				app: App{ID: "app-1", AccountID: "acct-1", Slug: "demo", Plan: api.PlanFree, MaxConcurrency: 1}}
			backend := &deploymentSmokeRoutingBackend{fakeBackend: fake, deploymentID: "dep-1"}
			h := NewHandlerWith(backend, NewMetrics(), nil)
			if tc.edit != nil {
				tc.edit(fake, h)
			}
			// An unproven 503 is sent again until the context ends.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			if tc.status == 0 && tc.rule.StatusCode == 0 {
				ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
			}
			defer cancel()
			session, err := apihostingreceipt.Verifier{BaseURL: "http://demo.apps.dom", Client: &http.Client{Transport: handlerTransport{h}},
				Authorize: func(_ context.Context, _, token string, _ time.Time) error { backend.token = token; return nil },
			}.OpenReadSession(ctx, "demo", "dep-1", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, tc.method, session.URL(tc.path), nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := session.Client().Do(req)
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode != tc.status {
					t.Fatalf("proven status %d, want %d", resp.StatusCode, tc.status)
				}
				return
			}
			var rule *apihostingreceipt.GatewayAnswerError
			switch marked := errors.As(err, &rule); {
			case tc.status != 0:
				t.Fatalf("the app was not asked: %v", err)
			case !marked && tc.rule.StatusCode != 0:
				t.Fatalf("unmarked: %v", err)
			case marked && (*rule != tc.rule || !errors.Is(err, apihostingreceipt.ErrCandidateUnproven)):
				t.Fatalf("marked %+v, want %+v", *rule, tc.rule)
			}
		})
	}
}
