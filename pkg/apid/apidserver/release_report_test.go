package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261225200000
func TestReleaseReportAPI(t *testing.T) {
	f := newScheduleFixture(t, "report-app")
	var report api.ReleaseReport
	if rec := guardDo(t, f.e, http.MethodGet, "/v1/release-report?days=7&app=report-app", nil, &report); rec.Code != http.StatusOK {
		t.Fatalf("report = %d %s", rec.Code, rec.Body)
	}
	if report.App != "report-app" || report.Days != 7 || report.Current.Releases != 1 || report.Current.Failed != 0 || report.Previous.Releases != 0 || len(report.Apps) != 1 {
		t.Fatalf("report = %+v", report)
	}
	for path, want := range map[string]int{"/v1/release-report?days=91": http.StatusBadRequest, "/v1/release-report?days=x": http.StatusBadRequest,
		"/v1/release-report?app=nope": http.StatusNotFound, "/v1/release-report": http.StatusOK} {
		if rec := guardDo(t, f.e, http.MethodGet, path, nil, nil); rec.Code != want {
			t.Errorf("%s = %d; want %d", path, rec.Code, want)
		}
	}
}
