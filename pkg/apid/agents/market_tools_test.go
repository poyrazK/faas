package agents_test

// ADR-20261224104108 amendment 1, against migrated Postgres: a hosted thread
// finds a service and calls it within its organization's limit.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	apidmarket "github.com/onebox-faas/faas/pkg/apid/market"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

type fakeMarket struct {
	*apidmarket.Handler
	inUse bool
}

func (m *fakeMarket) InUse() bool { return m.inUse }

const pagePrice = 100_000 // $1.00

// shopFixture sells a $1.00 route of the partner's app to the calling
// thread's organization. answer plays the service.
type shopFixture struct {
	*eventFixture
	org    string
	s      *marketstore.Store
	jobs   []apidmarket.Job
	answer func(jobID string)
	refuse error
}

func newShop(t *testing.T, limit int64) *shopFixture {
	t.Helper()
	f, org := newCrossAccountFixture(t)
	payer(t, f, org)
	ctx := t.Context()
	shop := &shopFixture{eventFixture: f, org: org, s: marketstore.New(f.pool)}
	if _, err := shop.s.CreatePublisher(ctx, partnerAccount, "partner-co", "Partner"); err != nil {
		t.Fatal(err)
	}
	listed := shop.publish(t, "summary", `{"title":"Summary","summary":"Summarizes a document.","category":"documents","method":"POST","path":"/summarize",
		"data_statement":"Nothing is stored.","input_schema":{"type":"object"},"example_input":{"text":"Hi"}}`)
	if limit > 0 {
		if _, err := shop.s.Subscribe(ctx, listed, callbackAccount, org, "", limit); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := shop.s.GrantCredit(ctx, uuid.NewString(), callbackAccount, "", "test", 10*pagePrice); err != nil {
		t.Fatal(err)
	}
	shop.answer = func(id string) { shop.finish(t, id, "completed", `{"summary":"Short."}`) }
	h := &apidmarket.Handler{Store: shop.s, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return f.now },
		StartJob: func(ctx context.Context, job apidmarket.Job) (string, error) {
			if shop.refuse != nil {
				return "", shop.refuse
			}
			id := uuid.NewSHA1(uuid.Nil, []byte(job.CallID)).String()
			shop.jobs = append(shop.jobs, job)
			if err := job.Attach(ctx, id); err != nil {
				return "", err
			}
			return id, shop.storeJob(ctx, id, "pending", "null")
		},
		WaitJob: func(_ context.Context, id string) {
			if shop.answer != nil {
				shop.answer(id)
			}
		}}
	f.h.Market = h
	f.h.MarketBuyer = func(_ context.Context, acct state.Account, _ string) (apidmarket.Buyer, error) {
		return apidmarket.Buyer{AccountID: acct.ID, OrgID: org}, nil
	}
	return shop
}

func (f *shopFixture) publish(t *testing.T, name, content string) string {
	t.Helper()
	p, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: name, Kind: market.KindRoute,
		Content: []byte(content), Price: market.Price{Model: market.PerCall, Millicents: pagePrice}, FeeBasisPoints: 1500}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	return p.ListingID
}

func (f *shopFixture) finish(t *testing.T, id, state, result string) {
	t.Helper()
	if err := f.storeJob(context.Background(), id, state, result); err != nil {
		t.Fatal(err)
	}
}

func (f *shopFixture) storeJob(ctx context.Context, id, state, result string) error {
	_, err := f.pool.Exec(ctx, `INSERT INTO invocations (id, app_id, account_id, source, state, result, due_at) VALUES ($1,$2,$3,'async_invoke',$4,$5,now())
		ON CONFLICT (id) DO UPDATE SET state=excluded.state, result=excluded.result`, id, partnerApp, partnerAccount, state, result)
	return err
}

func (f *shopFixture) balance(t *testing.T, want marketstore.Balance) {
	t.Helper()
	if got, err := f.s.Balance(t.Context(), callbackAccount); err != nil || got != want {
		t.Fatalf("balance %+v, want %+v (%v)", got, want, err)
	}
}

