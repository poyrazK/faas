package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestResumeCommitDeliveryReportVerifiesHistoricalPublisher(t *testing.T) {
	const source = "00000000-0000-0000-0000-000000000031"
	const event = "00000000-0000-0000-0000-000000000032"
	const originalApp = "00000000-0000-0000-0000-000000000033"
	const replacementApp = "00000000-0000-0000-0000-000000000034"
	accepted := time.Date(2026, 12, 1, 22, 23, 0, 0, time.UTC)
	publication := CommitEventPublication{
		Source: "app." + originalApp, ID: "commit." + source + "." + event,
		AcceptedAt: accepted, AcceptanceID: 19,
	}
	receipt := CommitReceiptResponse{SourceID: source, EventID: event, Publication: &publication}
	for _, tc := range []struct {
		name, currentApp string
		forged           bool
	}{
		{name: "detached"},
		{name: "reattached", currentApp: replacementApp},
		{name: "changed acceptance", currentApp: replacementApp, forged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/commit-sources/" + source:
					_ = json.NewEncoder(w).Encode(CommitSourceResponse{ID: source, AppID: tc.currentApp, Destination: "event"})
				case "/v1/commit-sources/" + source + "/events/" + event:
					_ = json.NewEncoder(w).Encode(receipt)
				case "/v1/events/receipt":
					if tc.forged || r.URL.Query().Get("source") != publication.Source || r.URL.Query().Get("id") != publication.ID {
						t.Error("subscriber evidence queried for an unverified publication")
					}
					_ = json.NewEncoder(w).Encode(EventReceiptResponse{
						EventSource: publication.Source, EventID: publication.ID, AcceptedAt: accepted, SnapshotCaptured: true,
					})
				default:
					t.Errorf("unexpected request to %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			savedPublication := publication
			if tc.forged {
				savedPublication.AcceptanceID++
			}
			savedReceipt := receipt
			savedReceipt.Publication = &savedPublication
			saved := CommitDeliveryReport{SourceID: source, Items: []CommitDeliveryReportItem{{
				Acceptance: CommitPublicationHistoryItem{CommitReceiptResponse: savedReceipt}, EvidenceStatus: "partial",
			}}}
			out, err := NewClient(srv.URL, "fixture").ResumeCommitDeliveryReport(t.Context(), saved, 1)
			if tc.forged {
				if err == nil || !strings.Contains(err.Error(), "saved publication identity mismatch") {
					t.Fatalf("forged report: %v", err)
				}
				return
			}
			if err != nil || !out.ReadComplete || out.Items[0].EvidenceStatus != "available" {
				t.Fatalf("historical report: %+v, %v", out, err)
			}
		})
	}
}
