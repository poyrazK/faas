package fcvm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStartupProbeDiagnosticTracksOriginalResponse(t *testing.T) {
	for _, final := range []int{http.StatusUnauthorized, http.StatusOK} {
		t.Run(http.StatusText(final), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/readyz/v1", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
			})
			mux.HandleFunc("/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(final) })
			srv := httptest.NewServer(mux)
			defer srv.Close()

			const target = "/readyz/%76%31?token=test_marker"
			got, initial, transportErr, err := healthcheckProbeHTTPResult(context.Background(), newHealthcheckClient(), strings.TrimPrefix(srv.URL, "http://"), target)
			if err != nil || transportErr != nil || got != final || initial != http.StatusTemporaryRedirect {
				t.Fatalf("got final=%d initial=%d transport=%v err=%v", got, initial, transportErr, err)
			}
			if final == http.StatusOK {
				ok, err := healthcheckProbe(context.Background(), newHealthcheckClient(), strings.TrimPrefix(srv.URL, "http://"), target)
				if !ok || err != nil {
					t.Fatalf("unchanged final-2xx readiness policy: %t %v", ok, err)
				}
				return
			}
			p := (&JailerVMM{}).healthcheckNotReadyProblem(Lease{Instance: "i-test"}, target,
				readinessObservation{responses: 1, lastStatus: got, initialStatus: initial}, time.Second)
			for _, want := range []string{"/readyz/%76%31", "last status 401", "initial probe status 307"} {
				if !strings.Contains(p.Detail, want) {
					t.Fatalf("missing %q from %q", want, p.Detail)
				}
			}
			if strings.Contains(p.Detail, "test_marker") || strings.Contains(p.Detail, "/login") {
				t.Fatalf("startup diagnostic discloses query or redirect destination: %q", p.Detail)
			}
		})
	}
}

func TestStartupProbeDiagnosticRetainsRedirectWhenDestinationTimesOut(t *testing.T) {
	target := "/ready/" + strings.Repeat("x", 300)
	mux := http.NewServeMux()
	mux.HandleFunc(target, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/login", func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := newHealthcheckClient()
	client.Timeout = 500 * time.Millisecond
	got, initial, transportErr, err := healthcheckProbeHTTPResult(context.Background(), client, strings.TrimPrefix(srv.URL, "http://"), target+"?token=test_marker")
	if err != nil || !errors.Is(transportErr, context.DeadlineExceeded) || got != 0 || initial != http.StatusTemporaryRedirect {
		t.Fatalf("got final=%d initial=%d transport=%v err=%v", got, initial, transportErr, err)
	}
	p := (&JailerVMM{}).healthcheckNotReadyProblem(Lease{Instance: "i-test"}, target+"?token=test_marker",
		readinessObservation{responses: 1, lastStatus: got, initialStatus: initial}, time.Second)
	for _, want := range []string{"<unavailable>", "no final HTTP response", "initial probe status 307"} {
		if !strings.Contains(p.Detail, want) {
			t.Fatalf("missing %q from %q", want, p.Detail)
		}
	}
	if strings.Contains(p.Detail, "test_marker") || strings.Contains(p.Detail, target) {
		t.Fatalf("startup diagnostic discloses query or oversized path: %q", p.Detail)
	}
}
