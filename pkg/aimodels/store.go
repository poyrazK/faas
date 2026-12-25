package aimodels

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
)

// Store reads and writes the model catalog and wallets.
type Store struct{ pool *pgxpool.Pool }

// New returns nil without a pool, so callers can treat the feature as off.
func New(pool *pgxpool.Pool) *Store {
	if pool == nil {
		return nil
	}
	return &Store{pool: pool}
}

// RepayDebtSQL moves this month's unused allowance ($2 is the plan) into the
// negative credit of account $1. Without it a debt would be taken off every
// month's allowance and never end. An account without debt writes nothing.
const RepayDebtSQL = `
	UPDATE ai_model_wallets wallet
	   SET allowance_month = month.start,
	       allowance_used_millicents = this.used + LEAST(this.allowance - this.used, -wallet.credit_millicents),
	       credit_millicents = wallet.credit_millicents + LEAST(this.allowance - this.used, -wallet.credit_millicents),
	       updated_at = now()
	  FROM (SELECT locked.account_id,
	               CASE WHEN locked.allowance_month = (date_trunc('month', now() AT TIME ZONE 'UTC'))::date
	                    THEN locked.allowance_used_millicents ELSE 0 END AS used,
	               CASE $2::text WHEN 'hobby' THEN settings.hobby_allowance_millicents
	                             WHEN 'pro' THEN settings.pro_allowance_millicents
	                             WHEN 'scale' THEN settings.scale_allowance_millicents ELSE 0 END AS allowance
	          FROM (SELECT * FROM ai_model_wallets WHERE account_id = $1 AND credit_millicents < 0 FOR UPDATE) locked
	          CROSS JOIN ai_model_settings settings) this
	  CROSS JOIN (SELECT (date_trunc('month', now() AT TIME ZONE 'UTC'))::date AS start) month
	 WHERE wallet.account_id = this.account_id AND this.allowance > this.used`

