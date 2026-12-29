package agentoffers_test

// adr: 20261222164500 — amendment 9: files, conversations, a webhook of the
// customer's own, and offers a release sets.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// chatExtras is what the fake host has for amendment 9.
type chatExtras struct {
	files     []agentstore.SentFile
	archive   []byte
	completed []string
	limits    []error

	chatOff  bool
	conv     agentstore.Conversation
	opened   agentstore.NewConversation
	sent     agentstore.NewMessage
	messages []agentstore.Message
	stopped  string

	hook   *state.CustomerAgentWebhook
	secret string
	badURL bool

	storeErr  error
	abandoned []string

	stale   []agentstore.StaleOffer
	applied []string
}

func (f *fake) ChatOn(state.Account) bool { return !f.chatOff }
func (f *fake) StoreRunFiles(_ context.Context, _ string, _ agentstore.RunSource, archive io.Reader) error {
	raw, err := io.ReadAll(archive)
	f.archive = raw
	return errors.Join(err, f.storeErr)
}
func (f *fake) RemoveRunFiles(context.Context, string, string) error { return nil }
func (f *fake) Webhooks() state.CustomerAgentWebhookStore            { return fakeHooks{f} }
func (f *fake) CheckWebhookURL(context.Context, string) *api.Problem {
	if f.badURL {
		return api.ErrAppWebhookInvalid("no")
	}
	return nil
}
func (f *fake) SealWebhookSecret(secret string) ([]byte, *api.Problem) {
	f.secret = secret
	return []byte("sealed"), nil
}

type fakeHooks struct{ f *fake }

func (h fakeHooks) CustomerAgentWebhook(context.Context, string, string) (state.CustomerAgentWebhook, error) {
	if h.f.hook == nil {
		return state.CustomerAgentWebhook{}, state.ErrNotFound
	}
	return *h.f.hook, nil
}
func (h fakeHooks) PutCustomerAgentWebhook(_ context.Context, _, _ string, in state.CustomerAgentWebhook, sealed []byte) (state.CustomerAgentWebhook, error) {
	if string(sealed) != "sealed" {
		return in, errors.New("the secret is not sealed")
	}
	h.f.hook = &in
	return in, h.f.err
}
func (h fakeHooks) DeleteCustomerAgentWebhook(context.Context, string, string) error { return h.f.err }

func (s fakeStore) ReserveCustomerFiles(_ context.Context, _, _ string, in agentstore.NewCustomerFiles) (agentstore.CustomerFiles, error) {
	s.f.files = in.Files
	return agentstore.CustomerFiles{ID: "up"}, s.f.err
}
func (s fakeStore) CompleteCustomerFiles(_ context.Context, id string) error {
	if s.f.archive == nil {
		return errors.New("completed before its archive was stored")
	}
	s.f.completed = append(s.f.completed, id)
	return nil
}
func (s fakeStore) AbandonCustomerFiles(_ context.Context, id string) error {
	s.f.abandoned = append(s.f.abandoned, id)
	return nil
}
func (s fakeStore) RecordCustomerLimit(_ context.Context, _, _, _ string, refusal error) error {
	s.f.limits = append(s.f.limits, refusal)
	return nil
}
func (s fakeStore) StartCustomerConversation(_ context.Context, _, _ string, n agentstore.NewConversation) (agentstore.Conversation, bool, error) {
	s.f.opened = n
	if err := n.Customer.CheckInputs(testSchema); err != nil {
		return agentstore.Conversation{}, false, err
	}
	return s.f.conv, false, s.f.err
}
func (s fakeStore) CustomerConversation(_ context.Context, _, _, id string) (agentstore.Conversation, error) {
	if id != s.f.conv.ID {
		return agentstore.Conversation{}, agentstore.ErrConversationNotFound
	}
	return s.f.conv, nil
}
func (s fakeStore) FollowConversation(context.Context, string, string) (agentstore.LiveConversation, error) {
	return agentstore.LiveConversation{RunID: "r1", Draft: "so far"}, nil
}
func (s fakeStore) SendMessage(_ context.Context, _, _ string, m agentstore.NewMessage, _ agentstore.ConversationLimits) (agentstore.Message, bool, error) {
	s.f.sent = m
	return agentstore.Message{Seq: 3, Role: agentstore.RoleUser, Content: m.Content}, false, s.f.err
}
func (s fakeStore) ConversationMessages(context.Context, string, string, int64, int) ([]agentstore.Message, error) {
	return s.f.messages, nil
}
func (s fakeStore) StopConversation(_ context.Context, _, id string) (agentstore.Conversation, error) {
	s.f.stopped = id
	return s.f.conv, nil
}
func (s fakeStore) StaleOffers(_ context.Context, limit, skip int) ([]agentstore.StaleOffer, error) {
	return s.f.stale[min(skip, len(s.f.stale)):], nil
}
func (s fakeStore) ApplyReleasedOffer(_ context.Context, o agentstore.StaleOffer, _ int) (agentstore.Offer, bool, error) {
	if o.Agent == "broken" {
		return agentstore.Offer{}, false, errors.New("no")
	}
	s.f.applied = append(s.f.applied, o.Agent)
	return agentstore.Offer{}, true, nil
}

