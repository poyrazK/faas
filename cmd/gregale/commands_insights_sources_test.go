package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// ADR 20261205221000: `gregale insight key|setting|export|destination`
// build their requests, page an export to the end and never take a bucket
// secret from a flag.
func TestInsightSourcesAndExportCommands(t *testing.T) {
	const base = "/v1/projects/shop/environments/production/insights"
	var (
		keyReq  api.CreateAnalyticsIngestKeyRequest
		setReq  api.UpdateAnalyticsSettingsRequest
		destReq api.CreateAnalyticsExportDestinationRequest
		cursors []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST " + base + "/keys":
			_ = json.NewDecoder(r.Body).Decode(&keyReq)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AnalyticsIngestKey{ID: "k1", Kind: keyReq.Kind, Name: keyReq.Name, Key: "gik_p_secret", AllowedOrigins: keyReq.AllowedOrigins})
		case "DELETE " + base + "/keys/k1", "DELETE " + base + "/export/destinations/stream":
			w.WriteHeader(http.StatusNoContent)
		case "PATCH " + base + "/settings":
			_ = json.NewDecoder(r.Body).Decode(&setReq)
			_ = json.NewEncoder(w).Encode(api.AnalyticsSettings{RequestEvents: setReq.RequestEvents != nil && *setReq.RequestEvents})
		case "GET " + base + "/export":
			cursors = append(cursors, r.URL.Query().Get("cursor"))
			w.Header().Set("Content-Type", "application/x-ndjson")
			if r.URL.Query().Get("cursor") == "" {
				w.Header().Set(api.AnalyticsExportNextCursorHeader, "7")
				_, _ = w.Write([]byte(`{"id":7,"name":"a"}` + "\n"))
				return
			}
			_, _ = w.Write([]byte(`{"id":8,"name":"b"}` + "\n"))
		case "POST " + base + "/export/destinations":
			_ = json.NewDecoder(r.Body).Decode(&destReq)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AnalyticsExportDestination{ID: "d1", Kind: destReq.Kind, Name: destReq.Name, Config: map[string]string{"bucket": destReq.Bucket}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	run := func(args ...string) (int, string, string) {
		main.ResetJSONOut(t)
		stdout, stderr, restore := main.SwapIO(t)
		code := main.Run(args)
		restore()
		return code, stdout.String(), stderr()
	}

	code, out, errOut := run("insight", "key", "create", "shop-web", "--project", "shop", "--kind", "browser", "--origin", "https://shop.example")
	if code != 0 || keyReq.Kind != "browser" || len(keyReq.AllowedOrigins) != 1 || !strings.Contains(out, "gik_p_secret") {
		t.Fatalf("key create = %d %q %q; request %+v", code, out, errOut, keyReq)
	}
	if code, out, _ = run([]string{"insights", "keys", "delete", "k1", "--project", "shop", "--json"}...); code != 0 || !strings.Contains(out, `"revoked"`) {
		t.Fatalf("key delete --json = %d %q", code, out)
	}
	if code, _, _ = run("insight", "setting", "set", "--project", "shop", "--request-events", "maybe"); code == 0 {
		t.Fatal("--request-events maybe accepted")
	}
	if code, out, _ = run("insight", "setting", "set", "--project", "shop", "--request-events", "on"); code != 0 ||
		setReq.RequestEvents == nil || !*setReq.RequestEvents || !strings.Contains(out, "on") {
		t.Fatalf("setting set = %d %q", code, out)
	}
	if code, out, _ = run("insight", "export", "--project", "shop"); code != 0 || len(cursors) != 2 || cursors[1] != "7" ||
		!strings.Contains(out, `"id":7`) || !strings.Contains(out, `"id":8`) {
		t.Fatalf("export = %d %q cursors %v; want both pages", code, out, cursors)
	}

	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	if code, _, errOut = run("insight", "destination", "create", "warehouse", "--project", "shop", "--kind", "bucket",
		"--endpoint", "https://s3.example.com", "--bucket", "events"); code == 0 || !strings.Contains(errOut, "secret access key") {
		t.Fatalf("bucket without credentials = %d %q", code, errOut)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIA")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "from-env")
	if code, out, errOut = run("insight", "destination", "create", "warehouse", "--project", "shop", "--kind", "bucket",
		"--endpoint", "https://s3.example.com", "--bucket", "events"); code != 0 || destReq.SecretAccessKey != "from-env" || destReq.AccessKeyID != "AKIA" {
		t.Fatalf("bucket create = %d %q %q; request %+v", code, out, errOut, destReq)
	}
	if code, out, _ = run("insight", "destination", "delete", "stream", "--project", "shop", "--json"); code != 0 || !strings.Contains(out, `"deleted"`) {
		t.Fatalf("destination delete --json = %d %q", code, out)
	}
}