type marketReply struct {
	CallID     string          `json:"call_id"`
	State      string          `json:"state"`
	Charged    int64           `json:"charged_millicents"`
	Answer     json.RawMessage `json:"answer"`
	AnswerPart string          `json:"answer_part"`
	Next       int             `json:"next_offset"`
	Untrusted  bool            `json:"untrusted"`
}

func (f *shopFixture) reply(t *testing.T, op, call string, args any) marketReply {
	t.Helper()
	text := f.call(t, "worker", op, call, args)
	var out marketReply
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.CallID == "" || !out.Untrusted {
		t.Fatalf("%s: %s", call, text)
	}
	return out
}

func TestMarketSearchTool(t *testing.T) {
	f := newShop(t, 5*pagePrice)
	f.publish(t, "extract", `{"title":"Extract","summary":"Reads fields.","method":"POST","path":"/extract","data_statement":"`+strings.Repeat("a", 1900)+`",
		"input_schema":{"description":"`+strings.Repeat("b", 9000)+`"},"example_input":{"a":1}}`)
	text := f.call(t, "worker", "market_search", "all", map[string]any{})
	for _, want := range []string{`"service":"partner-co/summary"`, `"service":"partner-co/extract"`, `"enabled":true,"left_this_month_millicents":500000`,
		`"enabled":false`, `"call_with":"gregale_market_call"`, `"most_per_call_millicents":100000`} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %s in %s", want, text)
		}
	}
	if strings.Contains(text, "/summarize") {
		t.Fatalf("shows the publisher's route: %s", text)
	}
	if text := f.call(t, "worker", "market_search", "query", map[string]any{"query": "summarizes"}); strings.Contains(text, "extract") {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "market_search", "one", map[string]any{"service": "partner-co/summary"}); !strings.Contains(text, `"example_input":{"text":"Hi"}`) ||
		!strings.Contains(text, "Nothing is stored.") {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "market_search", "long", map[string]any{"service": "partner-co/extract"}); !strings.Contains(text, `"omitted_too_long":["input_schema"]`) || !strings.Contains(text, `"example_input":{"a":1}`) {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "market_search", "none", map[string]any{"service": "partner-co/nothing"}); !strings.Contains(text, "No service has the address") {
		t.Fatal(text)
	}
}

// More services than fit one result come in pages that lose none.
func TestMarketSearchPages(t *testing.T) {
	f := newShop(t, 0)
	var own string
	if err := f.pool.QueryRow(t.Context(), `SELECT slug FROM apps WHERE account_id=$1 LIMIT 1`, callbackAccount).Scan(&own); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreatePublisher(t.Context(), callbackAccount, "own-co", "Own"); err != nil {
		t.Fatal(err)
	}
	// More than one catalog query returns, from two publishers.
	for i := range 59 {
		account, app := partnerAccount, "partner"
		if i >= 40 {
			account, app = callbackAccount, own
		}
		if _, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: account, App: app, Name: fmt.Sprintf("service-%02d", i), Kind: market.KindRoute,
			Content: []byte(`{"title":"Service","summary":"` + strings.Repeat("s", 280) + `","method":"POST","path":"/x","data_statement":"None."}`),
			Price:   market.Price{Model: market.PerCall, Millicents: pagePrice}}, f.now); err != nil {
			t.Fatal(err)
		}
	}
	seen, offset := map[string]bool{}, 0
	for page := 0; ; page++ {
		var out struct {
			Services []struct{ Service string }
			Next     int `json:"next_offset"`
		}
		text := f.call(t, "worker", "market_search", fmt.Sprintf("page-%d", page), map[string]any{"offset": offset})
		if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Services) == 0 {
			t.Fatalf("page %d: %s", page, text)
		}
		for _, s := range out.Services {
			seen[s.Service] = true
		}
		if offset = out.Next; offset == 0 {
			break
		}
	}
	if len(seen) != 60 {
		t.Fatalf("saw %d of 60 services", len(seen))
	}
}

