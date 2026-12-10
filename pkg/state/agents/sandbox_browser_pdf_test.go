// adr: 20261208072512 §1–§3 — a pdf action and a full-page screenshot are
// checked where every browser action is, a pdf action keeps its PDF's key
// and size as it ends, and the sweep finds it a retention after its session.
package agents_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestValidateSandboxActionPDFAndFullPage(t *testing.T) {
	for _, tc := range []struct {
		kind string
		a    agents.SandboxActionArgs
		want string
	}{
		{kind: "pdf"},
		{kind: "pdf", a: agents.SandboxActionArgs{PDF: &api.SandboxBrowserPDF{Path: "/workspace/out/invoice.pdf", Format: "A4",
			Margin: &api.SandboxBrowserPDFMargin{Top: "1cm"}, PageRanges: "1-3, 5"}}},
		{kind: "pdf", a: agents.SandboxActionArgs{Screenshot: true}, want: "takes no screenshot"},
		{kind: "pdf", a: agents.SandboxActionArgs{PDF: &api.SandboxBrowserPDF{Format: "B5"}}, want: "pdf.format"},
		{kind: "pdf", a: agents.SandboxActionArgs{PDF: &api.SandboxBrowserPDF{Path: "/tmp/x.pdf"}}, want: "pdf.path"},
		{kind: "pdf", a: agents.SandboxActionArgs{Dialog: &api.SandboxBrowserDialogAnswer{}}, want: "takes no dialog answer"},
		{kind: "snapshot", a: agents.SandboxActionArgs{PDF: &api.SandboxBrowserPDF{}}, want: "takes no pdf"},
		{kind: "snapshot", a: agents.SandboxActionArgs{Screenshot: true, FullPage: true}},
		{kind: "snapshot", a: agents.SandboxActionArgs{FullPage: true}, want: "goes with screenshot"},
		{kind: "network", a: agents.SandboxActionArgs{FullPage: true}, want: "takes no full_page"},
	} {
		got := agents.ValidateSandboxAction(tc.kind, tc.a, api.SandboxNetworkWeb, 30)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxAction(%s, %+v) = %q, want %q", tc.kind, tc.a, got, tc.want)
		}
	}
}

func TestSandboxPDFActionKeepsItsPDF(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	args := agents.SandboxActionArgs{MaxChars: 4000, PDF: &api.SandboxBrowserPDF{Path: "/workspace/invoice.pdf", Landscape: true}}
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "pdf", args, "pdf-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if a.Kind != "pdf" || a.Args.PDF == nil || *a.Args.PDF != *args.PDF {
		t.Fatalf("action = %+v", a)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim = %v, %v", found, err)
	}
	if ok, err := s.StartSandboxAction(ctx, a.ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	pdf := agents.SandboxPDF{Key: "sandbox-pdfs/" + account + "/" + sb.ID + "/" + a.ID + ".pdf", Bytes: 4321}
	code := 0
	if err := s.FinishSandboxAction(ctx, a.ID, "tok", &code, []byte(`{"path":"/workspace/invoice.pdf","bytes":4321}`),
		agents.SandboxActionKept{PDF: pdf}); err != nil {
		t.Fatal(err)
	}
	res, err := s.SandboxActionResult(ctx, account, sb.ID, a.Seq)
	if err != nil || res.PDF != pdf || res.Screenshot != (agents.SandboxScreenshot{}) {
		t.Fatalf("result = %+v, %v", res, err)
	}
	list, err := s.ListSandboxActions(ctx, account, sb.ID, 0, 10)
	if err != nil || len(list) != 1 || list[0].PDFBytes != pdf.Bytes {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if due, err := s.ExpiredSandboxPDFs(ctx, time.Hour, 10); err != nil || len(due) != 0 {
		t.Fatalf("a live session's PDF is due: %+v, %v", due, err)
	}
	if err := s.FinishSandbox(ctx, sb.ID, "tok", agents.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET closed_at = now() - interval '2 hours' WHERE id = $1`, sb.ID); err != nil {
		t.Fatal(err)
	}
	due, err := s.ExpiredSandboxPDFs(ctx, time.Hour, 10)
	if err != nil || len(due) != 1 || due[0].ActionID != a.ID || due[0].Key != pdf.Key {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if shots, err := s.ExpiredSandboxScreenshots(ctx, time.Hour, 10); err != nil || len(shots) != 0 {
		t.Fatalf("a PDF is listed as a screenshot: %+v, %v", shots, err)
	}
	if err := s.ClearSandboxPDF(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if due, err := s.ExpiredSandboxPDFs(ctx, time.Hour, 10); err != nil || len(due) != 0 {
		t.Fatalf("a cleared PDF is due again: %+v, %v", due, err)
	}
}

// adr: 20261208072512 §3 — a session runs at most
// SandboxBrowserPDFsPerSessionMax pdf actions; other actions still run.
func TestSandboxPDFActionsHaveTheirOwnCap(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	limit := api.SandboxBrowserPDFsPerSessionMax
	for i := range limit {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "pdf", agents.SandboxActionArgs{}, fmt.Sprintf("pdf-%d", i), 100); err != nil {
			t.Fatalf("pdf %d: %v", i, err)
		}
	}
	_, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "pdf", agents.SandboxActionArgs{}, "pdf-over", 100)
	var full *agents.SandboxActionsFullError
	if !errors.As(err, &full) || !full.PDFs || full.Limit != limit {
		t.Fatalf("pdf past the cap = %v", err)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{}, "snap", 100); err != nil {
		t.Fatalf("a snapshot after the PDFs: %v", err)
	}
	th, err := s.BrowserSessionThread(ctx, account, sb.ID)
	if err != nil || th.PDFs != limit {
		t.Fatalf("thread = %+v, %v", th, err)
	}
}
