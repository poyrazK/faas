// adr: 20261225220552
package edgecert_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgecert"
)

type previewStore struct {
	due    []edgecert.PreviewOrder
	stored map[string]edgecert.Certificate
	failed map[string]time.Time
	reason string
}

func (s *previewStore) ToOrder(context.Context, string, string, time.Time, int) ([]edgecert.PreviewOrder, error) {
	return s.due, nil
}
func (s *previewStore) PutPreview(_ context.Context, id string, c edgecert.Certificate) error {
	s.stored[id] = c
	return nil
}
func (s *previewStore) FailPreview(_ context.Context, id, _, reason string, next time.Time) error {
	s.failed[id], s.reason = next, reason
	return nil
}

func TestPreviewIssuer(t *testing.T) {
	ca, id := newFakeCA(t), newIdentity(t)
	ca.lifetime = 90 * 24 * time.Hour
	store := &previewStore{stored: map[string]edgecert.Certificate{}, failed: map[string]time.Time{},
		due: []edgecert.PreviewOrder{{DomainID: "d1", AccountID: "a", Domain: "preview.theirs.com"}}}
	now := time.Now()
	var names []string
	issuer := &edgecert.PreviewIssuer{ChallengeZone: "acme.gregale.dev", Recipient: id.Recipient(), CA: ca.CA(), Store: store,
		Orderer: func(name string) edgecert.Orderer { names = append(names, name); return ca },
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
	issuer.Step(t.Context())
	cert, ok := store.stored["d1"]
	if !ok || names[0] != "d1.acme.gregale.dev" || len(cert.Names) != 1 || cert.Names[0] != "*.preview.theirs.com" {
		t.Fatalf("stored %+v at %v (failed: %s)", cert, names, store.reason)
	}

	// The edge serves it for names one label below the domain, to loopback.
	served := &edgecert.PreviewCertificates{Identities: []*agekey.Identity{id}, Log: issuer.Log, Store: servedRows{{Domain: "preview.theirs.com",
		CA: cert.CA, SHA256: cert.SHA256, ChainPEM: cert.ChainPEM, KeySealed: cert.KeySealed}, {Domain: "new.theirs.com"}}}
	if err := served.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	get := func(name, peer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, edgecert.PreviewCertificatePath+"?server_name="+name, nil)
		r.RemoteAddr = peer
		w := httptest.NewRecorder()
		served.ServeHTTP(w, r)
		return w
	}
	w := get("3000-X.preview.theirs.com", "127.0.0.1:5000")
	pair, err := tls.X509KeyPair(w.Body.Bytes(), w.Body.Bytes())
	if w.Code != http.StatusOK || err != nil || len(pair.Certificate) != 2 {
		t.Fatalf("answer = %d, %v", w.Code, err)
	}
	for _, name := range []string{"preview.theirs.com", "a.b.preview.theirs.com", "x.new.theirs.com", "x.other.com", ""} {
		if w := get(name, "[::1]:5000"); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Errorf("%q = %d with %d bytes, want 204", name, w.Code, w.Body.Len())
		}
	}
	if w := get("x.preview.theirs.com", "203.0.113.9:5000"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "KEY") {
		t.Fatalf("a remote peer = %d", w.Code)
	}
	if !served.Covers("x.new.theirs.com") || served.Covers("new.theirs.com") || served.Covers("x.other.com") {
		t.Fatal("Covers is wrong")
	}
	// A key sealed for the apps domains never opens as a preview key.
	apps, err := edgecert.Issue(t.Context(), newFakeCA(t), []string{"*.preview.theirs.com"}, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	wrong := &edgecert.PreviewCertificates{Identities: served.Identities, Log: issuer.Log, Store: servedRows{{Domain: "preview.theirs.com",
		CA: apps.CA, SHA256: apps.SHA256, ChainPEM: apps.ChainPEM, KeySealed: apps.KeySealed}}}
	served = wrong
	if err := wrong.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w := get("x.preview.theirs.com", "127.0.0.1:5000"); w.Code != http.StatusNoContent {
		t.Fatalf("a key of another namespace was served: %d", w.Code)
	}
}

type servedRows []edgecert.ServedPreview

func (s servedRows) ServedPreviews(context.Context) ([]edgecert.ServedPreview, error) { return s, nil }

// A failed order waits longer each time, and one account cannot spend the
// fleet's hourly orders.
func TestPreviewIssuerRetriesAndBudgets(t *testing.T) {
	ca, id := newFakeCA(t), newIdentity(t)
	ca.fail = errors.New("CAA forbids issuance")
	now := time.Now()
	store := &previewStore{stored: map[string]edgecert.Certificate{}, failed: map[string]time.Time{},
		due: []edgecert.PreviewOrder{{DomainID: "d0", AccountID: "a", Domain: "p.theirs.com", Failures: 2}}}
	issuer := &edgecert.PreviewIssuer{ChallengeZone: "acme.gregale.dev", Recipient: id.Recipient(), CA: ca.CA(), Store: store,
		Orderer: func(string) edgecert.Orderer { return ca }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }}
	issuer.Step(t.Context())
	if got := store.failed["d0"].Sub(now); got != 4*time.Hour || !strings.Contains(store.reason, "CAA forbids issuance") {
		t.Fatalf("third failure waits %s (%q), want 4h", got, store.reason)
	}
	store.due = nil
	for i := range 10 {
		store.due = append(store.due, edgecert.PreviewOrder{DomainID: "a" + strconv.Itoa(i), AccountID: "a", Domain: "p.theirs.com"})
	}
	for i := range 30 {
		store.due = append(store.due, edgecert.PreviewOrder{DomainID: "b" + strconv.Itoa(i), AccountID: strconv.Itoa(i), Domain: "p.theirs.com"})
	}
	issuer.Step(t.Context())
	own := 0
	for id := range store.failed {
		if strings.HasPrefix(id, "a") {
			own++
		}
	}
	if own != api.SandboxPreviewCertAccountOrdersPerHour-1 || ca.orders != api.SandboxPreviewCertOrdersPerHour {
		t.Fatalf("account ordered %d more, fleet %d", own, ca.orders)
	}
	now = now.Add(time.Hour)
	issuer.Step(t.Context())
	if ca.orders != 2*api.SandboxPreviewCertOrdersPerHour {
		t.Fatalf("an hour later the fleet ordered %d in all", ca.orders)
	}
}
