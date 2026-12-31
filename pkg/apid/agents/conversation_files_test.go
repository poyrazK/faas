package agents_test

// adr: 20261224213000 — amendment 6: files and the model budget over the API.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fakeConversationFiles struct {
	reserved  agentstore.NewConversationFile
	sha256    string
	forgotten string
	budget    int64
	err       error
	version   *int
}

const uploadKey = "agents/conversation-files/a/f1"

func (f *fakeConversationFiles) ReserveConversationFile(_ context.Context, _, _ string, n agentstore.NewConversationFile) (string, string, error) {
	f.reserved = n
	return "f1", uploadKey, f.err
}

func (f *fakeConversationFiles) CompleteConversationFile(_ context.Context, _, sum string) error {
	f.sha256 = sum
	return nil
}

func (f *fakeConversationFiles) ForgetConversationFile(_ context.Context, id string) error {
	f.forgotten = id
	return nil
}

func (f *fakeConversationFiles) UpdateConversation(_ context.Context, _, id string, u agentstore.ConversationUpdate) (agentstore.Conversation, error) {
	f.version = u.Version
	if u.BudgetMillicents != nil {
		f.budget = *u.BudgetMillicents
	}
	return agentstore.Conversation{ID: id, AgentVersion: 4, BudgetMillicents: f.budget, SpentMillicents: 7}, f.err
}

func filesHandler(t *testing.T, conversations *fakeConversations, files *fakeConversationFiles, tokens *fakeTokens) *agents.Handler {
	t.Helper()
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := chatHandler(conversations, tokens)
	h.Files, h.ConversationFiles, h.ConversationFilesEnabled = backend, files, func(state.Account) bool { return true }
	return h
}

