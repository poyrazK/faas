//go:build !no_pg

package apidserver_test

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f *savedPreviewRepairFixture) checkProductionPromotion(ctx context.Context, t *testing.T, attemptPath, account, outsider string,
	candidate, predecessor state.Deployment, surfaces savedPreviewRepairSurfaces, store *state.PgStore, pool *pgxpool.Pool,
	handler http.Handler, issueSession func(*http.Request, string, bool) (string, error), notifyGitHub func(), checkProduction func(string),
) {
	t.Helper()
	const origin = "https://gregale.dev"
	const cookieName = "faas_csrf_repair_promotion"
	reviewPath := "/dashboard/apps/" + surfaces.App.Slug + "/rollouts/" + surfaces.AttemptID + "/repair-promotion"
	session := func(accountID string) *http.Cookie {
		t.Helper()
		value, err := issueSession(httptest.NewRequestWithContext(ctx, http.MethodGet, origin+reviewPath, nil), accountID, false)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: apidserver.SessionCookie, Value: value}
	}
	browserSession := session(account)
	get := func(path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		path, _, _ = strings.Cut(path, "#")
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
		req.Header.Set("Accept", "text/html")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	fields := regexp.MustCompile(`<input type="hidden" name="(csrf_token|review|intent)" value="([^"]+)">`)
	form := func(page *httptest.ResponseRecorder, intent string) (url.Values, *http.Cookie) {
		t.Helper()
		if page.Code != http.StatusOK {
			t.Fatalf("repair review returned HTTP %d: %s", page.Code, page.Body.String())
		}
		values := make(url.Values)
		for _, field := range fields.FindAllStringSubmatch(page.Body.String(), -1) {
			values.Set(field[1], html.UnescapeString(field[2]))
		}
		for _, cookie := range page.Result().Cookies() {
			if cookie.Name == cookieName && cookie.Value == values.Get("csrf_token") && values.Get("intent") == intent && values.Get("review") != "" {
				return values, cookie
			}
		}
		t.Fatalf("the repair promotion page did not offer a valid %s form", intent)
		return nil, nil
	}
	post := func(values url.Values, csrf *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, origin+reviewPath, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.AddCookie(browserSession)
		req.AddCookie(csrf)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	notifyGitHub()
	if reply := f.reply.Load(); reply == nil || !strings.Contains(*reply, "staged at zero traffic") ||
		!strings.Contains(*reply, origin+reviewPath) || f.replyCreates.Load() != 1 {
		t.Fatalf("the original reply lost its staged repair review: %v", reply)
	}
	if page := get(attemptPath, browserSession); page.Code != http.StatusOK ||
		!strings.Contains(page.Body.String(), `href="`+reviewPath+`">Review repair promotion`) {
		t.Fatal("the original rollout did not link to its repair promotion")
	}
	if page := get(reviewPath, session(outsider)); page.Code != http.StatusNotFound {
		t.Fatalf("an unrelated account opened the repair promotion with HTTP %d", page.Code)
	}
	review := get(reviewPath, browserSession)
	start, csrf := form(review, "check")
	for _, line := range []string{candidate.ID, candidate.CommitSHA, predecessor.ID, "Check staged repair"} {
		if !strings.Contains(review.Body.String(), line) {
			t.Fatalf("production review omitted %q", line)
		}
	}
	checked := post(start, csrf)
	approve, approvalCookie := form(checked, "promote")
	if !strings.Contains(checked.Body.String(), "GET <code>/catalog</code> returned HTTP 200") {
		t.Fatal("the dashboard offered approval without the exact staged GET")
	}
	mutated := url.Values{}
	for key, value := range approve {
		mutated[key] = append([]string(nil), value...)
	}
	mutated.Set("review", strings.ReplaceAll(mutated.Get("review"), predecessor.ID, candidate.ID))
	if response := post(mutated, approvalCookie); response.Code != http.StatusBadRequest {
		t.Fatalf("the dashboard accepted changed traffic under the same approval token: HTTP %d", response.Code)
	}
	for range 2 {
		response := post(approve, approvalCookie)
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != attemptPath {
			t.Fatalf("repair approval retry did not return to the rollout: HTTP %d %s", response.Code, response.Body.String())
		}
	}
	receipt, err := store.LatestDefaultDeploymentPromotion(ctx, surfaces.App.ID, candidate.ID)
	if err != nil || receipt.ExpectedServingDeploymentID != predecessor.ID || !api.ValidDeploymentAttemptID(receipt.AttemptID) {
		t.Fatalf("the browser did not commit an exact guarded promotion: %+v (%v)", receipt, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "select count(*) from deployment_promotion_receipts where app_id=$1 and deployment_id=$2",
		surfaces.App.ID, candidate.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("approval and retry committed %d promotion receipts (%v)", count, err)
	}
	notifyGitHub()
	if reply := f.reply.Load(); reply == nil || !strings.Contains(*reply, "Gregale is checking the original GET on production") {
		t.Fatalf("the original reply did not report pending production verification: %v", reply)
	}
	checkProduction(receipt.AttemptID)
	notifyGitHub()
	raw, denied := surfaces.MCP(surfaces.ReaderKey, "gregale_get_promotion_repair", map[string]any{
		"app": surfaces.App.Slug, "promotion_attempt_id": surfaces.AttemptID,
	})
	var mcp savedPreviewRepairView
	readSavedPreviewRepairJSON(t, raw, &mcp)
	var cli previewrepro.ProductionFixRelease
	out, err := surfaces.CLI(surfaces.ReaderKey, "release", "verify-fix", "--app", surfaces.App.Slug, "--from-promotion", surfaces.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	readSavedPreviewRepairJSON(t, out, &cli)
	if denied || mcp.RepairTracking == nil || mcp.RepairTracking.Production == nil ||
		mcp.RepairTracking.Production.PromotionAttemptID != receipt.AttemptID || cli.PromotionAttemptID != receipt.AttemptID ||
		cli.DeploymentID != candidate.ID || cli.Status != "verified" || cli.Verification == nil || !cli.Verification.VerifiesExpectedDeployment() ||
		cli.Verification.ObservedDeploymentID != candidate.ID || cli.Verification.ProductionVerificationPath() != "/catalog" ||
		!reflect.DeepEqual(cli.Verification, mcp.RepairTracking.Production.Verification) {
		t.Fatalf("CLI or hosted MCP lost the dashboard's exact verified promotion: %s; %s", out, raw)
	}
	reply := f.reply.Load()
	if reply == nil || !strings.Contains(*reply, "Production GET `/catalog` returned HTTP 200 from deployment `"+candidate.ID+"`") ||
		f.replyCreates.Load() != 1 || !strings.Contains(get(attemptPath, browserSession).Body.String(), "HTTP 200 from <code>"+candidate.ID+"</code>") {
		t.Fatalf("the dashboard or original reply did not report the exact production check: %v", reply)
	}
	t.Logf("After the private preview retired, the dashboard reviewed %s at zero traffic and committed one promotion %s. CLI, hosted MCP, and the original GitHub reply recovered GET /catalog HTTP 200 from production deployment %s.", candidate.ID, receipt.AttemptID, candidate.ID)
}
