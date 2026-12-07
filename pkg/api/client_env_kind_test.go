package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A kind conflict is retried once with replace_kind=true only when the caller
// asked to be told; otherwise it is returned.
func TestPutVariableRetriesKindConflictWithNotice(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if r.URL.Query().Get("replace_kind") != "true" {
			WriteProblem(w, ErrEnvKeyKindConflict("LOG_LEVEL", true))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	plainClient := NewClient(srv.URL, "tok")
	if err := plainClient.PutAppEnvInScope(context.Background(), "app", "", "LOG_LEVEL", "info"); !IsEnvKeyKindConflict(err) {
		t.Fatalf("without a notice err = %v, want env_key_kind_conflict", err)
	}

	queries = nil
	var told []string
	notified := plainClient.WithKindChangeNotice(func(key string, nowPlain bool) {
		if !nowPlain {
			t.Errorf("nowPlain = false for an env write")
		}
		told = append(told, key)
	})
	if err := notified.PutAppEnvInScope(context.Background(), "app", "", "LOG_LEVEL", "info"); err != nil {
		t.Fatalf("with a notice err = %v", err)
	}
	if len(queries) != 2 || queries[1] != "replace_kind=true" {
		t.Fatalf("queries = %q, want a retry with replace_kind=true", queries)
	}
	if len(told) != 1 || told[0] != "LOG_LEVEL" {
		t.Fatalf("notice = %v, want [LOG_LEVEL]", told)
	}
}
