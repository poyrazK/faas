//go:build go1.25

package sandboxsync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestTransfer: the second session's data plane is asked, with the first
// one named by its own token.
func TestTransfer(t *testing.T) {
	var got transferRequest
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sandboxes/fork", "/v1/sandboxes/source":
			_ = json.NewEncoder(w).Encode(sessionView{State: "ready", Token: "token-" + r.URL.Path[len("/v1/sandboxes/"):]})
		case "/v1/sandboxes/source/files:transfer":
			if r.Header.Get("Authorization") != "Bearer token-source" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			got = transferRequest{}
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			if refuse {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"validation_failed","detail":"no"}`))
				return
			}
			_, _ = w.Write([]byte(`{"from":"fork","to":"source","applied":true,"changes":[{"op":"put","path":"a","version":"f:1"}],"written":1,"left_out":["b"],"held_deletes":{"side":"pull","lost":2,"of":3,"paths":["c"]}}`))
		default:
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "key-1")
	res, err := c.Transfer(context.Background(), "fork", "source", TransferOptions{Dir: "/workspace/app", OnConflict: TransferFrom, Only: []Selected{{Path: "./src/"}}, DryRun: true})
	if err != nil || !res.Applied || res.Written != 1 || res.Changes[0].Path != "a" || res.LeftOut[0] != "b" || res.HeldDeletes.Lost != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	want := transferRequest{From: transferSource{SandboxID: "fork", Token: "token-fork", Path: "app"}, Path: "app", OnConflict: "from", Only: []transferPath{{Path: "src"}}, DryRun: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request = %+v", got)
	}
	refuse = true
	var apiErr *APIError
	if _, err := c.Transfer(context.Background(), "fork", "source", TransferOptions{}); !errors.As(err, &apiErr) || apiErr.Detail != "no" || got.Path != "." {
		t.Fatalf("a refusal: %v", err)
	}
	for _, bad := range []TransferOptions{{Dir: "/etc"}, {ToDir: "../x"}, {Only: []Selected{{Path: "../x"}}}} {
		if _, err := c.Transfer(context.Background(), "fork", "source", bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	if _, err := c.Transfer(context.Background(), "fork", "fork", TransferOptions{}); err == nil {
		t.Error("a session was transferred to itself")
	}
}
