package agents

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Scores of a run (ADR-20261222121500 amendment 7). A key scores any run of
// its account. A web page's visitor sets one score of one run with a token
// that a backend created, at /v1/agent-score, and can do nothing else.

// ScoreStore holds scores and score tokens; *agentstore.Store implements it.
type ScoreStore interface {
	PutScore(ctx context.Context, accountID, runID string, in agentstore.Score) (agentstore.Score, error)
	Scores(ctx context.Context, accountID, runID string) ([]agentstore.Score, error)
	DeleteScore(ctx context.Context, accountID, runID, name string, rater *string) error
	CreateScoreToken(ctx context.Context, accountID, runID string, n agentstore.NewScoreToken) (time.Time, error)
	ScoreTokenByHash(ctx context.Context, hash []byte) (agentstore.ScoreToken, error)
	RevokeScoreTokens(ctx context.Context, accountID, runID string) error
}

var scoreName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// scoresOff refuses scoring while it is not released to the account.
func (h *Handler) scoresOff(acct state.Account) *api.Problem {
	if h.Scores != nil && h.ScoresEnabled != nil && h.ScoresEnabled(acct) {
		return nil
	}
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "scores of agent runs are not available for this account yet")
}

// ScoreRoute serves a score route of the API.
func (h *Handler) ScoreRoute(serve func(*Handler, http.ResponseWriter, *http.Request, state.Account), w http.ResponseWriter, r *http.Request, acct state.Account) {
	if prob := h.scoresOff(acct); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	serve(h, w, r, acct)
}

