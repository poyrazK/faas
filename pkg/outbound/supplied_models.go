package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// SuppliedModel is one model Gregale supplies, with the supplier's address.
type SuppliedModel struct {
	Name          string
	SupplierID    string
	Supplier      string
	Origin        *url.URL
	SupplierModel string
	Kind          string
	// OutputField is the output-limit field the supplier honors.
	OutputField     string
	Price           AIPrice
	ContextTokens   int64
	MaxOutputTokens int64
}

// GregaleSupplied reports an integration for the models Gregale supplies.
func (i Integration) GregaleSupplied() bool { return i.CredentialSource == CredentialSourceGregale }

// SupplierCredentialResolver opens a supplier's key; only outboundd holds the
// identity that can. origin is where the caller will send the key: a supplier
// that has moved since the call was resolved returns an error, so a key never
// reaches another host.
type SupplierCredentialResolver interface {
	SupplierAuthorization(ctx context.Context, supplierID string, origin *url.URL) (string, error)
}

const (
	codeSuppliedUnavailable = "gregale_models_unavailable"
	codeSuppliedCredit      = "gregale_model_credit_exhausted"
	codeSuppliedCreditHeld  = "gregale_model_credit_held"
	titleSuppliedCreditHeld = "Calls in flight hold the rest of the allowance and credit for models supplied by Gregale; retry shortly"
	codeSuppliedNotFound    = "gregale_model_not_found"
	titleSuppliedCredit     = "The monthly allowance and credit for models supplied by Gregale are used up; add credit to continue"
	codeSupplierPaused      = "gregale_model_paused"
	titleSupplierPaused     = "This Gregale model is paused; try again later or use another model"
)

// suppliedModelsOn checks the plan and the release flag. Without flags the
// feature is off.
func (h *Handler) suppliedModelsOn(integration Integration) bool {
	return AIGatewayEntitled(integration.AccountPlan) && h.AIGatewayFlags != nil &&
		h.AIGatewayFlags.Enabled(platformflags.GregaleModels, platformflags.Subject{
			AccountID: integration.AccountID, Plan: string(integration.AccountPlan)})
}

// writeSuppliedModels answers GET /v1/models in the OpenAI format. It never
// asks a supplier, whose list belongs to Gregale's account.
func writeSuppliedModels(w http.ResponseWriter, integration Integration) {
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	list := struct {
		Object string  `json:"object"`
		Data   []model `json:"data"`
	}{Object: "list", Data: []model{}}
	for name := range integration.SuppliedModels {
		list.Data = append(list.Data, model{ID: name, Object: "model", OwnedBy: "gregale"})
	}
	slices.SortFunc(list.Data, func(a, b model) int { return bytes.Compare([]byte(a.ID), []byte(b.ID)) })
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(list)
}

// Request fields a supplier may receive. Every customer shares the
// supplier's account, so a field that stores data there, reads stored data,
// or buys something the model row does not price must stay out; so must one
// nobody has reviewed.
var (
	suppliedChatFields = fieldSet("model", "messages", "stream", "stream_options", "max_tokens", "max_completion_tokens",
		"temperature", "top_p", "top_k", "min_p", "n", "stop", "seed", "presence_penalty", "frequency_penalty",
		"repetition_penalty", "logit_bias", "logprobs", "top_logprobs", "tools", "tool_choice", "parallel_tool_calls",
		"response_format", "reasoning_effort", "user")
	suppliedEmbeddingFields = fieldSet("model", "input", "encoding_format", "dimensions", "user")
)

func fieldSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func suppliedRequestInvalid(detail string) *aiCallRejection {
	return &aiCallRejection{http.StatusBadRequest, "gregale_model_request_unsupported", detail}
}

