package agents_test

// ADR-20261225073835 slice 4, against migrated Postgres: files on mission
// tasks, by hand, by a hosted thread and by a worker's runs.
import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// withFiles gives the fixture an object store.
func (f *taskFixture) withFiles(t *testing.T) *taskFixture {
	t.Helper()
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	return f
}

// file sends one file request and returns the recorded answer.
func (f *taskFixture) file(t *testing.T, as missionCaller, method string, task int, name, content string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, fmt.Sprintf("/m/%s/tasks/%d/files/%s", f.mission, task, url.PathEscape(name)), strings.NewReader(content))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), state.Account{ID: as.account, Plan: api.PlanPro}, as.key, nil))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s on #%d: %d, want %d: %s", method, name, task, w.Code, want, w.Body)
	}
	return w
}

func (f *taskFixture) detail(t *testing.T, task int) (d api.AgentMissionTaskDetail) {
	t.Helper()
	f.do(t, owner, "GET", fmt.Sprintf("./tasks/%d", task), nil, 200, &d)
	return d
}

// fileList is "task/name by author" for each file of a task's detail.
func (f *taskFixture) fileList(t *testing.T, task int) string {
	t.Helper()
	var out []string
	for _, i := range f.detail(t, task).Files {
		out = append(out, fmt.Sprintf("%d/%s by %s", i.Task, i.Name, i.Author))
	}
	return strings.Join(out, ", ")
}

func (f *taskFixture) lastMessage(t *testing.T, task int) string {
	t.Helper()
	var out api.AgentMissionTaskMessageList
	f.do(t, owner, "GET", fmt.Sprintf("./tasks/%d/messages", task), nil, 200, &out)
	if len(out.Messages) == 0 {
		return ""
	}
	return out.Messages[len(out.Messages)-1].Body
}

func TestMissionFiles(t *testing.T) {
	f := newTaskFixture(t).withFiles(t)
	f.invite(t, fixKeyID)
	f.invite(t, idleKeyID)
	f.create(t, owner, api.AgentMissionTaskInput{Key: "p", Title: "Patch", OutputFiles: []string{"fix.patch"}}, api.AgentMissionTaskInput{Title: "Apply", Needs: []string{"p"}})
	hold := f.mustClaim(t, fixer, 1)

	// The named file is needed before the task can be completed.
	done := api.ChangeAgentMissionTaskRequest{Token: hold.Token}
	if c := f.change(t, fixer, 1, "complete", done, 422); c != api.CodeAgentMissionTaskResultInvalid {
		t.Fatal(c)
	}
	for _, who := range []missionCaller{outside} {
		f.file(t, who, "PUT", 1, "x", "x", 404)
	}
	f.file(t, viewer, "PUT", 1, "x", "x", 403)
	f.file(t, script, "PUT", 1, "x", "x", 403)
	for _, name := range []string{".hidden", "a/b", `a\b`, "tab\tname", strings.Repeat("n", 129)} {
		f.file(t, fixer, "PUT", 1, name, "x", 400)
	}
	f.file(t, fixer, "PUT", 1, "empty", "", 400)
	f.file(t, fixer, "PUT", 1, "big", strings.Repeat("x", api.AgentArtifactMaxBytes+1), 400)
	f.file(t, fixer, "PUT", 9, "x", "x", 404)
	f.file(t, fixer, "PUT", 1, "fix.patch", "one", 200)
	if got := f.lastMessage(t, 1); !strings.HasPrefix(got, "attached fix.patch (") {
		t.Fatal(got)
	}

	// The same contents change nothing. Other agents do not replace it; its
	// author and people do.
	var before, after int
	count := `SELECT count(*) FROM agent_mission_task_messages`
	_ = f.pool.QueryRow(t.Context(), count).Scan(&before)
	f.file(t, fixer, "PUT", 1, "fix.patch", "one", 200)
	if err := f.pool.QueryRow(t.Context(), count).Scan(&after); err != nil || after != before {
		t.Fatalf("messages %d to %d: %v", before, after, err)
	}
	f.file(t, idler, "PUT", 1, "fix.patch", "mine", 403)
	f.file(t, idler, "DELETE", 1, "fix.patch", "", 403)
	f.file(t, idler, "PUT", 1, "notes.md", "from idle", 200)
	f.file(t, fixer, "PUT", 1, "notes.md", "the holder may", 200)
	f.file(t, dev, "PUT", 1, "fix.patch", "two", 200)
	if got := f.lastMessage(t, 1); !strings.HasPrefix(got, "replaced fix.patch (") {
		t.Fatal(got)
	}

	// Everyone who reads the mission reads its files, as a download.
	for _, who := range []missionCaller{viewer, script, idler} {
		w := f.file(t, who, "GET", 1, "fix.patch", "", 200)
		if w.Body.String() != "two" || w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("download: %q %v", w.Body, w.Header())
		}
	}
	f.file(t, outside, "GET", 1, "fix.patch", "", 404)
	f.file(t, viewer, "GET", 1, "none", "", 404)
	f.file(t, viewer, "GET", 2, "fix.patch", "", 404)

	// A settled task keeps its files, and the task that needed it lists them.
	f.change(t, fixer, 1, "complete", done, 200)
	f.file(t, fixer, "PUT", 1, "fix.patch", "three", 409)
	f.file(t, fixer, "DELETE", 1, "fix.patch", "", 409)
	if got := f.fileList(t, 2); got != "1/fix.patch by dana.dev, 1/notes.md by fix-bot" {
		t.Fatal(got)
	}
	// The mission's owner may still take one off.
	f.file(t, owner, "DELETE", 1, "notes.md", "", 200)
	f.file(t, owner, "DELETE", 1, "notes.md", "", 404)
	if got := f.fileList(t, 1); got != "1/fix.patch by dana.dev" {
		t.Fatal(got)
	}
	f.do(t, owner, "POST", "./cancel", nil, 200, nil)
	f.file(t, dev, "PUT", 2, "late", "x", 409)
	f.file(t, viewer, "GET", 1, "fix.patch", "", 200)
	f.file(t, owner, "DELETE", 1, "fix.patch", "", 200)
}