// PutScore handles PUT /v1/agent-runs/{id}/scores/{name}.
func (h *Handler) PutScore(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.PutAgentRunScoreRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	in, prob := scoreRequest(r.PathValue("name"), body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	in.Source = api.AgentRunScoreSourceAPI
	score, err := h.Scores.PutScore(r.Context(), acct.ID, r.PathValue("id"), in)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.score", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, scoreJSON(score))
}

// scoreRequest checks a score. Its comment may be a visitor's own words, so it
// is redacted like recorded content.
func scoreRequest(name string, in api.PutAgentRunScoreRequest) (agentstore.Score, *api.Problem) {
	out := agentstore.Score{Name: name, Rater: in.Rater}
	switch {
	case !scoreName.MatchString(name):
		return out, api.ErrValidation("a score's name is 1-64 lowercase letters, digits, dashes and underscores, starting with a letter or digit")
	case name == api.AgentRatingScoreName:
		return out, api.ErrValidation("only a customer of a sold agent gives the score " + api.AgentRatingScoreName + "; use another name")
	case in.Value == nil || !(*in.Value >= 0 && *in.Value <= 1):
		return out, api.ErrValidation("value must be a number from 0 to 1")
	case !validRater(in.Rater):
		return out, api.ErrValidation(fmt.Sprintf("rater must be at most %d printable characters without spaces", api.AgentRunScoreRaterMaxLen))
	}
	if in.Comment != "" {
		if prob := validText("comment", in.Comment, api.AgentRunScoreCommentMaxBytes); prob != nil {
			return out, prob
		}
	}
	// Redaction can lengthen a text; the table takes twice the limit.
	out.Value, out.Comment = *in.Value, safetext.Truncate(agentcontent.Clean(in.Comment), 2*api.AgentRunScoreCommentMaxBytes)
	return out, nil
}

func validRater(rater string) bool {
	return utf8.ValidString(rater) && utf8.RuneCountInString(rater) <= api.AgentRunScoreRaterMaxLen &&
		!strings.ContainsFunc(rater, func(c rune) bool { return !unicode.IsGraphic(c) || unicode.IsSpace(c) })
}

// ListScores handles GET /v1/agent-runs/{id}/scores.
func (h *Handler) ListScores(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scores, err := h.Scores.Scores(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.scores", err))
		return
	}
	out := api.AgentRunScoreList{Items: make([]api.AgentRunScore, 0, len(scores))}
	for _, s := range scores {
		out.Items = append(out.Items, scoreJSON(s))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func scoreJSON(s agentstore.Score) api.AgentRunScore {
	return api.AgentRunScore{Name: s.Name, Value: s.Value, Comment: s.Comment, Source: s.Source, Rater: s.Rater, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

// DeleteScore handles DELETE /v1/agent-runs/{id}/scores/{name}.
func (h *Handler) DeleteScore(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var rater *string
	if q := r.URL.Query(); q.Has("rater") {
		value := q.Get("rater")
		rater = &value
	}
	err := h.Scores.DeleteScore(r.Context(), acct.ID, r.PathValue("id"), r.PathValue("name"), rater)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Score not found", "the run has no such score"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.score_delete", err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// CreateScoreToken handles POST /v1/agent-runs/{id}/score-tokens.
func (h *Handler) CreateScoreToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.CreateAgentRunScoreTokenRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	n, prob := scoreTokenRequest(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // never fails (crypto/rand)
	token := api.AgentRunScoreTokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	n.Hash = tokenHash(token)
	id := r.PathValue("id")
	expires, err := h.Scores.CreateScoreToken(r.Context(), acct.ID, id, n)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.score_token", err))
		return
	}
	h.Audit(r.Context(), "agent_run.score_token_created", acct.ID, map[string]any{"run_id": id, "name": n.Name, "allowed_origins": n.Origins})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentRunScoreToken{Token: token, RunID: id, Name: n.Name, Rater: n.Rater,
		AllowedOrigins: n.Origins, ExpiresAt: expires})
}

// scoreTokenRequest checks a token request. A token without a rater gets one of
// its own, so each token has one score.
func scoreTokenRequest(in api.CreateAgentRunScoreTokenRequest) (agentstore.NewScoreToken, *api.Problem) {
	if in.TTLSeconds == 0 {
		in.TTLSeconds = api.AgentRunScoreTokenTTLSec
	}
	if in.Name == "" {
		in.Name = api.AgentRunScoreNameDefault
	}
	if in.Rater == "" {
		in.Rater = "token-" + uuid.NewString()
	}
	n := agentstore.NewScoreToken{Name: in.Name, Rater: in.Rater, TTL: time.Duration(in.TTLSeconds) * time.Second}
	if in.TTLSeconds < 60 || in.TTLSeconds > api.AgentRunScoreTokenMaxTTLSec {
		return n, api.ErrValidation(fmt.Sprintf("ttl_seconds must be between 60 and %d", api.AgentRunScoreTokenMaxTTLSec))
	}
	zero := 0.0
	if _, prob := scoreRequest(in.Name, api.PutAgentRunScoreRequest{Value: &zero, Rater: in.Rater}); prob != nil {
		return n, prob
	}
	var prob *api.Problem
	n.Origins, prob = webOrigins(in.AllowedOrigins)
	return n, prob
}

// RevokeScoreTokens handles DELETE /v1/agent-runs/{id}/score-tokens.
func (h *Handler) RevokeScoreTokens(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if err := h.Scores.RevokeScoreTokens(r.Context(), acct.ID, id); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.score_tokens_revoke", err))
		return
	}
	h.Audit(r.Context(), "agent_run.score_tokens_revoked", acct.ID, map[string]any{"run_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// VisitorScorePreflight answers CORS preflight for /v1/agent-score. It cannot
// see the token, so it allows any origin; the request itself is checked.
func VisitorScorePreflight(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" {
		header := w.Header()
		header.Set("Access-Control-Allow-Origin", origin)
		header.Add("Vary", "Origin")
		header.Set("Access-Control-Allow-Methods", "GET, PUT")
		header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		header.Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetVisitorScore handles GET /v1/agent-score.
func (h *Handler) GetVisitorScore(w http.ResponseWriter, r *http.Request) {
	token, acct, ok := h.visitor(w, r)
	if !ok {
		return
	}
	scores, err := h.Scores.Scores(r.Context(), acct.ID, token.RunID)
	if err != nil {
		api.WriteProblem(w, h.visitorProblem(r, err))
		return
	}
	out := api.AgentScore{Name: token.Name, TokenExpiresAt: token.ExpiresAt}
	for _, s := range scores {
		if s.Name == token.Name && s.Source == api.AgentRunScoreSourceUser && s.Rater == token.Rater {
			out.Value, out.Comment = &s.Value, s.Comment
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutVisitorScore handles PUT /v1/agent-score.
func (h *Handler) PutVisitorScore(w http.ResponseWriter, r *http.Request) {
	token, acct, ok := h.visitor(w, r)
	if !ok {
		return
	}
	var body api.PutAgentRunScoreRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 16<<10) {
		return
	}
	if body.Rater != "" {
		api.WriteProblem(w, api.ErrValidation("the token already says who scores; leave out rater"))
		return
	}
	in, prob := scoreRequest(token.Name, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	in.Source, in.Rater = api.AgentRunScoreSourceUser, token.Rater
	score, err := h.Scores.PutScore(r.Context(), acct.ID, token.RunID, in)
	if err != nil {
		api.WriteProblem(w, h.visitorProblem(r, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentScore{Name: score.Name, Value: &score.Value, Comment: score.Comment, TokenExpiresAt: token.ExpiresAt})
}

// visitor checks a score token, its origin and its pace, and answers the
// request when it may not go on.
func (h *Handler) visitor(w http.ResponseWriter, r *http.Request) (agentstore.ScoreToken, state.Account, bool) {
	w.Header().Set("Cache-Control", "no-store")
	token, acct, prob := h.visitorAccess(w, r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return token, acct, false
	}
	return token, acct, true
}

func (h *Handler) visitorAccess(w http.ResponseWriter, r *http.Request) (agentstore.ScoreToken, state.Account, *api.Problem) {
	var none agentstore.ScoreToken
	denied := api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Score token not accepted",
		"send a live score token as Authorization: Bearer "+api.AgentRunScoreTokenPrefix+"...")
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !strings.HasPrefix(raw, api.AgentRunScoreTokenPrefix) || h.Scores == nil || h.ScoreAccount == nil {
		return none, state.Account{}, denied
	}
	hash := tokenHash(raw)
	token, err := h.Scores.ScoreTokenByHash(r.Context(), hash)
	if errors.Is(err, agentstore.ErrScoreTokenInvalid) {
		return none, state.Account{}, denied
	}
	if err != nil {
		return none, state.Account{}, h.visitorProblem(r, err)
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if !slices.Contains(token.Origins, strings.ToLower(origin)) {
			return none, state.Account{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Origin not allowed", "this score token is for other web origins")
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
		w.Header().Add("Vary", "Origin")
	}
	if !h.scorePace.allow(string(hash)) {
		w.Header().Set("Retry-After", "1")
		return none, state.Account{}, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many requests",
			fmt.Sprintf("a score token sends at most %d requests a second", api.AgentConversationTokenRequestsPerSecond))
	}
	acct, err := h.ScoreAccount(r.Context(), token.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (!acct.Active() || h.scoresOff(acct) != nil) {
		return none, state.Account{}, denied
	}
	if err != nil {
		return none, state.Account{}, h.visitorProblem(r, err)
	}
	return token, acct, nil
}

// visitorProblem says nothing about the owner's account.
func (h *Handler) visitorProblem(r *http.Request, err error) *api.Problem {
	var limit *agentstore.LimitError
	if errors.As(err, &limit) || errors.Is(err, agentstore.ErrNotFound) {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Score not taken", "this run takes no more scores")
	}
	if r.Context().Err() == nil {
		h.Log.Warn("agents: visitor score", "err", err)
	}
	return api.ErrCapacity("the score could not be stored; try again")
}

// scoreFilter reads a run list's score and score_below.
func scoreFilter(name, below string, f *agentstore.RunFilter) *api.Problem {
	if below == "" {
		if name != "" {
			return api.ErrValidation("score names the score that score_below applies to; give both")
		}
		return nil
	}
	value, err := strconv.ParseFloat(below, 64)
	if err != nil || !(value >= 0 && value <= 1) || name != "" && !scoreName.MatchString(name) {
		return api.ErrValidation("score_below must be a number from 0 to 1, and score the name of a score")
	}
	f.ScoreBelow, f.ScoreName = &value, name
	return nil
}
