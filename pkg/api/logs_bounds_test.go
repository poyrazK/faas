package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStreamAppLogsSendsOptionalSnapshotBounds(t *testing.T) {
	const since, until = "2026-12-08T12:00:00.100Z", "2026-12-08T12:00:00.200Z"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v1/apps/my-app/logs" || q.Get("since") != since || q.Get("until") != until {
			t.Errorf("unexpected path/bounds: %v", r.URL)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: end\ndata: {}\n\n")
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "fp_test")
	live, err := c.StreamAppLogs(t.Context(), "my-app", "", false, LogFilter{Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	_ = live.Close()
	archive, err := c.StreamAppArchivedLogs(t.Context(), "my-app", ArchiveLogSelector{InstanceID: "instance", Date: "2026-12-08", Since: since, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	_ = archive.Close()
}
