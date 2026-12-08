package datamove

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCompareReads(t *testing.T) {
	api := func(key string, answers map[string]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("apikey") != key || r.URL.Query().Get("limit") != "20" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			body, ok := answers[r.URL.Path+"?order="+r.URL.Query().Get("order")]
			if !ok {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"42501"}`)
				return
			}
			_, _ = io.WriteString(w, body)
		}))
	}
	supabase := api("anon", map[string]string{
		"/rest/v1/notes?order=id":    `[{"id": 1, "body": "pub", "price": 1.50}]`,
		"/rest/v1/tags?order=id":     `[{"id": 1}]`,
		"/rest/v1/profiles?order=id": `[]`,
		"/rest/v1/private?order=id":  `[]`,
		"/rest/v1/shown?order=id":    `[{"id": 1}]`,
	})
	defer supabase.Close()
	gregale := api("gpk_x", map[string]string{
		"/rest/v1/notes?order=id":    `[{"body": "pub", "price": 1.50, "id": 1}]`,
		"/rest/v1/tags?order=id":     `[{"id": 2}]`,
		"/rest/v1/profiles?order=id": `[]`,
	})
	defer gregale.Close()
	tables := []Table{
		{Schema: "public", Name: "notes", Key: []string{"id"}},
		{Schema: "public", Name: "tags", Key: []string{"id"}},
		{Schema: "public", Name: "profiles", Key: []string{"id"}},
		{Schema: "public", Name: "secrets", Key: []string{"id"}},
		{Schema: "public", Name: "private", Key: []string{"id"}},
		{Schema: "public", Name: "shown", Key: []string{"id"}},
		{Schema: "public", Name: "nokey"},
		{Schema: "billing", Name: "invoices", Key: []string{"id"}},
	}
	checks, err := CompareReads(context.Background(), http.DefaultClient, Endpoint{supabase.URL, "anon"}, Endpoint{gregale.URL, "gpk_x"}, tables, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"public.notes": true, "public.tags": false, "public.profiles": true, "public.secrets": true, "public.private": true, "public.shown": false}
	if len(checks) != len(want) {
		t.Fatalf("checks %+v", checks)
	}
	for _, c := range checks {
		if c.Match != want[c.Table] {
			t.Errorf("%s match = %v (%+v)", c.Table, c.Match, c)
		}
	}
}
