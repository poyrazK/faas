// adr: 20270101182500
package main_test

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// insightImportServer keeps one import, as the API does.
type insightImportServer struct {
	imp     api.InsightImport
	start   api.StartInsightImportRequest
	events  []api.InsightImportEvent
	used    int64
	fail    map[int64]int // batch: how many 503s it still answers
	stopAt  int64         // batch refused with 402, 0 for none
	deletes int
	held    []string // event names the environment has
	links   []api.InsightImportIdentity
}

func (s *insightImportServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const base = "/v1/projects/shop/environments/production/insights/imports"
	w.Header().Set("Content-Type", "application/json")
	reply := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch path := r.Method + " " + r.URL.Path; path {
	case "GET " + base:
		list := api.InsightImportList{Earliest: time.Now().AddDate(0, 0, -89), Allowance: api.InsightImportAllowance{Limit: 5000, Used: s.used}, Imports: []api.InsightImport{},
			Names: api.InsightImportNames{Events: s.held, EventsMax: 80, PropertiesMax: 40}}
		if s.imp.ID != "" {
			list.Imports = append(list.Imports, s.imp)
		}
		reply(http.StatusOK, list)
	case "POST " + base:
		var req api.StartInsightImportRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if s.imp.ID != "" && req.Settings != s.start.Settings {
			reply(http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: "analytics_import_exists", Detail: "other settings"})
			return
		}
		if s.imp.ID == "" {
			s.start = req
			s.imp = api.InsightImport{ID: "imp-1", Name: req.Name, Status: "running", From: time.Now().AddDate(0, 0, -89), Until: time.Now()}
		}
		reply(http.StatusOK, s.imp)
	case "POST " + base + "/imp-1/batches":
		var req api.InsightImportBatchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if s.fail[req.Batch] > 0 {
			s.fail[req.Batch]--
			reply(http.StatusServiceUnavailable, api.Problem{Status: http.StatusServiceUnavailable, Code: api.CodeCapacity})
			return
		}
		if s.stopAt != 0 && req.Batch == s.stopAt {
			reply(http.StatusPaymentRequired, api.Problem{Status: http.StatusPaymentRequired, Code: "analytics_import_quota_exceeded", Detail: "allowance used up"})
			return
		}
		if req.Batch != s.imp.NextBatch {
			reply(http.StatusConflict, api.Problem{Status: http.StatusConflict, Code: "analytics_import_out_of_order"})
			return
		}
		if len(req.Events) > 1000 || len(req.Identities) > 100 || len(req.Events)+len(req.Identities) == 0 {
			reply(http.StatusBadRequest, api.Problem{Status: http.StatusBadRequest, Code: api.CodeValidation})
			return
		}
		s.events = append(s.events, req.Events...)
		s.links = append(s.links, req.Identities...)
		s.imp.NextBatch++
		s.imp.Accepted += int64(len(req.Events))
		if req.Last {
			s.imp.Status = "complete"
		}
		reply(http.StatusOK, api.InsightImportBatchResult{Import: s.imp, Accepted: len(req.Events)})
	case "DELETE " + base + "/imp-1":
		s.deletes++
		reply(http.StatusOK, api.InsightImportDeletion{Deleted: 2, Done: s.deletes == 2})
	default:
		http.Error(w, "unexpected "+path, http.StatusTeapot)
	}
}

func runInsightImport(t *testing.T, s *insightImportServer, args ...string) (int, string, string) {
	t.Helper()
	defer main.SetInsightImportRetryWait(time.Millisecond)()
	return runInsightCLI(t, s, append([]string{"insight", "import"}, args...)...)
}

func writeHistoryFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInsightImportPostHog(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.DateOnly)
	lines := []string{
		`{"uuid":"1","event":"$pageview","distinct_id":"u1","timestamp":"` + day + `T10:00:00Z","properties":{"$pathname":"/pricing","$referring_domain":"$direct","plan":"pro","seats":3}}`,
		`{"uuid":"1","event":"$pageview","distinct_id":"u1","timestamp":"` + day + `T10:00:00Z","properties":{"$pathname":"/pricing"}}`,
		`{"uuid":"2","event":"Sign Up","distinct_id":"user with spaces","timestamp":"` + day + ` 10:05:00.123000+00:00","properties":"{\"utm_source\":\"news\",\"org\":\"acme\",\"cents\":1250}"}`,
		`{"uuid":"3","event":"$identify","distinct_id":"u1","timestamp":"` + day + `T10:00:00Z","properties":{"$anon_distinct_id":"anon-1"}}`,
		`{"uuid":"3b","event":"$identify","distinct_id":"u1","timestamp":"` + day + `T11:00:00Z","properties":{"$anon_distinct_id":"anon-1"}}`,
		`{"uuid":"3c","event":"$identify","distinct_id":"u1","timestamp":"2019-01-01T00:00:00Z","properties":{"$anon_distinct_id":"anon-0"}}`,
		`{"uuid":"4","event":"Sign Up","distinct_id":"u1","timestamp":"2019-01-01T00:00:00Z","properties":{}}`,
		`{"uuid":"5","event":"Sign Up","distinct_id":"u1","timestamp":"soon","properties":{}}`,
	}
	path := writeHistoryFile(t, "events.jsonl", strings.Join(lines, "\n"))
	s := &insightImportServer{fail: map[int64]int{0: 2}}
	args := []string{"create", path, "--project", "shop", "--property", "seats", "--customer-property", "org", "--value-property", "cents"}

	code, out, errOut := runInsightImport(t, s, append(args, "--dry-run")...)
	if code != 0 || s.imp.ID != "" || !strings.Contains(out, "2 posthog events") || !strings.Contains(out, `was "Sign Up"`) || !strings.Contains(out, "nothing was imported") || !strings.Contains(out, "add --until") ||
		!strings.Contains(out, "1 events name no customer") || !strings.Contains(out, "--unit subject --project shop") {
		t.Fatalf("dry run = %d %s %s", code, out, errOut)
	}
	if code, out, errOut = runInsightImport(t, s, args...); code != 0 || !strings.Contains(out, "Imported 2 events (imp-1)") {
		t.Fatalf("import = %d %s %s", code, out, errOut)
	}
	if fmt.Sprint(s.links) != "[{anon-1 u1}]" {
		t.Errorf("identities = %v; want the one sign-in in range, once", s.links)
	}
	view, signup := s.events[0], s.events[1]
	if view.Name != "page_viewed" || view.Subject != "u1" || fmt.Sprint(view.Properties) != "map[path:/pricing seats:3]" {
		t.Errorf("page view = %+v", view)
	}
	if signup.Name != "sign_up" || signup.CustomerRef != "acme" || signup.Value != 1250 || signup.Properties["utm_source"] != "news" || !strings.HasPrefix(signup.Subject, "imported-") {
		t.Errorf("sign up = %+v", signup)
	}
	if code, out, _ = runInsightImport(t, s, args...); code != 0 || !strings.Contains(out, "already imported") || len(s.events) != 2 {
		t.Fatalf("again = %d %s", code, out)
	}
	if code, _, _ = runInsightImport(t, s, append(args, "--event", "Sign Up")...); code == 0 {
		t.Fatal("the same file with other settings was accepted")
	}
}

