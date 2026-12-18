package mailoutbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	q "github.com/onebox-faas/faas/pkg/apid/mailoutbox/sqlc"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// Secret rotation digests (ADR-20261205144951 §5). Once a week the digest
// sweep sends each owner's recipients the keys that are overdue or due soon;
// this queues one recipient's email in the same transaction that records the
// digest for that owner, recipient and week, so it is mailed at most once.

const SecretRotationDueTemplate = "secret_rotation_due"

// SecretRotationDueNotice is one digest, as apid passes it. OwnerAccountID
// owns the secrets (a personal account or an organization's resource
// account); the email goes to the recipient account.
type SecretRotationDueNotice struct {
	OwnerAccountID string
	WeekStart      time.Time
	Digest         mail.SecretRotationDueDigest
	RecordedAt     time.Time
}

type secretRotationDuePayload struct {
	Org        string                       `json:"org,omitempty"`
	Overdue    int                          `json:"overdue"`
	DueSoon    int                          `json:"due_soon"`
	Items      []mail.SecretRotationDueItem `json:"items"`
	RecordedAt time.Time                    `json:"recorded_at"`
}

func (p secretRotationDuePayload) digest() mail.SecretRotationDueDigest {
	return mail.SecretRotationDueDigest{Org: p.Org, Overdue: p.Overdue, DueSoon: p.DueSoon, Items: p.Items}
}

// fit drops the last items until the payload fits its sealed size; the
// email then counts them in its "and N more" line.
func (p *secretRotationDuePayload) fit() {
	for len(p.Items) > 1 {
		plain, err := json.Marshal(p)
		if err != nil || len(plain) <= api.InternalMailSecretRotationDueMaxBytes {
			return
		}
		p.Items = p.Items[:len(p.Items)-1]
	}
}

// secretRotationDueExpiry is when a digest stops being useful: two days
// after it was recorded.
func secretRotationDueExpiry(p secretRotationDuePayload) time.Time {
	return p.RecordedAt.Add(api.InternalMailSecretRotationDueTTL).UTC()
}

func (s *Service) secretRotationDueEnabled() bool {
	return s.Enabled() && s.secretRotationDue != nil && s.secretRotationDue.enabled != nil && s.secretRotationDue.enabled()
}

// ConfigureSecretRotationDue reads only its own gate when disabled.
// It shares apid's credential readers, never maild's payload keys.
func (s *Service) ConfigureSecretRotationDue(ctx context.Context, getenv func(string) string) error {
	if getenv(internalmail.SecretRotationDueOutboxEnableEnv) != "1" {
		return nil
	}
	if !s.Enabled() || s.transport == nil {
		return errors.New("secret rotation due outbox requires the configured producer outbox")
	}
	if err := s.queries.SecretRotationDueSchemaReady(ctx, s.pool); err != nil {
		return errors.New("secret rotation due outbox schema unavailable")
	}
	ready, err := s.queries.SecretRotationDueReady(ctx, s.pool)
	if err != nil || !ready {
		return errors.New("secret rotation due outbox constraint unavailable")
	}
	keyID, writer, readers, err := credentialReaders(getenv)
	if err != nil {
		return errors.New("secret rotation due outbox encryption identities unavailable")
	}
	keys, err := s.queries.SecretRotationDueKeyReferences(ctx, s.pool, q.SecretRotationDueKeyReferencesParams{Namespace: s.namespace, ProducerID: s.producer})
	if err != nil {
		return errors.New("secret rotation due outbox schema unavailable")
	}
	for _, key := range keys {
		if readers[key] == nil {
			return errors.New("secret rotation due outbox is missing a pending payload's reader identity")
		}
	}
	on := func() bool { return s.Enabled() && internalmail.SecretRotationDueOutboxEnabled(getenv) }
	if !on() {
		return internalmail.ErrDisabled
	}
	s.secretRotationDue = &credentialConfig{keyID: keyID, writer: writer, readers: readers,
		sender: s.transport.WithScheduling(on).WithOutbox(on).WithSecretRotationDueOutbox(on), enabled: on}
	return nil
}

