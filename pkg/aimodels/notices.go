package aimodels

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// Balance levels: ok, low (at most AIModelBalanceLowPercent of the money
// left) and out (at most AIModelBalanceOutPercent).
const (
	LevelOK  = "ok"
	LevelLow = "low"
	LevelOut = "out"
)

// BalanceNotice is an account whose balance reached a level it has not been
// emailed about.
type BalanceNotice struct {
	AccountID string
	Level     string
	// AvailableMillicents is what was left when the level was reached, so a
	// retried email says the same.
	AvailableMillicents int64
	AllowanceMillicents int64
	// FilledAt is when money last came in; each level is emailed once per fill.
	FilledAt time.Time
	// IntegrationID is the account's connection; empty once deleted.
	IntegrationID string
}

// updateBalanceNoticesSQL compares every paid account's balance with what it
// was at the last check. Money that came in (a purchase, a grant, a new
// month's allowance) starts over from what the account had plus what it got,
// even if it is already spent. A refund starts over from what it left: the
// owner asked for that money back and did not use it up.
const updateBalanceNoticesSQL = `
	WITH wallet AS (
		SELECT wallet.account_id, month.start AS month, plan.allowance, ledger.added, ledger.refunded,
		       GREATEST(wallet.credit_millicents, 0) AS credit,
		       GREATEST(GREATEST(plan.allowance - CASE WHEN wallet.allowance_month = month.start
		                                               THEN wallet.allowance_used_millicents ELSE 0 END, 0)
		                + wallet.credit_millicents, 0) AS available
		  FROM ai_model_wallets wallet
		  JOIN accounts account ON account.id = wallet.account_id AND account.status IN ('active', 'past_due')
		  CROSS JOIN ai_model_settings settings
		  CROSS JOIN (SELECT (date_trunc('month', now() AT TIME ZONE 'UTC'))::date AS start) month
		  CROSS JOIN LATERAL (SELECT CASE account.plan WHEN 'hobby' THEN settings.hobby_allowance_millicents
		                                               WHEN 'pro' THEN settings.pro_allowance_millicents
		                                               ELSE settings.scale_allowance_millicents END AS allowance) plan
		  CROSS JOIN LATERAL (SELECT COALESCE(sum(amount_millicents) FILTER (WHERE amount_millicents > 0), 0)::bigint AS added,
		                             COALESCE(-sum(amount_millicents) FILTER (WHERE amount_millicents < 0), 0)::bigint AS refunded
		                        FROM ai_model_credit_entries entry WHERE entry.account_id = wallet.account_id) ledger
		 WHERE account.plan IN ('hobby', 'pro', 'scale')
	), compared AS (
		SELECT wallet.*, seen.allowance_month AS seen_month, seen.full_millicents AS seen_full, seen.available_millicents AS seen_available,
		       seen.level AS seen_level, seen.level_millicents AS seen_level_millicents, seen.filled_at AS seen_filled_at,
		       seen.mail_after AS seen_mail_after, seen.account_id IS NULL AS is_new,
		       wallet.added - seen.added_millicents AS got, wallet.refunded - seen.refunded_millicents AS returned,
		       COALESCE(seen.allowance_month <> wallet.month AND wallet.allowance > 0, false) AS renewed
		  FROM wallet LEFT JOIN ai_model_balance_notices seen ON seen.account_id = wallet.account_id
	), filled AS (
		SELECT compared.*, is_new OR renewed OR got <> 0 OR returned <> 0 OR available > seen_available AS is_filled
		  FROM compared
	), sized AS (
		SELECT filled.*,
		       CASE WHEN is_new THEN GREATEST(available, allowance + GREATEST(added - refunded, 0))
		            WHEN is_filled THEN GREATEST(available, seen_available + got - returned, CASE WHEN renewed THEN allowance + credit ELSE 0 END)
		            ELSE seen_full END AS full_now
		  FROM filled
	), leveled AS (
		SELECT sized.*,
		       CASE WHEN full_now = 0 THEN 'ok'
		            WHEN available * 100 <= full_now * $1::bigint THEN 'out'
		            WHEN available * 100 <= full_now * $2::bigint THEN 'low'
		            ELSE 'ok' END AS level_now,
		       CASE WHEN is_filled THEN 'ok' ELSE seen_level END AS level_before
		  FROM sized
	)
	INSERT INTO ai_model_balance_notices AS notice
	       (account_id, allowance_month, full_millicents, available_millicents, added_millicents, refunded_millicents,
	        level, level_millicents, filled_at, mail_after, updated_at)
	SELECT account_id, month, full_now, available, added, refunded, level_now,
	       CASE WHEN level_now = level_before AND NOT is_filled THEN seen_level_millicents ELSE available END,
	       CASE WHEN is_filled THEN now() ELSE seen_filled_at END,
	       CASE WHEN level_now = 'ok' THEN NULL
	            WHEN level_now = level_before THEN seen_mail_after
	            ELSE now() END,
	       now()
	  FROM leveled
	 WHERE is_filled OR available <> seen_available OR month <> seen_month
	ON CONFLICT (account_id) DO UPDATE
	   SET allowance_month = EXCLUDED.allowance_month, full_millicents = EXCLUDED.full_millicents,
	       available_millicents = EXCLUDED.available_millicents, added_millicents = EXCLUDED.added_millicents,
	       refunded_millicents = EXCLUDED.refunded_millicents, level = EXCLUDED.level, level_millicents = EXCLUDED.level_millicents,
	       filled_at = EXCLUDED.filled_at, mail_after = EXCLUDED.mail_after, updated_at = EXCLUDED.updated_at`

