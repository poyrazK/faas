package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const visualDeployment = "11111111-1111-4111-8111-111111111111"

// adr: 20261229210000
func TestReleaseVisual(t *testing.T) {
	enabled, accepted, sent := false, false, map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check := "/v1/deployments/" + visualDeployment + "/visual-check"
		switch r.Method + " " + r.URL.Path {
		case "DELETE /v1/apps/shop/visual-check":
			enabled = false
			w.WriteHeader(http.StatusNoContent)
		case "PUT /v1/apps/shop/visual-check":
			enabled = true
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fallthrough
		case "GET /v1/apps/shop/visual-check":
			if !enabled {
				_, _ = w.Write([]byte(`{"app":"shop","enabled":false,"paths":[],"max_difference_percent":0,"hold":false}`))
				return
			}
			_, _ = w.Write([]byte(`{"app":"shop","enabled":true,"paths":["/","/pricing"],"width":1280,"max_difference_percent":0.5,"hold":true}`))
		case "POST " + check + "/accept":
			accepted = true
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fallthrough
		case "GET " + check:
			tail := `"holding":true}`
			if accepted {
				tail = `"holding":false,"accepted_at":"2026-12-29T10:00:00Z","accepted_by":"ada","accept_comment":"fine"}`
			}
			_, _ = w.Write([]byte(`{"deployment_id":"` + visualDeployment + `","app":"shop","state":"changed","width":1280,"max_difference_percent":0.02,
"pages":[{"path":"/","state":"changed","changed_percent":12.345,"pictures":["after"]}],` + tail))
		case "GET " + check + "/pages/1/after":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "token-for-tests")
	dir := filepath.Join(t.TempDir(), "pictures")
	settings, visual := []string{"release", "visual-check", "--app", "shop"}, []string{"release", "visual", visualDeployment}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{settings, 0, "releases are not checked"},
		{append(settings, "--pages", "/, /pricing", "--allow-difference", "0.5%", "--hold"), 0, "/, /pricing are compared"},
		{append(settings, "--off"), 0, "releases are not checked"},
		{append(settings, "--hold"), 1, "usage:"},
		{append(settings, "--off", "--pages", "/"), 1, "usage:"},
		{append(settings, "--pages", "/", "--allow-difference", "x"), 1, "percentage"},
		{append(visual, "--save", dir), 0, "The rollout waits."},
		{visual, 0, "12.35%"},
		{append(visual, "--comment", "x"), 1, "usage:"},
		{append(visual, "--accept", "--comment", "fine"), 0, "Accepted by ada"},
	} {
		code, stdout, stderr := runCLI(t, tc.args...)
		if code != tc.code || !strings.Contains(stdout+stderr, tc.want) {
			t.Errorf("%v: exit %d, want %d with %q:\n%s%s", tc.args, code, tc.code, tc.want, stdout, stderr)
		}
	}
	if sent["comment"] != "fine" || sent["hold"] != true || sent["max_difference_percent"] != 0.5 {
		t.Errorf("sent %v", sent)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "1-after.jpg")); err != nil || string(raw) != "jpeg" {
		t.Errorf("saved %q, %v", raw, err)
	}
}