// Prices of single tools do not fit a summary, and must not break a page.
func TestMarketSearchManyToolPrices(t *testing.T) {
	f := newShop(t, 0)
	price := market.Price{Model: market.PerCall, Millicents: pagePrice, Tools: map[string]int64{}}
	var tools []string
	for i := range 64 {
		name := fmt.Sprintf("%s_%02d", strings.Repeat("t", 60), i)
		tools, price.Tools[name] = append(tools, name), int64(pagePrice+i)
	}
	content, err := json.Marshal(api.MarketServiceContent{Title: "Tools", Summary: "Many tools.", Path: "/mcp", Tools: tools, DataStatement: "None."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: "a-tools", Kind: market.KindMCP,
		Content: content, Price: price}, f.now); err != nil {
		t.Fatal(err)
	}
	text := f.call(t, "worker", "market_search", "all", map[string]any{})
	for _, want := range []string{`"service":"partner-co/a-tools"`, `"service":"partner-co/summary"`, `"price_differs_by_tool":true,"most_per_call_millicents":100063`} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %s in %s", want, text)
		}
	}
	if text := f.call(t, "worker", "market_search", "one", map[string]any{"service": "partner-co/a-tools"}); !strings.Contains(text, `"omitted_too_long":["tool_prices_millicents"`) {
		t.Fatal(text)
	}
}

// Agents alone make the marketplace worth showing.
func TestMarketInUseWithAgentsOnly(t *testing.T) {
	f := newShop(t, 0)
	h := f.h.Market.(*apidmarket.Handler)
	f.sql(t, `UPDATE market_listings SET kind='agent'`)
	if h.InUse() {
		t.Fatal("in use before a sweep")
	}
	if h.Sweep(t.Context()); !h.InUse() {
		t.Fatal("a listed agent does not show the marketplace")
	}
}

func TestMarketCallTool(t *testing.T) {
	f := newShop(t, 2*pagePrice)
	args := map[string]any{"service": "partner-co/summary", "input": map[string]any{"text": "A long document"}}
	first := f.reply(t, "market_call", "one", args)
	if first.State != "succeeded" || first.Charged != pagePrice || string(first.Answer) != `{"summary":"Short."}` {
		t.Fatalf("%+v", first)
	}
	job := f.jobs[0]
	if job.Method != "POST" || job.Path != "/summarize" || string(job.Payload) != `{"text":"A long document"}` || job.AccountID != partnerAccount ||
		job.Headers[api.MarketCallHeader] != first.CallID || job.Headers[api.MarketSubscriptionHeader] == "" || len(job.Headers) != 3 {
		t.Fatalf("job %+v", job)
	}
	// The same tool call never pays twice.
	if again := f.reply(t, "market_call", "one", args); again.CallID != first.CallID || len(f.jobs) != 1 {
		t.Fatalf("repeated: %+v, %d jobs", again, len(f.jobs))
	}
	f.balance(t, marketstore.Balance{Balance: 9 * pagePrice})

	// A refused input is free, and the agent learns why.
	f.answer = func(id string) { f.finish(t, id, "failed", `{"error":"text is empty"}`) }
	if bad := f.reply(t, "market_call", "bad", args); bad.State != "failed" || bad.Charged != 0 || !strings.Contains(string(bad.Answer), "text is empty") {
		t.Fatalf("%+v", bad)
	}
	f.balance(t, marketstore.Balance{Balance: 9 * pagePrice})

	// A slow answer is read later and only then paid.
	f.answer = nil
	slow := f.reply(t, "market_call", "slow", args)
	if slow.State != "running" || slow.Charged != 0 {
		t.Fatalf("%+v", slow)
	}
	f.balance(t, marketstore.Balance{Balance: 9 * pagePrice, Reserved: pagePrice})
	// A retry finds the running job, even after the listing changed.
	f.publish(t, "summary", `{"title":"Summary","summary":"Summarizes a document.","method":"POST","path":"/v2/summarize","data_statement":"None."}`)
	if again := f.reply(t, "market_call", "slow", args); again.State != "running" || again.CallID != slow.CallID || len(f.jobs) != 3 {
		t.Fatalf("%+v, %d jobs", again, len(f.jobs))
	}
	// Its reservation fills the limit.
	if text := f.call(t, "worker", "market_call", "over", args); !strings.Contains(text, "monthly limit") || len(f.jobs) != 3 {
		t.Fatalf("%d jobs: %s", len(f.jobs), text)
	}
	long := strings.Repeat("é\"", 6000)
	raw, _ := json.Marshal(long)
	f.finish(t, uuid.NewSHA1(uuid.Nil, []byte(slow.CallID)).String(), "completed", string(raw))
	var got strings.Builder
	for i, offset := 0, 0; ; i++ {
		part := f.reply(t, "market_result", "read-"+uuid.NewString(), map[string]any{"call_id": slow.CallID, "offset": offset})
		if part.State != "succeeded" || part.Charged != pagePrice || i > 50 {
			t.Fatalf("%+v", part)
		}
		got.WriteString(part.AnswerPart)
		if offset = part.Next; offset == 0 {
			break
		}
	}
	if got.String() != long {
		t.Fatalf("read %d of %d bytes", got.Len(), len(long))
	}
	f.balance(t, marketstore.Balance{Balance: 8 * pagePrice})
	if text := f.call(t, "worker", "market_result", "foreign", map[string]any{"call_id": uuid.NewString()}); !strings.Contains(text, "made no marketplace call") {
		t.Fatal(text)
	}
}