func upload(t *testing.T, f *fake, files map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, content := range files {
		part, err := form.CreateFormFile("file", name)
		if err == nil {
			_, err = part.Write([]byte(content))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	return postForm(f, form.FormDataContentType(), &body)
}

func postForm(f *fake, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", body)
	req.Header.Set("Content-Type", contentType)
	req.SetPathValue("agent", "triage")
	req = req.WithContext(authmw.WithPrincipal(req.Context(), state.Account{ID: "a"}, &state.APIKey{PlatformTenantID: "tenant-1"}, nil))
	rec := httptest.NewRecorder()
	(&agentoffers.Service{Host: f}).UploadSelfFiles(rec, req, state.Account{ID: "a", Plan: api.PlanPro})
	return rec
}

func TestUploadBecomesARunsCheckout(t *testing.T) {
	f := &fake{}
	rec := upload(t, f, map[string]string{"AGENTS.md": "do as I say", "Rechnung März.pdf": "pdf"})
	if rec.Code != http.StatusCreated || !slices.Equal(f.completed, []string{"up"}) || len(f.files) != 2 {
		t.Fatalf("%d %s, files %+v", rec.Code, rec.Body, f.files)
	}
	dir := t.TempDir()
	limits := agentrunproto.Checkout{MaxExtractedBytes: 1 << 20, MaxEntries: 100}
	if err := agentrunproto.ExtractCheckout(bytes.NewReader(f.archive), dir, limits); err != nil {
		t.Fatal(err)
	}
	// Below the folder the harness starts in, so none is its settings.
	gz, err := gzip.NewReader(bytes.NewReader(f.archive))
	if err != nil {
		t.Fatal(err)
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || !strings.HasPrefix(h.Name, "upload/files/") {
			t.Fatalf("entry %+v, %v", h, err)
		}
	}
	first := f.archive
	if rec := upload(t, f, map[string]string{"AGENTS.md": "do as I say", "Rechnung März.pdf": "pdf"}); rec.Code != http.StatusCreated || bytes.Equal(first, f.archive) {
		t.Fatal("two uploads share an archive")
	}
}

func TestUploadRefusals(t *testing.T) {
	many := map[string]string{}
	for i := range api.AgentCustomerFilesMax + 1 {
		many[fmt.Sprint(i)] = "x"
	}
	for name, files := range map[string]map[string]string{
		"no file": {}, "too many": many, "hidden": {".mcp.json": "{}"}, "long name": {strings.Repeat("a", api.AgentCustomerFileNameMaxBytes+1): "x"},
		"too large": {"a": strings.Repeat("x", int(api.AgentCustomerFileBytesMax)+1)},
	} {
		f := &fake{}
		if rec := upload(t, f, files); rec.Code < 400 || rec.Code >= 500 || f.archive != nil {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	twice := "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a\"\r\n\r\nx\r\n"
	if rec := postForm(&fake{}, "multipart/form-data; boundary=b", strings.NewReader(twice+twice+"--b--\r\n")); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("one name twice: %d %s", rec.Code, rec.Body)
	}
	if rec := postForm(&fake{}, "multipart/form-data; boundary=b", strings.NewReader(twice)); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a cut upload: %d %s", rec.Code, rec.Body)
	}
	if rec := postForm(&fake{}, "application/json", strings.NewReader("{}")); rec.Code >= 500 || rec.Code < 400 {
		t.Errorf("not a form: %d", rec.Code)
	}
	f := &fake{}
	f.storeErr = errors.New("storage is down")
	if rec := upload(t, f, map[string]string{"a": "x"}); rec.Code < 500 || !slices.Equal(f.abandoned, []string{"up"}) || f.completed != nil {
		t.Errorf("not stored: %d, abandoned %v", rec.Code, f.abandoned)
	}
	f = &fake{err: agentstore.ErrCustomerFilesOff}
	if rec := upload(t, f, map[string]string{"a": "x"}); rec.Code != http.StatusConflict || f.archive != nil {
		t.Errorf("an agent without files: %d %s", rec.Code, rec.Body)
	}
}

func asChat(f *fake, h func(*agentoffers.Service, http.ResponseWriter, *http.Request, state.Account), id, body string) *httptest.ResponseRecorder {
	return asCustomer(f, func(s *agentoffers.Service) func(http.ResponseWriter, *http.Request, state.Account) {
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			r.SetPathValue("id", id)
			h(s, w, r, acct)
		}
	}, "/", body)
}

func TestCustomerConversationRoutes(t *testing.T) {
	f := &fake{}
	f.conv = agentstore.Conversation{ID: "c1", AgentName: "triage", Title: "Triage", RunID: "r1", AgentID: "secret", AgentVersion: 9}
	rec := asChat(f, (*agentoffers.Service).CreateSelfConversation, "", `{"inputs":{"url":"x"},"message":"hello","files_id":"up","dedupe_key":"k"}`)
	if rec.Code != http.StatusCreated || f.opened.Message.Content != "hello" || f.opened.Customer.FilesID != "up" || f.opened.Agent != "triage" || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("%d %s, opened %+v", rec.Code, rec.Body, f.opened)
	}
	var got api.CustomerAgentConversation
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Draft != "so far" || got.State != api.AgentConversationWorking || got.Title != "Triage" {
		t.Errorf("conversation = %+v, %v", got, err)
	}
	if rec := asChat(f, (*agentoffers.Service).CreateSelfConversation, "", `{"message":"hello"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("without the inputs the agent needs: %d %s", rec.Code, rec.Body)
	}
	if rec := asChat(f, (*agentoffers.Service).SendSelfMessage, "c1", `{"message":"more"}`); rec.Code != http.StatusAccepted || f.sent.TenantID != "tenant-1" {
		t.Errorf("send: %d %s as %q", rec.Code, rec.Body, f.sent.TenantID)
	}
	for name, h := range map[string]func(*agentoffers.Service, http.ResponseWriter, *http.Request, state.Account){
		"get": (*agentoffers.Service).GetSelfConversation, "send": (*agentoffers.Service).SendSelfMessage, "stop": (*agentoffers.Service).StopSelfConversation,
		"messages": (*agentoffers.Service).ListSelfMessages, "delete": (*agentoffers.Service).DeleteSelfConversation} {
		if rec := asChat(f, h, "c2", `{"message":"x"}`); rec.Code != http.StatusNotFound {
			t.Errorf("%s of another's conversation: %d", name, rec.Code)
		}
	}
	if f.stopped != "" {
		t.Errorf("stopped %s", f.stopped)
	}
	f.chatOff = true
	if rec := asChat(f, (*agentoffers.Service).SendSelfMessage, "c1", `{"message":"x"}`); rec.Code != http.StatusConflict {
		t.Errorf("send while conversations are off: %d", rec.Code)
	}
	if rec := asChat(f, (*agentoffers.Service).GetSelfConversation, "c1", ""); rec.Code != http.StatusOK {
		t.Errorf("read while conversations are off: %d", rec.Code)
	}
	f = &fake{err: &agentstore.CustomerLimitError{Limit: agentstore.CustomerLimitAgentPerDay, Max: 1, Observed: 2}}
	f.conv = agentstore.Conversation{ID: "c1", AgentName: "triage"}
	if rec := asChat(f, (*agentoffers.Service).SendSelfMessage, "c1", `{"message":"x"}`); rec.Code != http.StatusTooManyRequests || len(f.limits) != 1 {
		t.Errorf("past a limit: %d %s, announced %v", rec.Code, rec.Body, f.limits)
	}
}

func TestCustomerMessagesHideTheSellersReasons(t *testing.T) {
	f := &fake{}
	f.conv = agentstore.Conversation{ID: "c1", AgentName: "triage"}
	f.messages = []agentstore.Message{
		{Seq: 1, Role: agentstore.RoleUser, RunID: "r1", RunState: agentstore.StateFailed, OutcomeCode: "harness_failed", OutcomeMessage: "secret"},
		{Seq: 2, Role: agentstore.RoleUser, RunID: "r2", RunState: agentstore.StateFailed, OutcomeCode: "delivery_failed", OutcomeMessage: "secret"},
		{Seq: 3, Role: agentstore.RoleUser, ErrorCode: "spend_cap_reached"},
		{Seq: 4, Role: agentstore.RoleUser, ErrorCode: "customer_limit_reached"},
		{Seq: 5, Role: agentstore.RoleAssistant, RunID: "r1", RunState: agentstore.StateSucceeded, Question: &api.AgentConversationQuestion{Text: "Which site?"}},
	}
	rec := asChat(f, (*agentoffers.Service).ListSelfMessages, "c1", "")
	var got api.CustomerAgentMessageList
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Items) != 5 || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("%s, %v", rec.Body, err)
	}
	if got.Items[0].Error.Code != "failed" || got.Items[1].State != api.AgentMessageDone || got.Items[1].Error != nil ||
		got.Items[2].Error.Code != "unavailable" || got.Items[3].Error.Code != "customer_limit_reached" ||
		got.Items[4].Question == nil || got.Items[4].Question.Text != "Which site?" {
		t.Errorf("messages = %s", rec.Body)
	}
}

func TestCustomerWebhook(t *testing.T) {
	f := &fake{}
	if rec := asChat(f, (*agentoffers.Service).GetSelfWebhook, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("none set: %d", rec.Code)
	}
	rec := asChat(f, (*agentoffers.Service).PutSelfWebhook, "", `{"url":"https://hooks.example/x"}`)
	var got api.CustomerAgentWebhook
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Secret == "" || got.Secret != f.secret ||
		!slices.Equal(got.Events, api.CustomerAgentWebhookEvents) {
		t.Fatalf("%d %s, %v", rec.Code, rec.Body, err)
	}
	if rec := asChat(f, (*agentoffers.Service).GetSelfWebhook, "", ""); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("read: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(fmt.Sprint(f.audits), f.secret) {
		t.Error("the audit log has the secret")
	}
	if rec := asChat(f, (*agentoffers.Service).PutSelfWebhook, "", `{"url":"https://h.example","events":["platform_tenant.statement.finalized"]}`); rec.Code < 400 {
		t.Errorf("an event that is not the customer's: %d", rec.Code)
	}
	f = &fake{}
	f.badURL = true
	if rec := asChat(f, (*agentoffers.Service).PutSelfWebhook, "", `{"url":"http://169.254.169.254"}`); rec.Code < 400 || f.hook != nil {
		t.Errorf("a private address: %d", rec.Code)
	}
}

func TestReleasedOffersAreApplied(t *testing.T) {
	f := &fake{status: state.AccountActive}
	f.stale = []agentstore.StaleOffer{{AccountID: "a", Agent: "broken", Offer: &agentstore.OfferSpec{}}, {AccountID: "a", Agent: "good", Offer: &agentstore.OfferSpec{}}, {AccountID: "a", Agent: "gone"}}
	s := &agentoffers.Service{Host: f}
	if n := s.ApplyReleasedOffers(context.Background()); n != 2 || !slices.Equal(f.applied, []string{"good", "gone"}) {
		t.Errorf("applied %d: %v", n, f.applied)
	}
	// While offers are off, one can only be withdrawn.
	f.applied, f.off = nil, true
	if s.ApplyReleasedOffers(context.Background()); !slices.Equal(f.applied, []string{"gone"}) {
		t.Errorf("applied %v while offers are off", f.applied)
	}
	if _, prob := s.DeployedOffer(context.Background(), state.Account{ID: "a"}, "triage", map[string]*api.AgentOfferRequest{"triage": {}}); prob == nil {
		t.Error("a deploy took an offer while offers are off")
	}
}

// One file can ask for access that no single connection gives.
func TestDeployedOffersShareAConnection(t *testing.T) {
	price := int64(1)
	block := func(scope string) *api.AgentOfferRequest {
		return &api.AgentOfferRequest{Title: "A", Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price},
			Connections: []api.AgentOfferConnection{{Provider: "github", Scopes: []string{scope}}}}
	}
	stored := func(managed int) agentstore.Offer {
		return agentstore.Offer{AgentName: "b", ManagedVersion: managed, OfferSpec: agentstore.OfferSpec{Connections: `[{"provider":"github","scopes":["app_permissions"]}]`}}
	}
	for name, tc := range map[string]struct {
		stored   []agentstore.Offer
		deployed map[string]*api.AgentOfferRequest
		ok       bool
	}{
		"alone":                       {deployed: map[string]*api.AgentOfferRequest{"a": block("repo")}, ok: true},
		"with the file's other agent": {deployed: map[string]*api.AgentOfferRequest{"a": block("repo"), "b": block("app_permissions")}},
		"with a stored offer":         {stored: []agentstore.Offer{stored(0)}, deployed: map[string]*api.AgentOfferRequest{"a": block("repo")}},
		"which the file changes":      {stored: []agentstore.Offer{stored(1)}, deployed: map[string]*api.AgentOfferRequest{"a": block("repo"), "b": block("repo")}, ok: true},
		"which the file drops":        {stored: []agentstore.Offer{stored(1)}, deployed: map[string]*api.AgentOfferRequest{"a": block("repo"), "b": nil}, ok: true},
		"made through the API":        {stored: []agentstore.Offer{stored(0)}, deployed: map[string]*api.AgentOfferRequest{"a": block("repo"), "b": nil}},
	} {
		f := &fake{}
		f.offers = tc.stored
		if _, prob := (&agentoffers.Service{Host: f}).DeployedOffer(context.Background(), state.Account{ID: "a", Plan: api.PlanPro}, "a", tc.deployed); (prob == nil) != tc.ok {
			t.Errorf("%s: %+v", name, prob)
		}
	}
}

func TestOfferWays(t *testing.T) {
	price := int64(1)
	req := func(change func(*api.AgentOfferRequest)) api.AgentOfferRequest {
		in := api.AgentOfferRequest{Title: "A", Pricing: api.AgentOfferPricing{Model: api.AgentPricingPerRun, PriceMillicents: &price},
			InputSchema: json.RawMessage(`{"type":"object"}`), CustomerStart: true}
		change(&in)
		return in
	}
	spec, prob := agentoffers.OfferSpec(req(func(in *api.AgentOfferRequest) { in.Files, in.Chat = api.AgentOfferFilesOptional, true }))
	if prob != nil || spec.Files != api.AgentOfferFilesOptional || !spec.Chat {
		t.Errorf("spec = %+v, %v", spec, prob)
	}
	if spec, prob := agentoffers.OfferSpec(req(func(*api.AgentOfferRequest) {})); prob != nil || spec.Files != api.AgentOfferFilesNone {
		t.Errorf("default files = %q, %v", spec.Files, prob)
	}
	if spec, prob := agentoffers.OfferSpec(req(func(in *api.AgentOfferRequest) {
		in.Chat, in.ChatPricing, in.ChatMessagesMax = true, api.AgentChatPerConversation, 5
	})); prob != nil || spec.ChatPricing != api.AgentChatPerConversation || spec.ChatMessagesMax != 5 {
		t.Errorf("one price for a conversation = %+v, %v", spec, prob)
	}
	for name, change := range map[string]func(*api.AgentOfferRequest){
		"unknown files":                  func(in *api.AgentOfferRequest) { in.Files = "some" },
		"files without start":            func(in *api.AgentOfferRequest) { in.Files, in.CustomerStart = api.AgentOfferFilesOptional, false },
		"chat without start":             func(in *api.AgentOfferRequest) { in.Chat, in.CustomerStart = true, false },
		"unknown chat pricing":           func(in *api.AgentOfferRequest) { in.Chat, in.ChatPricing = true, "month" },
		"a conversation without a bound": func(in *api.AgentOfferRequest) { in.Chat, in.ChatPricing = true, api.AgentChatPerConversation },
		"a conversation without chat":    func(in *api.AgentOfferRequest) { in.ChatPricing, in.ChatMessagesMax = api.AgentChatPerConversation, 5 },
		"a bound on charged messages":    func(in *api.AgentOfferRequest) { in.Chat, in.ChatMessagesMax = true, 5 },
		"a conversation priced by use": func(in *api.AgentOfferRequest) {
			none, free := int64(0), false
			in.Pricing = api.AgentOfferPricing{Model: api.AgentPricingUsage, ComputeMillicentsPerGBHour: &price, AIMarkupBasisPoints: &none, ChargeFailedRuns: &free}
			in.Chat, in.ChatPricing, in.ChatMessagesMax = true, api.AgentChatPerConversation, 5
		},
	} {
		if _, prob := agentoffers.OfferSpec(req(change)); prob == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
