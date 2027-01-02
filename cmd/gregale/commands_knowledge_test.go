package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The SQL itself is tested on PostgreSQL by tests/data-api/knowledge-sql.test.mjs,
// which reads this file. Write it again with UPDATE_KNOWLEDGE_SQL=1.
func TestKnowledgeCreateRendersTheTestedMigration(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdKnowledge([]string{"create", "shop-data", "--embed-with", "tiny", "--dimensions", "3", "--print"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	golden := filepath.Join("..", "..", "tests", "data-api", "testdata", "knowledge.sql")
	if os.Getenv("UPDATE_KNOWLEDGE_SQL") != "" {
		if err := os.WriteFile(golden, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != string(want) {
		t.Fatal("the migration changed; run with UPDATE_KNOWLEDGE_SQL=1, then the SQL tests")
	}
	if strings.Contains(out.String(), "{{") {
		t.Fatal("unfilled placeholder")
	}
}

func TestKnowledgeCreateRefusesBadNames(t *testing.T) {
	main.ResetJSONOut(t)
	for _, args := range [][]string{
		{"--name", "Bad"}, {"--name", "a-b"}, {"--name", strings.Repeat("a", 25)}, {"--name", "gregale_x"},
		{"--tenant-claim", "a'b"}, {"--tenant-claim", "gregale_tenant"}, {"--embed-with", "unknown-model"}, {"--language", "x'y"},
		{"--setup"}, {"--database", "db"}, {"--issuer", "https://auth.example"},
	} {
		if code := main.CmdKnowledge(append([]string{"create", "shop-data", "--print"}, args...)); code == 0 {
			t.Errorf("accepted %v", args)
		}
	}
}

// A setup that data-api create would refuse writes no migration, and running
// the command again adds no second copy.
func TestKnowledgeCreateWritesOneMigration(t *testing.T) {
	main.ResetJSONOut(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"status":404,"code":"not_found","title":"not found"}`)
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fk_test")
	migrations := t.TempDir()
	sql := filepath.Join(migrations, "sql")
	if err := os.Mkdir(sql, 0o755); err != nil {
		t.Fatal(err)
	}
	files := func() int {
		entries, err := os.ReadDir(sql)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}
	out, restore := main.CaptureStdout(t)
	defer restore()
	create := []string{"create", "shop-data", "--migrations", migrations}
	for _, verifier := range [][]string{
		{"--issuer", "https://auth.example"},
		{"--issuer", "http://auth.example", "--jwks-url", "https://auth.example/jwks", "--audience", "shop"},
	} {
		if code := main.CmdKnowledge(append(append([]string{}, create...), append([]string{"--setup", "--database", "shop", "--yes"}, verifier...)...)); code == 0 || files() != 0 {
			t.Errorf("%v: exit %d, %d files", verifier, code, files())
		}
	}
	for range 2 {
		if code := main.CmdKnowledge(create); code != 0 || files() != 1 {
			t.Fatalf("exit %d, %d files", code, files())
		}
	}
	if !strings.Contains(out.String(), "--migrations "+migrations) {
		t.Errorf("the next steps lose the migration directory:\n%s", out.String())
	}
	if code := main.CmdKnowledge(append(create, "--name", "manuals")); code != 0 || files() != 2 {
		t.Fatalf("another knowledge base: exit %d, %d files", code, files())
	}
}

// A document that fits is not refused for how JSON escapes HTML.
func TestKnowledgeAddSendsHTMLUnescaped(t *testing.T) {
	main.ResetJSONOut(t)
	var base string
	var sent int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/apps/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "shop-data", "canonical_url": base})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		sent = len(raw)
		_, _ = io.WriteString(w, `{"id":"d1","state":"indexing"}`)
	}))
	defer srv.Close()
	base = srv.URL
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fk_test")
	t.Setenv("GREGALE_DATA_API_SERVER_KEY", "gdsk_test")
	file := filepath.Join(t.TempDir(), "table.md")
	if err := os.WriteFile(file, []byte(strings.Repeat("<td>a & b</td>\n", 27_000)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdKnowledge([]string{"add", "shop-data", file, "--tenant", "acme", "--readers", "everyone"}); code != 0 || sent < 27_000*15 {
		t.Fatalf("exit %d, sent %d bytes", code, sent)
	}
}

func TestKnowledgeAddAndSearch(t *testing.T) {
	main.ResetJSONOut(t)
	type call struct {
		path, auth, tenant, subject string
		body                        map[string]any
	}
	var calls []call
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/v1/apps/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"slug": "shop-data", "canonical_url": base})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		c := call{path: r.URL.Path, auth: r.Header.Get("Authorization"), tenant: r.Header.Get("X-Gregale-Tenant"), subject: r.Header.Get("X-Gregale-Subject")}
		_ = json.Unmarshal(raw, &c.body)
		calls = append(calls, c)
		if strings.HasSuffix(r.URL.Path, "_search") {
			_, _ = io.WriteString(w, `{"passages":[{"title":"Refunds","url":"https://x.example/r","heading":"Cards","locator":{"line_start":3,"line_end":4},"content":"Five\n \u001b]52;c;x\u0007days"}],"updating":true}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"d1","state":"indexing","chunks":1,"chunks_reused":0,"readers":["user:ann"],"same_id_elsewhere":[{"id":"d0","tenant":"globex"}]}`)
	}))
	defer srv.Close()
	base = srv.URL
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fk_test")
	file := filepath.Join(t.TempDir(), "refunds.md")
	if err := os.WriteFile(file, []byte("# Cards\n\nFive days\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	add := []string{"add", "shop-data", file, "--tenant", "acme", "--readers", "user:ann", "--id", "refunds"}
	t.Setenv("GREGALE_DATA_API_SERVER_KEY", "")
	if code := main.CmdKnowledge(add); code == 0 || len(calls) != 0 {
		t.Fatal("ran without a server key")
	}
	t.Setenv("GREGALE_DATA_API_SERVER_KEY", "gdsk_test")
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdKnowledge(add); code != 0 {
		t.Fatalf("add: exit %d", code)
	}
	if code := main.CmdKnowledge([]string{"search", "shop-data", "how long", "--tenant", "acme", "--subject", "ann"}); code != 0 {
		t.Fatalf("search: exit %d", code)
	}
	if len(calls) != 2 {
		t.Fatalf("calls: %+v", calls)
	}
	doc, _ := calls[0].body["document"].(map[string]any)
	chunks, _ := calls[0].body["chunks"].([]any)
	if calls[0].path != "/rest/v1/rpc/knowledge_put_document" || calls[0].auth != "Bearer gdsk_test" || calls[0].tenant != "" || calls[0].subject != "" ||
		doc["external_id"] != "refunds" || doc["tenant"] != "acme" || len(chunks) != 1 || chunks[0].(map[string]any)["heading"] != "Cards" {
		t.Fatalf("add sent %+v", calls[0])
	}
	if calls[1].path != "/rest/v1/rpc/knowledge_search" || calls[1].tenant != "acme" || calls[1].subject != "ann" {
		t.Fatalf("search sent %+v", calls[1])
	}
	for _, want := range []string{"1. Refunds › Cards (lines 3–4)", "https://x.example/r", "Five ]52;c;x days", "still being indexed", "also belongs to customer globex (d0)", "search drain shop-data"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Errorf("a document reached the terminal with control characters: %q", out.String())
	}
	for _, args := range [][]string{
		{"add", "shop-data", file, "--readers", "everyone"},
		{"add", "shop-data", file, "--tenant", "acme"},
		{"add", "shop-data", file, "--tenant", "acme", "--shared", "--readers", "everyone"},
		{"add", "shop-data", file, "--tenant", "acme", "--readers", "ann"},
		{"add", "shop-data", file, file, "--tenant", "acme", "--readers", "everyone", "--id", "x"},
		{"add", "shop-data", file + ".pdf", "--tenant", "acme", "--readers", "everyone"},
		{"search", "shop-data", "q", "--subject", "ann"},
		{"reader", "set", "shop-data", "not-an-id", "everyone"},
	} {
		if code := main.CmdKnowledge(args); code == 0 {
			t.Errorf("accepted %v", args)
		}
	}
	if len(calls) != 2 {
		t.Errorf("a refused command called the API: %+v", calls[2:])
	}
}
