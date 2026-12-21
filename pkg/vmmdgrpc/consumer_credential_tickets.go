package vmmdgrpc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Fetch-mode consumer credentials (ADR-20261206150000 §5). Instead of the
// value, a request carries Gregale-Credential-Ticket: 32 random bytes this
// vmmd keeps in memory for one instance, one consumer and the fetch fields
// that consumer has set. The guest redeems it on its instance-bound metadata
// endpoint while the request is in flight and for
// api.ConsumerCredentialTicketTTL after; vmmd opens the value through
// secretd only then. A ticket never leaves this vmmd's memory, so a restart
// ends every ticket and the guest's fetch fails closed.

// ConsumerCredentialTickets is the ticket table. One is shared by the
// forwarders, which issue tickets, and the guest metadata receiver, which
// redeems them.
type ConsumerCredentialTickets struct {
	mu      sync.Mutex
	tickets map[string]*consumerCredentialTicket
	now     func() time.Time
}

type consumerCredentialTicket struct {
	instance, consumerID string
	names                map[string]bool
	expires              time.Time
}

// NewConsumerCredentialTickets returns an empty table.
func NewConsumerCredentialTickets() *ConsumerCredentialTickets {
	return &ConsumerCredentialTickets{tickets: map[string]*consumerCredentialTicket{}, now: time.Now}
}

var errConsumerCredentialTicketsFull = errors.New("too many live consumer credential tickets")

// Issue mints a ticket for names, live for the request's lifetime (at most
// api.ConsumerCredentialTicketMaxLife) until finish shortens it.
func (t *ConsumerCredentialTickets) Issue(instance, consumerID string, names []string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw[:])
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.tickets) >= api.ConsumerCredentialTicketsMax {
		t.sweepLocked(now)
		if len(t.tickets) >= api.ConsumerCredentialTicketsMax {
			return "", errConsumerCredentialTicketsFull
		}
	}
	t.tickets[ticket] = &consumerCredentialTicket{instance: instance, consumerID: consumerID, names: set,
		expires: now.Add(api.ConsumerCredentialTicketMaxLife)}
	return ticket, nil
}

// finish starts each ticket's after-request window: a ticket still live
// redeems for api.ConsumerCredentialTicketTTL after its request ends (ADR
// §5), whether that shortens or extends it. One that outlived the maximum
// in-flight life stays expired and is dropped.
func (t *ConsumerCredentialTickets) finish(tickets []string) {
	if t == nil || len(tickets) == 0 {
		return
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ticket := range tickets {
		e, ok := t.tickets[ticket]
		switch {
		case !ok:
		case !now.Before(e.expires):
			delete(t.tickets, ticket)
		default:
			e.expires = now.Add(api.ConsumerCredentialTicketTTL)
		}
	}
}

// Redeem returns the consumer a live ticket names, when the ticket was
// issued to instance and covers the field name.
func (t *ConsumerCredentialTickets) Redeem(instance, ticket, name string) (string, bool) {
	if t == nil || ticket == "" {
		return "", false
	}
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.tickets[ticket]
	if !ok {
		return "", false
	}
	if !now.Before(e.expires) {
		delete(t.tickets, ticket)
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(e.instance), []byte(instance)) != 1 || !e.names[name] {
		return "", false
	}
	return e.consumerID, true
}

func (t *ConsumerCredentialTickets) sweepLocked(now time.Time) {
	for k, e := range t.tickets {
		if !now.Before(e.expires) {
			delete(t.tickets, k)
		}
	}
}

// WithConsumerCredentialTickets lets the forwarders issue fetch-mode
// tickets. Without it, a forward that names a fetch field is refused.
func (s *Server) WithConsumerCredentialTickets(t *ConsumerCredentialTickets) *Server {
	if s != nil {
		s.consumerTickets = t
	}
	return s
}

// edgeSecretTickets returns the tickets among opened headers, before they
// are cleared.
func edgeSecretTickets(hs []edgeSecretHeader) []string {
	var out []string
	for _, h := range hs {
		if h.ticket {
			out = append(out, h.value)
		}
	}
	return out
}
