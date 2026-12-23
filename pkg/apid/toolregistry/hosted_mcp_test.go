// adr: 20261215203446
package toolregistry_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/toolregistry"
	auth "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/toolgrant/granttest"
)

type hostedProvider struct {
	calls         atomic.Int32
	changed, lost atomic.Bool
	listHook      atomic.Pointer[func()]
}

func (x *hostedProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != "tool.example" || r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer guided-access-2" {
		http.Error(w, "wrong target or credential", http.StatusForbidden)
		return
	}
	var rpc struct {
		ID     int
		Method string
		Params struct {
			Arguments json.RawMessage
			Name      string
		}
	}
	if json.NewDecoder(r.Body).Decode(&rpc) != nil {
		http.Error(w, "invalid RPC", http.StatusBadRequest)
		return
	}
	var result any
	switch rpc.Method {
	case "server/discover":
		result = map[string]any{"supportedVersions": []string{api.MCPProtocolVersion}, "capabilities": map[string]any{"tools": map[string]any{}}}
	case "tools/list":
		if hook := x.listHook.Load(); hook != nil {
			(*hook)()
		}
		result = map[string]any{"tools": []any{map[string]any{"name": "publish", "changed": x.changed.Load(), "inputSchema": map[string]any{"type": "object", "required": []string{"title"}}}}}
	case "tools/call":
		x.calls.Add(1)
		if x.lost.Load() || rpc.Params.Name != "publish" || string(rpc.Params.Arguments) != `{"title":"release"}` {
			http.Error(w, "no confirmation", http.StatusBadGateway)
			return
		}
		result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "done guided-access-2 guided-refresh-2"}}}
	default:
		http.Error(w, "unexpected RPC", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
}

type hostedReceipt struct {
	ID     string          `json:"action_id"`
	Status string          `json:"status"`
	Digest string          `json:"request_sha256"`
	Result json.RawMessage `json:"result"`
}