// ClaimBalanceNotices checks every balance and claims at most limit emails
// that are due. A claim not finished is due again after lease.
func (s *Store) ClaimBalanceNotices(ctx context.Context, limit int, lease time.Duration) ([]BalanceNotice, error) {
	if _, err := s.pool.Exec(ctx, updateBalanceNoticesSQL, api.AIModelBalanceOutPercent, api.AIModelBalanceLowPercent); err != nil {
		return nil, storeError("check AI model balances", err)
	}
	rows, err := s.pool.Query(ctx, `
		UPDATE ai_model_balance_notices notice SET mail_after = now() + make_interval(secs => $2)
		  FROM (SELECT waiting.account_id FROM ai_model_balance_notices waiting
		          JOIN accounts payer ON payer.id = waiting.account_id AND payer.status IN ('active', 'past_due') AND payer.plan IN ('hobby', 'pro', 'scale')
		         WHERE waiting.mail_after <= now() ORDER BY waiting.mail_after LIMIT $1 FOR UPDATE OF waiting SKIP LOCKED) due
		  JOIN accounts account ON account.id = due.account_id
		  CROSS JOIN ai_model_settings settings
		 WHERE notice.account_id = due.account_id
		RETURNING notice.account_id::text, notice.level, notice.level_millicents,
		          CASE account.plan WHEN 'hobby' THEN settings.hobby_allowance_millicents
		                            WHEN 'pro' THEN settings.pro_allowance_millicents
		                            WHEN 'scale' THEN settings.scale_allowance_millicents ELSE 0 END,
		          notice.filled_at,
		          COALESCE((SELECT integration.id::text FROM outbound_integrations integration
		                     WHERE integration.account_id = notice.account_id AND integration.credential_source = 'gregale' LIMIT 1), '')`, limit, lease.Seconds())
	if err != nil {
		return nil, storeError("claim AI model balance notices", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[BalanceNotice])
	return out, storeError("claim AI model balance notices", err)
}

// FinishBalanceNotice ends a claimed notice. A level reached, or money that
// came in, since the claim keeps its own email.
func (s *Store) FinishBalanceNotice(ctx context.Context, n BalanceNotice) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ai_model_balance_notices SET mail_after = NULL
		 WHERE account_id = $1 AND level = $2 AND filled_at = $3`, n.AccountID, n.Level, n.FilledAt)
	return storeError("finish AI model balance notice", err)
}

// SupplierSpend is an enabled supplier's cost today against its daily limit.
type SupplierSpend struct {
	Supplier                 string
	SpentMillicents          int64
	DailyCostLimitMillicents int64
}

// SupplierSpendToday lists the enabled suppliers' cost this UTC day.
func (s *Store) SupplierSpendToday(ctx context.Context) ([]SupplierSpend, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT supplier.name, COALESCE(day.cost_millicents, 0), supplier.daily_cost_limit_millicents
		  FROM ai_model_suppliers supplier
		  LEFT JOIN ai_model_supplier_days day ON day.supplier_id = supplier.id AND day.usage_date = (now() AT TIME ZONE 'UTC')::date
		 WHERE supplier.enabled ORDER BY supplier.name`)
	if err != nil {
		return nil, storeError("read AI model supplier spend", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[SupplierSpend])
	return out, storeError("read AI model supplier spend", err)
}

// EventPurchaseUnmatched records a paid credit pack that no account got.
const EventPurchaseUnmatched = "ai_model.credit_purchase_unmatched"

// UnmatchedPurchases counts the paid credit packs no account got within the
// last window.
func (s *Store) UnmatchedPurchases(ctx context.Context, window time.Duration) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM events WHERE kind = $1 AND at > now() - make_interval(secs => $2)`,
		EventPurchaseUnmatched, window.Seconds()).Scan(&n)
	return n, storeError("count unmatched AI credit purchases", err)
}
