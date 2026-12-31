package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20261227090000
func TestReleaseMigrations(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	status := "risky"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/deployments/"+id+"/migration-check" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"deployment_id":"` + id + `","status":"` + status + `","migrations":3,"new_migrations":["migrations/2.sql","migrations/3.sql"],
"risks":[{"code":"column_dropped","effect":"breaks_serving_release","path":"migrations/2.sql","line":4,"table":"users","column":"email","next_action":"Drop it later."}],"unread":["migrations/3.sql"]}`))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "t")
	code, stdout, stderr := runCLI(t, "release", "migrations", id)
	for _, want := range []string{"2 new, 1 risk(s)", "Can break the release that is serving:", "migrations/2.sql:4 drops column users.email", "Drop it later.", "migrations/3.sql could not be read"} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Fatalf("exit %d, stdout lacks %q:\n%s%s", code, want, stdout, stderr)
		}
	}
	if code, _, _ = runCLI(t, "release", "migrations", id, "--check"); code != 1 {
		t.Fatalf("--check with a risk = %d", code)
	}
	status = "clear"
	if code, _, _ = runCLI(t, "release", "migrations", id, "--check"); code != 0 {
		t.Fatalf("--check without one = %d", code)
	}
}
