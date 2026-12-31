// Package sandboxbucket reads a bucket for a sandbox session's bucket folders
// (ADR-20261231182920 §3). gatewayd-internal takes the guest's unsigned
// requests, which name a folder by its number, and sends signed ones to the
// node's storage gateway. The credential comes from apid for a one-time ticket
// and never leaves the gateway's memory.
//
//	guest helper -> vmmd -> gatewayd-internal -> s3-gatewayd
//	                               | ticket
//	                               v
//	                             apid
package sandboxbucket

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"time"
)

const (
	// CredentialPath is where a gateway redeems a ticket, on apid.
	CredentialPath = "/v1/sandbox-buckets/credential"
	// TicketHeader carries the ticket.
	TicketHeader = "X-Gregale-Bucket-Ticket"

	ticketBytes = 32
)

// Credential reads one bucket under one prefix for one instance of a session.
type Credential struct {
	AccessKeyID     string    `json:"access_key_id"`
	SecretAccessKey string    `json:"secret_access_key"`
	ExpiresAt       time.Time `json:"expires_at"`
	Bucket          string    `json:"bucket"`
	KeyPrefix       string    `json:"key_prefix,omitempty"`
	// Endpoint is the storage gateway's public address, whose host every
	// signature covers.
	Endpoint string `json:"endpoint"`
	Region   string `json:"region"`
}

// NewTicket returns a ticket for one credential.
func NewTicket() (string, error) {
	b := make([]byte, ticketBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("sandbox bucket ticket: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Hash is what the database keeps of a ticket.
func Hash(ticket string) []byte {
	sum := sha256.Sum256([]byte(ticket))
	return sum[:]
}
