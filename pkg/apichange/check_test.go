package apichange

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	w := tar.NewWriter(gz)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestReadArchivePicksTheAppsDocument(t *testing.T) {
	const doc = `{"openapi":"3.0.3","paths":{}}`
	for _, tc := range []struct {
		name, root, want string
		files            map[string]string
		fails            bool
	}{
		{name: "none", files: map[string]string{"server.js": "", "client/openapi.json": doc, "node_modules/x/openapi.json": doc}},
		{name: "nearest wins", want: "openapi.yaml", files: map[string]string{"docs/openapi.json": doc, "openapi.yaml": doc}},
		{name: "json before yaml", want: "api/openapi.json", files: map[string]string{"api/openapi.yaml": doc, "api/openapi.json": doc}},
		{name: "only the app's root", root: "services/shop", want: "services/shop/docs/openapi.json",
			files: map[string]string{"openapi.json": doc, "services/shop/docs/openapi.json": doc, "services/shopping/openapi.json": doc}},
		{name: "too large", want: "openapi.json", fails: true, files: map[string]string{"openapi.json": strings.Repeat("x", api.APIChangeMaxDocumentBytes+1)}},
		{name: "not a document", want: "openapi.yaml", fails: true, files: map[string]string{"openapi.yaml": "a: [b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadArchive(context.Background(), bytes.NewReader(archive(t, tc.files)), tc.root)
			if (err != nil) != tc.fails || got.Path != tc.want {
				t.Fatalf("got %q, %v; want %q", got.Path, err, tc.want)
			}
		})
	}
}

const shopV1 = `
openapi: 3.0.3
servers: [{url: "https://api.example.com/v1"}]
paths:
  /orders/{id}:
    get:
      responses:
        200:
          description: ok
          content:
            application/json:
              schema: {type: object, required: [total], properties: {total: {type: integer}, note: {type: string}}}
    delete:
      responses: {204: {description: gone}}
  /orders/recent:
    get:
      responses: {200: {description: ok}}
  /orders:
    post:
      requestBody: {content: {application/json: {schema: {type: object, properties: {sku: {type: string}, color: {type: string}}}}}}
      responses: {201: {description: made}}
`

