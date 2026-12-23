package commit

import (
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// CredentialMaxBytes bounds a commit source's database connection URL.
const CredentialMaxBytes = 8192

// ValidateConnection accepts only a narrow TLS-verified PostgreSQL URL. Network
// destination policy must additionally be enforced by the relay's dialer before
// each connection, including DNS refresh. This check never opens a connection.
func ValidateConnection(raw string) error {
	if len(raw) == 0 || len(raw) > CredentialMaxBytes {
		return errors.New("commit: invalid database connection")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || strings.Contains(u.Hostname(), "/") || u.User == nil || u.User.Username() == "" || u.Path == "" || u.Path == "/" || u.Fragment != "" {
		return errors.New("commit: invalid database connection")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return errors.New("commit: invalid database options")
	}
	for key, values := range q {
		if len(values) != 1 || (key != "sslmode" && key != "connect_timeout") {
			return errors.New("commit: unsupported database option")
		}
	}
	if q.Get("sslmode") != "verify-full" {
		return errors.New("commit: database TLS verification is required")
	}
	cfg, err := pgxpool.ParseConfig(raw)
	if err != nil || cfg.ConnConfig.TLSConfig == nil || cfg.ConnConfig.TLSConfig.InsecureSkipVerify {
		return errors.New("commit: invalid database TLS configuration")
	}
	return nil
}

func SealConnection(recipient *agekey.Recipient, sourceID, raw string) ([]byte, error) {
	if recipient == nil {
		return nil, errors.New("commit: no credential recipient")
	}
	return SealConnectionTo([]*agekey.Recipient{recipient}, sourceID, raw)
}

// SealConnectionTo is SealConnection for several recipients: the delivery
// seal domain and the fleet recipient while the domain rolls out (ADR
// 20261022111812). Any one of them opens the connection.
func SealConnectionTo(recipients []*agekey.Recipient, sourceID, raw string) ([]byte, error) {
	id, err := uuid.Parse(sourceID)
	if err != nil {
		return nil, errors.New("commit: invalid source ID")
	}
	if err := ValidateConnection(raw); err != nil {
		return nil, err
	}
	return secretbox.SealBytesTo(recipients, ConnectionNamespace(id.String()), []byte(raw), CredentialMaxBytes)
}

const connectionNamespacePrefix = "gregale.commit.database."

// ConnectionNamespace is the namespace a commit source's connection is
// sealed under; it binds the ciphertext to its source.
func ConnectionNamespace(sourceID string) string {
	return connectionNamespacePrefix + sourceID
}

func OpenConnection(identities []*agekey.Identity, sourceID string, blob []byte) (string, error) {
	namespace, plain, err := secretbox.OpenBytesMulti(identities, blob)
	expected, expectedErr := uuid.Parse(sourceID)
	bound, hasPrefix := strings.CutPrefix(namespace, connectionNamespacePrefix)
	actual, actualErr := uuid.Parse(bound)
	if err != nil || !hasPrefix || expectedErr != nil || actualErr != nil || actual != expected {
		return "", errors.New("commit: database credential unavailable")
	}
	raw := string(plain)
	if err := ValidateConnection(raw); err != nil {
		return "", err
	}
	return raw, nil
}