// selectSuppliedModel checks the call against what a supplier may receive and
// returns the integration bound to the called model.
func selectSuppliedModel(r *http.Request, integration Integration, path string, ai *aiRequest) (Integration, *aiCallRejection) {
	kind, allowed := "", map[string]bool(nil)
	switch path {
	case aimodels.PathChatCompletions:
		kind, allowed = aimodels.KindChat, suppliedChatFields
	case aimodels.PathEmbeddings:
		kind, allowed = aimodels.KindEmbeddings, suppliedEmbeddingFields
	}
	if kind == "" || r.Method != http.MethodPost {
		return integration, &aiCallRejection{http.StatusForbidden, "outbound_route_not_allowed",
			"Gregale models serve POST /v1/chat/completions, POST /v1/embeddings and GET /v1/models"}
	}
	if r.URL.RawQuery != "" {
		return integration, suppliedRequestInvalid("Gregale models take no query parameters")
	}
	if ai == nil {
		return integration, &aiCallRejection{http.StatusRequestEntityTooLarge, "outbound_ai_request_too_large",
			"AI request body exceeds the size the gateway can check"}
	}
	fields, ok := uniqueJSONObject(ai.body)
	if !ok {
		return integration, suppliedRequestInvalid("The request body must be one JSON object without repeated fields")
	}
	for name := range fields {
		if !allowed[name] {
			return integration, suppliedRequestInvalid("Gregale models do not support the request field " + strconv.QuoteToASCII(truncateField(name)))
		}
	}
	model, ok := integration.SuppliedModels[jsonString(fields["model"])]
	if !ok || model.Kind != kind {
		return integration, &aiCallRejection{http.StatusNotFound, codeSuppliedNotFound,
			"No Gregale model of that name serves this endpoint; GET /v1/models lists them"}
	}
	if kind == aimodels.KindChat {
		if rejection := normalizeSuppliedChat(fields, model); rejection != nil {
			return integration, rejection
		}
		body, err := marshalPlain(fields)
		if err != nil {
			return integration, suppliedRequestInvalid("The request body could not be read")
		}
		ai.body = body
		if _, named := fields[model.OutputField]; !named {
			model.MaxOutputTokens = model.outputRoom(int64(len(body)))
		}
	} else if containsJSONObject(fields["input"]) {
		return integration, suppliedRequestInvalid("input must be text or tokens")
	}
	integration.Supplied, integration.Origin = &model, model.Origin
	return integration, nil
}

// suppliedMinOutputRoom is the output limit left to a call whose input seems
// to fill the context window: the estimate is rough, and the supplier refuses
// a call that really does not fit.
const suppliedMinOutputRoom = 256

// outputRoom is the output limit for a call that names none: the model's
// limit, less what the input leaves no room for in the context window. The
// input estimate gets a quarter more, since text varies per token.
func (m SuppliedModel) outputRoom(bodyBytes int64) int64 {
	input := (bodyBytes + api.OutboundAIReserveBytesPerToken - 1) / api.OutboundAIReserveBytesPerToken
	return min(m.MaxOutputTokens, max(m.ContextTokens-input-input/4, suppliedMinOutputRoom))
}

func truncateField(name string) string {
	if len(name) > 64 {
		return name[:64]
	}
	return name
}

// uniqueJSONObject reads a JSON object and refuses repeated keys, which the
// gateway and a supplier could read differently.
func uniqueJSONObject(body []byte) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		name, ok := token.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if _, repeated := fields[name]; repeated || decoder.Decode(&value) != nil {
			return nil, false
		}
		fields[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return fields, true
}