func storeError(operation string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505", "23503", "23001":
			return fmt.Errorf("%s: %w", operation, ErrConflict)
		case "23514", "22003":
			return fmt.Errorf("%s: %w", operation, ErrInvalid)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

// Suppliers lists every supplier with today's settled cost.
func (s *Store) Suppliers(ctx context.Context) ([]Supplier, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT supplier.id::text, supplier.name, supplier.origin, supplier.authorization_sealed IS NOT NULL,
		       supplier.resale_approval, supplier.daily_cost_limit_millicents, COALESCE(day.cost_millicents, 0),
		       supplier.enabled, supplier.updated_at
		  FROM ai_model_suppliers supplier
		  LEFT JOIN ai_model_supplier_days day
		    ON day.supplier_id = supplier.id AND day.usage_date = (now() AT TIME ZONE 'UTC')::date
		 ORDER BY supplier.name`)
	if err != nil {
		return nil, storeError("list AI model suppliers", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Supplier, error) {
		var v Supplier
		err := row.Scan(&v.ID, &v.Name, &v.Origin, &v.KeyConfigured, &v.ResaleApproval, &v.DailyCostLimitMillicents,
			&v.SpentTodayMillicents, &v.Enabled, &v.UpdatedAt)
		return v, err
	})
	return out, storeError("list AI model suppliers", err)
}

// PutSupplier creates or replaces the supplier with the update's name. A new
// origin needs a new key, so a stored key is never sent to another host. The
// proposed row carries the stored key because Postgres checks its constraints
// before it looks for a conflict.
func (s *Store) PutSupplier(ctx context.Context, update SupplierUpdate) error {
	if !update.Valid() {
		return ErrInvalid
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO ai_model_suppliers AS supplier
		    (id, name, origin, authorization_sealed, resale_approval, daily_cost_limit_millicents, enabled)
		VALUES ($1, $2, $3, COALESCE($4::bytea, (SELECT stored.authorization_sealed FROM ai_model_suppliers stored WHERE stored.name = $2)),
		        $5, $6, $7)
		ON CONFLICT (name) DO UPDATE SET
		    origin = EXCLUDED.origin,
		    authorization_sealed = COALESCE($4::bytea, supplier.authorization_sealed),
		    resale_approval = EXCLUDED.resale_approval,
		    daily_cost_limit_millicents = EXCLUDED.daily_cost_limit_millicents,
		    enabled = EXCLUDED.enabled, updated_at = now()
		 WHERE supplier.origin = EXCLUDED.origin OR $4::bytea IS NOT NULL
		    OR supplier.authorization_sealed IS NULL`,
		uuid.New(), update.Name, update.Origin, update.SealedKey, update.ResaleApproval, update.DailyCostLimitMillicents, update.Enabled)
	if err != nil {
		return storeError("save AI model supplier", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// Models lists models by name; onlyServed leaves out those a customer cannot
// call.
func (s *Store) Models(ctx context.Context, onlyServed bool) ([]Model, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT model.name, supplier.name, model.supplier_model, model.kind, model.output_limit_field,
		       model.input_millicents_per_mtok, model.cached_input_millicents_per_mtok, model.output_millicents_per_mtok,
		       model.context_tokens, model.max_output_tokens, model.enabled, model.updated_at
		  FROM ai_supplied_models model
		  JOIN ai_model_suppliers supplier ON supplier.id = model.supplier_id
		 WHERE NOT $1::boolean OR (model.enabled AND supplier.enabled)
		 ORDER BY model.name`, onlyServed)
	if err != nil {
		return nil, storeError("list supplied AI models", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Model, error) {
		var m Model
		err := row.Scan(&m.Name, &m.Supplier, &m.SupplierModel, &m.Kind, &m.OutputLimitField, &m.InputMillicentsPerMTok,
			&m.CachedInputMillicentsPerMTok, &m.OutputMillicentsPerMTok, &m.ContextTokens, &m.MaxOutputTokens, &m.Enabled, &m.UpdatedAt)
		return m, err
	})
	return out, storeError("list supplied AI models", err)
}

// PutModel creates or replaces a model.
func (s *Store) PutModel(ctx context.Context, m Model) error {
	if !m.Valid() {
		return ErrInvalid
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO ai_supplied_models
		    (name, supplier_id, supplier_model, kind, output_limit_field, input_millicents_per_mtok,
		     cached_input_millicents_per_mtok, output_millicents_per_mtok, context_tokens, max_output_tokens, enabled)
		SELECT $1, supplier.id, $3, $4, $5, $6, $7, $8, $9, $10, $11 FROM ai_model_suppliers supplier WHERE supplier.name = $2
		ON CONFLICT (name) DO UPDATE SET
		    supplier_id = EXCLUDED.supplier_id, supplier_model = EXCLUDED.supplier_model, kind = EXCLUDED.kind,
		    output_limit_field = EXCLUDED.output_limit_field,
		    input_millicents_per_mtok = EXCLUDED.input_millicents_per_mtok,
		    cached_input_millicents_per_mtok = EXCLUDED.cached_input_millicents_per_mtok,
		    output_millicents_per_mtok = EXCLUDED.output_millicents_per_mtok,
		    context_tokens = EXCLUDED.context_tokens, max_output_tokens = EXCLUDED.max_output_tokens,
		    enabled = EXCLUDED.enabled, updated_at = now()`,
		m.Name, m.Supplier, m.SupplierModel, m.Kind, m.OutputLimitField, m.InputMillicentsPerMTok,
		m.CachedInputMillicentsPerMTok, m.OutputMillicentsPerMTok, m.ContextTokens, m.MaxOutputTokens, m.Enabled)
	if err != nil {
		return storeError("save supplied AI model", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Allowances reads the monthly allowances.
func (s *Store) Allowances(ctx context.Context) (Allowances, error) {
	var a Allowances
	err := s.pool.QueryRow(ctx, `
		SELECT hobby_allowance_millicents, pro_allowance_millicents, scale_allowance_millicents FROM ai_model_settings`).
		Scan(&a.HobbyMillicents, &a.ProMillicents, &a.ScaleMillicents)
	return a, storeError("read AI model allowances", err)
}

// SetAllowances replaces the monthly allowances; the next call uses them.
func (s *Store) SetAllowances(ctx context.Context, a Allowances) error {
	if !a.Valid() {
		return ErrInvalid
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE ai_model_settings SET hobby_allowance_millicents = $1, pro_allowance_millicents = $2,
		       scale_allowance_millicents = $3, updated_at = now()`, a.HobbyMillicents, a.ProMillicents, a.ScaleMillicents)
	return storeError("save AI model allowances", err)
}

// Balance reads an account's allowance and credit.
func (s *Store) Balance(ctx context.Context, accountID string) (Balance, error) {
	var b Balance
	var now time.Time
	var plan string
	if err := s.pool.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1`, accountID).Scan(&plan); err != nil {
		return b, storeError("read AI model balance", err)
	}
	if _, err := s.pool.Exec(ctx, RepayDebtSQL, accountID, plan); err != nil {
		return b, storeError("read AI model balance", err)
	}
	err := s.pool.QueryRow(ctx, `
		SELECT now(), COALESCE(wallet.credit_millicents, 0),
		       CASE account.plan WHEN 'hobby' THEN settings.hobby_allowance_millicents
		                         WHEN 'pro' THEN settings.pro_allowance_millicents
		                         WHEN 'scale' THEN settings.scale_allowance_millicents ELSE 0 END,
		       CASE WHEN wallet.allowance_month = (date_trunc('month', now() AT TIME ZONE 'UTC'))::date
		            THEN wallet.allowance_used_millicents ELSE 0 END
		  FROM accounts account CROSS JOIN ai_model_settings settings
		  LEFT JOIN ai_model_wallets wallet ON wallet.account_id = account.id
		 WHERE account.id = $1`, accountID).Scan(&now, &b.CreditMillicents, &b.AllowanceMillicents, &b.AllowanceUsedMillicents)
	if err != nil {
		return b, storeError("read AI model balance", err)
	}
	b.AvailableMillicents = max(max(b.AllowanceMillicents-b.AllowanceUsedMillicents, 0)+b.CreditMillicents, 0)
	now = now.UTC()
	b.AllowanceResetsAt = time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return b, nil
}

// Entries lists an account's newest credit changes.
func (s *Store) Entries(ctx context.Context, accountID string, limit int) ([]Entry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, kind, amount_millicents, note, created_at FROM ai_model_credit_entries
		 WHERE account_id = $1 ORDER BY created_at DESC, id LIMIT $2`, accountID, limit)
	if err != nil {
		return nil, storeError("list AI model credit", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var e Entry
		err := row.Scan(&e.ID, &e.Kind, &e.AmountMillicents, &e.Note, &e.CreatedAt)
		return e, err
	})
	return out, storeError("list AI model credit", err)
}

// Grant adds operator credit. requestID makes a retried grant count once: it
// returns false when that request already granted this credit, and ErrConflict
// when it made another grant.
func (s *Store) Grant(ctx context.Context, accountID, requestID string, amount int64, note string) (bool, error) {
	if amount < 1 || amount > api.AIModelCreditGrantMaxMillicents || requestID == "" || len(requestID) > 128 || len(note) > 500 {
		return false, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, storeError("grant AI model credit", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	added, err := applyEntry(ctx, tx, entryWrite{account: accountID, kind: EntryGrant, amount: amount, provider: "operator", ref: requestID, note: note})
	if err != nil {
		return false, err
	}
	if !added {
		var same bool
		if err := tx.QueryRow(ctx, `
			SELECT account_id = $2 AND amount_millicents = $3 FROM ai_model_credit_entries
			 WHERE provider = 'operator' AND kind = 'grant' AND provider_ref = $1`, requestID, accountID, amount).Scan(&same); err != nil {
			return false, storeError("grant AI model credit", err)
		}
		if !same {
			return false, fmt.Errorf("grant AI model credit: %w", ErrConflict)
		}
	}
	return added, storeError("grant AI model credit", tx.Commit(ctx))
}

// Purchase credits a paid pack once per provider order, less any refund that
// arrived before it.
func (s *Store) Purchase(ctx context.Context, accountID, provider, orderID string, amount, paidCents int64) error {
	if amount < 1 || provider == "" || orderID == "" || paidCents < 0 {
		return ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return storeError("buy AI model credit", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOrder(ctx, tx, provider, orderID); err != nil {
		return err
	}
	if _, err := applyEntry(ctx, tx, entryWrite{account: accountID, kind: EntryPurchase, amount: amount, provider: provider, ref: orderID, order: orderID, paid: &paidCents}); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
		DELETE FROM ai_model_early_refunds WHERE provider = $1 AND order_ref = $2 RETURNING refund_ref, refunded_cents`, provider, orderID)
	if err != nil {
		return storeError("buy AI model credit", err)
	}
	type early struct {
		Ref   string
		Cents int64
	}
	refunds, err := pgx.CollectRows(rows, pgx.RowToStructByPos[early])
	if err != nil {
		return storeError("buy AI model credit", err)
	}
	for _, refund := range refunds {
		if _, err := refundOrder(ctx, tx, provider, orderID, refund.Ref, refund.Cents); err != nil {
			return err
		}
	}
	return storeError("buy AI model credit", tx.Commit(ctx))
}

// lockOrder makes one order's purchase and refunds take turns, so neither
// misses the other.
func lockOrder(ctx context.Context, tx pgx.Tx, provider, orderID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('gregale:ai-credit-order:' || $1::text || ':' || $2::text, 0))`, provider, orderID)
	return storeError("lock AI model credit order", err)
}

type entryWrite struct {
	account, kind        string
	amount               int64
	provider, ref, order string
	paid                 *int64
	note                 string
}

// applyEntry writes the ledger row and moves the wallet. A reference already
// in the ledger changes nothing and returns false.
func applyEntry(ctx context.Context, tx pgx.Tx, entry entryWrite) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO ai_model_credit_entries (id, account_id, kind, amount_millicents, provider, provider_ref, order_ref, paid_cents, note)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9)
		ON CONFLICT (provider, kind, provider_ref) WHERE provider_ref IS NOT NULL DO NOTHING`,
		uuid.New(), entry.account, entry.kind, entry.amount, entry.provider, entry.ref, entry.order, entry.paid, entry.note)
	if err != nil {
		return false, storeError("record AI model credit", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO ai_model_wallets AS wallet (account_id, credit_millicents) VALUES ($1, $2)
		ON CONFLICT (account_id) DO UPDATE
		   SET credit_millicents = wallet.credit_millicents + EXCLUDED.credit_millicents, updated_at = now()`, entry.account, entry.amount)
	return err == nil, storeError("change AI model credit", err)
}

// Refund takes back the refunded share of a pack, never more than the pack in
// total. Providers do not deliver events in order, and a refund does not say
// what its order bought: with no purchase recorded it returns false and keeps
// the refund for Purchase to apply.
func (s *Store) Refund(ctx context.Context, provider, orderID, refundID string, refundedCents int64) (bool, error) {
	if provider == "" || orderID == "" || refundID == "" || refundedCents < 1 {
		return false, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, storeError("refund AI model credit", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockOrder(ctx, tx, provider, orderID); err != nil {
		return false, err
	}
	known, err := refundOrder(ctx, tx, provider, orderID, refundID, refundedCents)
	if err != nil {
		return false, err
	}
	if !known {
		if err := keepEarlyRefund(ctx, tx, provider, orderID, refundID, refundedCents); err != nil {
			return false, err
		}
	}
	return known, storeError("refund AI model credit", tx.Commit(ctx))
}

// keepEarlyRefund stores a refund whose order bought no pack so far. Most are
// refunds of other orders, so rows are dropped after 90 days, long after a
// provider stops redelivering.
func keepEarlyRefund(ctx context.Context, tx pgx.Tx, provider, orderID, refundID string, refundedCents int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM ai_model_early_refunds WHERE created_at < now() - interval '90 days'`); err != nil {
		return storeError("refund AI model credit", err)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO ai_model_early_refunds (provider, refund_ref, order_ref, refunded_cents) VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING`, provider, refundID, orderID, refundedCents)
	return storeError("refund AI model credit", err)
}

func refundOrder(ctx context.Context, tx pgx.Tx, provider, orderID, refundID string, refundedCents int64) (bool, error) {
	var account string
	var bought, paid int64
	err := tx.QueryRow(ctx, `
		SELECT account_id::text, amount_millicents, COALESCE(paid_cents, 0) FROM ai_model_credit_entries
		 WHERE provider = $1 AND kind = 'purchase' AND provider_ref = $2 FOR UPDATE`, provider, orderID).Scan(&account, &bought, &paid)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storeError("refund AI model credit", err)
	}
	var returned int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(-sum(amount_millicents), 0)::bigint FROM ai_model_credit_entries
		 WHERE provider = $1 AND kind = 'refund' AND order_ref = $2`, provider, orderID).Scan(&returned); err != nil {
		return false, storeError("refund AI model credit", err)
	}
	amount := min(refundShare(bought, paid, refundedCents), bought-returned)
	if amount > 0 {
		if _, err := applyEntry(ctx, tx, entryWrite{account: account, kind: EntryRefund, amount: -amount, provider: provider, ref: refundID, order: orderID}); err != nil {
			return false, err
		}
	}
	return true, nil
}

// refundShare is the credit a refund returns, rounded up. paid includes tax,
// as the refund does.
func refundShare(bought, paid, refunded int64) int64 {
	if paid <= 0 || refunded >= paid {
		return bought
	}
	// bought is at most 1e10 millicents and refunded a cent amount below
	// paid, so split the product to stay inside int64.
	whole, rest := bought/paid, bought%paid
	return whole*refunded + (rest*refunded+paid-1)/paid
}

// Connect returns the account's Gregale-supplied integration, creating it on
// first use.
func (s *Store) Connect(ctx context.Context, accountID string, maxIntegrations int) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", storeError("connect Gregale models", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var plan string
	if err := tx.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1 FOR UPDATE`, accountID).Scan(&plan); err != nil {
		return "", storeError("connect Gregale models", err)
	}
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM outbound_integrations WHERE account_id = $1 AND credential_source = 'gregale'`, accountID).Scan(&id)
	if err == nil {
		return id, storeError("connect Gregale models", tx.Commit(ctx))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", storeError("connect Gregale models", err)
	}
	policy, ok := api.AIOutboundRequestPolicyForPlan(api.Plan(plan))
	if !ok || api.Plan(plan) == api.PlanFree {
		return "", ErrInvalid
	}
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM outbound_integrations WHERE account_id = $1 AND owner_kind = 'customer' AND enabled`, accountID).Scan(&active); err != nil {
		return "", storeError("connect Gregale models", err)
	}
	if active >= maxIntegrations {
		return "", ErrLimit
	}
	id = uuid.NewString()
	// The account may already use the plain name for an integration of its own.
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbound_integrations
		    (id, account_id, name, origin, token_hash, rate_per_second, burst, max_in_flight, request_timeout_ms, max_retries,
		     response_cache_ttl_seconds, circuit_breaker_failure_threshold, circuit_breaker_open_seconds, retry_budget_per_minute,
		     enabled, provider_auth_mode, allowed_methods, allowed_path_prefixes, credential_source, owner_kind, ai_provider)
		VALUES ($1::uuid, $2, CASE WHEN EXISTS (SELECT 1 FROM outbound_integrations WHERE account_id = $2 AND name = 'gregale')
		                     THEN 'gregale-' || left($1::text, 8) ELSE 'gregale' END,
		        $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, true, 'managed', $14, $15, 'gregale', 'customer', 'openai')`,
		id, accountID, IntegrationOrigin, make([]byte, 32), policy.RatePerSecond, policy.Burst, policy.MaxInFlight,
		policy.RequestTimeoutMS, policy.MaxRetries, policy.ResponseCacheTTLSeconds, policy.CircuitBreakerFailureThreshold,
		policy.CircuitBreakerOpenSeconds, policy.RetryBudgetPerMinute, []string{http.MethodGet, http.MethodPost},
		[]string{PathChatCompletions, PathEmbeddings, PathModels}); err != nil {
		return "", storeError("connect Gregale models", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ai_model_wallets (account_id) VALUES ($1) ON CONFLICT DO NOTHING`, accountID); err != nil {
		return "", storeError("connect Gregale models", err)
	}
	return id, storeError("connect Gregale models", tx.Commit(ctx))
}
