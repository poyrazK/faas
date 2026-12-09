package datamove

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDataAPIBucket(t *testing.T) {
	for id, want := range map[string]string{"avatars": "avatars", "User-Files": "user_files", "2024": "", "_x": ""} {
		got, ok := DataAPIBucket(id)
		if (want == "") == ok || (ok && got != want) {
			t.Errorf("DataAPIBucket(%q) = %q, %v", id, got, ok)
		}
	}
}

func TestStorageCopy(t *testing.T) {
	files := map[string]string{"/storage/v1/object/authenticated/User-Files/alice/a%20b.png": "PNGDATA", "/storage/v1/object/authenticated/User-Files/big.bin": "0123456789"}
	supabase := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer service" || r.Header.Get("apikey") != "service" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, ok := files[r.URL.EscapedPath()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer supabase.Close()
	var mu sync.Mutex
	stored := map[string]string{}
	gregale := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPut || r.Header.Get("Authorization") != "Bearer gdsk_x" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if len(body) > 8 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		mu.Lock()
		stored[r.URL.EscapedPath()] = r.Header.Get("X-Gregale-Subject") + "|" + r.Header.Get("Content-Type") + "|" + string(body)
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer gregale.Close()
	objects := []StorageObject{
		{Bucket: "User-Files", Name: "alice/a b.png", Owner: "u-1", ContentType: "image/png", Size: 7},
		{Bucket: "User-Files", Name: "big.bin", ContentType: "application/octet-stream", Size: 10},
		{Bucket: "User-Files", Name: "kept.txt", ContentType: "text/plain", Size: 3},
		{Bucket: "User-Files", Name: "gone.txt", ContentType: "text/plain", Size: 3},
	}
	c := StorageCopy{SupabaseURL: supabase.URL, ServiceKey: "service", DataAPIURL: gregale.URL, ServerKey: "gdsk_x", HTTP: http.DefaultClient,
		Existing: map[string]int64{"user_files/kept.txt": 3}, Buckets: map[string]string{"User-Files": "user_files"}}
	res, err := c.Copy(context.Background(), objects, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 1 || res.Skipped != 1 || res.Bytes != 7 || len(res.Failures) != 2 {
		t.Fatalf("result %+v", res)
	}
	if got := stored["/storage/v1/object/user_files/alice/a%20b.png"]; got != "u-1|image/png|PNGDATA" {
		t.Fatalf("stored %v", stored)
	}
	if !strings.Contains(res.Failures[0].Reason, "object size limit") || !strings.Contains(res.Failures[1].Reason, "HTTP 404") {
		t.Fatalf("failures %+v", res.Failures)
	}
	c.ServerKey = "gdsk_wrong"
	c.Existing = nil
	if _, err := c.Copy(context.Background(), objects[:1], nil); err == nil || !strings.Contains(err.Error(), "refused the upload") {
		t.Fatalf("a refused server key should stop the copy: %v", err)
	}
}