// normalizeSuppliedChat rebuilds the nested objects from the fields a supplier
// may receive, and moves the caller's output limit to the field the supplier
// honors.
func normalizeSuppliedChat(fields map[string]json.RawMessage, model SuppliedModel) *aiCallRejection {
	for name, clean := range suppliedChatObjects {
		raw, ok := fields[name]
		if !ok || jsonNull(raw) {
			continue
		}
		cleaned, rejection := clean(raw)
		if rejection != nil {
			return rejection
		}
		fields[name] = cleaned
	}
	if jsonNull(fields["messages"]) {
		return suppliedRequestInvalid("messages must be a list of chat messages")
	}
	limit := int64(0)
	for _, name := range []string{"max_completion_tokens", "max_tokens"} {
		raw, ok := fields[name]
		delete(fields, name)
		if !ok || jsonNull(raw) {
			continue
		}
		var value int64
		if json.Unmarshal(raw, &value) != nil || value < 1 || value > model.MaxOutputTokens || (limit != 0 && limit != value) {
			return suppliedRequestInvalid(fmt.Sprintf("%s must be a whole number from 1 to %d for this model", name, model.MaxOutputTokens))
		}
		limit = value
	}
	if raw, ok := fields["n"]; ok && !jsonNull(raw) {
		var n int64
		if json.Unmarshal(raw, &n) != nil || n < 1 || n > aiChoicesMax {
			return suppliedRequestInvalid(fmt.Sprintf("n must be a whole number from 1 to %d", aiChoicesMax))
		}
	}
	if limit > 0 {
		fields[model.OutputField] = json.RawMessage(strconv.FormatInt(limit, 10))
	}
	return nil
}

// prepareSuppliedCall writes the supplier's model name and, for a call that
// still names none, the output limit its reservation assumed, then opens the
// supplier's key.
func (h *Handler) prepareSuppliedCall(ctx context.Context, w http.ResponseWriter, integration Integration, plan *aiCallPlan, ai *aiRequest) (string, bool) {
	unavailable := func() (string, bool) {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_provider_credential_unavailable", "Outbound provider credential is unavailable", "1")
		return "", false
	}
	model := integration.Supplied
	if plan.endpoint.generation && plan.facts.outputCeiling == 0 {
		body, ok := withOutputCeiling(plan.endpoint, ai.body, model.MaxOutputTokens)
		if !ok {
			return unavailable()
		}
		ai.body = body
		plan.facts.outputCeiling = model.MaxOutputTokens
	}
	if model.MaxOutputTokens < integration.SuppliedModels[model.Name].MaxOutputTokens {
		// selectSuppliedModel lowered the limit to what the input leaves.
		w.Header().Set(AIOutputCappedHeader, strconv.FormatInt(plan.facts.outputCeiling, 10))
	}
	body, err := withModel(ai.body, model.SupplierModel)
	if err != nil {
		return unavailable()
	}
	ai.body = body
	resolver, ok := h.CredentialResolver.(SupplierCredentialResolver)
	if !ok {
		return unavailable()
	}
	authorization, err := resolver.SupplierAuthorization(ctx, model.SupplierID, integration.Origin)
	if err != nil || !ValidManagedAuthorization(authorization) {
		if h.Log != nil {
			h.Log.Warn("outbound: supplier credential unavailable", "supplier_id", model.SupplierID, "err", err)
		}
		if errors.Is(err, errSupplierKeyUnusable) {
			h.Metrics.ObserveSupplierCall(model.Supplier, supplierRefused)
		}
		return unavailable()
	}
	return authorization, true
}

// suppliedRequestHeaders keeps what the call needs. Any other header could
// select a project or feature of Gregale's supplier account.
func suppliedRequestHeaders(in http.Header) http.Header {
	out := http.Header{"Content-Type": {"application/json"}}
	if accept := in.Get("Accept"); accept != "" {
		out.Set("Accept", accept)
	}
	return out
}

// Outcomes of a call to a supplier, as an operator acts on them.
const (
	supplierOK      = "ok"
	supplierRequest = "request" // the caller's own request was refused
	supplierBusy    = "busy"    // Gregale's shared rate limit there
	supplierRefused = "refused" // Gregale's account, key or model name
	supplierFailed  = "failed"  // an outage: 5xx or no answer
)

// errSupplierKeyUnusable is a stored key no call can use until an operator
// enters it again.
var errSupplierKeyUnusable = errors.New("supplier key is unusable")