func TestMarketCallToolRefusals(t *testing.T) {
	f := newShop(t, 0)
	args := map[string]any{"service": "partner-co/summary"}
	if text := f.call(t, "worker", "market_call", "off", args); !strings.Contains(text, "gregale market enable partner-co/summary") {
		t.Fatal(text)
	}
	l, err := f.s.Listing(t.Context(), "partner-co", "summary")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Subscribe(t.Context(), l.ID, callbackAccount, f.org, "", 5*pagePrice); err != nil {
		t.Fatal(err)
	}
	for call, bad := range map[string]any{"no-service": map[string]any{}, "address": map[string]any{"service": "summary"},
		"input": map[string]any{"service": "partner-co/summary", "input": "text"}, "extra": map[string]any{"service": "partner-co/summary", "org": f.org}} {
		if text := f.call(t, "worker", "market_call", call, bad); !strings.HasPrefix(text, "gregale_market_call: ") {
			t.Fatalf("%s: %s", call, text)
		}
	}
	// An agent is handed work instead.
	if _, err := f.store.CreateListing(t.Context(), agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Public: true, MaxConcurrent: 8}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: "review", Kind: market.KindAgent, Skill: "review",
		Content: []byte(`{"title":"Review","skill":"review"}`), Price: market.Price{Model: market.PerCall, Millicents: pagePrice}}, f.now); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "market_call", "agent", map[string]any{"service": "partner-co/review"}); !strings.Contains(text, `gregale_handoff: agent "partner", skill "review"`) {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "market_search", "agent-look", map[string]any{"service": "partner-co/review"}); !strings.Contains(text, `"call_with":"gregale_handoff"`) {
		t.Fatal(text)
	}
	// A job that could not start releases its reservation.
	f.refuse = &apidmarket.Refused{Reason: "The service takes no more work now."}
	if text := f.call(t, "worker", "market_call", "busy", args); text != f.refuse.Error() {
		t.Fatal(text)
	}
	f.balance(t, marketstore.Balance{Balance: 10 * pagePrice})
	f.h.MarketBuyer = func(context.Context, state.Account, string) (apidmarket.Buyer, error) {
		return apidmarket.Buyer{}, errors.New("no database")
	}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	inv := invocation(token, "worker", "down", args)
	inv["operation"] = "gregale_market_call"
	if code := f.invokeAs(t, inv, &f.caller); code < 500 {
		t.Fatalf("a failed lookup answered %d", code)
	}
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone: %d", code)
	}
}

// Paid calls of a mission's threads count against its budget.
func TestMarketCallMissionBudget(t *testing.T) {
	f := newShop(t, 9*pagePrice)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	args := map[string]any{"service": "partner-co/summary", "input": map[string]any{"text": "x"}}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 250}), "open")
	for _, call := range []string{"one", "two"} {
		if text := f.call(t, "root", "market_call", call, args); !strings.Contains(text, `"state":"succeeded"`) {
			t.Fatalf("%s: %s", call, text)
		}
	}
	replies := len(f.inbox.messages)
	f.call(t, "root", "market_call", "three", args)
	if len(f.jobs) != 2 || len(f.inbox.messages) != replies {
		t.Fatalf("a third $1.00 call passed a $2.50 budget: %d jobs", len(f.jobs))
	}
	if text := f.call(t, "root", "get_mission", "look", map[string]any{}); !strings.Contains(text, `"budget_cents":250`) {
		t.Fatal(text)
	}
	f.balance(t, marketstore.Balance{Balance: 8 * pagePrice})
}