func TestHostedMCPActionPostgres(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	m := granttest.NewGuided(t, store, "")
	f := m.Private.Base
	m.ExpiresIn.Store(20)
	m.Connect(t)
	m.ExpiresIn.Store(3600)
	ep, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{
		ID: uuid.NewString(), AccountID: f.Account.ID, AppID: f.AppA.ID, Enabled: true,
		CallbackURL: "https://app.example/inbox", CallbackAuthTokenSealed: []byte("sealed"), AuthTokenSealed: []byte{},
		ConnectPath: "/connect", MessagePath: "/message", DisconnectPath: "/disconnect",
		MaxConnections: 5, MaxMessageBytes: 4096, MaxConnectionAgeSeconds: 3600}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	provider := &hostedProvider{}
	rpc := httptest.NewTLSServer(provider)
	t.Cleanup(rpc.Close)
	transport := rpc.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = rpc.Listener.Addr().(*net.TCPAddr).IP.String()
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "tool.example:443" {
			address = rpc.Listener.Addr().String()
		}
		return dialer.DialContext(ctx, network, address)
	}
	live := true
	newBridge := func() *toolregistry.HostedMCP {
		e := toolregistry.NewPrivateExecutor(store, toolregistry.PrivateExecutionOptions{Enabled: true, ConnectionIdentities: func(context.Context) []*agekey.Identity { return []*agekey.Identity{m.AccountIdentity} }, ConnectionRecipients: func() ([]*agekey.Recipient, error) {
			return []*agekey.Recipient{m.AccountIdentity.Recipient()}, nil
		}, HTTP: &http.Client{Transport: transport}})
		t.Cleanup(e.Close)
		return e.HostedMCP(pool, func(context.Context, agentmcp.Thread) bool { return live })
	}
	h := newBridge()
	bind := func(key state.APIKey, tools []string) int {
		raw, _ := json.Marshal(map[string]any{"endpoint_id": ep.ID, "tools": tools, "binding_sha256": m.Connection.BindingSHA256})
		r := httptest.NewRequest("PUT", "/", bytes.NewReader(raw))
		r.SetPathValue("id", m.Connection.ID)
		r = r.WithContext(auth.WithPrincipal(ctx, f.Account, &key, nil))
		rec := httptest.NewRecorder()
		h.Bind(rec, r, f.Account)
		return rec.Code
	}
	owner := state.APIKey{AccountID: f.Account.ID, Scopes: api.ScopesAdminOnly}
	if code := bind(f.AgentKey, []string{"publish"}); code != 403 {
		t.Fatal("agent set up delegation", code)
	}
	if code := bind(owner, []string{"publish", "publish"}); code != 400 {
		t.Fatal("duplicate names", code)
	}
	if code := bind(owner, []string{"publish"}); code != 200 {
		t.Fatal("bind", code)
	}
	if code := bind(owner, []string{"another"}); code != 409 {
		t.Fatal("binding change", code)
	}
	thread := agentmcp.Thread{Account: f.Account.ID, Endpoint: ep.ID, ThreadID: "thread", IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	request := agentmcp.Request{Operation: agentmcp.Propose, Connection: m.Connection.ID, Name: "publish", Arguments: json.RawMessage(`{"title":"release"}`)}
	for _, check := range []struct {
		request agentmcp.Request
		want    string
	}{
		{agentmcp.Request{Operation: agentmcp.ListOAuth}, m.Connection.ID},
		{agentmcp.Request{Operation: agentmcp.ListActions, Connection: m.Connection.ID}, "publish"},
		{agentmcp.Request{Operation: agentmcp.ListActions, Connection: m.Connection.ID, Name: "publish"}, "inputSchema"},
	} {
		result, err := h.Invoke(ctx, thread, check.request)
		raw, _ := json.Marshal(result)
		if err != nil || !bytes.Contains(raw, []byte(check.want)) || !bytes.Contains(raw, []byte(`"approval_required":true`)) || bytes.Contains(raw, []byte("guided-")) {
			t.Fatal("catalog", check.want, err)
		}
	}
	invalid := request
	invalid.ID, invalid.Name = "other", "unlisted"
	if _, err = h.Invoke(ctx, thread, invalid); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("allowed unlisted action", err)
	}
	invalid.Name, invalid.Arguments = "publish", json.RawMessage(`{}`)
	if _, err = h.Invoke(ctx, thread, invalid); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatal("ignored provider input schema", err)
	}
	invoke := func(r agentmcp.Request) hostedReceipt {
		t.Helper()
		result, err := h.Invoke(ctx, thread, r)
		raw, _ := json.Marshal(result)
		var receipt hostedReceipt
		if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.ID == "" || bytes.Contains(raw, []byte("guided-")) {
			t.Fatal("bad receipt", err)
		}
		return receipt
	}
	propose := func(id string) hostedReceipt { request.ID = id; return invoke(request) }
	status := func(id string) hostedReceipt { return invoke(agentmcp.Request{Operation: agentmcp.Status, Action: id}) }
	first := propose("one")
	h = newBridge()
	if first.Status != "pending" || propose("one").ID != first.ID || provider.calls.Load() != 0 || m.RefreshExchanges.Load() != 1 {
		t.Fatal("replay or renewal")
	}
	row, err := mcpdb.New().Action(ctx, pool, mcpdb.ActionParams{AccountID: uuid.MustParse(f.Account.ID), ID: uuid.MustParse(first.ID)})
	if err != nil || bytes.Contains(row.SealedRequest, []byte("release")) {
		t.Fatal("plaintext request", err)
	}
	altered := request
	altered.Arguments = json.RawMessage(`{"title":"changed"}`)
	if _, err = h.Invoke(ctx, thread, altered); !errors.Is(err, state.ErrConflict) {
		t.Fatal("edited action did not conflict", err)
	}
	other := thread
	other.ThreadID = "other"
	if _, err = h.Invoke(ctx, other, agentmcp.Request{Operation: agentmcp.Status, Action: first.ID}); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("cross-thread receipt")
	}
	sessions, err := session.NewManager(bytes.Repeat([]byte("K"), 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pending := httptest.NewRecorder()
	h.Review(pending, httptest.NewRequest("GET", agentmcp.ReviewPath, nil), f.Account.ID, sessions)
	if pending.Code != 200 || !strings.Contains(pending.Body.String(), first.ID) {
		t.Fatal("pending review missing", pending.Code)
	}
	review := func(a hostedReceipt) func(string, string) int {
		t.Helper()
		page := agentmcp.ReviewPath + "/" + a.ID
		get := httptest.NewRequest("GET", page, nil)
		get.SetPathValue("id", a.ID)
		rec := httptest.NewRecorder()
		h.Review(rec, get, uuid.NewString(), sessions)
		if rec.Code != 404 {
			t.Fatal("cross-account review")
		}
		rec = httptest.NewRecorder()
		h.Review(rec, get, f.Account.ID, sessions)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "release") || !strings.Contains(rec.Body.String(), a.Digest) || len(rec.Result().Cookies()) != 1 {
			t.Fatal("review page", rec.Code)
		}
		cookie := rec.Result().Cookies()[0]
		return func(decision, digest string) int {
			values := url.Values{"csrf_token": {cookie.Value}, "decision": {decision}, "digest": {digest}}
			post := httptest.NewRequest("POST", page, strings.NewReader(values.Encode()))
			post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			post.SetPathValue("id", a.ID)
			post.AddCookie(cookie)
			w := httptest.NewRecorder()
			h.Review(w, post, f.Account.ID, sessions)
			return w.Code
		}
	}
	decide := review(first)
	if decide("approve", "wrong") != 403 {
		t.Fatal("accepted changed proof")
	}
	done := make(chan int, 2)
	for range 2 {
		go func() { done <- decide("approve", first.Digest) }()
	}
	a, b := <-done, <-done
	if !(a == 303 && b == 409 || a == 409 && b == 303) {
		t.Fatal("competing approvals", a, b)
	}
	if result := status(first.ID); result.Status != "completed" || !bytes.Contains(result.Result, []byte("done")) || provider.calls.Load() != 1 {
		t.Fatal("execution", result.Status)
	}
	held := propose("held-account")
	if placed, err := store.SetAccountAbuseHold(ctx, f.Account.ID, state.AccountAbuseHoldOperator, time.Now()); err != nil || !placed {
		t.Fatalf("place account hold: %v, %v", placed, err)
	}
	if review(held)("approve", held.Digest) != 303 || status(held.ID).Status != "failed" || provider.calls.Load() != 1 {
		t.Fatal("held account dispatched")
	}
	if released, err := store.ReleaseAccountAbuseHold(ctx, f.Account.ID); err != nil || !released {
		t.Fatalf("release account hold: %v, %v", released, err)
	}
	if got := propose("one"); got.ID != first.ID || got.Status != "pending" || len(got.Result) != 0 {
		t.Fatal("result-only proposal replay changed the initial receipt", got)
	}
	denied := propose("two")
	if review(denied)("deny", denied.Digest) != 303 || status(denied.ID).Status != "denied" {
		t.Fatal("denial")
	}
	withEvent := request
	withEvent.ID = "wake"
	withEvent.Notify = true
	start := func() agentmcp.Subscription {
		t.Helper()
		out, err := h.Invoke(ctx, thread, withEvent)
		sub, ok := out.(agentmcp.Subscription)
		if err != nil || !ok {
			t.Fatal("subscription", err)
		}
		return sub
	}
	sub := start()
	initial, _ := json.Marshal(sub.Receipt)
	var wake hostedReceipt
	if json.Unmarshal(initial, &wake) != nil || review(wake)("deny", wake.Digest) != 303 {
		t.Fatal("deny subscribed request")
	}
	events := 0
	send := func(_ context.Context, target agentmcp.Thread, call string, n agentmcp.Notice) error {
		events++
		if target.ThreadID != thread.ThreadID || target.Endpoint != ep.ID || call != withEvent.ID || n.ID != wake.ID || n.Status != "denied" || n.Digest != wake.Digest {
			t.Fatal("notification mismatch")
		}
		return nil
	}
	h = newBridge()
	if h.DeliverNotifications(ctx, send) != nil || events != 0 {
		t.Fatal("notification overtook receipt")
	}
	replay := start()
	again, _ := json.Marshal(replay.Receipt)
	if !bytes.Equal(again, initial) {
		t.Fatal("receipt replay")
	}
	md := map[string]string{"thread_id": thread.ThreadID, "message_id": agentinbox.MessageID(agentinbox.ResultPrefix, withEvent.ID), "kind": api.AgentCallbackKindToolResult}
	key := agentinbox.ReplyKey(thread.ThreadID, withEvent.ID)
	abort := errors.New("registration interrupted")
	_, err = store.AppendAgentInboxSubscription(ctx, ep.ID, again, key, md, func(ctx context.Context, tx pgx.Tx) error {
		if err := replay.Register(ctx, tx); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal("expected receipt and notification registration to roll back", err)
	}
	history, err := store.ReadManagedRealtimeChannelHistory(ctx, ep.ID, api.AgentInboxChannel, 0, 10)
	if err != nil || len(history.Messages) != 0 || h.DeliverNotifications(ctx, send) != nil || events != 0 {
		t.Fatal("failed registration left a visible receipt or event", err)
	}
	if _, err := store.AppendAgentInboxSubscription(ctx, ep.ID, again, key, md, replay.Register); err != nil {
		t.Fatal("publish subscription receipt", err)
	}
	if err := h.DeliverNotifications(ctx, send); err != nil || events != 1 {
		t.Fatal("delivery", events, err)
	}
	if _, err := store.AppendAgentInboxSubscription(ctx, ep.ID, initial, key, md, sub.Register); err != nil {
		t.Fatal("retry subscription receipt", err)
	}
	if h.DeliverNotifications(ctx, send) != nil || events != 1 {
		t.Fatal("duplicate notification")
	}
	changed := propose("three")
	provider.changed.Store(true)
	if review(changed)("approve", changed.Digest) != 303 || status(changed.ID).Status != "failed" {
		t.Fatal("catalog changed")
	}
	provider.changed.Store(false)
	closed := propose("four")
	live = false
	if review(closed)("approve", closed.Digest) != 303 {
		t.Fatal("closed thread")
	}
	live = true
	if status(closed.ID).Status != "failed" || provider.calls.Load() != 1 {
		t.Fatal("closed thread triggered dispatch")
	}
	lost := propose("five")
	provider.lost.Store(true)
	retry := review(lost)
	if retry("approve", lost.Digest) != 303 || status(lost.ID).Status != "unknown" || retry("approve", lost.Digest) != 409 || provider.calls.Load() != 2 {
		t.Fatal("unknown result retried")
	}
	// Use the database clock to model a decision whose audit/dispatch budget
	// was already spent before the provider call could start.
	withEvent.ID = "late"
	lateSub := start()
	lateRaw, _ := json.Marshal(lateSub.Receipt)
	var late hostedReceipt
	if json.Unmarshal(lateRaw, &late) != nil {
		t.Fatal("decode late action receipt")
	}
	md["message_id"] = agentinbox.MessageID(agentinbox.ResultPrefix, withEvent.ID)
	if _, err := store.AppendAgentInboxSubscription(ctx, ep.ID, lateRaw,
		agentinbox.ReplyKey(thread.ThreadID, withEvent.ID), md, lateSub.Register); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
		CREATE FUNCTION age_hosted_test_decision() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			NEW.decided_at := clock_timestamp() - interval '2 minutes';
			RETURN NEW;
		END $$;
		CREATE TRIGGER age_hosted_test_decision BEFORE UPDATE OF status ON agent_mcp_actions
		FOR EACH ROW WHEN (OLD.status='pending' AND NEW.status='dispatching') EXECUTE FUNCTION age_hosted_test_decision();
	`)
	if err != nil {
		t.Fatal(err)
	}
	latePoll := propose("late-poll")
	if review(latePoll)("approve", latePoll.Digest) != 409 || review(late)("approve", late.Digest) != 409 || provider.calls.Load() != 2 {
		t.Fatal("an expired dispatch reached the provider")
	}
	// Nothing reached the provider, so the approving replica settles its own
	// claim as failed rather than leaving it to expire as unknown.
	if got := status(latePoll.ID); got.Status != "failed" {
		t.Fatal("poll did not return the expired dispatch status", got.Status)
	}
	expired, err := mcpdb.New().Action(ctx, pool, mcpdb.ActionParams{AccountID: uuid.MustParse(f.Account.ID), ID: uuid.MustParse(latePoll.ID)})
	if err != nil || expired.Status != "failed" {
		t.Fatal("poll returned a terminal status before it was committed", expired.Status, err)
	}
	if _, err := pool.Exec(ctx, "DROP TRIGGER age_hosted_test_decision ON agent_mcp_actions"); err != nil {
		t.Fatal(err)
	}
	lateNotices := 0
	if err := h.DeliverNotifications(ctx, func(ctx context.Context, _ agentmcp.Thread, call string, notice agentmcp.Notice) error {
		lateNotices++
		row, err := mcpdb.New().Action(ctx, pool, mcpdb.ActionParams{AccountID: uuid.MustParse(f.Account.ID), ID: uuid.MustParse(late.ID)})
		if err != nil || row.Status != "failed" || call != withEvent.ID || notice.Status != row.Status {
			t.Fatal("terminal status was not committed before delivery", call, notice, row.Status, err)
		}
		return nil
	}); err != nil || lateNotices != 1 {
		t.Fatal("expired dispatch notification", lateNotices, err)
	}

	fenced := propose("terminal-during-discovery")
	onList := func() {
		tag, err := pool.Exec(ctx, "UPDATE agent_mcp_actions SET status='unknown' WHERE id=$1 AND status='dispatching'", uuid.MustParse(fenced.ID))
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("terminal transition during discovery: %v, %v", tag, err)
		}
	}
	provider.listHook.Store(&onList)
	if code := review(fenced)("approve", fenced.Digest); code != 409 || status(fenced.ID).Status != "unknown" || provider.calls.Load() != 2 {
		t.Fatalf("terminal action reached the provider: %d, calls %d", code, provider.calls.Load())
	}
	provider.listHook.Store(nil)

	expiring := propose("expiry-during-discovery")
	expireOnList := func() {
		// Advance the durable proposal cutoff while the executor still has
		// its original snapshot and the one-minute dispatch budget is live.
		tag, err := pool.Exec(ctx, `UPDATE agent_mcp_actions
			SET created_at=clock_timestamp()-interval '2 minutes', expires_at=clock_timestamp()-interval '1 minute'
			WHERE id=$1 AND status='dispatching'`, uuid.MustParse(expiring.ID))
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("expire proposal during discovery: %v, %v", tag, err)
		}
	}
	provider.listHook.Store(&expireOnList)
	if code := review(expiring)("approve", expiring.Digest); code != 303 || provider.calls.Load() != 2 {
		t.Fatalf("expired proposal reached the provider: %d, calls %d", code, provider.calls.Load())
	}
	provider.listHook.Store(nil)
	if row, err := mcpdb.New().Action(ctx, pool, mcpdb.ActionParams{AccountID: uuid.MustParse(f.Account.ID), ID: uuid.MustParse(expiring.ID)}); err != nil || row.Status != "failed" {
		t.Fatalf("expired proposal outcome: %s, %v", row.Status, err)
	}

	withEvent.ID = "closed-notice"
	closedSub := start()
	closedRaw, _ := json.Marshal(closedSub.Receipt)
	var closedNotice hostedReceipt
	if json.Unmarshal(closedRaw, &closedNotice) != nil || review(closedNotice)("deny", closedNotice.Digest) != 303 {
		t.Fatal("deny action before closing its thread")
	}
	md["message_id"] = agentinbox.MessageID(agentinbox.ResultPrefix, withEvent.ID)
	if _, err := store.AppendAgentInboxSubscription(ctx, ep.ID, closedRaw,
		agentinbox.ReplyKey(thread.ThreadID, withEvent.ID), md, closedSub.Register); err != nil {
		t.Fatal(err)
	}
	revoked := propose("six")
	if _, err = f.Owner.RevokeToolOAuthConnection(ctx, m.Connection.ID); err != nil {
		t.Fatal(err)
	}
	if review(revoked)("approve", revoked.Digest) != 303 || status(revoked.ID).Status != "failed" || provider.calls.Load() != 2 {
		t.Fatal("revoked credential used")
	}

	live = false
	undeliverable := func(context.Context, agentmcp.Thread, string, agentmcp.Notice) error {
		t.Error("delivered notice to an unavailable thread")
		return nil
	}
	checkNotice := func(wantSettled bool) {
		t.Helper()
		if err := h.DeliverNotifications(ctx, undeliverable); err != nil {
			t.Fatal(err)
		}
		var settled bool
		err := pool.QueryRow(ctx, `SELECT notify_after='infinity'::timestamptz FROM agent_mcp_actions WHERE id=$1`, closedNotice.ID).Scan(&settled)
		if err != nil || settled != wantSettled {
			t.Fatalf("notice settled %v, want %v: %v", settled, wantSettled, err)
		}
	}
	checkNotice(false)
	if _, err := pool.Exec(ctx, `UPDATE agent_mcp_actions SET notify_after=clock_timestamp() WHERE id=$1`, closedNotice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_callback_revocations (account_id, endpoint_id, thread_id, revoked_at)
		VALUES ($1, $2, $3, clock_timestamp())`, thread.Account, thread.Endpoint, thread.ThreadID); err != nil {
		t.Fatal(err)
	}
	checkNotice(true)

	if _, err := pool.Exec(ctx, `UPDATE agent_mcp_actions
		SET notify_after=clock_timestamp(), sealed_request=decode('01','hex') WHERE id=$1`, closedNotice.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.DeliverNotifications(ctx, undeliverable); err == nil {
		t.Fatal("expected unreadable notice to remain retryable before its deadline")
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_mcp_actions
		SET notify_after=clock_timestamp(), created_at=clock_timestamp()-interval '25 hours' WHERE id=$1`, closedNotice.ID); err != nil {
		t.Fatal(err)
	}
	checkNotice(true)
}
