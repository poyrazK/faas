// Package consumercreds serves per-consumer upstream credentials for sold
// MCP servers (ADR-20261206150000): the seller declares fields, and each
// consumer stores its own values through its consumer key or a hosted page
// opened by a signed link. apid seals every value to the consumer seal
// domain and never reads one back. Like the other apid domains (ADR-982), it
// reaches apid only through Host; apidserver keeps the route table.
package consumercreds

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what consumer credentials need from apid.
type Host interface {
	Store() state.Store
	AppRoute(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool)
	// Released reports whether the mcp_consumer_credentials flag is on for
	// the account.
	Released(acct state.Account) bool
	// PublicOrigin is apid's public origin, for links.
	PublicOrigin() string
	ClientIP(r *http.Request) string
	Audit(ctx context.Context, event, accountID string, fields map[string]any)
}

// Service serves the endpoints. Recipient returns the consumer domain's
// recipient, nil until the seal_domains role stages it. LinkKey signs page
// links. Now is the clock; nil uses time.Now.
type Service struct {
	Host      Host
	Recipient func() *agekey.Recipient
	LinkKey   []byte
	Now       func() time.Time

	mu       sync.Mutex
	limiters map[string]*rate.Limiter
}

// limiterCap bounds the limiter map; past it the map is rebuilt from the
// limiters that still hold back a caller.
const limiterCap = 10000

// Per caller: a key prefix or a client address.
const (
	requestsPerMinute = 60
	requestBurst      = 20
	requestBodyMax    = 16 << 10
)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) allow(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limiters == nil {
		s.limiters = map[string]*rate.Limiter{}
	}
	l, ok := s.limiters[key]
	if !ok {
		if len(s.limiters) >= limiterCap {
			now := time.Now()
			for k, old := range s.limiters {
				if old.TokensAt(now) >= requestBurst {
					delete(s.limiters, k)
				}
			}
		}
		l = rate.NewLimiter(rate.Limit(float64(requestsPerMinute)/60), requestBurst)
		s.limiters[key] = l
	}
	return l.Allow()
}

func (s *Service) store(w http.ResponseWriter) (state.ConsumerCredentialStore, bool) {
	st, ok := s.Host.Store().(state.ConsumerCredentialStore)
	if !ok {
		unavailable(w)
	}
	return st, ok
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeConsumerCredentialsUnavailable,
		"Consumer credentials unavailable", "consumer credentials cannot be stored right now; try again later"))
}

func rateLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeConsumerCredentialsRateLimited, "Too many requests",
		"consumer credentials allow 60 requests per minute").WithLimit(requestsPerMinute, requestsPerMinute+1))
}

// seal seals value for one consumer's field. ok is false when the consumer
// domain is not staged: values are never sealed to the fleet identity.
func (s *Service) seal(accountID, consumerID, name, value string) (sealed []byte, keyID string, ok bool, err error) {
	if s.Recipient == nil {
		return nil, "", false, nil
	}
	r := s.Recipient()
	if r == nil {
		return nil, "", false, nil
	}
	sealed, err = secretbox.SealBytes(r, api.ConsumerCredentialNamespace(accountID, consumerID, name), []byte(value),
		api.ConsumerCredentialValueMaxBytes)
	if err != nil {
		return nil, "", true, err
	}
	return sealed, r.String(), true, nil
}

// putValue validates, seals and stores one value. On false it has written
// the problem.
func (s *Service) putValue(ctx context.Context, w http.ResponseWriter, st state.ConsumerCredentialStore, app state.App,
	consumer state.APIConsumer, name, value string) bool {
	fields, err := st.ListConsumerCredentialFields(ctx, app.AccountID, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the credential fields"))
		return false
	}
	field, found := findField(fields, name)
	if !found {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such credential",
			"this API does not ask for a credential named "+name))
		return false
	}
	if err := api.ValidateConsumerCredentialValue(toAPIField(field), value); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeConsumerCredentialInvalid, "Invalid credential", err.Error()))
		return false
	}
	sealed, keyID, staged, err := s.seal(app.AccountID, consumer.ID, name, value)
	if !staged {
		unavailable(w)
		return false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not seal the credential"))
		return false
	}
	_, err = st.PutConsumerCredential(ctx, state.ConsumerCredential{AccountID: app.AccountID, AppID: app.ID,
		ConsumerID: consumer.ID, Name: name, SealedValue: sealed, KeyID: keyID})
	clear(sealed)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such credential", "the credential was removed"))
		return false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not store the credential"))
		return false
	}
	s.Host.Audit(ctx, "api_consumer.credential_set", app.AccountID, map[string]any{"app_id": app.ID, "consumer_id": consumer.ID, "name": name})
	return true
}

// deleteValue removes one value. On false it has written the problem.
func (s *Service) deleteValue(ctx context.Context, w http.ResponseWriter, st state.ConsumerCredentialStore, app state.App,
	consumer state.APIConsumer, name string) bool {
	err := st.DeleteConsumerCredential(ctx, app.AccountID, app.ID, consumer.ID, name)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not set", "no value is stored for "+name))
		return false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not remove the credential"))
		return false
	}
	s.Host.Audit(ctx, "api_consumer.credential_unset", app.AccountID, map[string]any{"app_id": app.ID, "consumer_id": consumer.ID, "name": name})
	return true
}

// statuses is the consumer's view: every field, set or not, never a value.
func statuses(fields []state.ConsumerCredentialField, values []state.ConsumerCredential) []api.ConsumerCredentialStatus {
	set := map[string]time.Time{}
	for _, v := range values {
		set[v.Name] = v.UpdatedAt
	}
	out := make([]api.ConsumerCredentialStatus, 0, len(fields))
	for _, f := range fields {
		st := api.ConsumerCredentialStatus{Name: f.Name, Label: f.Label, HelpURL: f.HelpURL, Required: f.Required}
		if at, ok := set[f.Name]; ok {
			st.Set, st.UpdatedAt = true, &at
		}
		out = append(out, st)
	}
	return out
}

func findField(fields []state.ConsumerCredentialField, name string) (state.ConsumerCredentialField, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return state.ConsumerCredentialField{}, false
}

func toAPIField(f state.ConsumerCredentialField) api.ConsumerCredentialField {
	return api.ConsumerCredentialField{Name: f.Name, Label: f.Label, HelpURL: f.HelpURL, Pattern: f.Pattern, Required: f.Required,
		Delivery: f.Delivery, CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt}
}
