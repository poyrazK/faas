package aitasks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Refusal is an ErrConflict that tells the operator what to change. Limit is
// zero unless a quota refused the request.
type Refusal struct {
	Reason          string
	Limit, Observed int
}

func (r *Refusal) Error() string        { return r.Reason }
func (r *Refusal) Is(target error) bool { return target == ErrConflict }

func refuse(reason string) error { return &Refusal{Reason: reason} }

// explainPins names the first condition of pins that c fails. Only operator
// requests ask: the app's own traffic gets a bare ErrConflict without the
// extra query. Keep the conditions in step with pins.
func explainPins(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig) error {
	var reason string
	err := tx.QueryRow(ctx, `WITH routes AS (
 SELECT * FROM outbound_ai_routes WHERE account_id=$1 AND id IN ($3,$4)
), targets AS (
 SELECT t.position,t.route_id,coalesce(t.model,'')<>'' AS has_model,z.app_id IS NOT NULL AS bound,
 i.enabled IS TRUE AS enabled,i.ai_provider IS NOT NULL AS ai
 FROM outbound_ai_route_targets t JOIN routes r ON r.id=t.route_id
 LEFT JOIN outbound_app_bindings z ON z.app_id=$2 AND z.account_id=$1 AND z.integration_id=t.integration_id
 LEFT JOIN outbound_integrations i ON i.id=t.integration_id AND i.account_id=$1
)
SELECT CASE
 WHEN EXISTS(SELECT FROM apps WHERE id=$2 AND account_id=$1 AND status='evicted_cold') THEN 'The app is parked. Wake it first.'
 WHEN NOT EXISTS(SELECT FROM apps WHERE id=$2 AND account_id=$1 AND status='active') THEN 'The app is not active.'
 WHEN EXISTS(SELECT FROM apps WHERE id=$2 AND coalesce(preview_of_slug,'')<>'') THEN 'A preview app cannot run a task canary. Use the production app.'
 WHEN NOT EXISTS(SELECT FROM deployments WHERE id=$7 AND app_id=$2) THEN 'The deployment does not belong to this app.'
 WHEN NOT EXISTS(SELECT FROM deployments WHERE id=$7 AND scope IN ('','default','production')) THEN 'The deployment is not a production deployment.'
 WHEN NOT EXISTS(SELECT FROM deployments WHERE id=$7 AND status='live') THEN 'The deployment is not live.'
 WHEN NOT EXISTS(SELECT FROM outbound_ai_prompts WHERE id=$5 AND account_id=$1) THEN 'The prompt does not exist.'
 WHEN NOT EXISTS(SELECT FROM outbound_ai_prompts WHERE id=$5 AND live_version=$6) THEN 'The prompt version is not the live version.'
 WHEN NOT EXISTS(SELECT FROM routes WHERE id=$3) THEN 'The control route does not exist.'
 WHEN NOT EXISTS(SELECT FROM routes WHERE id=$4) THEN 'The candidate route does not exist.'
 WHEN NOT EXISTS(SELECT FROM outbound_ai_prompt_versions WHERE prompt_id=$5 AND version=$6 AND route_id=$3) THEN 'The prompt version does not use the control route.'
 WHEN EXISTS(SELECT FROM routes WHERE format<>'openai') THEN 'Both routes must use the openai format.'
 WHEN EXISTS(SELECT FROM routes WHERE strategy<>'ordered') THEN 'Both routes must use the ordered strategy.'
 WHEN EXISTS(SELECT FROM outbound_ai_route_canaries WHERE route_id IN ($3,$4) AND state='active') THEN 'A route canary is active on the control or candidate route. Finish it first.'
 WHEN EXISTS(SELECT FROM outbound_ai_prompt_canaries WHERE prompt_id=$5 AND state='active') THEN 'A prompt canary is active on this prompt. Finish it first.'
 WHEN (SELECT count(DISTINCT route_id) FROM targets WHERE position=1)<2 THEN 'Both routes need a first target.'
 WHEN EXISTS(SELECT FROM targets WHERE NOT bound) THEN 'A route target uses an integration that is not bound to this app.'
 WHEN EXISTS(SELECT FROM targets WHERE NOT enabled) THEN 'A route target uses a disabled integration.'
 WHEN EXISTS(SELECT FROM targets WHERE NOT ai) THEN 'A route target uses an integration without an AI provider.'
 WHEN EXISTS(SELECT FROM targets WHERE NOT has_model) THEN 'Every route target needs an explicit model.'
 ELSE 'The deployment, prompt or routes changed during the request. Try again.' END`,
		account, app, c.Control, c.Candidate, c.PromptID, c.Version, c.Deployment).Scan(&reason)
	if err != nil {
		return err
	}
	return refuse(reason)
}

// operatorPins is pins with a reason on refusal.
func operatorPins(ctx context.Context, tx pgx.Tx, account, app string, c RolloutConfig) (Rollout, error) {
	r, err := pins(ctx, tx, account, app, c)
	if errors.Is(err, ErrConflict) {
		return r, explainPins(ctx, tx, account, app, c)
	}
	return r, err
}
