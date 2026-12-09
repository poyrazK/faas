package dataimport_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/dataimport"
)

// fakeDataAPI refuses any batch holding a row whose body is "bad", as RLS
// would with 403, and records what it committed.
type fakeDataAPI struct {
	mu        sync.Mutex
	committed []string
	requests  []*http.Request
	strict    bool
}

func (f *fakeDataAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r)
	if r.Header.Get("Authorization") != "Bearer gdsk_key" {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"token_invalid"}`))
		return
	}
	prefer := r.Header.Get("Prefer")
	if f.strict && strings.Contains(prefer, "tx=rollback") {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"PGRST122","message":"Invalid preferences"}`))
		return
	}
	var rows []map[string]any
	_ = json.NewDecoder(r.Body).Decode(&rows)
	for _, row := range rows {
		if row["body"] == "bad" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"42501","message":"new row violates row-level security policy for table \"notes\""}`))
			return
		}
	}
	if !strings.Contains(prefer, "tx=rollback") {
		for _, row := range rows {
			f.committed = append(f.committed, row["body"].(string))
		}
	}
	w.WriteHeader(http.StatusCreated)
}

func restTarget(url string) dataimport.RESTTarget {
	return dataimport.RESTTarget{Target: dataimport.Target{Schema: "api", Table: "notes", Columns: []string{"id", "body"}}, BaseURL: url, ServerKey: "gdsk_key", Subject: "user-1"}
}

func TestPostSendsBatchesAsTheSubjectAndStopsAtARefusal(t *testing.T) {
	api := &fakeDataAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	var committed []int
	result, err := dataimport.Post(context.Background(), csvReader(t, "id,body\n1,a\n2,b\n3,bad\n4,c\n"), restTarget(server.URL), dataimport.RESTOptions{BatchRows: 2, BatchBytes: 1 << 20, MaxFailures: 10, Committed: func(b dataimport.Batch) error {
		committed = append(committed, b.LastLine())
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows != 2 || len(result.Failures) != 1 || result.Failures[0].Line != 4 || result.Failures[0].LastLine != 5 || result.Failures[0].Code != "42501" {
		t.Fatalf("result = %+v", result)
	}
	if !reflect.DeepEqual(api.committed, []string{"a", "b"}) || !reflect.DeepEqual(committed, []int{3}) {
		t.Fatalf("committed = %v / %v", api.committed, committed)
	}
	first := api.requests[0]
	if first.Header.Get("X-Gregale-Subject") != "user-1" || first.Header.Get("Content-Profile") != "api" || first.URL.Path != "/rest/v1/notes" || first.URL.Query().Get("columns") != "id,body" || first.Header.Get("Prefer") != "return=minimal" {
		t.Fatalf("request = %s %v %v", first.URL, first.Header, first.URL.Query())
	}
}

func TestPostDryRunFindsEachRefusedRowAndCommitsNothing(t *testing.T) {
	api := &fakeDataAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	input := "id,body\n1,a\n2,bad\n3,b\n4,c\n5,bad\n6,d\n"
	result, err := dataimport.Post(context.Background(), csvReader(t, input), restTarget(server.URL), dataimport.RESTOptions{DryRun: true, BatchRows: 4, BatchBytes: 1 << 20, MaxFailures: 10})
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, f := range result.Failures {
		lines = append(lines, f.Line)
		if f.LastLine != 0 {
			t.Fatalf("a located row names a range: %+v", f)
		}
	}
	if !reflect.DeepEqual(lines, []int{3, 6}) || result.Rows != 4 || len(api.committed) != 0 {
		t.Fatalf("dry run = %+v committed %v", result, api.committed)
	}
	for _, r := range api.requests {
		if !strings.Contains(r.Header.Get("Prefer"), "tx=rollback") || !strings.Contains(r.Header.Get("Prefer"), "handling=strict") {
			t.Fatalf("a dry-run request could commit: %v", r.Header.Get("Prefer"))
		}
	}
}

func TestPostRefusesWholeImportProblems(t *testing.T) {
	strict := &fakeDataAPI{strict: true}
	server := httptest.NewServer(strict)
	defer server.Close()
	if _, err := dataimport.Post(context.Background(), csvReader(t, "id,body\n1,a\n"), restTarget(server.URL), dataimport.RESTOptions{DryRun: true, BatchRows: 4, BatchBytes: 1 << 20, MaxFailures: 10}); !errors.Is(err, dataimport.ErrDryRunUnsupported) {
		t.Fatalf("no rollback override: %v", err)
	}
	target := restTarget(server.URL)
	target.ServerKey = "wrong"
	if _, err := dataimport.Post(context.Background(), csvReader(t, "id,body\n1,a\n"), target, dataimport.RESTOptions{BatchRows: 4, BatchBytes: 1 << 20, MaxFailures: 10}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad key: %v", err)
	}
	upsert := &fakeDataAPI{}
	up := httptest.NewServer(upsert)
	defer up.Close()
	target = restTarget(up.URL)
	target.UpsertOn = []string{"id"}
	if _, err := dataimport.Post(context.Background(), csvReader(t, "id,body\n1,a\n"), target, dataimport.RESTOptions{BatchRows: 4, BatchBytes: 1 << 20, MaxFailures: 10}); err != nil {
		t.Fatal(err)
	}
	if r := upsert.requests[0]; r.URL.Query().Get("on_conflict") != "id" || !strings.Contains(r.Header.Get("Prefer"), "resolution=merge-duplicates") {
		t.Fatalf("upsert request = %v %v", r.URL.Query(), r.Header.Get("Prefer"))
	}
}