// NoticeSecretRotationDue queues one digest email to recipientAccountID. It
// does nothing for a digest past its email's lifetime, for a recipient that
// is gone, inactive or being deleted, or for a digest already mailed to that
// recipient for the owner and week.
func (s *Service) NoticeSecretRotationDue(ctx context.Context, recipientAccountID string, notice SecretRotationDueNotice) error {
	if !s.secretRotationDueEnabled() {
		return internalmail.ErrDisabled
	}
	payload := secretRotationDuePayload{Org: notice.Digest.Org, Overdue: notice.Digest.Overdue, DueSoon: notice.Digest.DueSoon,
		Items: notice.Digest.Items, RecordedAt: notice.RecordedAt.UTC()}
	payload.fit()
	if _, _, ok := mail.SecretRotationDueBodyV1("", payload.digest()); !ok || payload.RecordedAt.IsZero() {
		return internalmail.ErrInvalid
	}
	if !secretRotationDueExpiry(payload).After(time.Now()) {
		return nil
	}
	if !validID(recipientAccountID) || !validID(notice.OwnerAccountID) || notice.WeekStart.IsZero() {
		return internalmail.ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)
	if err := s.queries.LockAdmission(ctx, tx, s.namespace); err != nil {
		return err
	}
	account, err := s.queries.LockManagedPostgresCapAccount(ctx, tx, pgID(recipientAccountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !quotaWarningAccountAvailable(account.Status) || account.DeletionRequestedAt.Valid {
		return nil
	}
	recovery, err := s.recovery(ctx, tx)
	if err != nil {
		return err
	}
	if recovery.Held {
		return internalmail.ErrRecoveryHeld
	}
	recorded, err := s.queries.RecordSecretRotationDigest(ctx, tx, q.RecordSecretRotationDigestParams{
		OwnerAccountID: pgID(notice.OwnerAccountID), RecipientAccountID: account.ID,
		WeekStart: pgtype.Date{Time: notice.WeekStart.UTC(), Valid: true}})
	if err != nil || recorded != 1 {
		return err // already mailed this week: nothing to queue
	}
	if _, err := s.saveSecretRotationDue(ctx, tx, account, recovery.RecoveryID, payload); err != nil {
		return err
	}
	if !s.secretRotationDueEnabled() {
		return internalmail.ErrDisabled
	}
	return tx.Commit(ctx)
}

func (s *Service) saveSecretRotationDue(ctx context.Context, tx pgx.Tx, account q.LockManagedPostgresCapAccountRow, recovery pgtype.UUID, payload secretRotationDuePayload) (q.PlatformMailProducerOutbox, error) {
	address, err := internalmail.NormalizeSuppressionAddress(account.Email)
	if err != nil {
		return q.PlatformMailProducerOutbox{}, internalmail.ErrInvalid
	}
	pending, err := s.queries.Pending(ctx, tx, s.namespace)
	if err != nil {
		return q.PlatformMailProducerOutbox{}, err
	}
	if pending >= api.InternalMailProducerOutboxMaxPending {
		return q.PlatformMailProducerOutbox{}, internalmail.ErrQuota
	}
	r := q.PlatformMailProducerOutbox{ID: pgID(uuid.NewString()), AccountID: account.ID, Namespace: s.namespace, ProducerID: s.producer, FromAddress: s.from,
		RecipientAddress: address, Template: SecretRotationDueTemplate, TemplateVersion: 1,
		ExpiresAt: pgtype.Timestamptz{Time: secretRotationDueExpiry(payload), Valid: true}, RecoveryID: recovery,
		SecurityAlertKeyID: s.secretRotationDue.keyID}
	plain, err := json.Marshal(payload)
	if err != nil {
		return r, errVerificationPayloadUnavailable
	}
	defer clear(plain)
	sealed, err := secretbox.SealBytes(s.secretRotationDue.writer.Recipient(), secretRotationDueBinding(r), plain, api.InternalMailSecretRotationDueMaxBytes)
	if err != nil || len(sealed) > api.InternalMailVerificationCipherMaxBytes {
		return r, errVerificationPayloadUnavailable
	}
	return r, s.queries.CreateSecretRotationDueIntent(ctx, tx, q.CreateSecretRotationDueIntentParams{ID: r.ID, AccountID: r.AccountID, Namespace: r.Namespace,
		ProducerID: r.ProducerID, FromAddress: r.FromAddress, RecipientAddress: address, ExpiresAt: r.ExpiresAt, RecoveryID: r.RecoveryID,
		SealedSecurityAlert: sealed, SecurityAlertKeyID: r.SecurityAlertKeyID})
}

func secretRotationDueBinding(r q.PlatformMailProducerOutbox) string {
	metadata := strings.Join([]string{uuidString(r.ID.Bytes), uuidString(r.AccountID.Bytes), r.Namespace, r.ProducerID, r.FromAddress, r.RecipientAddress,
		r.Template, "1", r.ExpiresAt.Time.UTC().Format(time.RFC3339Nano), uuidString(r.RecoveryID.Bytes), r.SecurityAlertKeyID}, "\x00")
	digest := sha256.Sum256([]byte(metadata))
	return "producer-secret-rotation-due:v1:" + r.Namespace + ":" + uuidString(r.ID.Bytes) + ":" + hex.EncodeToString(digest[:])
}

func secretRotationDuePayloadFor(config *credentialConfig, r q.PlatformMailProducerOutbox) (secretRotationDuePayload, error) {
	var payload secretRotationDuePayload
	reader := config.readers[r.SecurityAlertKeyID]
	if reader == nil || len(r.SealedSecurityAlert) > api.InternalMailVerificationCipherMaxBytes {
		return payload, errVerificationPayloadUnavailable
	}
	binding, plain, err := secretbox.OpenBytes(reader, r.SealedSecurityAlert)
	defer clear(plain)
	if err != nil || binding != secretRotationDueBinding(r) || len(plain) > api.InternalMailSecretRotationDueMaxBytes {
		return payload, errVerificationPayloadUnavailable
	}
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&payload) != nil || decoder.Decode(new(any)) != io.EOF || payload.RecordedAt.IsZero() ||
		!secretRotationDueExpiry(payload).Equal(r.ExpiresAt.Time) {
		return secretRotationDuePayload{}, errVerificationPayloadUnavailable
	}
	return payload, nil
}

func (s *Service) secretRotationDueMessage(r q.PlatformMailProducerOutbox) (mail.Message, error) {
	if !s.secretRotationDueEnabled() {
		return mail.Message{}, internalmail.ErrDisabled
	}
	payload, err := secretRotationDuePayloadFor(s.secretRotationDue, r)
	if err != nil {
		return mail.Message{}, err
	}
	subject, body, ok := mail.SecretRotationDueBodyV1(r.RecipientAddress, payload.digest())
	if !ok {
		return mail.Message{}, errVerificationPayloadUnavailable
	}
	return mail.Message{To: []string{r.RecipientAddress}, Subject: subject, TextBody: body, MessageID: "secret-rotation-due:" + uuidString(r.ID.Bytes)}, nil
}