func TestRunComparesWithTheServingRelease(t *testing.T) {
	ctx, store := context.Background(), state.NewMemStore()
	account, err := store.CreateAccount(ctx, "api-changes@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	newApp := func(a state.App) state.App {
		t.Helper()
		a.AccountID, a.Type, a.RAMMB, a.MaxConcurrency, a.IdleTimeoutS = account.ID, state.AppTypeApp, 128, 1, 60
		out, err := store.CreateApp(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	app := newApp(state.App{Slug: "shop", Manifest: state.AppManifest{APIChangeCheck: api.APIChangePolicyBlock}})
	run := func(appID, doc string, accepted bool) state.APIChangeRecord {
		t.Helper()
		files := map[string]string{"server.js": ""}
		if doc != "" {
			files["openapi.yaml"] = doc
		}
		path := filepath.Join(t.TempDir(), "source.tar.gz")
		if err := os.WriteFile(path, archive(t, files), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Run(ctx, store, Source{AppID: appID, Path: path, Accepted: accepted})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	release := func(record state.APIChangeRecord) string {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending})
		if err != nil {
			t.Fatal(err)
		}
		record.DeploymentID = d.ID
		if err := store.SaveDeploymentAPIChanges(ctx, record); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}

	first := run(app.ID, "", false)
	if first.Status != api.APIChangesNoDocument || Problem(first) != nil {
		t.Fatalf("without a document: %+v", first)
	}
	if got := run(app.ID, shopV1, false); got.Status != api.APIChangesFirstRelease {
		t.Fatalf("first release: %+v", got)
	}
	release(first)
	if got := run(app.ID, shopV1, false); got.Status != api.APIChangesNoBaseline {
		t.Fatalf("after a release without a document: %+v", got)
	}
	serving := release(run(app.ID, shopV1, false))
	if got := run(app.ID, shopV1+"  /new:\n    get:\n      responses: {200: {description: ok}}\n", false); got.Status != api.APIChangesClear || got.BaselineDeploymentID != serving {
		t.Fatalf("an addition: %+v", got)
	}

	// The serving release requires a key for one operation. Dropping it breaks
	// no client; adding a second one does.
	login := shopV1 + "  /me:\n    get:\n      security: [{key: []}]\n      responses: {200: {description: ok}}\ncomponents:\n  securitySchemes: {key: {type: apiKey, in: header, name: X-Key}}\n"
	release(run(app.ID, login, false))
	if got := run(app.ID, strings.Replace(login, "security: [{key: []}]", "security: []", 1), false); got.Status != api.APIChangesClear || got.Unclassified != 0 || got.Total != 0 {
		t.Fatalf("a dropped login: %+v", got)
	}
	if got := run(app.ID, strings.Replace(login, "    post:\n", "    post:\n      security: [{key: []}]\n", 1), false); got.Status != api.APIChangesBreaking || got.Total != 1 {
		t.Fatalf("a new login: %+v", got)
	}
	serving = release(run(app.ID, shopV1, true))

	v2 := strings.NewReplacer("    delete:\n      responses: {204: {description: gone}}\n", "",
		"{type: object, properties: {sku", "{type: object, required: [color], properties: {sku",
		"properties: {total: {type: integer}", "properties: {total: {type: string}").Replace(shopV1)
	got := run(app.ID, v2, false)
	var summaries []string
	for _, change := range got.Changes {
		summaries = append(summaries, change.Summary)
	}
	if got.Status != api.APIChangesBreaking || got.Total != 3 || got.BasePath != "/v1" || !slices.Equal(got.Literals["/orders/{id}"], []string{"/orders/recent"}) {
		t.Fatalf("breaking = %+v, %q", got, summaries)
	}
	if text := strings.Join(summaries, "\n"); !strings.Contains(text, "DELETE /orders/{id} removed") || !strings.Contains(text, "POST /orders now requires") ||
		!strings.Contains(text, "GET /orders/{id} changes the type of the 200 response") {
		t.Fatalf("summaries:\n%s", text)
	}
	if problem := Problem(got); problem == nil || problem.Code != api.CodeAPIChanges || problem.Status != 422 {
		t.Fatalf("blocked = %+v", problem)
	}
	if Problem(run(app.ID, v2, true)) != nil {
		t.Fatal("an accepted deploy is refused")
	}
	preview := newApp(state.App{Slug: "shop-pr-1", PreviewOfSlug: "shop", PreviewPrNumber: 1, Manifest: state.AppManifest{APIChangeCheck: api.APIChangePolicyBlock}})
	if got := run(preview.ID, v2, false); got.Status != api.APIChangesBreaking || got.BaselineDeploymentID != serving || Problem(got) != nil {
		t.Fatalf("a preview is compared with production and never refused: %+v", got)
	}
}

func TestAddCallers(t *testing.T) {
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	record := state.APIChangeRecord{APIChangeFindings: state.APIChangeFindings{BasePath: "/v1", Literals: map[string][]string{"/orders/{id}": {"/orders/recent"}}}}
	out := api.APIChanges{Changes: []api.APIChange{{Method: "GET", Path: "/orders/{id}"}, {Method: "DELETE", Path: "/orders/{id}"}, {Kind: "whole document"}}}
	AddCallers(&out, record, []state.APIRouteCalls{
		{Route: "GET /v1/orders/{id}", ConsumerID: "c1", Name: "Acme", Requests: 5, LastCalledAt: at},
		{Route: "GET /orders/blue", ConsumerID: "c1", Name: "Acme", Requests: 2, LastCalledAt: at.Add(time.Hour)},
		{Route: "GET /orders/{id}", ConsumerID: "c2", Name: "Big", Requests: 50, LastCalledAt: at},
		{Route: "GET /v1/orders/{id}", Requests: 3, LastCalledAt: at},
		{Route: "GET /v1/orders/recent", ConsumerID: "c3", Requests: 100, LastCalledAt: at},
		{Route: "POST /v1/orders/{id}", ConsumerID: "c3", Requests: 100, LastCalledAt: at},
		{Route: "__route_other__", Requests: 9, LastCalledAt: at},
	})
	got := out.Changes[0].Callers
	if got == nil || got.Requests != 60 || got.AnonymousRequests != 3 || !got.LastCalledAt.Equal(at.Add(time.Hour)) || len(got.Customers) != 2 ||
		got.Customers[0].Name != "Big" || got.Customers[1].Requests != 7 || !got.Customers[1].LastCalledAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("callers = %+v", got)
	}
	if none := out.Changes[1].Callers; none == nil || none.Requests != 0 || none.Customers == nil || out.Changes[2].Callers != nil {
		t.Fatalf("no calls = %+v, no route = %+v", none, out.Changes[2].Callers)
	}
}
