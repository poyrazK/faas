// Package consumerteam serves consumer teams for sold MCP servers and APIs
// (ADR-20261209184216): one consumer, one subscription, with an owner,
// admins and members who share the plan's usage pool. Members manage the
// team with their consumer key, a hosted page opened by a signed link, or
// the CLI; invitees join with the invite's token. Like the other apid
// domains (ADR-982), it reaches apid only through Host; apidserver keeps the
// route table.
package consumerteam

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Host is what consumer teams need from apid.
type Host interface {
	Store() state.Store
	// Released reports whether the api_consumer_teams flag is on for the
	// account. Off, new invites are refused; existing teams keep working.
	Released(ctx context.Context, accountID string) bool
	// PublicOrigin is apid's public origin, for links.
	PublicOrigin() string
	ClientIP(r *http.Request) string
	// IssueConsumerKey creates a key for consumer within the seller's key
	// quotas and returns its plaintext once.
	IssueConsumerKey(ctx context.Context, consumer state.APIConsumer, name string, scopes []string) (state.ConsumerKey, string, *api.Problem)
	Audit(ctx context.Context, event, accountID string, fields map[string]any)
	// ConsumerEmailOn reports whether the seller turned consumer email on
	// for app and the server status release covers it
	// (ADR-20261209184217 §5): only then are invites emailed.
	ConsumerEmailOn(ctx context.Context, app state.App) bool
	// SendEmail sends one plain-text email from Gregale's transactional
	// sender; messageID makes a retry idempotent at the provider.
	SendEmail(ctx context.Context, to, subject, text, messageID string) error
	// RelayWebhook hurries a queued app webhook event out (best effort).
	RelayWebhook(ctx context.Context, event state.AppWebhookEvent, sourceID string)
}

// Service serves the endpoints. LinkKey signs hosted page links. Now is the
// clock; nil uses time.Now.
type Service struct {
	Host    Host
	LinkKey []byte
	Now     func() time.Time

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
	requestBodyMax    = 8 << 10
)

// inviteTokenPrefix marks invite tokens; the rest is 32 random bytes.
const inviteTokenPrefix = "cti1_"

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

func (s *Service) store(w http.ResponseWriter) (state.APIConsumerTeamStore, bool) {
	st, ok := s.Host.Store().(state.APIConsumerTeamStore)
	if !ok {
		unavailable(w)
	}
	return st, ok
}

func unavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeConsumerTeamUnavailable,
		"Consumer teams unavailable", "the team cannot be read or changed right now; try again later"))
}

func rateLimited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeConsumerTeamRateLimited, "Too many requests",
		"consumer teams allow 60 requests per minute").WithLimit(requestsPerMinute, requestsPerMinute+1))
}

func forbidden(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeConsumerTeamForbidden, "Not allowed", detail))
}

func badRequest(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", detail))
}

func memberNotFound(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such member", "no member with this ID is on your team"))
}

// newInviteToken returns an invite token and the hash the store keeps.
func newInviteToken() (string, []byte, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", nil, fmt.Errorf("consumerteam: invite token: %w", err)
	}
	token := inviteTokenPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	return token, hashInviteToken(token), nil
}

func hashInviteToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// SeatsProblem refuses moving a consumer onto planID (empty: the app's
// default plan, one seat) when its team holds more seats than the plan
// allows (ADR-20261209184216 §2). The seller's assignment and the
// consumer's own plan changes share it. nil when the move fits, or when the
// store keeps no teams.
func SeatsProblem(ctx context.Context, st state.Store, accountID, consumerID, planID string, now time.Time) *api.Problem {
	teams, ok := st.(state.APIConsumerTeamStore)
	if !ok {
		return nil
	}
	used, err := teams.APIConsumerTeamSeatsInUse(ctx, accountID, consumerID, now)
	if errors.Is(err, state.ErrNotFound) || (err == nil && used <= 1) {
		return nil
	}
	if err != nil {
		return api.ErrInternal("could not count the team's seats")
	}
	seats := 1
	if planID != "" {
		seats, err = teams.APIConsumerPlanMaxMembers(ctx, accountID, planID)
		if errors.Is(err, state.ErrNotFound) {
			return nil // the caller reports the unknown plan
		}
		if err != nil {
			return api.ErrInternal("could not read the plan's seats")
		}
	}
	if used <= seats {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConsumerTeamOverMemberCap, "Team too large for this plan",
		fmt.Sprintf("the team holds %d seats and this plan allows %d; remove members or cancel invites first", used, seats)).
		WithLimit(int64(seats), int64(used))
}

// memberResponse is a member as the team sees it.
func memberResponse(m state.APIConsumerMember) api.ConsumerTeamMember {
	return api.ConsumerTeamMember{ID: m.ID, Role: string(m.Role), Status: string(m.Status), Email: m.Email,
		MonthlyUnitCap: m.MonthlyUnitCap, InviteExpiresAt: m.InviteExpiresAt, CreatedAt: m.CreatedAt.UTC(),
		JoinedAt: m.JoinedAt, RemovedAt: m.RemovedAt}
}

// manages reports whether role may invite, remove and change members.
func manages(role state.APIConsumerMemberRole) bool {
	return role == state.APIConsumerMemberOwner || role == state.APIConsumerMemberAdmin
}
