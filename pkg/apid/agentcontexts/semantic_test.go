package agentcontexts_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
	"github.com/onebox-faas/faas/pkg/outbound"
)

func TestHandlerSemanticSearch(t *testing.T) {
	st, pool := openStoreWithPool(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	base := srv.URL + "/v1/agent-context-packages/support"
	const openai, anthropic = "bbbbbbbb-0000-0000-0000-000000000001", "bbbbbbbb-0000-0000-0000-000000000002"
	if _, err := pool.Exec(t.Context(), `INSERT INTO outbound_integrations (id, account_id, name, ai_provider)
		VALUES ($1, $3, 'openai', 'openai'), ($2, $3, 'claude', 'anthropic')`, openai, anthropic, acctID); err != nil {
		t.Fatal(err)
	}
	if resp, body := do(t, "POST", base+"/versions", tgz(t, map[string]string{
		"knowledge/refunds.md": "Refunds take 30 days.\n", "knowledge/shipping.md": "We send parcels in two days.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	search := func(body string) api.AgentContextSearchResult {
		t.Helper()
		var out api.AgentContextSearchResult
		if resp, got := do(t, "POST", base+"/versions/live/search", strings.NewReader(body), &out); resp.StatusCode != http.StatusOK {
			t.Fatalf("search: %d %s", resp.StatusCode, got)
		}
		return out
	}
	if out := search(`{"query":"money back"}`); out.Mode != api.AgentContextSearchKeyword || len(out.Hits) != 0 || out.Indexing {
		t.Fatalf("a package without it: %+v", out)
	}
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"no integration":        {`{"model":"m"}`, http.StatusUnprocessableEntity},
		"no embeddings":         {`{"integration_id":"` + anthropic + `","model":"m"}`, http.StatusUnprocessableEntity},
		"not a model":           {`{"integration_id":"` + openai + `","model":"a b"}`, http.StatusBadRequest},
		"unknown search method": {"", http.StatusBadRequest},
	} {
		method, url, body := "PUT", base+"/semantic-search", tc.body
		if body == "" {
			method, url, body = "POST", base+"/versions/live/search", `{"query":"x","mode":"magic"}`
		}
		if resp, got := do(t, method, url, strings.NewReader(body), nil); resp.StatusCode != tc.want {
			t.Errorf("%s: %d %s, want %d", name, resp.StatusCode, got, tc.want)
		}
	}
	var s api.AgentContextSemanticSearch
	if resp, body := do(t, "PUT", base+"/semantic-search", strings.NewReader(`{"integration_id":"`+openai+`","model":"embedder"}`), &s); resp.StatusCode != http.StatusOK || s.Files != 2 || s.Indexed != 0 {
		t.Fatalf("enable: %d %s", resp.StatusCode, body)
	}

	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	// embed plays outboundd: money and refunds point one way, parcels another.
	embed := func(kind string) {
		job, ok, err := backend.ClaimAgentContextEmbeddings(t.Context(), kind, nil)
		if err != nil || !ok || job.AccountID != acctID || job.IntegrationID != openai || job.Model != "embedder" {
			t.Errorf("claim %s: %+v %v %v", kind, job, ok, err)
			return
		}
		var done []outbound.AgentContextEmbedding
		for _, text := range job.Texts {
			v := []float32{0, 1}
			if strings.Contains(text.Text, "Refunds") || strings.Contains(text.Text, "money") {
				v = []float32{1, 0}
			}
			done = append(done, outbound.AgentContextEmbedding{SHA256: text.SHA256, Dimensions: 2, Lines: []int32{1, 1}, Vectors: agentcontext.Quantize(v)})
		}
		if err := backend.FinishAgentContextEmbeddings(t.Context(), job, done); err != nil {
			t.Error(err)
		}
	}
	if _, ok, err := backend.ClaimAgentContextEmbeddings(t.Context(), outbound.AgentContextEmbedFile, []string{acctID}); ok || err != nil {
		t.Fatalf("a busy account's files were claimed: %v %v", ok, err)
	}
	embed(outbound.AgentContextEmbedFile)
	if _, ok, err := backend.ClaimAgentContextEmbeddings(t.Context(), outbound.AgentContextEmbedFile, nil); ok || err != nil {
		t.Fatalf("a second claim: %v %v", ok, err)
	}
	if resp, body := do(t, "GET", base+"/semantic-search", nil, &s); resp.StatusCode != http.StatusOK || s.Indexed != 2 {
		t.Fatalf("status: %d %s", resp.StatusCode, body)
	}
	answered := make(chan struct{})
	go func() { // The query arrives while the search waits.
		defer close(answered)
		for range 100 {
			var n int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_context_embeddings WHERE kind = 'query'`).Scan(&n); err != nil || n > 0 {
				embed(outbound.AgentContextEmbedQuery)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	out := search(`{"query":"money back"}`)
	<-answered
	if out.Mode != api.AgentContextSearchHybrid || out.Indexing || len(out.Hits) != 2 || out.Hits[0].Path != "knowledge/refunds.md" ||
		out.Hits[0].Similarity < 0.99 || out.Hits[0].Text != "Refunds take 30 days." {
		t.Fatalf("hybrid: %+v", out)
	}
	var kept string
	if err := pool.QueryRow(t.Context(), `SELECT query FROM agent_context_embeddings WHERE kind = 'query'`).Scan(&kept); err != nil || kept != "" {
		t.Fatalf("the query's text is kept: %q %v", kept, err)
	}
	if out := search(`{"query":"money  back"}`); out.Mode != api.AgentContextSearchHybrid { // from the stored vector
		t.Fatalf("again: %+v", out)
	}
	// A search locks no vector that it only reads.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM agent_context_embeddings FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if out := search(`{"query":"money back"}`); out.Mode != api.AgentContextSearchHybrid || time.Since(began) > 2*time.Second {
		t.Fatalf("while the vectors are locked: %+v after %s", out, time.Since(began))
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := search(`{"query":"money back","mode":"keyword"}`); out.Mode != api.AgentContextSearchKeyword || len(out.Hits) != 0 {
		t.Fatalf("keyword only: %+v", out)
	}
	// A query nobody embeds falls back, and a failed one is not waited for.
	if out := search(`{"query":"parcels"}`); out.Mode != api.AgentContextSearchKeyword || len(out.Hits) != 1 {
		t.Fatalf("no answer in time: %+v", out)
	}
	job, _, err := backend.ClaimAgentContextEmbeddings(t.Context(), outbound.AgentContextEmbedQuery, nil)
	if err != nil || len(job.Texts) != 1 || job.Texts[0].Text != "parcels" {
		t.Fatalf("claim: %+v %v", job, err)
	}
	if err := backend.FailAgentContextEmbeddings(t.Context(), job, "code", true); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if out := search(`{"query":"parcels"}`); out.Mode != api.AgentContextSearchKeyword || time.Since(started) > 2*time.Second {
		t.Fatalf("after a failure: %+v in %s", out, time.Since(started))
	}
	if n, err := st.SweepEmbeddings(t.Context(), time.Now().AddDate(0, 0, 10), 100); err != nil || n != 2 {
		t.Fatalf("sweep removed %d, %v; want the two queries", n, err)
	}
	if resp, _ := do(t, "DELETE", base+"/semantic-search", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("disable: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", base+"/semantic-search", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status when off: %d", resp.StatusCode)
	}
}

func TestEmbeddingRetries(t *testing.T) {
	st, pool := openStoreWithPool(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	const openai = "bbbbbbbb-0000-0000-0000-000000000001"
	if _, err := pool.Exec(t.Context(), `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai')`, openai, acctID); err != nil {
		t.Fatal(err)
	}
	base := srv.URL + "/v1/agent-context-packages/support"
	do(t, "POST", base+"/versions", tgz(t, map[string]string{"knowledge/a.md": "a\n", "knowledge/b.md": "b\n"}), nil)
	enable := func() (s api.AgentContextSemanticSearch) {
		do(t, "PUT", base+"/semantic-search", strings.NewReader(`{"integration_id":"`+openai+`","model":"embedder"}`), &s)
		return s
	}
	enable()
	backend, err := outbound.NewPostgresBackend(pool)
	if err != nil {
		t.Fatal(err)
	}
	for try, want := range []int{2, 1, 1, 1, 1} { // together once, then alone
		job, ok, err := backend.ClaimAgentContextEmbeddings(t.Context(), outbound.AgentContextEmbedFile, nil)
		if err != nil || !ok || len(job.Texts) != want {
			t.Fatalf("try %d claimed %d, %v; want %d", try, len(job.Texts), err, want)
		}
		if err := backend.FailAgentContextEmbeddings(t.Context(), job, "agent_context_embedding_call_failed", false); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE agent_context_embeddings SET claimed_until = now() - interval '1 second' WHERE state = 'pending'`); err != nil {
			t.Fatal(err)
		}
	}
	// Texts given back were not tried.
	if _, err := pool.Exec(t.Context(), `UPDATE agent_context_embeddings SET state = 'pending', attempts = 0, claimed_until = NULL`); err != nil {
		t.Fatal(err)
	}
	job, _, err := backend.ClaimAgentContextEmbeddings(t.Context(), outbound.AgentContextEmbedFile, nil)
	if err != nil || len(job.Texts) != 2 {
		t.Fatalf("claim: %+v %v", job, err)
	}
	if err := backend.ReleaseAgentContextEmbeddings(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	var waiting int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_context_embeddings WHERE state = 'pending' AND attempts = 0 AND claimed_until > now()`).Scan(&waiting); err != nil || waiting != 2 {
		t.Fatalf("%d texts wait untried, %v", waiting, err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE agent_context_embeddings SET state = 'failed', error_code = 'agent_context_embedding_call_failed', claimed_until = NULL`); err != nil {
		t.Fatal(err)
	}
	var s api.AgentContextSemanticSearch
	if do(t, "GET", base+"/semantic-search", nil, &s); s.Failed != 2 || s.ErrorCode != "agent_context_embedding_call_failed" {
		t.Fatalf("status %+v", s)
	}
	if s := enable(); s.Failed != 0 {
		t.Fatalf("enabling again did not ask again: %+v", s)
	}
}