// observeSupplierCall counts a call by how it ended. An answer that has begun
// is counted when its body ends, since a supplier can break off part way. It
// runs before hideSupplier replaces an error's body.
func (h *Handler) observeSupplierCall(ctx context.Context, supplier string, resp *http.Response, err error) {
	outcome := supplierOutcome(ctx, resp, err)
	switch {
	case outcome == supplierOK:
		resp.Body = &supplierBody{ReadCloser: resp.Body, ended: func(readErr error) {
			if readErr != nil {
				h.Metrics.ObserveSupplierCall(supplier, supplierOutcome(ctx, nil, readErr))
				return
			}
			h.Metrics.ObserveSupplierCall(supplier, supplierOK)
		}}
		return
	case outcome == supplierRefused && refusesContent(resp):
		outcome = supplierRequest
	}
	h.Metrics.ObserveSupplierCall(supplier, outcome)
}

// supplierBody reports once how a supplier's answer ended: nil at its end or
// when the gateway stopped reading, or the error that broke it off.
type supplierBody struct {
	io.ReadCloser
	once  sync.Once
	ended func(error)
}

func (b *supplierBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		b.once.Do(func() { b.ended(nil) })
	} else if err != nil {
		b.once.Do(func() { b.ended(err) })
	}
	return n, err
}

func (b *supplierBody) Close() error {
	b.once.Do(func() { b.ended(nil) })
	return b.ReadCloser.Close()
}

// refusesContent reports a 403 or 451 about the caller's prompt, as some
// suppliers answer when their moderation flags it. It uses up the body, which
// hideSupplier replaces for these statuses.
func refusesContent(resp *http.Response) bool {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnavailableForLegalReasons {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	text := strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(string(body)))
	for _, sign := range []string{"content policy", "content filter", "moderation"} {
		if strings.Contains(text, sign) {
			return true
		}
	}
	return false
}

// supplierOutcome classifies a finished call. It is empty for a call its
// caller ended or whose own body was too large, which says nothing about the
// supplier.
func supplierOutcome(ctx context.Context, resp *http.Response, err error) string {
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.Is(ctx.Err(), context.Canceled) || errors.As(err, &tooLarge) {
			return ""
		}
		return supplierFailed
	}
	switch status := resp.StatusCode; {
	case status < 300:
		return supplierOK
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusUnprocessableEntity:
		return supplierRequest
	case status == http.StatusTooManyRequests:
		return supplierBusy
	case status < 500 && status != http.StatusRequestTimeout:
		return supplierRefused
	}
	return supplierFailed
}

// hideSupplier drops response headers and error text that describe Gregale's
// supplier account. 400 and 422 describe the caller's own request.
func hideSupplier(resp *http.Response) {
	kept := http.Header{}
	for _, name := range []string{"Content-Type", "Retry-After", ShouldRetryHeader} {
		if value := resp.Header.Get(name); value != "" {
			kept.Set(name, value)
		}
	}
	resp.Header, resp.Trailer = kept, nil
	if resp.StatusCode < 300 || resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
		return
	}
	message := "The model's supplier could not answer this call"
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		message = "The model is busy; try again shortly"
	case resp.StatusCode < 500:
		// A redirect, or a refusal of Gregale's own account.
		resp.StatusCode = http.StatusBadGateway
	}
	resp.Status = http.StatusText(resp.StatusCode)
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"message": message, "type": "gregale_model_error", "code": "gregale_model_unavailable"}})
	_ = resp.Body.Close()
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	resp.Header.Set("Content-Type", "application/json")
}

// suppliedCacheTTL is how long the supplier lets its answer be cached, read
// before hideSupplier drops the headers that say so.
func suppliedCacheTTL(resp *http.Response, ttlSeconds int, now time.Time) int {
	remaining, _, ok := outboundResponseFreshness(resp, time.Duration(ttlSeconds)*time.Second, now)
	if !ok {
		return 0
	}
	return int(remaining / time.Second)
}

// suppliedUsage records usage under the public model name.
func suppliedUsage(integration Integration, usage AIUsage) AIUsage {
	if integration.Supplied != nil {
		usage.Model = integration.Supplied.Name
	}
	return usage
}

