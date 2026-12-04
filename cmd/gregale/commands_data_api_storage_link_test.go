// adr: 20261021101510 — amendment 4: data-api storage link signs a link up
// to 7 days through the MCP data tools.
package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDataAPIStorageLinkOptions(t *testing.T) {
	for _, tc := range []struct {
		expires    string
		download   bool
		downloadAs string
		want       string
	}{
		{"1h", false, "", `{"expires_in":3600}`},
		{"7d", true, "", `{"expires_in":604800,"download":true}`},
		{"90s", false, "Q4 report.pdf", `{"expires_in":90,"download":"Q4 report.pdf"}`},
		{"168h", false, "", `{"expires_in":604800}`},
	} {
		options, err := main.DataAPIStorageLinkOptions(tc.expires, tc.download, tc.downloadAs)
		if err != nil {
			t.Fatalf("%s: %v", tc.expires, err)
		}
		if got, _ := json.Marshal(options); string(got) != tc.want {
			t.Fatalf("%s: body %s, want %s", tc.expires, got, tc.want)
		}
	}
	for _, bad := range []struct {
		expires    string
		download   bool
		downloadAs string
	}{{"8d", false, ""}, {"0d", false, ""}, {"9999999999999d", false, ""}, {"106751d", false, ""}, {"0s", false, ""}, {"1500ms", false, ""}, {"soon", false, ""}, {"xd", false, ""}, {"-1h", false, ""}, {"1h", true, "a.pdf"}} {
		if _, err := main.DataAPIStorageLinkOptions(bad.expires, bad.download, bad.downloadAs); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
}

func TestDataAPIStorageLinkSignsThroughMCP(t *testing.T) {
	var asked api.DataAPIMCPRequest
	enabled, signedFor := true, "604800"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/shop-data/data-api/mcp":
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPSettingsResponse{App: "shop-data", Enabled: enabled, Subject: "support"})
		case "/v1/apps/shop-data/data-api/mcp/read":
			_ = json.NewDecoder(r.Body).Decode(&asked)
			if asked.File == "alice/missing.pdf" {
				_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "shop-data", Status: 404, Body: json.RawMessage(`{"code":"storage_not_found"}`)})
				return
			}
			body, _ := json.Marshal(map[string]string{"url": "https://s3.example/b/_gregale/objects/x?X-Amz-Expires=" + signedFor + "&X-Amz-Signature=abc", "expires_at": "2026-12-11T10:00:00.000Z"})
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "shop-data", Status: 200, Body: body})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := api.NewClient(server.URL, "test-token")
	ctx := context.Background()
	options, err := main.DataAPIStorageLinkOptions("7d", true, "")
	if err != nil {
		t.Fatal(err)
	}

	receipt, err := main.DataAPIStorageLink(ctx, client, "shop-data", "uploads", "alice/invoice.pdf", options)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.URL == "" || receipt.ExpiresAt != "2026-12-11T10:00:00.000Z" || receipt.Subject != "support" {
		t.Fatalf("receipt %+v", receipt)
	}
	if asked.Operation != api.DataAPIMCPSignFile || asked.Bucket != "uploads" || asked.File != "alice/invoice.pdf" || string(asked.Body) != `{"expires_in":604800,"download":true}` {
		t.Fatalf("request %+v %s", asked, asked.Body)
	}
	if _, err := main.DataAPIStorageLink(ctx, client, "shop-data", "uploads", "alice/missing.pdf", options); err == nil || !strings.Contains(err.Error(), "policies hide it") {
		t.Fatalf("missing file: %v", err)
	}
	// A runtime from before amendment 4 signs 60 seconds whatever it was asked.
	signedFor = "60"
	if _, err := main.DataAPIStorageLink(ctx, client, "shop-data", "uploads", "alice/invoice.pdf", options); err == nil || !strings.Contains(err.Error(), "data-api deploy shop-data") {
		t.Fatalf("old runtime: %v", err)
	}
	enabled = false
	if _, err := main.DataAPIStorageLink(ctx, client, "shop-data", "uploads", "alice/invoice.pdf", options); err == nil || !strings.Contains(err.Error(), "--mcp on") {
		t.Fatalf("MCP off: %v", err)
	}
}
