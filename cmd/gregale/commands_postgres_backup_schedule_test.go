package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupScheduleVerificationCLI(t *testing.T) {
	const database = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const bucket = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	requests := make(chan api.SetManagedPostgresBackupScheduleRequest, 3)
	const databasesPath = "/v1/orgs/commerce/postgres/databases"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == databasesPath {
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{
				Items: []api.ManagedPostgresDatabase{{ID: database, Name: "orders"}},
			})
			return
		}
		if r.Method != http.MethodPut || r.URL.Path != databasesPath+"/"+database+"/backup-schedule" {
			t.Errorf("unexpected schedule request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		var request api.SetManagedPostgresBackupScheduleRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- request
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupSchedule{
			DatabaseID: database, BucketID: bucket, State: "scheduled", DailyAtUTC: "03:00", NextRunAt: time.Now(),
			VerifyAfterDelivery: request.VerifyAfterDelivery != nil && *request.VerifyAfterDelivery,
		})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	base := []string{"--org", "commerce", "postgres", "backup-schedule", database, "--daily-at", "03:00", "--bucket-app", "archive", "--bucket", bucket, "--json"}
	for _, tc := range []struct {
		flag    string
		enabled bool
	}{
		{flag: "--verify-after-delivery", enabled: true},
		{flag: "--verify-after-delivery=false"},
		{},
	} {
		args := append([]string(nil), base...)
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		stdout.Reset()
		if exit := main.Run(args); exit != 0 {
			t.Fatalf("schedule exit=%d output=%s", exit, &stdout)
		}
		select {
		case request := <-requests:
			if request.BucketID != bucket || request.BucketApp != "archive" || request.DailyAtUTC != "03:00" ||
				(tc.flag == "") != (request.VerifyAfterDelivery == nil) ||
				request.VerifyAfterDelivery != nil && *request.VerifyAfterDelivery != tc.enabled {
				t.Fatalf("schedule request = %+v", request)
			}
		default:
			t.Fatal("schedule request missing")
		}
		var result api.ManagedPostgresBackupSchedule
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.VerifyAfterDelivery != tc.enabled {
			t.Fatalf("schedule output = %s (%v)", &stdout, err)
		}
	}
}
