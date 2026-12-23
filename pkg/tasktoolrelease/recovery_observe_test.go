package tasktoolrelease

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestObserveRecoveryHistoryBoundary(t *testing.T) {
	at := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	pin := api.TaskToolReleaseApp{App: "alpha", Review: api.AppReleaseReview{AppID: "142e5310-a623-4b20-84b3-9c498850aad1"}}
	release := strings.Repeat("a", 32)
	row := func(n int) api.DeploymentResponse {
		d := api.DeploymentResponse{ID: fmt.Sprintf("e525bc90-6292-4eed-ab7e-%012x", n), AppID: pin.Review.AppID, CreatedAt: at.Format(time.RFC3339Nano)}
		if n <= 2 {
			d.Reason = SubmissionReason(release, "web")
		}
		return d
	}
	for _, tc := range []struct {
		name, lookup string
		matches      int
	}{
		{"second match at identical timestamp", "ambiguous_history", 2},
		{"wrong boundary ID", "history_incomplete", 1},
		{"lost keyset", "history_incomplete", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			boundary := api.DeploymentCursor(at, row(2).ID)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var page api.DeploymentListResponse
				switch r.URL.Query().Get("before") {
				case "":
					for i := 201; i >= 2; i-- {
						page.Items = append(page.Items, row(i))
					}
					page.NextBefore, page.NextCursor = row(2).CreatedAt, boundary
					if tc.name == "wrong boundary ID" {
						page.NextCursor = api.DeploymentCursor(at, row(3).ID)
					}
				case boundary:
					if tc.name == "lost keyset" {
						page.NextBefore = at.Add(-time.Minute).Format(time.RFC3339Nano)
					} else {
						page.Items = []api.DeploymentResponse{row(1)}
					}
				default:
					t.Error("unexpected deployment cursor")
					http.Error(w, "unexpected cursor", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer server.Close()
			got := observeRecoveryHistory(t.Context(), api.NewClient(server.URL, ""), pin, release, "web")
			if got.HistoryComplete || got.Lookup != tc.lookup || got.Matches != tc.matches || got.DeploymentID != "" {
				t.Fatalf("incorrect submission evidence: %+v", got)
			}
		})
	}
}
