package journeys

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type authorized string

func (a authorized) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", string(a))
	r.Header.Set("Gregale-Tenant", "tenant-1")
	return http.DefaultTransport.RoundTrip(r)
}

// TestHarnessBillingServer runs the journey's MCP server and calls it with
// the library outboundd calls servers with.
func TestHarnessBillingServer(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	_, port, _ := net.SplitHostPort(addr)
	cmd := exec.CommandContext(t.Context(), node, filepath.Join("testdata", "mcp-billing", "server.js"))
	cmd.Env = append(os.Environ(), "PORT="+port)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	eventually(t, "the server", 20*time.Second, 50*time.Millisecond, func() (bool, string) {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			return false, err.Error()
		}
		return conn.Close() == nil, ""
	})
	connect := func(credential string) (*mcp.ClientSession, error) {
		return mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(),
			&mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: authorized(credential)},
				MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	}
	if _, err := connect("Bearer wrong"); err == nil {
		t.Fatal("a wrong credential was accepted")
	}
	cs, err := connect(billingCredential)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 3 {
		t.Fatalf("tools %v, %v", list, err)
	}
	for _, call := range []struct{ tool, want string }{{"refund", "refunded 7"}, {"lookup_invoice", "invoice 7 tenant=tenant-1 run=none refunds=1 "}} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: call.tool, Arguments: map[string]any{"id": "7"}})
		if err != nil || res.IsError || !strings.HasPrefix(res.Content[0].(*mcp.TextContent).Text, call.want) {
			t.Fatalf("%s: %+v, %v", call.tool, res, err)
		}
	}
}
