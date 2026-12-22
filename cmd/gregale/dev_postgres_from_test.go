// adr: 20261222125255 — `gregale dev --postgres-from` names the managed
// database the developer database starts as a copy of.
package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func TestResolveDevPostgresFrom(t *testing.T) {
	declared := &gregalemanifest.Manifest{Dev: &gregalemanifest.DevConfig{PostgresFrom: "orders"}}
	regional := &gregalemanifest.Manifest{Dev: &gregalemanifest.DevConfig{PostgresRegion: "eu"}}
	for _, tc := range []struct {
		name         string
		manifest     *gregalemanifest.Manifest
		explicit     []string
		from, region string
		postgres     bool
		wantFrom     string
		wantRegion   string
		wantPostgres bool
		wantErr      string
	}{
		{name: "nothing asked"},
		{name: "plain postgres", explicit: []string{"postgres"}, postgres: true, wantPostgres: true},
		{name: "flag implies postgres", explicit: []string{"postgres-from"}, from: "orders", wantFrom: "orders", wantPostgres: true},
		{name: "manifest implies postgres", manifest: declared, wantFrom: "orders", wantPostgres: true},
		{name: "flag wins over the manifest", manifest: declared, explicit: []string{"postgres-from"}, from: "ledger", wantFrom: "ledger", wantPostgres: true},
		{name: "empty flag drops the manifest's source", manifest: declared, explicit: []string{"postgres", "postgres-from"}, postgres: true, wantPostgres: true},
		{name: "postgres=false drops the manifest's source", manifest: declared, explicit: []string{"postgres"}},
		{name: "source flag drops the manifest's region", manifest: regional, explicit: []string{"postgres-from"}, from: "orders", region: "eu", wantFrom: "orders", wantPostgres: true},
		{name: "region flag drops the manifest's source", manifest: declared, explicit: []string{"postgres", "postgres-region"}, postgres: true, region: "eu", wantRegion: "eu", wantPostgres: true},
		{name: "source with postgres=false", explicit: []string{"postgres", "postgres-from"}, from: "orders", wantErr: "--postgres=false"},
		{name: "source with region", explicit: []string{"postgres-from", "postgres-region"}, from: "orders", region: "eu", wantErr: "--postgres-region"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			explicit := map[string]bool{}
			for _, flag := range tc.explicit {
				explicit[flag] = true
			}
			from, region, postgres := tc.from, tc.region, tc.postgres
			err := main.ResolveDevPostgresFromForTest(tc.manifest, explicit, &from, &postgres, &region)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || from != tc.wantFrom || region != tc.wantRegion || postgres != tc.wantPostgres {
				t.Fatalf("= from %q region %q postgres %v, %v", from, region, postgres, err)
			}
		})
	}
}

func TestResolveDevPostgresSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/postgres/databases" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":"db-1","name":"orders"},{"id":"db-2","name":"ledger"}]}`))
	}))
	defer server.Close()
	client := main.NewClient(server.URL, "token")
	for reference, want := range map[string]string{"": "", "orders": "db-1", "db-2": "db-2"} {
		if got, err := main.ResolveDevPostgresSourceForTest(client, reference); err != nil || got != want {
			t.Fatalf("source %q = %q, %v; want %q", reference, got, err, want)
		}
	}
	if _, err := main.ResolveDevPostgresSourceForTest(client, "missing"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing source = %v", err)
	}
}

func TestDevPostgresCopyRequestAndWait(t *testing.T) {
	plain := api.UpsertDevSessionRequest{Postgres: &api.DevPostgresRequest{Region: "eu"}}
	if got := main.WithDevPostgresSourceForTest(plain, ""); got.Postgres.Region != "eu" || got.Postgres.SourceDatabaseID != "" {
		t.Fatalf("request without a source = %+v", got.Postgres)
	}
	if got := main.WithDevPostgresSourceForTest(plain, "db-1"); got.Postgres.SourceDatabaseID != "db-1" || got.Postgres.Region != "" {
		t.Fatalf("request with a source = %+v", got.Postgres)
	}
	pending, ready := &api.DevPostgresResponse{BindingState: "provisioning"}, &api.DevPostgresResponse{BindingState: "ready"}
	if err := main.DevPostgresCopyPendingForTest(pending, "orders"); err == nil || !strings.Contains(err.Error(), "run the same command again") {
		t.Fatalf("pending copy = %v", err)
	}
	for name, err := range map[string]error{
		"ready copy": main.DevPostgresCopyPendingForTest(ready, "orders"), "pending empty database": main.DevPostgresCopyPendingForTest(pending, ""),
	} {
		if err != nil {
			t.Fatalf("%s = %v", name, err)
		}
	}
}
