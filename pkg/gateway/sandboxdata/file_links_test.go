// adr: 20261027090013 amendment "file links" — a read link downloads its one
// file as an attachment and a write link uploads it (raw or as a multipart
// form's file), each asking apid where the session runs; a link for another
// session, direction or key, or an expired one, answers like an absent
// route, and the path in the query is ignored for the link's own.
package sandboxdata_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

func (f fixture) link(t *testing.T, path string, write bool, signer ...*sandboxtoken.Issuer) string {
	t.Helper()
	s := f.signer
	if len(signer) > 0 {
		s = signer[0]
	}
	tok, err := s.SignFile(sandboxtoken.FileClaims{SandboxID: "sbx-1", AccountID: "acct-1", Path: path, Write: write,
		IssuedAt: testNow.Add(-time.Minute), ExpiresAt: testNow.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return url.QueryEscape(tok)
}

func TestFileLinkDownloadsAndUploads(t *testing.T) {
	res := &fakeResumer{pending: 1}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	f.vmmd.files["out/report.txt"] = []byte("report")

	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:download?path=other&gregale_file_token="+f.link(t, "out/report.txt", false), "", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "report" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename=report.txt` {
		t.Fatalf("download = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}

	rec = f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files:upload?gregale_file_token="+f.link(t, "in/a.csv", true), "", strings.NewReader("a,b"))
	if rec.Code != http.StatusOK || string(f.vmmd.files["in/a.csv"]) != "a,b" {
		t.Fatalf("raw upload = %d %s", rec.Code, rec.Body)
	}

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("note", "ignored")
	fw, _ := mw.CreateFormFile("file", "b.csv")
	_, _ = fw.Write([]byte("c,d"))
	_ = mw.Close()
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:upload?gregale_file_token="+f.link(t, "in/b.csv", true), "", &form,
		"Content-Type", mw.FormDataContentType())
	if rec.Code != http.StatusOK || string(f.vmmd.files["in/b.csv"]) != "c,d" {
		t.Fatalf("form upload = %d %s", rec.Code, rec.Body)
	}
}

func TestFileLinkRefusals(t *testing.T) {
	res := &fakeResumer{}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	expired, _ := f.signer.SignFile(sandboxtoken.FileClaims{SandboxID: "sbx-1", AccountID: "acct-1", Path: "a", IssuedAt: testNow.Add(-2 * time.Hour),
		ExpiresAt: testNow.Add(-time.Hour)})
	for name, target := range map[string]string{
		"no token":        "/v1/sandboxes/sbx-1/files:download",
		"write link":      "/v1/sandboxes/sbx-1/files:download?gregale_file_token=" + f.link(t, "a", true),
		"another session": "/v1/sandboxes/sbx-2/files:download?gregale_file_token=" + f.link(t, "a", false),
		"another key":     "/v1/sandboxes/sbx-1/files:download?gregale_file_token=" + f.link(t, "a", false, newSigner(t, "b")),
		"expired":         "/v1/sandboxes/sbx-1/files:download?gregale_file_token=" + url.QueryEscape(expired),
		"session token":   "/v1/sandboxes/sbx-1/files:download?gregale_file_token=" + url.QueryEscape(f.token(t, placed())),
	} {
		if rec := f.do(t, http.MethodGet, target, "", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if rec := f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files:upload?gregale_file_token="+f.link(t, "a", false), "", strings.NewReader("x")); rec.Code != http.StatusNotFound {
		t.Fatalf("read link uploaded: %d", rec.Code)
	}
	if asked := res.asked(); len(asked) != 0 {
		t.Fatalf("apid asked for refused links: %d", len(asked))
	}

	// An ended session's link is 404; a gateway without apid cannot serve links.
	gone := newFixture(t, withResumer(&fakeResumer{err: sandboxdata.ErrResumeGone}))
	if rec := gone.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:download?gregale_file_token="+gone.link(t, "a", false), "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("ended = %d", rec.Code)
	}
	bare := newFixture(t)
	if rec := bare.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:download?gregale_file_token="+bare.link(t, "a", false), "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without apid = %d", rec.Code)
	}
}

// A link whose session apid cannot place (restarting, or an older apid
// mid-deploy) answers a retryable 503 that names the link, not the 409 that
// tells a token holder to read the session again: a link holder has none.
func TestFileLinkWhenApidFailsIsRetryable(t *testing.T) {
	f := newFixture(t, withResumer(&fakeResumer{err: sandboxdata.ErrResumeUnavailable}))
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:download?gregale_file_token="+f.link(t, "out/report.txt", false), "", nil)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "1" ||
		!strings.Contains(rec.Body.String(), "retry the link") || strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("link = %d Retry-After %q: %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
	}
}