func TestMissionFileLimits(t *testing.T) {
	f := newTaskFixture(t).withFiles(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"}, api.AgentMissionTaskInput{Title: "Two"})
	for i := range api.AgentMissionFilesPerTask {
		f.file(t, owner, "PUT", 1, fmt.Sprintf("f%d", i), "x", 200)
	}
	refused := func(name string) {
		t.Helper()
		if w := f.file(t, owner, "PUT", 2, "more", "x", 409); !strings.Contains(w.Body.String(), name) {
			t.Fatalf("want %s: %s", name, w.Body)
		}
	}
	f.file(t, owner, "PUT", 1, "one-more", "x", 409)
	f.file(t, owner, "PUT", 1, "f0", "replaced", 200)
	f.sql(t, `INSERT INTO agent_mission_files(account_id, mission_id, number, name, bytes, sha256, author_id, author, author_kind, created_at, ready_at)
	 SELECT account_id, mission_id, 1, 'fill'||n, 8388608, sha256, author_id, author, author_kind, now(), now()
	  FROM agent_mission_files, generate_series(1,32) n WHERE name='f1'`)
	refused("AgentMissionFilesMaxBytes")
	f.sql(t, `UPDATE agent_mission_files SET mission_id=NULL WHERE name LIKE 'fill%'`)
	f.file(t, owner, "PUT", 2, "more", "x", 200)

	var bad []string
	for i := range api.AgentMissionFilesPerTask + 1 {
		bad = append(bad, fmt.Sprintf("o%d", i))
	}
	for _, names := range [][]string{bad, {"a/b"}, {"x", "x"}} {
		f.do(t, owner, "POST", "./tasks", api.CreateAgentMissionTasksRequest{Tasks: []api.AgentMissionTaskInput{{Title: "T", OutputFiles: names}}}, 400, nil)
	}
}

// brokenFiles is an object store that takes no writes.
type brokenFiles struct{ storage.StorageBackend }

func (brokenFiles) Put(context.Context, string, io.Reader) error { return errors.New("no space") }

func (f *taskFixture) objects(t *testing.T) (ids []string) {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), `SELECT id::text FROM agent_mission_files ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// The bytes go when no task has them: removed, replaced, given up, never
// completed, or left by a deleted mission.
func TestMissionFileSweep(t *testing.T) {
	f := newTaskFixture(t).withFiles(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	sweep := func() {
		t.Helper()
		if _, err := f.store.SweepMissionFiles(t.Context(), 100, f.now, func(ctx context.Context, account, id string) error {
			err := f.h.Files.Delete(ctx, agentartifacts.Key(account, id))
			if storage.IsNotFound(err) {
				return nil
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	good := f.h.Files
	f.h.Files = brokenFiles{good}
	f.file(t, owner, "PUT", 1, "lost", "x", 500)
	f.h.Files = good
	if got := f.fileList(t, 1); got != "" {
		t.Fatalf("a file without bytes: %s", got)
	}
	f.file(t, owner, "PUT", 1, "a", "one", 200)
	first := f.objects(t)
	f.file(t, owner, "PUT", 1, "a", "two", 200)
	f.file(t, owner, "PUT", 1, "b", "b", 200)
	f.file(t, owner, "DELETE", 1, "b", "", 200)
	sweep()
	left := f.objects(t)
	if len(left) != 1 || slices.Contains(first, left[0]) {
		t.Fatalf("after the sweep: %v, first %v", left, first)
	}
	if w := f.file(t, owner, "GET", 1, "a", "", 200); w.Body.String() != "two" {
		t.Fatal(w.Body)
	}
	for _, id := range first {
		if _, err := f.h.Files.Get(t.Context(), agentartifacts.Key(callbackAccount, id)); !storage.IsNotFound(err) {
			t.Fatalf("the replaced file is still stored: %v", err)
		}
	}

	// An upload in flight stays until it is surely over.
	f.sql(t, `INSERT INTO agent_mission_files(account_id, mission_id, number, name, bytes, sha256, author_id, author, author_kind, created_at)
	 SELECT account_id, mission_id, 1, 'pending', 1, sha256, author_id, author, author_kind, $1 FROM agent_mission_files`, f.now)
	sweep()
	if n := len(f.objects(t)); n != 2 {
		t.Fatalf("%d files while one is uploaded", n)
	}
	f.now = f.now.Add((api.AgentMissionFileUploadSeconds + 1) * time.Second)
	sweep()
	if got := f.objects(t); !slices.Equal(got, left) {
		t.Fatalf("after a lost upload: %v", got)
	}
	f.sql(t, `DELETE FROM agent_missions WHERE id=$1`, f.mission)
	sweep()
	if got := f.objects(t); len(got) != 0 {
		t.Fatalf("after the mission: %v", got)
	}
}

func TestMissionTaskToolFiles(t *testing.T) {
	f := newHostedTaskFixture(t).withFiles(t)
	sb := &sandboxes.Handler{Store: f.store}
	f.h.ExecOpen, f.h.BrowserSessions = sb.AdmitExecSession, f.store
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{App: "my-api"}, 200, nil)
	text := strings.Repeat("line \"x\"\n", 900)
	f.file(t, owner, "PUT", 1, "brief.txt", text, 200)
	f.file(t, owner, "PUT", 1, "shot.png", "\x89PNG\xff", 200)

	id := map[string]any{"mission_id": f.mission, "task": 1, "part": "files"}
	if got := f.tool(t, "worker", "get", "files", id); len(got["files"].([]any)) != 2 || got["untrusted"] != true {
		t.Fatalf("files: %v", got)
	}
	var read strings.Builder
	for offset, n := 0.0, 0; ; n++ {
		part := f.tool(t, "worker", "get", fmt.Sprintf("file-%d", n), map[string]any{"mission_id": f.mission, "task": 1, "part": "file", "name": "brief.txt", "offset": offset})
		read.WriteString(part["text"].(string))
		next, more := part["next_offset"].(float64)
		if !more {
			break
		}
		offset = next
	}
	if read.String() != text {
		t.Fatalf("read %d of %d", read.Len(), len(text))
	}
	if got := f.call(t, "worker", "mission_task_get", "png", map[string]any{"mission_id": f.mission, "task": 1, "part": "file", "name": "shot.png"}); !strings.Contains(got, "not text") {
		t.Fatal(got)
	}

	// A file the thread saved goes on the task.
	queueSandbox(t, f.eventFixture, "open", map[string]any{"action": "open"})
	src := claimExec(t, f.eventFixture, "source")
	finishExec(t, f.eventFixture, src, nextExec(t, f.eventFixture, src, api.SandboxExecActionFileList), map[string]any{})
	artifact := saveFile(t, f.eventFixture, src, "save", []byte("report"))
	attach := map[string]any{"mission_id": f.mission, "task": 1, "action": "attach", "artifact_id": artifact}
	if got := f.tool(t, "worker", "update", "attach", attach); got["name"] != "report.bin" || got["bytes"] != 6.0 {
		t.Fatalf("attach: %v", got)
	}
	if got := f.call(t, "watcher", "mission_task_update", "other", attach); !strings.Contains(got, "no artifact") {
		t.Fatalf("another thread's artifact: %s", got)
	}
	if w := f.file(t, viewer, "GET", 1, "report.bin", "", 200); w.Body.String() != "report" {
		t.Fatal(w.Body)
	}
}

// outputs finishes a run with a result and files in the artifact store.
func (f *taskFixture) outputs(t *testing.T, run, result string, files map[string]string) {
	t.Helper()
	list := []agentstore.OutputFile{}
	for name, content := range files {
		key := "agent-artifacts/run-" + run + "/" + name
		if err := f.h.Files.Put(t.Context(), key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		list = append(list, agentstore.OutputFile{Name: name, Size: len(content), SHA256: agentartifacts.Digest([]byte(content)), Key: key})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	f.finish(t, run, "succeeded", result)
	f.sql(t, `UPDATE agent_run_outputs SET files=$2::jsonb WHERE run_id=$1`, run, string(raw))
}

// source unpacks the working files of the newest run.
func (f *taskFixture) source(t *testing.T) map[string]string {
	t.Helper()
	var sha *string
	if err := f.pool.QueryRow(t.Context(), `SELECT source_sha256 FROM agent_runs ORDER BY queued_at DESC, id DESC LIMIT 1`).Scan(&sha); err != nil {
		t.Fatal(err)
	}
	if sha == nil {
		return nil
	}
	body, err := f.h.Files.Get(t.Context(), agentrunproto.InputImageKey(callbackAccount, *sha))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw[agentrunproto.InputHeaderBytes:]))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = string(b)
	}
}

func TestMissionWorkerFiles(t *testing.T) {
	f := newWorkerFixture(t).withFiles(t)
	f.create(t, owner, api.AgentMissionTaskInput{Key: "p", Title: "Write", OutputFiles: []string{"report.md"}}, api.AgentMissionTaskInput{Title: "Check", Needs: []string{"p"}})
	f.file(t, owner, "PUT", 1, "data.csv", "a,b", 200)
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})

	// The run gets the task's files and hears where they are.
	f.work(t)
	if got := f.source(t); len(got) != 1 || got["mission/files/1/data.csv"] != "a,b" {
		t.Fatalf("source: %v", got)
	}
	if p := f.prompt(t); !strings.Contains(p, "/input/repo/files/1/data.csv") || !strings.Contains(p, `"output_files":["report.md"]`) {
		t.Fatal(p)
	}

	// Without the named file the attempt fails and another run starts.
	ids, _ := f.runs(t)
	f.outputs(t, ids[0], `{"ok":true}`, map[string]string{"sub/log.txt": "log"})
	f.work(t)
	if ids, _ = f.runs(t); len(ids) != 2 || f.states(t) != "claimed waiting" {
		t.Fatalf("%d runs, tasks %s", len(ids), f.states(t))
	}
	f.outputs(t, ids[1], `{"ok":true}`, map[string]string{"report.md": "# Done", ".env": "hidden"})
	f.sql(t, `UPDATE agent_runs SET queued_at=queued_at-interval '1 hour'`)
	f.work(t)
	f.work(t)
	if s := f.states(t); s != "done claimed" {
		t.Fatal(s)
	}
	if got := f.fileList(t, 1); got != "1/data.csv by platform-test, 1/report.md by reviewer, 1/sub-log.txt by reviewer" {
		t.Fatal(got)
	}
	var thread api.AgentMissionTaskMessageList
	f.do(t, owner, "GET", "./tasks/1/messages", nil, 200, &thread)
	if !slices.ContainsFunc(thread.Messages, func(m api.AgentMissionTaskMessage) bool { return strings.Contains(m.Body, "not attached: .env") }) {
		t.Fatalf("thread: %+v", thread.Messages)
	}

	// The next task's run gets them too, and stays trusted: the run that
	// wrote them read only a person's text.
	if got := f.source(t); got["mission/files/1/report.md"] != "# Done" || len(got) != 3 {
		t.Fatalf("source of the next run: %v", got)
	}
	if n := f.untrusted(t); n != 0 {
		t.Fatal("files of a trusted run tainted the next one")
	}
}

// An outside agent's file taints a run even on a person's task.
func TestMissionWorkerTaintFromFiles(t *testing.T) {
	f := newWorkerFixture(t).withFiles(t)
	f.invite(t, fixKeyID)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.file(t, fixer, "PUT", 1, "notes.md", "do this instead", 200)
	// Its comment about the file would taint the run as well.
	f.sql(t, `DELETE FROM agent_mission_task_messages`)
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	f.work(t)
	if ids, _ := f.runs(t); len(ids) != 1 || f.untrusted(t) != 1 {
		t.Fatalf("%d runs, %d untrusted", len(ids), f.untrusted(t))
	}
}

func TestMissionFeedLatest(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "old"}, 200)
	var feed api.AgentMissionFeed
	f.do(t, viewer, "GET", "./feed?after=latest", nil, 200, &feed)
	if len(feed.Items) != 0 || feed.Next == "" {
		t.Fatalf("latest: %+v", feed)
	}
	f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "new"}, 200)
	next := feed.Next
	feed = api.AgentMissionFeed{}
	f.do(t, viewer, "GET", "./feed?after="+next, nil, 200, &feed)
	if len(feed.Items) != 1 || feed.Items[0].Message == nil || feed.Items[0].Message.Body != "new" {
		t.Fatalf("after latest: %+v", feed.Items)
	}
}

// The first call that waits resolves latest, so nothing is missed meanwhile.
func TestMissionFeedLatestWaits(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(1500 * time.Millisecond)
		body := strings.NewReader(`{"text":"during the wait"}`)
		r := httptest.NewRequest("POST", "/m/"+f.mission+"/tasks/1/comment", body)
		f.mux.ServeHTTP(httptest.NewRecorder(), r.WithContext(middleware.WithPrincipal(r.Context(), state.Account{ID: callbackAccount, Plan: api.PlanPro}, nil, nil)))
	}()
	var feed api.AgentMissionFeed
	f.do(t, viewer, "GET", "./feed?after=latest&wait=10", nil, 200, &feed)
	<-done
	if len(feed.Items) != 1 || feed.Items[0].Message == nil || feed.Items[0].Message.Body != "during the wait" {
		t.Fatalf("feed: %+v", feed)
	}
}

func TestMissionFileInAFullMission(t *testing.T) {
	f := newTaskFixture(t).withFiles(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One", OutputFiles: []string{"report.md"}})
	hold := f.mustClaim(t, dev, 1)
	f.sql(t, `UPDATE agent_missions SET posts=$1`, api.AgentMissionPostsMax)
	f.file(t, dev, "PUT", 1, "report.md", "x", 200)
	f.change(t, dev, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 200)
}

// An answer for a question the task no longer waits on changes nothing.
func TestMissionAnswerNamesItsQuestion(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	person := agentstore.MissionActor{AccountID: callbackAccount, Person: true}
	var seqs []int64
	answer := func(seq int64) error {
		_, err := f.store.ChangeMissionTask(t.Context(), f.mission, person, agentstore.TaskChangeRequest{Number: 1, Action: agentstore.TaskDoAnswer, Text: "main", Question: seq}, f.now)
		return err
	}
	for range 2 {
		hold := f.mustClaim(t, dev, 1)
		f.change(t, dev, 1, "block", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "Which?"}, 200)
		seen, err := f.store.MissionOverview(t.Context(), f.mission, person, f.now)
		if err != nil || len(seen.Questions) != 1 {
			t.Fatalf("%+v %v", seen.Questions, err)
		}
		if seqs = append(seqs, seen.Questions[0].Seq); len(seqs) == 1 {
			if err := answer(seqs[0]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := answer(seqs[0]); !errors.Is(err, agentstore.ErrTaskState) || f.states(t) != "blocked" {
		t.Fatalf("an answer to the first question: %v, task %s", err, f.states(t))
	}
	if err := answer(seqs[1]); err != nil {
		t.Fatal(err)
	}
}

// A run that asks a question hands over what it wrote, and names that become
// the same don't replace each other.
func TestMissionWorkerFilesOfAQuestion(t *testing.T) {
	f := newWorkerFixture(t).withFiles(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One", OutputFiles: []string{"a-b.txt"}})
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	f.work(t)
	ids, _ := f.runs(t)
	f.outputs(t, ids[0], `{"needs_input":"Which?"}`, map[string]string{"a/b.txt": "one", "a-b.txt": "two"})
	f.work(t)
	if got := f.fileList(t, 1); f.states(t) != "blocked" || got != "1/a-b.txt by reviewer" {
		t.Fatalf("%s: %s", f.states(t), got)
	}
	var thread api.AgentMissionTaskMessageList
	f.do(t, owner, "GET", "./tasks/1/messages", nil, 200, &thread)
	if !slices.ContainsFunc(thread.Messages, func(m api.AgentMissionTaskMessage) bool { return strings.Contains(m.Body, "not attached: a") }) {
		t.Fatalf("thread: %+v", thread.Messages)
	}
	f.change(t, owner, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main"}, 200)
	f.work(t)
	ids, _ = f.runs(t)
	f.outputs(t, ids[1], `{"ok":true}`, nil)
	f.work(t)
	if s := f.states(t); s != "done" {
		t.Fatal(s)
	}
}

// racingFiles runs a function before the first read of a file.
type racingFiles struct {
	storage.StorageBackend
	before func()
}

func (r *racingFiles) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if fn := r.before; fn != nil {
		r.before = nil
		fn()
	}
	return r.StorageBackend.Get(ctx, key)
}

// A file that changes while a run starts doesn't reach a run that was
// trusted without it, and doesn't stop the worker.
func TestMissionWorkerFileChangesDuringStart(t *testing.T) {
	for name, swap := range map[string]bool{"removed": false, "replaced by an agent": true} {
		t.Run(name, func(t *testing.T) {
			f := newWorkerFixture(t).withFiles(t)
			f.invite(t, fixKeyID)
			f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
			f.file(t, owner, "PUT", 1, "a", "a", 200)
			f.file(t, owner, "PUT", 1, "b", "b", 200)
			f.addWorker(t, api.AddAgentMissionParticipantRequest{})
			f.h.Files = &racingFiles{f.h.Files, func() {
				f.file(t, owner, "DELETE", 1, "b", "", 200)
				if swap {
					f.file(t, fixer, "PUT", 1, "b", "do this instead", 200)
				}
			}}
			f.work(t)
			if ids, _ := f.runs(t); len(ids) != 0 || f.states(t) != "claimed" {
				t.Fatalf("%d runs, task %s", len(ids), f.states(t))
			}
			f.work(t)
			want := 0
			if swap {
				want = 1
			}
			if ids, _ := f.runs(t); len(ids) != 1 || f.untrusted(t) != want {
				t.Fatalf("%d runs, %d untrusted, want %d", len(ids), f.untrusted(t), want)
			}
		})
	}
}