// SupplierAuthorization reads and opens the key on every call, so a rotated
// or disabled supplier takes effect at once.
func (r *PostgresSealedCredentialResolver) SupplierAuthorization(ctx context.Context, supplierID string, origin *url.URL) (string, error) {
	id, err := uuid.Parse(supplierID)
	if err != nil {
		return "", errors.New("supplier ID is invalid")
	}
	var sealed []byte
	var current string
	if err := r.pool.QueryRow(ctx, `
		SELECT authorization_sealed, origin FROM ai_model_suppliers
		 WHERE id = $1 AND enabled AND authorization_sealed IS NOT NULL`, id).Scan(&sealed, &current); err != nil {
		return "", fmt.Errorf("supplier credential unavailable: %w", err)
	}
	if parsed, err := url.Parse(current); err != nil || origin == nil || parsed.String() != origin.String() {
		return "", errors.New("supplier origin changed since the call was resolved")
	}
	namespace, plaintext, err := secretbox.OpenBytesMulti(r.identities, sealed)
	if err != nil {
		return "", fmt.Errorf("supplier credential cannot be opened: %w: %w", errSupplierKeyUnusable, err)
	}
	defer clear(plaintext)
	value := string(plaintext)
	if namespace != ManagedAuthorizationSealNamespace || !ValidManagedAuthorization(value) {
		return "", fmt.Errorf("supplier credential namespace or value is invalid: %w", errSupplierKeyUnusable)
	}
	return value, nil
}

// suppliedModelsSQL lists the models a Gregale-supplied integration can call;
// any other integration has none.
const suppliedModelsSQL = `
	SELECT model.name, supplier.id::text, supplier.name, supplier.origin, model.supplier_model, model.kind, model.output_limit_field,
	       model.input_millicents_per_mtok, model.cached_input_millicents_per_mtok, model.output_millicents_per_mtok,
	       model.context_tokens, model.max_output_tokens
	  FROM outbound_integrations integration
	  JOIN ai_model_suppliers supplier ON supplier.enabled
	  JOIN ai_supplied_models model ON model.supplier_id = supplier.id AND model.enabled
	 WHERE integration.id = $1 AND integration.credential_source = 'gregale'`

func scanSuppliedModels(rows pgx.Rows) (map[string]SuppliedModel, error) {
	defer rows.Close()
	var models map[string]SuppliedModel
	for rows.Next() {
		var model SuppliedModel
		var origin string
		if err := rows.Scan(&model.Name, &model.SupplierID, &model.Supplier, &origin, &model.SupplierModel, &model.Kind, &model.OutputField,
			&model.Price.Input, &model.Price.CachedInput, &model.Price.Output, &model.ContextTokens, &model.MaxOutputTokens); err != nil {
			return nil, err
		}
		parsed, err := url.Parse(origin)
		if err != nil {
			return nil, fmt.Errorf("%w: supplier origin is invalid", ErrInvalidIntegration)
		}
		model.Origin = parsed
		model.Price.ModelPrefix, model.Price.CacheWrite = model.Name, model.Price.Input
		if models == nil {
			models = map[string]SuppliedModel{}
		}
		models[model.Name] = model
	}
	return models, rows.Err()
}

// suppliedState is what admission reads for a Gregale-supplied model.
type suppliedState struct {
	// open reports an enabled supplier under its daily cost limit.
	open bool
	// available is the allowance left this month plus credit, never negative.
	available int64
}