func stored(t *testing.T, h *agents.Handler, key string) string {
	t.Helper()
	r, err := h.Files.Get(context.Background(), key)
	if err != nil {
		return ""
	}
	defer func() { _ = r.Close() }()
	content, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestUploadConversationFile(t *testing.T) {
	path := map[string]string{"id": conversationID}
	files := &fakeConversationFiles{}
	h := filesHandler(t, &fakeConversations{}, files, &fakeTokens{})
	rec := serve(h.UploadConversationFile, api.PlanPro, http.MethodPost, "/x?name=my+log.txt", "hello", path)
	var up api.AgentConversationUpload
	if err := json.Unmarshal(rec.Body.Bytes(), &up); err != nil || rec.Code != http.StatusCreated || up != (api.AgentConversationUpload{ID: "f1", Name: "my log.txt", Size: 5}) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	sum := sha256.Sum256([]byte("hello"))
	if files.sha256 != "sha256:"+hex.EncodeToString(sum[:]) || stored(t, h, uploadKey) != "hello" ||
		files.reserved.AccountBytes != api.AgentConversationFileBytesPerAccount[api.PlanPro.PlanIndex()] {
		t.Errorf("stored %+v", files)
	}

	for name, tc := range map[string]struct {
		target, body string
		length       int64
		want         int
	}{
		"no name":       {"/x", "a", 1, http.StatusUnprocessableEntity},
		"a folder":      {"/x?name=a%2Fb", "a", 1, http.StatusUnprocessableEntity},
		"hidden":        {"/x?name=.env", "a", 1, http.StatusUnprocessableEntity},
		"empty":         {"/x?name=a", "", 0, http.StatusUnprocessableEntity},
		"no length":     {"/x?name=a", "a", -1, http.StatusLengthRequired},
		"too large":     {"/x?name=a", "a", api.AgentConversationTurnFileBytesMax + 1, http.StatusRequestEntityTooLarge},
		"ends too soon": {"/x?name=a", "a", 2, http.StatusBadRequest},
	} {
		files := &fakeConversationFiles{}
		h := filesHandler(t, &fakeConversations{}, files, &fakeTokens{})
		r := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
		r.ContentLength = tc.length
		r.SetPathValue("id", conversationID)
		rec := httptest.NewRecorder()
		h.UploadConversationFile(rec, r, state.Account{ID: "a", Plan: api.PlanPro})
		if rec.Code != tc.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if name == "ends too soon" && (files.forgotten != "f1" || stored(t, h, uploadKey) != "") {
			t.Errorf("%s: left a file behind: %+v", name, files)
		}
	}

	h.ConversationFilesEnabled = func(state.Account) bool { return false }
	if rec := serve(h.UploadConversationFile, api.PlanPro, http.MethodPost, "/x?name=a", "a", path); problemCode(t, rec) != api.CodeAgentConversationsUnavailable {
		t.Errorf("switched off: %s", rec.Body)
	}
}

func TestSendConversationFiles(t *testing.T) {
	path := map[string]string{"id": conversationID}
	f := &fakeConversations{}
	h := filesHandler(t, f, &fakeConversationFiles{}, &fakeTokens{})
	send := func(body string) *httptest.ResponseRecorder {
		return serve(h.SendConversationMessage, api.PlanPro, http.MethodPost, "/x", body, path)
	}
	if rec := send(`{"content":"see","files":["f1"]}`); rec.Code != http.StatusAccepted || len(f.sent.Files) != 1 || f.sent.Files[0] != "f1" {
		t.Errorf("%d %+v", rec.Code, f.sent)
	}
	for name, body := range map[string]string{"twice": `{"content":"x","files":["a","A"]}`, "too many": `{"content":"x","files":["1","2","3","4","5","6"]}`} {
		if rec := send(body); rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeAgentFilesInvalid {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	for want, err := range map[string]error{api.CodeAgentConversationFileNotFound: agentstore.ErrConversationFileNotFound,
		api.CodeAgentFilesInvalid: agentstore.ErrConversationFilesTooLarge, api.CodeAgentConversationBudgetReached: agentstore.ErrConversationBudget} {
		f.err = err
		if rec := send(`{"content":"x"}`); problemCode(t, rec) != want {
			t.Errorf("%v: %s", err, rec.Body)
		}
	}
	f.err = nil
	rec := serve(h.CreateConversation, api.PlanPro, http.MethodPost, "/x", `{"message":{"content":"x","files":["f1"]}}`, map[string]string{"agent": "triage"})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("files with the first message: %d", rec.Code)
	}
}

func TestReadConversationFile(t *testing.T) {
	f := &fakeConversations{messages: []agentstore.Message{{Seq: 2, Role: agentstore.RoleAssistant, RunID: runID, RunState: agentstore.StateSucceeded,
		Files: []agentstore.OutputFile{{Name: "charts/a.csv", Size: 3, Key: "k"}, {Name: "gone", Size: 3}}}}}
	h := filesHandler(t, f, &fakeConversationFiles{}, &fakeTokens{files: true})
	if err := h.Files.Put(context.Background(), "k", strings.NewReader("1,2")); err != nil {
		t.Fatal(err)
	}
	read := func(seq, name string) *httptest.ResponseRecorder {
		return serve(h.GetConversationFile, api.PlanPro, http.MethodGet, "/x", "", map[string]string{"id": conversationID, "seq": seq, "name": name})
	}
	if rec := read("2", "charts/a.csv"); rec.Code != http.StatusOK || rec.Body.String() != "1,2" || rec.Header().Get("Content-Disposition") != "attachment" {
		t.Errorf("%d %q", rec.Code, rec.Body)
	}
	for _, tc := range [][2]string{{"1", "charts/a.csv"}, {"x", "charts/a.csv"}, {"2", "other"}, {"2", "gone"}} {
		if rec := read(tc[0], tc[1]); rec.Code != http.StatusNotFound {
			t.Errorf("%v: %d", tc, rec.Code)
		}
	}
	list := serve(h.ListConversationMessages, api.PlanPro, http.MethodGet, "/x", "", map[string]string{"id": conversationID})
	if body := list.Body.String(); !strings.Contains(body, `"files":[{"name":"charts/a.csv","size":3}]`) {
		t.Errorf("messages %s", body)
	}
}

// A page sends and reads files only with a token made for it, and never gets
// what a failed turn left.
func TestChatFiles(t *testing.T) {
	const page = "https://app.example.com"
	run := agentstore.StateSucceeded
	f := &fakeConversations{messages: []agentstore.Message{{Seq: 2, Role: agentstore.RoleAssistant, RunID: runID,
		Files: []agentstore.OutputFile{{Name: "a.csv", Size: 3, Key: "k"}}}}}
	tokens := &fakeTokens{}
	files := &fakeConversationFiles{}
	h := filesHandler(t, f, files, tokens)
	if err := h.Files.Put(context.Background(), "k", strings.NewReader("1,2")); err != nil {
		t.Fatal(err)
	}
	call := func(serve chatServe, target, body string) *httptest.ResponseRecorder {
		f.messages[0].RunState = run
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer gcv_live")
		r.Header.Set("Origin", page)
		r.SetPathValue("seq", "2")
		r.SetPathValue("name", "a.csv")
		rec := httptest.NewRecorder()
		h.Chat(serve)(rec, r)
		return rec
	}
	upload := func() int { return call((*agents.Handler).ChatUpload, "/v1/agent-chat/files?name=a", "x").Code }
	read := func() int { return call((*agents.Handler).ChatFile, "/x", "").Code }
	send := func() int { return call((*agents.Handler).ChatSend, "/x", `{"content":"x","files":["f1"]}`).Code }
	listed := func() bool {
		return strings.Contains(call((*agents.Handler).ChatMessages, "/x", "").Body.String(), "a.csv")
	}
	if u, r, s := upload(), read(), send(); u != http.StatusForbidden || r != http.StatusForbidden || s != http.StatusForbidden || listed() {
		t.Errorf("a token without files: upload %d read %d send %d listed %v", u, r, s, listed())
	}
	tokens.files = true
	if u, r, s := upload(), read(), send(); u != http.StatusCreated || r != http.StatusOK || s != http.StatusAccepted || !listed() {
		t.Errorf("a token with files: upload %d read %d send %d listed %v", u, r, s, listed())
	}
	if !files.reserved.Browser {
		t.Error("a page's upload has no pace")
	}
	files.err = &agentstore.LimitError{Limit: "AgentConversationUploadsPerMinute", Max: 20, Observed: 20}
	if rec := call((*agents.Handler).ChatUpload, "/v1/agent-chat/files?name=a", "x"); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("too many uploads: %d %s", rec.Code, rec.Body)
	}
	run = agentstore.StateFailed
	if read() != http.StatusNotFound || listed() {
		t.Error("a page got the files of a failed turn")
	}
}

func TestChatFilePreflight(t *testing.T) {
	for path, want := range map[string]string{"/v1/agent-chat/files": "POST", "/v1/agent-chat/messages/2/files/a/b.txt": "GET",
		"/v1/agent-chat/messages": "GET, POST", "/v1/agent-chat/messages/2": ""} {
		r := httptest.NewRequest(http.MethodOptions, path, nil)
		r.Header.Set("Origin", "https://app.example.com")
		rec := httptest.NewRecorder()
		agents.ChatPreflight(rec, r)
		if got := rec.Header().Get("Access-Control-Allow-Methods"); got != want {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestConversationBudgetRequests(t *testing.T) {
	files, f := &fakeConversationFiles{}, &fakeConversations{}
	h := filesHandler(t, f, files, &fakeTokens{})
	patch := func(body string) *httptest.ResponseRecorder {
		return serve(h.UpdateConversation, api.PlanPro, http.MethodPatch, "/x", body, map[string]string{"id": conversationID})
	}
	rec := patch(`{"ai_budget_millicents":500}`)
	if body := rec.Body.String(); rec.Code != http.StatusOK || files.budget != 500 || !strings.Contains(body, `"ai_budget_millicents":500`) || !strings.Contains(body, `"ai_spent_millicents":7`) {
		t.Errorf("%d %s", rec.Code, body)
	}
	if rec := patch(`{"ai_budget_millicents":0}`); rec.Code != http.StatusOK || files.budget != 0 {
		t.Errorf("remove: %d", rec.Code)
	}
	if rec := patch(`{"agent_version":0}`); rec.Code != http.StatusOK || files.version == nil || *files.version != 0 || !strings.Contains(rec.Body.String(), `"agent_version":4`) {
		t.Errorf("version: %d %s", rec.Code, rec.Body)
	}
	for _, body := range []string{`{}`, `{"agent_version":-1}`, `{"agent_version":1,"ai_budget_millicents":-1}`, `{"ai_budget_millicents":-1}`, `{"ai_budget_millicents":9000000000000000}`} {
		if rec := patch(body); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	files.err = agentstore.ErrConversationNotFound
	if rec := patch(`{"ai_budget_millicents":1}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown: %d", rec.Code)
	}
	files.err = agentstore.ErrCustomerConversation
	if rec := patch(`{"ai_budget_millicents":1}`); rec.Code != http.StatusConflict {
		t.Errorf("a customer's conversation: %d", rec.Code)
	}
	create := func(body string) int {
		return serve(h.CreateConversation, api.PlanPro, http.MethodPost, "/x", body, map[string]string{"agent": "triage"}).Code
	}
	if code := create(`{"ai_budget_millicents":900}`); code != http.StatusCreated || f.started.BudgetMillicents != 900 {
		t.Errorf("create: %d %+v", code, f.started)
	}
	if code := create(`{"ai_budget_millicents":-1}`); code < 400 {
		t.Errorf("a negative budget: %d", code)
	}
	// A page is told that the chat ended, not what it cost.
	h.Conversations = &fakeConversations{err: agentstore.ErrConversationBudget}
	page := chat(h, (*agents.Handler).ChatSend, "gcv_live", "", `{"content":"x"}`)
	if page.Code != http.StatusForbidden || strings.Contains(page.Body.String(), "millicents") {
		t.Errorf("page: %d %s", page.Code, page.Body)
	}
}
