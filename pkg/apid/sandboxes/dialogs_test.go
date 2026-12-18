// adr: 20261206152828 §2, §3 — dialogs goes with a browser session and is
// shown on reads; an action records its dialog answer, and only page action
// kinds take one.
package sandboxes_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestCreateStoresDialogs(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	sb, code := f.create(t, pro(), `{"preset":"codex","browser":true,"dialogs":"leave"}`)
	if code != http.StatusCreated || f.store.admitted.Dialogs != "leave" || sb.Dialogs != "leave" {
		t.Fatalf("create = %d admitted %q view %q", code, f.store.admitted.Dialogs, sb.Dialogs)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.Dialogs != "" {
		t.Fatalf("unset = %d admitted %q", code, f.store.admitted.Dialogs)
	}
	for _, body := range []string{`{"preset":"codex","dialogs":"accept"}`, `{"preset":"codex","browser":true,"dialogs":"auto"}`,
		`{"preset":"codex","browser":true,"dialogs":"yes"}`} {
		if _, code := f.create(t, pro(), body); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, code)
		}
	}
}

func TestCreateActionRecordsDialogAnswer(t *testing.T) {
	f := actionsFixture(t)
	w, _ := f.act(t, "sbx-web", `{"kind":"click","ref":4,"dialog":{"accept":true,"text":"Ada"}}`, "")
	if w.Code != http.StatusAccepted {
		t.Fatalf("click = %d %s", w.Code, w.Body)
	}
	if d := f.store.apiActions[0].args.Dialog; d == nil || !d.Accept || d.Text != "Ada" {
		t.Fatalf("recorded %+v", d)
	}
	for _, tc := range []struct{ name, body, detail string }{
		{"on a capture read", `{"kind":"console","dialog":{"accept":true}}`, "takes no dialog answer"},
		{"on mcp", `{"kind":"mcp","tool":"browser_snapshot","dialog":{"accept":true}}`, "takes no dialog answer"},
		{"text with dismiss", `{"kind":"snapshot","dialog":{"accept":false,"text":"x"}}`, "goes with dialog.accept"},
		{"text too long", `{"kind":"snapshot","dialog":{"accept":true,"text":"` + strings.Repeat("x", 1001) + `"}}`, "at most 1000"},
	} {
		w, _ := f.act(t, "sbx-web", tc.body, "")
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.detail) {
			t.Errorf("%s = %d %s, want 400 naming %q", tc.name, w.Code, w.Body, tc.detail)
		}
	}
}
