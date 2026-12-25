// adr: 20261223210000 §1 — a private port's preview token can carry a small
// JSON object about the account's own user; it is normalised to ASCII so a
// header can hold it, and never minted for a port it could not open.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewTokenCarriesUserData(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", `{"port":3000}`, nil); code != http.StatusCreated {
		t.Fatalf("expose = %d %+v", code, prob)
	}
	var got api.SandboxPreviewToken
	code, prob := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, "3000",
		`{"user_data": { "user": "Zoë 😀\u007f", "big": 12345678901234567890 }, "ttl_seconds": 60}`, &got)
	if code != http.StatusCreated {
		t.Fatalf("mint = %d %+v", code, prob)
	}
	claims, err := f.signer.VerifyPreview(got.Token, f.now)
	if err != nil || claims.Port != 3000 || claims.SandboxID != sb.ID || !claims.ExpiresAt.Equal(f.now.Add(time.Minute)) || !got.ExpiresAt.Equal(claims.ExpiresAt) {
		t.Fatalf("claims %+v, %v", claims, err)
	}
	if want := `{"user":"Zo\u00eb \ud83d\ude00\u007f","big":12345678901234567890}`; claims.UserData != want {
		t.Fatalf("user data %s, want %s", claims.UserData, want)
	}
	var back struct{ User string }
	if json.Unmarshal([]byte(claims.UserData), &back) != nil || back.User != "Zoë 😀\u007f" {
		t.Fatalf("user data reads back as %q", back.User)
	}
	u, err := url.Parse(got.OpenURL)
	if err != nil || u.Host != "3000-"+sb.ID+"."+previewDomain || u.Query().Get(api.SandboxPreviewTokenParam) != got.Token {
		t.Fatalf("open url %q, %v", got.OpenURL, err)
	}

	// The largest object still fits a token the gateway accepts, at the
	// worst escaping a token's own JSON adds.
	full := `{"a":"` + strings.Repeat(`\"`, (api.SandboxPreviewUserDataMaxBytes-8)/2) + `"}`
	if len(full) != api.SandboxPreviewUserDataMaxBytes {
		t.Fatalf("test object is %d bytes", len(full))
	}
	if code, prob := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, "3000", `{"user_data":`+full+`}`, &got); code != http.StatusCreated {
		t.Fatalf("largest user data = %d %+v", code, prob)
	}
	if claims, err := f.signer.VerifyPreview(got.Token, f.now); err != nil || claims.UserData != full {
		t.Fatalf("largest user data token (%d bytes): %v", len(got.Token), err)
	}
	// Neither do the characters Go's JSON encoder escapes for HTML.
	html := `{"a":"` + strings.Repeat("<&>", (api.SandboxPreviewUserDataMaxBytes-8)/3) + `"}`
	if code, prob := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, "3000", `{"user_data":`+html+`}`, &got); code != http.StatusCreated {
		t.Fatalf("HTML user data = %d %+v", code, prob)
	}
	if claims, err := f.signer.VerifyPreview(got.Token, f.now); err != nil || claims.UserData != html {
		t.Fatalf("HTML user data token (%d bytes): %v", len(got.Token), err)
	}
	// Without user data it is a plain preview token of the default life.
	if code, _ := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, "3000", `{}`, &got); code != http.StatusCreated {
		t.Fatalf("no user data = %d", code)
	}
	if claims, err := f.signer.VerifyPreview(got.Token, f.now); err != nil || claims.UserData != "" ||
		!claims.ExpiresAt.Equal(f.now.Add(api.SandboxPreviewTokenTTLSec*time.Second)) {
		t.Fatalf("plain token %+v, %v", claims, err)
	}
}

func TestPreviewTokenRefusals(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	for _, body := range []string{`{"port":3000}`, `{"port":8080,"visibility":"public"}`} {
		if code, prob := f.port(t, f.h.ExposePort, pro(), http.MethodPost, sb.ID, "", body, nil); code != http.StatusCreated {
			t.Fatalf("expose %s = %d %+v", body, code, prob)
		}
	}
	for name, tc := range map[string]struct {
		port, body string
		want       int
	}{
		"not exposed":         {"4000", `{}`, http.StatusNotFound},
		"public port":         {"8080", `{}`, http.StatusBadRequest},
		"browser live view":   {"9223", `{}`, http.StatusBadRequest},
		"not an object":       {"3000", `{"user_data":"u_1"}`, http.StatusBadRequest},
		"too much user data":  {"3000", `{"user_data":{"a":"` + strings.Repeat("x", api.SandboxPreviewUserDataMaxBytes) + `"}}`, http.StatusBadRequest},
		"grown by escaping":   {"3000", `{"user_data":{"a":"` + strings.Repeat("é", 100) + `"}}`, http.StatusBadRequest},
		"life past the limit": {"3000", `{"ttl_seconds":3601}`, http.StatusBadRequest},
		"negative life":       {"3000", `{"ttl_seconds":-1}`, http.StatusBadRequest},
	} {
		if code, prob := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, tc.port, tc.body, nil); code != tc.want {
			t.Errorf("%s = %d %+v, want %d", name, code, prob, tc.want)
		}
	}
	closing := f.now
	f.store.sessions[0].CloseRequestedAt = &closing
	if code, prob := f.port(t, f.h.CreatePreviewToken, pro(), http.MethodPost, sb.ID, "3000", `{}`, nil); code != http.StatusConflict {
		t.Fatalf("closing session = %d %+v", code, prob)
	}
}
