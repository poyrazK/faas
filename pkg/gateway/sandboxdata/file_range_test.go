package sandboxdata_test

// adr: 20261027090013 — Ranged reads through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func rangeGuest(req sandboxproto.Request) (any, error) {
	switch req.Path {
	case "a + b/log":
		if req.Tail {
			return sandboxproto.FileRange{Offset: 4, NextOffset: 6, Size: 6, Data: []byte("ef")}, nil
		}
		return sandboxproto.FileRange{Offset: 1, NextOffset: 4, Size: 6, Data: []byte("b\x00\xff")}, nil
	case "legacy":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unknown op file_range"}
	case "legacy-fields":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"}
	case "bad-cursor":
		return sandboxproto.FileRange{Size: 1, Data: []byte("x")}, nil
	case "too-many":
		return sandboxproto.FileRange{NextOffset: 2, Size: 2, Data: []byte("xx")}, nil
	}
	return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "file not found"}
}

func TestFileRangeClientAndGateway(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	c := api.NewClient(srv.URL, "account-credential")
	read := func(path string, opts api.SandboxFileRangeOptions) (api.SandboxFileRange, error) {
		return c.ReadSandboxFileRange(t.Context(), "sbx-1", f.token(t, placed()), path, opts)
	}
	page, err := read("a + b/log", api.SandboxFileRangeOptions{Offset: 1, MaxBytes: 3})
	if err != nil || string(page.Data) != "b\x00\xff" || page.Offset != 1 || page.NextOffset != 4 || page.Size != 6 {
		t.Fatalf("page %+v: %v", page, err)
	}
	end, err := read("a + b/log", api.SandboxFileRangeOptions{Tail: true, MaxBytes: 2})
	if err != nil || string(end.Data) != "ef" || end.Offset != page.NextOffset || end.NextOffset != end.Size {
		t.Fatalf("tail %+v: %v", end, err)
	}
	for _, name := range []string{"bad-cursor", "too-many"} {
		if _, err := read(name, api.SandboxFileRangeOptions{MaxBytes: 1}); err == nil || !strings.Contains(err.Error(), "inconsistent") {
			t.Errorf("accepted malformed range %s: %v", name, err)
		}
	}
	for _, opts := range []api.SandboxFileRangeOptions{{Offset: -1}, {Offset: 1, Tail: true}, {MaxBytes: 65537}} {
		if _, err := read("log", opts); err == nil {
			t.Errorf("accepted %+v", opts)
		}
	}
	req := f.vmmd.requests()
	if len(req) != 4 || req[0].Op != sandboxproto.OpFileRange || req[0].MaxBytes != 3 || req[0].Offset != 1 || req[0].Tail ||
		!req[1].Tail || req[1].MaxBytes != 2 || req[1].Offset != 0 {
		t.Fatalf("guest calls %+v", req)
	}
}

func TestFileRangeChecksAccessAndInput(t *testing.T) {
	f := newFixture(t)
	const route = "/v1/sandboxes/sbx-1/files:range?"
	token := f.token(t, placed())
	for _, query := range []string{"", "path=", "path=x&offset=-1", "path=x&offset=1&offset=2",
		"path=x&tail=true&offset=0", "path=x&tail=maybe", "path=x&tail=true&tail=false",
		"path=x&offset=9223372036854775808", "path=x&max_bytes=0", "path=x&max_bytes=65537",
		"path=x&max_bytes=", "path=x&unexpected=1", "path=x&offset=1;ignored"} {
		if rec := f.do(t, http.MethodGet, route+query, token, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d %s", query, rec.Code, rec.Body)
		}
	}
	if rec := f.do(t, http.MethodGet, route+"path=log", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("missing token: %d", rec.Code)
	}
	if req := f.vmmd.requests(); len(req) != 0 {
		t.Fatalf("invalid requests reached the VM: %+v", req)
	}
	for _, path := range []string{"legacy", "legacy-fields&tail=true"} {
		rec := f.do(t, http.MethodGet, route+"path="+path, token, nil)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), api.CodeSandboxUnsupported) {
			t.Errorf("legacy: %d %s", rec.Code, rec.Body)
		}
	}
	if req := f.vmmd.requests(); len(req) != 2 || req[0].MaxBytes != 65536 || req[1].Op != sandboxproto.OpFileRange {
		t.Fatalf("unexpected fallback: %+v", req)
	}
}
