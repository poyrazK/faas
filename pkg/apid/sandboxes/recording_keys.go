package sandboxes

// Recording keys (ADR-20261201081510 amendment 1): each recorded session
// gets an age key of its own at create. The private half is stored sealed to
// the account domain, which only apid opens; the node that records is given
// the public half, so it writes segments it cannot read back.

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/secretbox"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// recordingKeyPlainMax bounds a recording key's private half, an age
// identity string.
const recordingKeyPlainMax = 256

// RecordingKeys makes and opens recording keys.
type RecordingKeys struct {
	// Seal is FAAS_SANDBOX_BROWSER_RECORDING_SEALED: new recordings get a
	// key, once every apid reads encrypted segments. Off, keys already made
	// still open.
	Seal bool
	// Recipients and Identities are the account seal domain's.
	Recipients func() ([]*agekey.Recipient, error)
	Identities func(ctx context.Context) []*agekey.Identity
}

// recordingKeyNamespace binds a sealed key to its account and its own
// public half, so a key copied to another row does not open.
func recordingKeyNamespace(accountID, recipient string) string {
	return "browser_recording:" + accountID + ":" + recipient
}

func (k RecordingKeys) newKey(accountID string) (*agentstore.BrowserRecordingKey, error) {
	if k.Recipients == nil {
		return nil, errors.New("recording key: no account recipients")
	}
	to, err := k.Recipients()
	if err != nil {
		return nil, fmt.Errorf("recording key: %w", err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		return nil, fmt.Errorf("recording key: %w", err)
	}
	recipient := identity.Recipient().String()
	sealed, err := secretbox.SealBytesTo(to, recordingKeyNamespace(accountID, recipient), []byte(identity.String()), recordingKeyPlainMax)
	if err != nil {
		return nil, fmt.Errorf("seal recording key: %w", err)
	}
	return &agentstore.BrowserRecordingKey{Recipient: recipient, Sealed: sealed}, nil
}

func (k RecordingKeys) open(ctx context.Context, accountID string, key *agentstore.BrowserRecordingKey) (*agekey.Identity, error) {
	if key == nil || k.Identities == nil {
		return nil, errors.New("recording key: none to open the segment with")
	}
	namespace, raw, err := secretbox.OpenBytesMulti(k.Identities(ctx), key.Sealed)
	if err != nil {
		return nil, fmt.Errorf("open recording key: %w", err)
	}
	defer clear(raw)
	if namespace != recordingKeyNamespace(accountID, key.Recipient) {
		return nil, errors.New("recording key: sealed for another recording")
	}
	identity, err := agekey.ParseIdentity(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse recording key: %w", err)
	}
	return identity, nil
}

// recordingReader reads one recording's segments, opening its key once.
type recordingReader struct {
	h         *Handler
	accountID string
	key       *agentstore.BrowserRecordingKey
	identity  *agekey.Identity
}

// open returns a segment's archive, decrypted when it is stored encrypted.
func (r *recordingReader) open(ctx context.Context, g agentstore.BrowserRecordingSegmentInfo) (io.ReadCloser, error) {
	if !g.Sealed {
		return r.h.Files.Get(ctx, g.StorageKey)
	}
	if r.identity == nil {
		identity, err := r.h.RecordingKeys.open(ctx, r.accountID, r.key)
		if err != nil {
			return nil, err
		}
		r.identity = identity
	}
	return crashcrypt.Backend{Inner: r.h.Files, Identity: r.identity}.Get(ctx, g.StorageKey)
}

// applyRecordingKey gives a session that records its key.
func (h *Handler) applyRecordingKey(a *agentstore.SandboxAdmission) *api.Problem {
	if !a.Record || !h.RecordingKeys.Seal {
		return nil
	}
	key, err := h.RecordingKeys.newKey(a.AccountID)
	if err != nil {
		if h.Log != nil {
			h.Log.Error("sandboxes: make recording key", "err", err)
		}
		return api.ErrCapacity("the recording could not be encrypted; retry")
	}
	a.RecordKey = key
	return nil
}
