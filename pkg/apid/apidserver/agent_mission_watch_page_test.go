package apidserver

// adr: 20261225073835 slice 4
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// fakeMissionPages is an agent store with one mission its owner works on and
// a viewer reads.
type fakeMissionPages struct {
	agents.Store
	owner, viewer string
	seen          agentstore.MissionOverview
	answers       []agentstore.TaskChangeRequest
	refuse        error
}

func (f *fakeMissionPages) MissionOverview(_ context.Context, id string, a agentstore.MissionActor, _ time.Time) (agentstore.MissionOverview, error) {
	if id != f.seen.ID || !a.Person || a.AccountID != f.owner && a.AccountID != f.viewer {
		return agentstore.MissionOverview{}, agentstore.ErrNotFound
	}
	out := f.seen
	out.Works, out.Manages = a.AccountID == f.owner, a.AccountID == f.owner
	return out, nil
}

func (f *fakeMissionPages) ChangeMissionTask(_ context.Context, _ string, _ agentstore.MissionActor, in agentstore.TaskChangeRequest, _ time.Time) (agentstore.MissionTask, error) {
	if f.refuse == nil {
		f.answers = append(f.answers, in)
	}
	return agentstore.MissionTask{}, f.refuse
}

func TestAgentMissionPage(t *testing.T) {
	srv, store := newCliAuthTestServer(t)
	ids := map[string]string{}
	for _, name := range []string{"owner", "viewer", "stranger"} {
		acct, err := store.CreateAccount(t.Context(), "page-"+name+"@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = acct.ID
	}
	const id = "0193b6e4-0000-7000-8000-000000000002"
	hostile := `<script>alert(1)</script>`
	fake := &fakeMissionPages{owner: ids["owner"], viewer: ids["viewer"], seen: agentstore.MissionOverview{
		MissionView: agentstore.MissionView{Mission: agentstore.Mission{ID: id, Title: "Fix " + hostile, State: agentstore.MissionOpen, StartedBy: "ada",
			BudgetCents: 500, SpentMillicents: 123_000, DeadlineAt: time.Now().Add(time.Hour)}},
		Tasks: []agentstore.MissionTask{{Number: 1, Title: "Patch", State: "blocked", Result: json.RawMessage(`{"a":"` + "</pre>" + `"}`)},
			{Number: 2, Title: "Apply", State: "claimed", ClaimedBy: "fix-bot", Needs: []int{1}}},
		Files:     []agentstore.MissionFile{{Task: 1, Name: "a&b.patch", Bytes: 2048, Author: "fix-bot"}},
		Questions: []agentstore.MissionTaskMessage{{Seq: 7, Task: 1, Kind: "question", Author: "fix-bot", Body: "Which branch? " + hostile}},
		Recent:    []agentstore.MissionTaskMessage{{Seq: 7, Task: 1, Kind: "question", Author: "fix-bot", Body: "Which branch?", At: time.Now()}},
	}}
	srv.apid.agentAPI = &agents.Handler{Store: fake}

	open := func(who, more string) (*httptest.ResponseRecorder, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/cli-auth?mission="+id+more, nil)
		session := srv.issueBrowserSessionForTest(t, "page-"+who+"@example.com")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		srv.ServeHTTP(rec, r)
		return rec, session
	}
	const unavailable = "unavailable for the signed-in account"
	if rec, _ := open("owner", ""); !strings.Contains(rec.Body.String(), unavailable) {
		t.Fatalf("shown while the flags are off: %s", rec.Body)
	}
	srv.apid.EnablePlatformFlagForAll(platformflags.AgentMissions)
	srv.apid.EnablePlatformFlagForAll(platformflags.AgentMissionTasks)
	for _, more := range []string{"", "&task=1&file=a%26b.patch"} {
		if rec, _ := open("stranger", more); !strings.Contains(rec.Body.String(), unavailable) || strings.Contains(rec.Body.String(), "Patch") {
			t.Fatalf("stranger: %d %s", rec.Code, rec.Body)
		}
	}
	rec, _ := open("viewer", "")
	if body := rec.Body.String(); strings.Contains(body, "<form") || !strings.Contains(body, "Which branch?") || !strings.Contains(body, `http-equiv="refresh" content="15;url=/cli-auth?mission=`+id) {
		t.Fatalf("viewer page: %s", body)
	}
	// Open pages load often, and don't use up anyone's sign-in attempts.
	for range 20 {
		if rec, _ := open("viewer", ""); rec.Code != http.StatusOK {
			t.Fatalf("reload: %d", rec.Code)
		}
	}
	login := httptest.NewRecorder()
	srv.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "/cli-auth?code=x", nil))
	if login.Code == http.StatusTooManyRequests {
		t.Fatal("the mission page used up the sign-in limit")
	}
	rec, session := open("owner", "")
	body := rec.Body.String()
	for _, want := range []string{"$1.23", "of $5.00", "1 blocked", "1 claimed", "fix-bot", "a&amp;b.patch", "file=a%26b.patch", "Which branch?", `name="question" value="7"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("owner page misses %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, hostile) || strings.Contains(body, `"</pre>"`) || strings.Contains(body, `http-equiv="refresh"`) {
		t.Fatalf("owner page: %s", body)
	}

	form := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(body)
	if len(form) != 2 {
		t.Fatal("no form token")
	}
	post := func(csrf string, values url.Values) *httptest.ResponseRecorder {
		values.Set("mission", id)
		values.Set("task", "1")
		values.Set(middleware.FormFieldName, csrf)
		out := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/cli-auth", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		for _, c := range rec.Result().Cookies() {
			if c.Name == middleware.CookieNameAuthenticated {
				r.AddCookie(c)
			}
		}
		srv.ServeHTTP(out, r)
		return out
	}
	if out := post("forged", url.Values{"question": {"7"}, "answer": {"main"}}); out.Code != http.StatusForbidden || len(fake.answers) != 0 {
		t.Fatalf("forged form: %d", out.Code)
	}
	if out := post(form[1], url.Values{"question": {"6"}, "answer": {"main"}}); out.Code != http.StatusConflict || len(fake.answers) != 0 {
		t.Fatalf("an older question: %d %s", out.Code, out.Body)
	}
	for err, code := range map[error]int{agentstore.ErrMissionInput: 400, agentstore.ErrMissionReadOnly: 403, agentstore.ErrTaskState: 409, agentstore.ErrMissionClosed: 409, context.Canceled: 500} {
		fake.refuse = err
		if out := post(form[1], url.Values{"question": {"7"}, "answer": {"main"}}); out.Code != code || !strings.Contains(out.Body.String(), `role="alert"`) {
			t.Fatalf("%v: %d", err, out.Code)
		}
	}
	fake.refuse = nil
	out := post(form[1], url.Values{"question": {"7"}, "answer": {"main"}})
	if out.Code != http.StatusSeeOther || out.Header().Get("Location") != missionPagePath(id) || len(fake.answers) != 1 ||
		fake.answers[0].Text != "main" || fake.answers[0].Number != 1 || fake.answers[0].Question != 7 || fake.answers[0].Action != agentstore.TaskDoAnswer {
		t.Fatalf("answer: %d %v %+v", out.Code, out.Header(), fake.answers)
	}

	// An ended mission asks nothing and does not update.
	fake.seen.State = agentstore.MissionFinished
	if rec, _ := open("owner", ""); strings.Contains(rec.Body.String(), "<form") || strings.Contains(rec.Body.String(), `http-equiv="refresh"`) {
		t.Fatalf("finished mission: %s", rec.Body)
	}
}