// queueSuppliedState reads the wallet after the integration's state row is
// locked. A settlement holds that row until it commits its charge, so a call
// is never missing from both the wallet and the live leases.
//
// Debt is repaid first, whether or not the call is admitted: an account whose
// debt exceeds its allowance is refused every call, so no charge would do it.
func queueSuppliedState(batch *pgx.Batch, integrationID, supplierID, accountID uuid.UUID, plan string) {
	batch.Queue(aimodels.RepayDebtSQL, accountID, plan)
	batch.Queue(`
		SELECT EXISTS (SELECT 1 FROM ai_model_suppliers supplier
		                WHERE supplier.id = $2 AND supplier.enabled
		                  AND supplier.daily_cost_limit_millicents > COALESCE((SELECT day.cost_millicents FROM ai_model_supplier_days day
		                        WHERE day.supplier_id = supplier.id AND day.usage_date = (now() AT TIME ZONE 'UTC')::date), 0)),
		       GREATEST(GREATEST(CASE $3::text WHEN 'hobby' THEN settings.hobby_allowance_millicents
		                                       WHEN 'pro' THEN settings.pro_allowance_millicents
		                                       WHEN 'scale' THEN settings.scale_allowance_millicents ELSE 0 END
		                         - CASE WHEN wallet.allowance_month = (date_trunc('month', now() AT TIME ZONE 'UTC'))::date
		                                THEN wallet.allowance_used_millicents ELSE 0 END, 0)
		                + COALESCE(wallet.credit_millicents, 0), 0)::bigint
		  FROM outbound_integrations integration CROSS JOIN ai_model_settings settings
		  LEFT JOIN ai_model_wallets wallet ON wallet.account_id = integration.account_id
		 WHERE integration.id = $1`, integrationID, supplierID, plan)
}

func scanSuppliedState(results pgx.BatchResults, state *suppliedState) error {
	if _, err := results.Exec(); err != nil {
		return err
	}
	return results.QueryRow().Scan(&state.open, &state.available)
}

// queueSuppliedCharge takes a settled call from the account's allowance, then
// its credit, and adds it to the supplier's day. It runs after the usage
// rollup, whose settled cost it reads (ADR-20261207081550), and last in the
// batch so the shared supplier row is locked briefly.
func queueSuppliedCharge(batch *pgx.Batch, accountID uuid.UUID, plan api.Plan, record AIUsageRecord) {
	if record.CostMillicents == 0 && record.CostFraction == 0 {
		return
	}
	batch.Queue(`INSERT INTO ai_model_wallets (account_id) VALUES ($1) ON CONFLICT DO NOTHING`, accountID)
	batch.Queue(`
		UPDATE ai_model_wallets wallet
		   SET allowance_month = charge.month,
		       allowance_used_millicents = charge.used + LEAST(charge.cost, GREATEST(charge.allowance - charge.used, 0)),
		       credit_millicents = wallet.credit_millicents - (charge.cost - LEAST(charge.cost, GREATEST(charge.allowance - charge.used, 0))),
		       updated_at = now()
		  FROM (SELECT locked.account_id, month.start AS month,
		               CASE WHEN locked.allowance_month = month.start THEN locked.allowance_used_millicents ELSE 0 END AS used,
		               CASE $2::text WHEN 'hobby' THEN settings.hobby_allowance_millicents
		                             WHEN 'pro' THEN settings.pro_allowance_millicents
		                             WHEN 'scale' THEN settings.scale_allowance_millicents ELSE 0 END AS allowance,
		               COALESCE(NULLIF(current_setting('faas.ai_call_cost_millicents', true), '')::bigint, $3::bigint) AS cost
		          FROM (SELECT * FROM ai_model_wallets WHERE account_id = $1 FOR UPDATE) locked
		          CROSS JOIN ai_model_settings settings
		          CROSS JOIN (SELECT (date_trunc('month', now() AT TIME ZONE 'UTC'))::date AS start) month) charge
		 WHERE wallet.account_id = charge.account_id`, accountID, string(plan), record.CostMillicents)
	batch.Queue(`
		INSERT INTO ai_model_supplier_days AS day (supplier_id, usage_date, cost_millicents)
		SELECT supplier.id, (now() AT TIME ZONE 'UTC')::date,
		       COALESCE(NULLIF(current_setting('faas.ai_call_cost_millicents', true), '')::bigint, $2::bigint)
		  FROM ai_model_suppliers supplier WHERE supplier.id = $1
		ON CONFLICT (supplier_id, usage_date) DO UPDATE SET cost_millicents = day.cost_millicents + EXCLUDED.cost_millicents`,
		uuid.MustParse(record.SupplierID), record.CostMillicents)
}
