package customeremail

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/internalmail"
)

// adr: 20261209094951

const testToken = "tenant-token-for-tests-at-least-32-bytes"

func fakeMaild(t *testing.T, h http.Handler) *Client {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "m.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return New(socket, testToken)
}

func TestAccountIDRoundTrip(t *testing.T) {
	id := "0123abcd-4567-89ef-0123-456789abcdef"
	ns, err := Namespace(id)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := AccountID(ns); !ok || got != id {
		t.Fatal(got, ok)
	}
	if _, ok := AccountID("t-short"); ok {
		t.Fatal("invalid namespace accepted")
	}
}

// The notifier emails each warned or paused owner once per revision and
// marks the revision notified in maild; an owner without an address is
// marked without mail.
func TestNotifierEmailsOwnersAndMarksRevisions(t *testing.T) {
	warned := internalmail.TenantStanding{Namespace: "t-0123abcd456789ef0123456789abcdef", State: "warned", Reason: "bounce_rate", Samples: 1000, Bounces: 45, Revision: 1}
	paused := internalmail.TenantStanding{Namespace: "t-11111111111111111111111111111111", State: "paused", Reason: "complaint_rate", Samples: 1000, Complaints: 4, Revision: 3}
	orphan := internalmail.TenantStanding{Namespace: "t-22222222222222222222222222222222", State: "warned", Reason: "bounce_rate", Revision: 1}
	var mu sync.Mutex
	marked := map[string]int64{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+internalmail.TenantStandingsPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []internalmail.TenantStanding{warned, paused, orphan}})
	})
	mux.HandleFunc("POST "+internalmail.TenantPath+"/{ns}/standing/notified", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Revision int64 }
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		marked[r.PathValue("ns")] = in.Revision
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"notified"}`))
	})
	type sent struct{ to, subject, body, key string }
	var mails []sent
	n := Notifier{
		Client: fakeMaild(t, mux),
		OwnerEmail: func(_ context.Context, id string) (string, error) {
			switch id {
			case "0123abcd-4567-89ef-0123-456789abcdef":
				return "owner@example.com", nil
			case "11111111-1111-1111-1111-111111111111":
				return "paused@example.com", nil
			}
			return "", nil
		},
		Send: func(_ context.Context, to, subject, body, key string) error {
			mails = append(mails, sent{to, subject, body, key})
			return nil
		},
	}
	count, err := n.RunOnce(t.Context())
	if err != nil || count != 2 || len(mails) != 2 {
		t.Fatal(count, err, mails)
	}
	if mails[0].to != "owner@example.com" || !strings.Contains(mails[0].subject, "bounces") || !strings.Contains(mails[0].body, "45 of your last 1000") ||
		mails[0].key != "customer_email_standing:"+warned.Namespace+":warned:1" {
		t.Fatalf("warned notice %+v", mails[0])
	}
	if !strings.Contains(mails[1].subject, "paused") || !strings.Contains(mails[1].body, "spam complaints: 4 of your last 1000") {
		t.Fatalf("paused notice %+v", mails[1])
	}
	if marked[warned.Namespace] != 1 || marked[paused.Namespace] != 3 || marked[orphan.Namespace] != 1 {
		t.Fatal("revisions not marked", marked)
	}
}
