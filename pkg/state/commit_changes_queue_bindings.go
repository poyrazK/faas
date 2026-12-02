package state

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Capture activation takes the same locks as standalone queue edits. The
// declaration is immutable once staged. Locking the release still determines
// whether this activation is allowed to change its app's bindings.
func lockCommitChangesQueueBindings(ctx context.Context, tx pgx.Tx, account, app, deployment string) ([]QueueBinding, error) {
	if deployment == "" {
		return nil, nil
	}
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT commit_changes_intent->'queue_bindings' FROM deployments
 WHERE id=$1::uuid AND app_id=$2::uuid`, deployment, app).Scan(&raw); err != nil {
		return nil, mapErr(err)
	}
	if raw == nil {
		return nil, nil
	}
	var bindings []QueueBinding
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return nil, err
	}
	for i := range bindings {
		if bytes.Equal(bindings[i].RetryPolicyJSON, []byte("null")) {
			bindings[i].RetryPolicyJSON = nil
		}
	}
	owner, err := queuePolicyAccountDB(ctx, tx, account, app, true)
	if err != nil {
		return nil, err
	}
	q := sqlc.New()
	if _, err := q.QueueConsumerLockApp(ctx, tx, sqlc.QueueConsumerLockAppParams{AccountID: mustPgUUID(account), AppID: mustPgUUID(app)}); err != nil {
		return nil, mapErr(err)
	}
	if !owner.ResourceOwnershipEnabled {
		// Queue consumers and the explicit pause both acquire this account
		// lock before changing the source row.
		if _, err := q.QueueConsumerLockAccount(ctx, tx, mustPgUUID(account)); err != nil {
			return nil, mapErr(err)
		}
	}
	return bindings, nil
}

// applyCommitChangesQueueBindings publishes the binding and any push consumer
// with the capture destination. Omitted declarations leave bindings alone.
func (s *PgStore) applyCommitChangesQueueBindings(ctx context.Context, tx pgx.Tx, account, app, deployment string, bindings []QueueBinding) error {
	if bindings == nil {
		return nil
	}
	rows, err := sqlc.New().ListQueueBindingHistoryForApp(ctx, tx, sqlc.ListQueueBindingHistoryForAppParams{
		AccountID: mustPgUUID(account), AppID: mustPgUUID(app),
	})
	if err != nil {
		return mapErr(err)
	}
	// Older production intents carried only the capture declaration. Record
	// the existing bindings on the preceding release before replacing them.
	// Its queue must still be enabled in this app for the snapshot to apply.
	previous := make([]QueueBinding, 0, len(rows))
	for _, record := range rows {
		binding := queueConsumerBindingFromSQL(record)
		if binding.DeploymentScope == "" && binding.RetiredAt == nil {
			previous = append(previous, binding)
		}
	}
	snapshot, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `WITH prior AS (
 SELECT d.id FROM deployments d WHERE d.app_id=$1::uuid AND d.id<>$2::uuid
 AND d.commit_changes_reconciled_at IS NOT NULL AND `+commitChangesParticipatingProduction+`
 ORDER BY `+commitChangesPromotion+` DESC,d.revision DESC,d.id DESC LIMIT 1
 ) UPDATE deployments d SET commit_changes_intent=d.commit_changes_intent || jsonb_build_object('queue_bindings',$3::jsonb)
 WHERE d.id=(SELECT id FROM prior) AND jsonb_typeof(d.commit_changes_intent)='object'
 AND NOT (d.commit_changes_intent ? 'queue_bindings')
 AND EXISTS (SELECT 1 FROM queue_bindings b WHERE b.app_id=d.app_id AND b.deployment_scope=''
  AND b.queue_name=d.commit_changes_intent->>'queue_name' AND b.enabled AND b.retired_at IS NULL)`, app, deployment, snapshot); err != nil {
		return err
	}

	wanted := make(map[string]QueueBinding, len(bindings))
	for _, binding := range bindings {
		wanted[binding.Name] = binding
	}
	for _, row := range previous {
		binding, ok := wanted[row.Name]
		var patch UpdateQueueBindingParams
		if !ok {
			if !row.Enabled {
				continue
			}
			disabled := false
			patch.Enabled = &disabled
		} else {
			delete(wanted, row.Name)
			if row.QueueName == binding.QueueName && row.Mode == binding.Mode && row.WorkloadClass == binding.WorkloadClass &&
				row.Enabled == binding.Enabled && row.MaxConcurrency == binding.MaxConcurrency &&
				(binding.RetryPolicyJSON == nil || bytes.Equal(row.RetryPolicyJSON, binding.RetryPolicyJSON)) {
				continue
			}
			patch = UpdateQueueBindingParams{QueueName: &binding.QueueName, Mode: &binding.Mode,
				WorkloadClass: &binding.WorkloadClass, Enabled: &binding.Enabled, MaxConcurrency: &binding.MaxConcurrency}
			if binding.RetryPolicyJSON != nil {
				policy := []byte(binding.RetryPolicyJSON)
				patch.RetryPolicyJSON = &policy
			}
		}
		if _, err := s.mutateQueueBindingConsumerTx(ctx, tx, account, app, row.ID, nil, &patch, false); err != nil {
			return mapErr(err)
		}
	}
	for _, binding := range bindings {
		if _, ok := wanted[binding.Name]; !ok {
			continue
		}
		if _, err := s.mutateQueueBindingConsumerTx(ctx, tx, account, app, uuid.NewString(), &binding, nil, false); err != nil {
			return mapErr(err)
		}
	}
	return nil
}