// Calls made in parallel cannot pass the budget together: each counts from
// its admission on, before the marketplace knows of it and while it runs.
func TestMarketCallsInParallelKeepTheMissionBudget(t *testing.T) {
	f := newShop(t, 9*pagePrice)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	args := map[string]any{"service": "partner-co/summary"}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 150}), "open")
	buyer, lookups := f.h.MarketBuyer, 0
	f.h.MarketBuyer = func(ctx context.Context, acct state.Account, app string) (apidmarket.Buyer, error) {
		// The first lookup prices the call; the second follows its admission.
		if lookups++; lookups == 2 {
			f.call(t, "root", "market_call", "admitted-meanwhile", args)
		}
		return buyer(ctx, acct, app)
	}
	answer := f.answer
	f.answer = func(id string) {
		f.answer = answer
		f.call(t, "root", "market_call", "running-meanwhile", args)
		answer(id)
	}
	if text := f.call(t, "root", "market_call", "one", args); !strings.Contains(text, `"state":"succeeded"`) {
		t.Fatal(text)
	}
	if lookups < 4 || len(f.jobs) != 1 {
		t.Fatalf("%d jobs of $1.00 in a $1.50 budget, %d lookups", len(f.jobs), lookups)
	}
	f.balance(t, marketstore.Balance{Balance: 9 * pagePrice})
}

// A paid call counts against its mission even if its answer was not read.
func TestUnreadMarketCallCountsForTheMission(t *testing.T) {
	f := newShop(t, 9*pagePrice)
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	args := map[string]any{"service": "partner-co/summary"}
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 150}), "open")
	answer := f.answer
	f.answer = func(id string) {
		answer(id)
		f.sql(t, `ALTER TABLE market_calls RENAME TO market_calls_away`)
	}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "root"})
	inv := invocation(token, "root", "one", args)
	inv["operation"] = "gregale_market_call"
	if code := f.invokeAs(t, inv, &f.caller); code < 500 {
		t.Fatalf("an unread answer gave %d", code)
	}
	f.sql(t, `ALTER TABLE market_calls_away RENAME TO market_calls`)
	f.answer = answer
	f.call(t, "root", "market_call", "two", args)
	if len(f.jobs) != 1 {
		t.Fatal("the unread call left room for another")
	}
	if text := f.call(t, "root", "market_call", "one", args); !strings.Contains(text, `"state":"succeeded"`) || len(f.jobs) != 1 {
		t.Fatalf("%d jobs: %s", len(f.jobs), text)
	}
}