func TestInsightImportResumesMixpanel(t *testing.T) {
	var b strings.Builder
	start := time.Now().AddDate(0, 0, -10).Unix()
	for i := range 2500 {
		fmt.Fprintf(&b, `{"event":"Order","properties":{"time":%d,"distinct_id":"u%d","$insert_id":"i%d"}}`+"\n", start+int64(i), i%50, i)
	}
	path := filepath.Join(t.TempDir(), "raw.jsonl.gz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	_, _ = gz.Write([]byte(b.String()))
	_ = gz.Close()
	_ = file.Close()

	s := &insightImportServer{stopAt: 1}
	code, _, errOut := runInsightImport(t, s, "create", path, "--project", "shop")
	if code == 0 || len(s.events) != 1000 || !strings.Contains(errOut, "Run the same command again") {
		t.Fatalf("stopped = %d, %d events, %s", code, len(s.events), errOut)
	}
	s.stopAt = 0
	code, out, errOut := runInsightImport(t, s, "create", path, "--project", "shop", "--json")
	var receipt struct {
		Import api.InsightImport `json:"import"`
		Scan   struct {
			Format string `json:"format"`
			Total  int64  `json:"total"`
		} `json:"scan"`
	}
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || code != 0 || receipt.Import.Status != "complete" || receipt.Scan.Format != "mixpanel" || receipt.Scan.Total != 2500 {
		t.Fatalf("resumed = %d %s %s %v", code, out, errOut, err)
	}
	for i, e := range s.events {
		if e.At.Unix() != start+int64(i) {
			t.Fatalf("event %d is at %s: the resumed import skipped or repeated one", i, e.At)
		}
	}
	if len(s.events) != 2500 {
		t.Fatalf("events = %d; want 2500", len(s.events))
	}
}

func TestInsightImportCSVAndZone(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5)
	path := writeHistoryFile(t, "events.csv", "\xef\xbb\xbfevent,timestamp,user_id,value,Page Title\norder.completed,"+day.Format(time.DateOnly)+" 08:00:00,u1,19.99,Home\n")
	s := &insightImportServer{}
	code, out, errOut := runInsightImport(t, s, "create", path, "--project", "shop", "--time-zone", "America/New_York", "--map", "order.completed=order")
	if code != 0 || len(s.events) != 1 || !strings.Contains(out, "not a whole number") {
		t.Fatalf("csv = %d %s %s", code, out, errOut)
	}
	if e := s.events[0]; e.Name != "order" || e.At.Hour() == 8 || e.Value != 0 || e.Properties["page_title"] != "Home" {
		t.Errorf("event = %+v", e)
	}
}

func TestInsightImportUnixTimesIgnoreTheZone(t *testing.T) {
	at := time.Now().UTC().AddDate(0, 0, -5).Truncate(time.Second)
	csv := fmt.Sprintf("event,timestamp,user_id\nsignup,%d,u1\n", at.Unix())
	mixpanel := fmt.Sprintf(`{"event":"signup","properties":{"time":%d,"distinct_id":"u1"}}`, at.Unix())
	for name, tc := range map[string]struct {
		content string
		shifted bool
	}{"csv": {csv, false}, "mixpanel": {mixpanel, true}} {
		s := &insightImportServer{}
		code, out, errOut := runInsightImport(t, s, "create", writeHistoryFile(t, name, tc.content), "--project", "shop", "--time-zone", "America/New_York")
		if code != 0 || len(s.events) != 1 || s.events[0].At.Equal(at) == tc.shifted {
			t.Errorf("%s = %d %s %s %+v; want shifted %t from %s", name, code, out, errOut, s.events, tc.shifted, at)
		}
	}
}

func TestInsightImportColumnsPastTheLimit(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339)
	header, row, pick := "event,timestamp,user_id", "signup,"+day+",u1", []string{}
	for i := range 12 {
		header, row = header+fmt.Sprintf(",c%02d", i), row+fmt.Sprintf(",v%d", i)
		pick = append(pick, "--property", fmt.Sprintf("c%02d", i))
	}
	path := writeHistoryFile(t, "wide.csv", header+"\n"+row+"\n")
	s := &insightImportServer{}
	code, out, errOut := runInsightImport(t, s, "create", path, "--project", "shop")
	if code != 0 || len(s.events) != 1 || len(s.events[0].Properties) != 10 || !strings.Contains(out, "columns c10, c11; an event holds 10") {
		t.Fatalf("wide = %d %s %s", code, out, errOut)
	}
	s = &insightImportServer{}
	if code, _, errOut := runInsightImport(t, s, append([]string{"create", path, "--project", "shop"}, pick...)...); code == 0 || s.imp.ID != "" || !strings.Contains(errOut, "--property names 12") {
		t.Fatalf("12 properties = %d %s; want a refusal before anything starts", code, errOut)
	}
}

func TestInsightImportLeavesRoomForLiveNames(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339)
	path := writeHistoryFile(t, "a.jsonl", `{"name":"signup","at":"`+day+`","subject":"u1"}`+"\n"+`{"name":"order","at":"`+day+`","subject":"u1"}`)
	s := &insightImportServer{held: []string{"signup"}}
	for i := range 79 {
		s.held = append(s.held, fmt.Sprintf("e%d", i))
	}
	if code, _, errOut := runInsightImport(t, s, "create", path, "--project", "shop"); code == 0 || s.imp.ID != "" || !strings.Contains(errOut, "1 event names that are new") || !strings.Contains(errOut, "room for 0") {
		t.Fatalf("full = %d %s", code, errOut)
	}
	if code, _, errOut := runInsightImport(t, s, "create", path, "--project", "shop", "--event", "signup"); code != 0 || len(s.events) != 1 {
		t.Fatalf("a known name = %d %s", code, errOut)
	}
}

