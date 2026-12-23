package apidserver_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/analyticsexport"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ADR 20261205221000 §5: the download pages NDJSON with a next cursor and
// names each event's source.
func TestAnalyticsExportDownload(t *testing.T) {
	e, token, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	now := time.Now().UTC()
	events := make([]api.FlagEvent, 0, 3)
	for i := range 3 {
		events = append(events, api.FlagEvent{Name: "order_completed", CustomerID: customer, Value: int64(i), At: now.Add(-time.Duration(i+1) * time.Minute)})
	}
	if res := e.Do(t, http.MethodPost, "/v1/runtime/flags/events", api.FlagEventsRequest{Events: events},
		map[string]string{"Authorization": "Bearer " + token}); res.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/export?from=yesterday", nil, nil); res.Code != http.StatusBadRequest {
		t.Fatalf("bad from = %d; want 400", res.Code)
	}
	res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/export?event=order_completed", nil, nil)
	if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "application/x-ndjson" || res.Header().Get(api.AnalyticsExportNextCursorHeader) != "" {
		t.Fatalf("export = %d %v %s", res.Code, res.Header(), res.Body.String())
	}
	var got []api.AnalyticsExportEvent
	sc := bufio.NewScanner(bytes.NewReader(res.Body.Bytes()))
	for sc.Scan() {
		var ev api.AnalyticsExportEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		got = append(got, ev)
	}
	if len(got) != 3 || got[0].Source != "app" || got[0].CustomerID != customer || got[0].ID >= got[1].ID {
		t.Fatalf("events = %+v; want 3 app events oldest id first", got)
	}
	res = e.Do(t, http.MethodGet, analyticsSourcesBase+"/export?cursor="+jsonInt(got[2].ID), nil, nil)
	if res.Code != http.StatusOK || res.Body.Len() != 0 {
		t.Fatalf("after the last id = %d %q; want an empty page", res.Code, res.Body.String())
	}
}

// ADR 20261205221000 §5: destinations are validated, a webhook's signing
// secret is returned once and sealed to the alerting domain.
func TestAnalyticsExportDestinations(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	withAlertingRecipients(t, fleet.Recipient(), false, nil, sealdomain.WriteFleet)
	base := analyticsSourcesBase + "/export/destinations"
	for _, tc := range []struct {
		name string
		req  api.CreateAnalyticsExportDestinationRequest
		want string
	}{
		{"kind", api.CreateAnalyticsExportDestinationRequest{Kind: "ftp", Name: "a"}, "kind"},
		{"plain http webhook", api.CreateAnalyticsExportDestinationRequest{Kind: "webhook", Name: "a", URL: "http://hooks.example.com"}, "https"},
		{"bucket without keys", api.CreateAnalyticsExportDestinationRequest{Kind: "bucket", Name: "a", Endpoint: "https://s3.example.com", Bucket: "events"}, "access_key_id"},
		{"bucket name", api.CreateAnalyticsExportDestinationRequest{Kind: "bucket", Name: "a", Endpoint: "https://s3.example.com", Bucket: "No_Such", AccessKeyID: "k", SecretAccessKey: "s"}, "bucket"},
	} {
		if res := e.Do(t, http.MethodPost, base, tc.req, nil); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), tc.want) {
			t.Errorf("%s: %d %s; want 400 naming %q", tc.name, res.Code, res.Body.String(), tc.want)
		}
	}
	if res := e.Do(t, http.MethodPost, base, api.CreateAnalyticsExportDestinationRequest{Kind: "webhook", Name: "local", URL: "https://127.0.0.1/hook"}, nil); res.Code != http.StatusForbidden {
		t.Fatalf("loopback webhook = %d %s; want 403 egress denied", res.Code, res.Body.String())
	}

	res := e.Do(t, http.MethodPost, base, api.CreateAnalyticsExportDestinationRequest{Kind: "webhook", Name: "stream", URL: "https://203.0.113.10/hook"}, nil)
	var d api.AnalyticsExportDestination
	if err := json.Unmarshal(res.Body.Bytes(), &d); res.Code != http.StatusCreated || err != nil || !strings.HasPrefix(d.SigningSecret, "whsec_") ||
		d.Config["environment"] != "production" {
		t.Fatalf("create webhook = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodPost, base, api.CreateAnalyticsExportDestinationRequest{Kind: "webhook", Name: "stream", URL: "https://203.0.113.10/hook"}, nil); res.Code != http.StatusConflict {
		t.Fatalf("duplicate name = %d; want 409", res.Code)
	}
	bucket := api.CreateAnalyticsExportDestinationRequest{Kind: "bucket", Name: "warehouse", Endpoint: "https://203.0.113.11", Bucket: "acme-events",
		Prefix: "/gregale/", AccessKeyID: "AKIA", SecretAccessKey: "bucket-secret"}
	if res := e.Do(t, http.MethodPost, base, bucket, nil); res.Code != http.StatusCreated || strings.Contains(res.Body.String(), "bucket-secret") {
		t.Fatalf("create bucket = %d %s; want no secret in the response", res.Code, res.Body.String())
	}

	list := e.Do(t, http.MethodGet, base, nil, nil)
	var ds api.AnalyticsExportDestinationList
	if err := json.Unmarshal(list.Body.Bytes(), &ds); list.Code != http.StatusOK || err != nil || len(ds.Destinations) != 2 ||
		strings.Contains(list.Body.String(), "whsec_") || strings.Contains(list.Body.String(), "bucket-secret") {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	sealed := apidserverExportDestinationSecret(t, e, "stream")
	ns, plain, err := secretbox.OpenBytesMulti([]*agekey.Identity{fleet}, sealed)
	if err != nil || ns != analyticsexport.SealNamespace || string(plain) != d.SigningSecret {
		t.Fatalf("sealed secret opens to %q in %q (%v); want the signing secret", plain, ns, err)
	}
	if res := e.Do(t, http.MethodDelete, base+"/stream", nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodDelete, base+"/stream", nil, nil); res.Code != http.StatusNotFound {
		t.Fatalf("delete again = %d; want 404", res.Code)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func apidserverExportDestinationSecret(t *testing.T, e apidserver.TestEnv, name string) []byte {
	t.Helper()
	ctx, store, acct := t.Context(), *e.Store(), (*e.Acct()).ID
	project, err := store.ProjectBySlug(ctx, acct, "flags-events")
	if err != nil {
		t.Fatal(err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, acct, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := store.ListAnalyticsExportDestinations(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Name == name {
			return d.SecretSealed
		}
	}
	t.Fatalf("no destination %q", name)
	return nil
}