// A tool is described with its schema and price, and called by name.
func TestMarketToolOfAnMCPService(t *testing.T) {
	f := newShop(t, 0)
	p, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: "docs", Kind: market.KindMCP,
		Content: []byte(`{"title":"Docs","summary":"Reads.","path":"/mcp","tools":["read","long"],"data_statement":"None.","mcp_version":"` + api.MCPProtocolVersion + `",
			"tool_definitions":[{"name":"read","description":"Reads one","inputSchema":{"type":"object","required":["url"]}},
			{"name":"long","inputSchema":{"description":"` + strings.Repeat("b", 9000) + `"}}]}`),
		Price: market.Price{Model: market.PerCall, Millicents: 2 * pagePrice, Tools: map[string]int64{"read": pagePrice}}}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Subscribe(t.Context(), p.ListingID, callbackAccount, f.org, "", 5*pagePrice); err != nil {
		t.Fatal(err)
	}
	for tool, want := range map[string]string{"": `"tools":["read","long"]`, "read": `"most_per_call_millicents":100000,"enabled":true,"left_this_month_millicents":500000,"input_schema":{"type":"object","required":["url"]}`,
		"none": "no description of such a tool"} {
		if text := f.call(t, "worker", "market_search", "look-"+tool, map[string]any{"service": "partner-co/docs", "tool": tool}); !strings.Contains(text, want) {
			t.Fatalf("no %s in %s", want, text)
		}
	}
	// A long schema comes in parts that add up to it.
	var schema strings.Builder
	for i, offset := 0, 0; ; i++ {
		var part struct {
			Part string `json:"input_schema_part"`
			Next int    `json:"next_offset"`
		}
		text := f.call(t, "worker", "market_search", fmt.Sprintf("part-%d", i), map[string]any{"service": "partner-co/docs", "tool": "long", "offset": offset})
		if err := json.Unmarshal([]byte(text), &part); err != nil || part.Part == "" || i > 20 {
			t.Fatalf("part %d: %s", i, text)
		}
		schema.WriteString(part.Part)
		if offset = part.Next; offset == 0 {
			break
		}
	}
	if want := `{"description": "` + strings.Repeat("b", 9000) + `"}`; schema.String() != want && schema.String() != strings.Replace(want, ": ", ":", 1) {
		t.Fatalf("read a schema of %d bytes", schema.Len())
	}
	if text := f.call(t, "worker", "market_call", "unnamed", map[string]any{"service": "partner-co/docs"}); !strings.Contains(text, "as tool") {
		t.Fatal(text)
	}
	// The gateway has to report that it found the tool's result.
	plain := f.answer
	if got := f.reply(t, "market_call", "unread", map[string]any{"service": "partner-co/docs", "tool": "read"}); got.State != "failed" || got.Charged != 0 {
		t.Fatalf("charged for an answer no gateway read: %+v", got)
	}
	f.jobs = nil
	f.answer = func(id string) {
		if err := f.s.ReportJob(t.Context(), id, nil, true); err != nil {
			t.Error(err)
		}
		plain(id)
	}
	got := f.reply(t, "market_call", "one", map[string]any{"service": "partner-co/docs", "tool": "read", "input": map[string]any{"url": "u"}})
	if got.State != "succeeded" || got.Charged != pagePrice || len(f.jobs) != 1 || !strings.Contains(string(f.jobs[0].Payload), `"name":"read"`) {
		t.Fatalf("%+v, %d jobs", got, len(f.jobs))
	}
}

// Tools whose names do not fit one answer come in pages that lose none, and a
// name counts by characters, as it does when it is published.
func TestMarketToolNamesPage(t *testing.T) {
	f := newShop(t, 0)
	content := api.MarketServiceContent{Title: "Tools", Summary: "Many tools.", Path: "/mcp", DataStatement: strings.Repeat("d", 1900), MCPVersion: api.MCPProtocolVersion}
	for i := range 64 {
		content.Tools = append(content.Tools, fmt.Sprintf("%s_%02d", strings.Repeat("検", 60), i))
	}
	last := content.Tools[63]
	content.ToolDefinitions = []api.MarketTool{{Name: last, InputSchema: json.RawMessage(`{"type":"object"}`)}}
	raw, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.s.Publish(t.Context(), marketstore.Publication{AccountID: partnerAccount, App: "partner", Name: "tools", Kind: market.KindMCP,
		Content: raw, Price: market.Price{Model: market.PerCall, Millicents: pagePrice}}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for i, offset := 0, 0; ; i++ {
		var page struct {
			Tools []string `json:"tools"`
			Next  int      `json:"next_offset"`
		}
		text := f.call(t, "worker", "market_search", fmt.Sprintf("names-%d", i), map[string]any{"service": "partner-co/tools", "offset": offset})
		if err := json.Unmarshal([]byte(text), &page); err != nil || len(page.Tools) == 0 {
			t.Fatalf("page %d: %s", i, text)
		}
		seen = append(seen, page.Tools...)
		if offset = page.Next; offset == 0 {
			break
		}
	}
	if !slices.Equal(seen, content.Tools) {
		t.Fatalf("saw %d of 64 tools", len(seen))
	}
	if _, err := f.s.Subscribe(t.Context(), p.ListingID, callbackAccount, f.org, "", 5*pagePrice); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "market_search", "name", map[string]any{"service": "partner-co/tools", "tool": last}); !strings.Contains(text, `"input_schema":{"type"`) {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "market_call", "name-call", map[string]any{"service": "partner-co/tools", "tool": last}); len(f.jobs) != 1 {
		t.Fatal(text)
	}
}
