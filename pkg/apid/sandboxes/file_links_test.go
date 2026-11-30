// adr: 20261027090013 amendment "file links" — a live session's file link
// names one workspace path and one direction, lasts SandboxFileLinkDefaultSec
// unless asked otherwise (at most SandboxFileLinkMaxSec), and its URL routes
// to files:download or files:upload; paths outside the workspace, unknown
// directions and ended sessions are refused.
package sandboxes_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateFileLink(t *testing.T) {
	f := newFixture(t)
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	var link api.SandboxFileLink
	code := f.call(t, f.h.CreateFileLink, pro(), http.MethodPost, "/v1/sandboxes/"+sb.ID+"/file-links",
		`{"path":"/workspace/out/report.pdf"}`, sb.ID, &link)
	if code != http.StatusCreated || link.Op != api.SandboxFileLinkRead || link.Path != "out/report.pdf" ||
		!link.ExpiresAt.Equal(f.now.Add(time.Duration(api.SandboxFileLinkDefaultSec)*time.Second)) {
		t.Fatalf("read link = %d %+v", code, link)
	}
	u, err := url.Parse(link.URL)
	if err != nil || u.Path != "/v1/sandboxes/"+sb.ID+"/files:download" {
		t.Fatalf("url %q: %v", link.URL, err)
	}
	c, err := f.signer.VerifyFile(u.Query().Get(api.SandboxFileLinkTokenParam), f.now)
	if err != nil || c.SandboxID != sb.ID || c.AccountID != account || c.Path != "out/report.pdf" || c.Write {
		t.Fatalf("claims %+v, %v", c, err)
	}
	code = f.call(t, f.h.CreateFileLink, pro(), http.MethodPost, "", `{"path":"data/in.csv","op":"write","expires_in_s":60}`, sb.ID, &link)
	if code != http.StatusCreated || !strings.Contains(link.URL, "/files:upload?") || !link.ExpiresAt.Equal(f.now.Add(time.Minute)) {
		t.Fatalf("write link = %d %+v", code, link)
	}
	if f.audits[len(f.audits)-1] != "sandbox.file_link.created" {
		t.Fatalf("audits %v", f.audits)
	}
}

func TestCreateFileLinkRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		end  bool
		code int
	}{
		"outside the workspace": {body: `{"path":"/etc/passwd"}`, code: http.StatusBadRequest},
		"escapes the workspace": {body: `{"path":"../x"}`, code: http.StatusBadRequest},
		"the workspace itself":  {body: `{"path":"/workspace"}`, code: http.StatusBadRequest},
		"no path":               {body: `{}`, code: http.StatusBadRequest},
		"long path":             {body: `{"path":"` + strings.Repeat("a", api.SandboxFileLinkMaxPathBytes+1) + `"}`, code: http.StatusBadRequest},
		"unknown op":            {body: `{"path":"a","op":"delete"}`, code: http.StatusBadRequest},
		// Under SandboxFileLinkMaxPathBytes, but each & is escaped to 6
		// bytes in the token: refused rather than a link that never works.
		"escaped path":    {body: `{"path":"` + strings.Repeat("&", 300) + `"}`, code: http.StatusBadRequest},
		"too long a life": {body: `{"path":"a","expires_in_s":86401}`, code: http.StatusBadRequest},
		"ended":           {body: `{"path":"a"}`, end: true, code: http.StatusConflict},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
			if tc.end {
				f.store.sessions[0].State = agentstore.SandboxClosed
			}
			var p api.Problem
			if code := f.call(t, f.h.CreateFileLink, pro(), http.MethodPost, "", tc.body, sb.ID, &p); code != tc.code {
				t.Fatalf("code = %d %+v", code, p)
			}
		})
	}
}