func TestInsightImportManySignIns(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339)
	var b strings.Builder
	for i := range 250 {
		fmt.Fprintf(&b, `{"uuid":"%d","event":"$identify","distinct_id":"u%d","timestamp":"%s","properties":{"$anon_distinct_id":"a%d"}}`+"\n", i, i, day, i)
	}
	fmt.Fprintf(&b, `{"uuid":"x","event":"signup","distinct_id":"u1","timestamp":"%s","properties":{}}`+"\n", day)
	s := &insightImportServer{}
	if code, out, errOut := runInsightImport(t, s, "create", writeHistoryFile(t, "a.jsonl", b.String()), "--project", "shop"); code != 0 || len(s.links) != 250 || len(s.events) != 1 || s.imp.NextBatch != 3 {
		t.Fatalf("sign-ins = %d, %d links, %d events, %d batches %s %s", code, len(s.links), len(s.events), s.imp.NextBatch, out, errOut)
	}
}

func TestInsightImportRefusals(t *testing.T) {
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.RFC3339)
	good := writeHistoryFile(t, "a.jsonl", `{"name":"signup","at":"`+day+`","subject":"u1"}`)
	copied := writeHistoryFile(t, "b.jsonl", `{"name":"signup","at":"`+day+`","subject":"u1"}`)
	for name, args := range map[string][]string{
		"no file":         {"create"},
		"bad map":         {"create", good, "--map", "signup=Sign Up"},
		"bad format":      {"create", good, "--format", "amplitude"},
		"bad zone":        {"create", good, "--time-zone", "Mars/Base"},
		"same file twice": {"create", good, copied},
		"unknown JSON":    {"create", writeHistoryFile(t, "c.json", `{"a":1}`)},
		"cut-off array":   {"create", writeHistoryFile(t, "d.json", `[{"name":"signup","at":"`+day+`","subject":"u1"}`)},
		"empty":           {"create", writeHistoryFile(t, "e.json", "\n")},
		"no events left":  {"create", good, "--event", "other"},
		"unknown verb":    {"undo", "imp-1"},
	} {
		s := &insightImportServer{}
		if code, out, _ := runInsightImport(t, s, append(args, "--project", "shop")...); code == 0 || s.imp.ID != "" {
			t.Errorf("%s = %d %s; want a refusal before anything starts", name, code, out)
		}
	}
	// Past the allowance: the import it started is taken back.
	s := &insightImportServer{used: 5000, deletes: 1}
	if code, _, errOut := runInsightImport(t, s, "create", good, "--project", "shop"); code == 0 || len(s.events) != 0 || s.deletes != 2 || !strings.Contains(errOut, "do not fit") {
		t.Fatalf("past the allowance = %d %s", code, errOut)
	}
}

func TestInsightImportListAndDelete(t *testing.T) {
	s := &insightImportServer{imp: api.InsightImport{ID: "imp-1", Name: "events.jsonl", Status: "complete", Accepted: 4}, used: 4}
	if code, out, _ := runInsightImport(t, s, "list", "--project", "shop"); code != 0 || !strings.Contains(out, "4 of 5000 used") || !strings.Contains(out, "events.jsonl") {
		t.Fatalf("list = %d %s", code, out)
	}
	if code, out, _ := runInsightImport(t, s, "list", "--project", "shop", "--json"); code != 0 || !json.Valid([]byte(out)) {
		t.Fatalf("list --json = %d %s", code, out)
	}
	if code, out, _ := runInsightImport(t, s, "delete", "imp-1", "--project", "shop", "--json"); code != 0 || !strings.Contains(out, `"deleted_events": 4`) && !strings.Contains(out, `"deleted_events":4`) {
		t.Fatalf("delete = %d %s", code, out)
	}
}
