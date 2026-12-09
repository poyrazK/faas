//go:build !no_pg

package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/middleware"
)

func TestProductionReplayComparisonBrowserApprovalFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewProductionReplayComparisonBrowserApproval)
}

type comparisonApprovalBrowser struct {
	t       *testing.T
	server  *server
	handler http.Handler
	session string
}

func newComparisonApprovalBrowser(ctx context.Context, t *testing.T, server *server, handler http.Handler, accountID string) *comparisonApprovalBrowser {
	t.Helper()
	session, _, err := server.issueDashboardSession(ctx, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil), accountID, false, "test")
	if err != nil {
		t.Fatal(err)
	}
	return &comparisonApprovalBrowser{t: t, server: server, handler: handler, session: session}
}

func (b *comparisonApprovalBrowser) open(ctx context.Context, id string) *httptest.ResponseRecorder {
	return b.getPage(ctx, cliAuthPath+"?agent_approval="+url.QueryEscape(id))
}

func (b *comparisonApprovalBrowser) getPage(ctx context.Context, path string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.session})
	page := httptest.NewRecorder()
	b.handler.ServeHTTP(page, req)
	return page
}

func (b *comparisonApprovalBrowser) approve(ctx context.Context, id string, review *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	b.t.Helper()
	match := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(review.Body.String())
	if len(match) != 2 {
		b.t.Fatalf("the approval page did not offer a CSRF-bound form: %d %s", review.Code, review.Body)
	}
	form := url.Values{"agent_approval": {id}, "decision": {"approve_advance"}, middleware.FormFieldName: {match[1]}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, cliAuthPath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.session})
	for _, cookie := range review.Result().Cookies() {
		if cookie.Name == middleware.CookieNameAuthenticated {
			req.AddCookie(cookie)
		}
	}
	page := httptest.NewRecorder()
	b.handler.ServeHTTP(page, req)
	return page
}

func (b *comparisonApprovalBrowser) expect(page *httptest.ResponseRecorder, status int, text ...string) {
	b.t.Helper()
	if page.Code != status {
		b.t.Fatalf("browser got %d, expected %d: %s", page.Code, status, page.Body)
	}
	for _, want := range text {
		if !strings.Contains(page.Body.String(), want) {
			b.t.Fatalf("browser review omitted %q: %s", want, page.Body)
		}
	}
}

func (b *comparisonApprovalBrowser) noDecision(page *httptest.ResponseRecorder) {
	b.t.Helper()
	if strings.Contains(page.Body.String(), `name="decision" value="approve`) {
		b.t.Fatalf("an advanced or stale comparison still offered approval: %s", page.Body)
	}
}
