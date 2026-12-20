package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// serveCompletedRestart answers the restart status poll that Data API
// settings commands make after a fresh restart, reporting it completed. Fakes
// call it first so the poll stays out of the calls they record.
func serveCompletedRestart(w http.ResponseWriter, r *http.Request) bool {
	const marker = "/runtime-config-restarts/"
	i := strings.Index(r.URL.Path, marker)
	if r.Method != http.MethodGet || i < 0 {
		return false
	}
	now := time.Now()
	writeJSONTest(w, api.RuntimeConfigRestartStatusResponse{WakeID: r.URL.Path[i+len(marker):], Status: "completed", RequestedAt: now.Add(-time.Second), CompletedAt: &now})
	return true
}
