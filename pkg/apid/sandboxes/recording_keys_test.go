// adr: 20261201081510 amendment 1 — a recording made while the switch is on
// has a key of its own; its segments are stored encrypted to it and served
// decrypted, and the key opens for no other recording.
package sandboxes_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func recordingKeys(t *testing.T) sandboxes.RecordingKeys {
	t.Helper()
	domain, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return sandboxes.RecordingKeys{Seal: true,
		Recipients: func() ([]*agekey.Recipient, error) { return []*agekey.Recipient{domain.Recipient()}, nil },
		Identities: func(context.Context) []*agekey.Identity { return []*agekey.Identity{domain} }}
}

// recordKey creates a recorded session and returns the key it was given.
func (f *fixture) recordKey(t *testing.T) *agentstore.BrowserRecordingKey {
	t.Helper()
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,"record":true}`); code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	return f.store.admitted.RecordKey
}

func (f *fixture) segment(n string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/recording/segments/"+n, nil)
	r.SetPathValue("id", "sbx")
	r.SetPathValue("n", n)
	w := httptest.NewRecorder()
	f.h.RecordingSegment(w, r, pro())
	return w
}

func TestRecordedSessionGetsItsOwnKey(t *testing.T) {
	f := newFixture(t)
	f.h.Browser, f.h.BrowserRecording = true, true
	if key := f.recordKey(t); key != nil {
		t.Fatalf("a key while the switch is off: %+v", key)
	}
	f.h.RecordingKeys = recordingKeys(t)
	first, second := f.recordKey(t), f.recordKey(t)
	if first == nil || second == nil || first.Recipient == second.Recipient {
		t.Fatalf("keys %+v, %+v; want one per recording", first, second)
	}
	if bytes.Contains(first.Sealed, []byte("AGE-SECRET-KEY")) {
		t.Fatal("the private key is stored in the clear")
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.RecordKey != nil {
		t.Fatalf("a session that does not record = %d, key %+v", code, f.store.admitted.RecordKey)
	}
	f.h.RecordingKeys.Recipients = func() ([]*agekey.Recipient, error) { return nil, errors.New("none staged") }
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","browser":true,"record":true}`, "",
		&p); code != http.StatusServiceUnavailable {
		t.Fatalf("without a recipient = %d %q; a recording that cannot be encrypted must not start", code, p.Code)
	}
}

func TestEncryptedRecordingIsServedDecrypted(t *testing.T) {
	f, seg := recordingFixture(t)
	f.h.RecordingKeys = recordingKeys(t)
	key, other := f.recordKey(t), f.recordKey(t)
	recipient, err := agekey.ParseRecipient(key.Recipient)
	if err != nil {
		t.Fatal(err)
	}
	// The recording's first segment is from a node that could not encrypt.
	at := agentstore.BrowserRecordingSegmentKey(account, "sbx", 2)
	if err := (crashcrypt.Sealer{Inner: f.h.Files, Recipient: recipient}).Put(context.Background(), at, bytes.NewReader(seg)); err != nil {
		t.Fatal(err)
	}
	f.store.recordingSegs["rec-1"] = append(f.store.recordingSegs["rec-1"], agentstore.BrowserRecordingSegmentInfo{N: 2,
		Bytes: int64(len(seg)), StartMS: 10_000, EndMS: 20_000, StorageKey: at, Sealed: true})
	rec := f.store.recordings["sbx"]
	rec.Key = key
	f.store.recordings["sbx"] = rec
	// Turning the switch off keeps keys already made working.
	f.h.RecordingKeys.Seal = false
	for _, n := range []string{"1", "2"} {
		if w := f.segment(n); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), seg) {
			t.Fatalf("segment %s = %d, %d bytes", n, w.Code, w.Body.Len())
		}
	}
	timeline := func() (gaps, events int) {
		var tl api.SandboxBrowserRecordingTimeline
		if code := f.call(t, f.h.RecordingTimeline, pro(), http.MethodGet, "", "", "sbx", &tl); code != http.StatusOK {
			t.Fatalf("timeline = %d", code)
		}
		for _, ev := range tl.Events {
			if ev.Type == "gap" {
				gaps++
			}
		}
		return gaps, len(tl.Events)
	}
	if gaps, events := timeline(); gaps != 0 || events != 6 {
		t.Fatalf("timeline has %d events, %d gaps", events, gaps)
	}
	// Another recording's key, or that key under this recipient, opens nothing.
	for _, wrong := range []*agentstore.BrowserRecordingKey{nil, other, {Recipient: key.Recipient, Sealed: other.Sealed}} {
		rec.Key = wrong
		f.store.recordings["sbx"] = rec
		if w := f.segment("2"); w.Code != http.StatusServiceUnavailable || bytes.Contains(w.Body.Bytes(), seg[:16]) {
			t.Fatalf("key %+v: segment = %d", wrong, w.Code)
		}
		if gaps, _ := timeline(); gaps != 1 {
			t.Fatalf("key %+v: %d gaps, want 1", wrong, gaps)
		}
	}
}
