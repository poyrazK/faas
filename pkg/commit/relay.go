package commit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
)

type Receipt struct {
	Publication  *api.CommitEventPublication `json:"publication,omitempty"`
	ID           string                      `json:"receipt_id"`
	InvocationID string                      `json:"invocation_id,omitempty"`
	OperationID  string                      `json:"operation_id,omitempty"`
}

// Acceptor must durably deduplicate source/event identity and return the
// original receipt on replay. A successful response means accepted, not done.
type Acceptor interface {
	Accept(context.Context, Event) (Receipt, error)
}

// ReceiptPayloadLimit bounds new ordinary Commit receipts in PostgreSQL JSON text bytes.
const ReceiptPayloadLimit = 64 * 1024

// retainedPayloadSizer authorizes an individual oversized fetch only when the
// platform already holds that event's payload. Accept still compares identity.
type retainedPayloadSizer interface {
	RetainedPayloadBytes(context.Context, string) (int, error)
}

// PermanentError blocks an event until explicitly repaired/replayed. It must
// contain only a stable public code, never credentials or database error text.
type PermanentError struct{ Code string }

func (e *PermanentError) Error() string { return e.Code }

type Relay struct {
	ContractVersion int
	SourceID        string
	// CaptureID fences self-managed activation. An empty pointed-to string
	// means a legacy installation. Nil means capture markers are unused.
	CaptureID *string
	// CaptureActivated checks whether a stamped row's installation ever activated.
	CaptureActivated func(ctx context.Context, captureID string) (bool, error)
	Pool             *pgxpool.Pool
	Acceptor         Acceptor
	Batch            int
	PayloadLimit     int // PostgreSQL JSON text bytes per new event; zero uses the acceptor's own limit
	Lease            time.Duration
	RetryDelay       time.Duration
}

// Tick leases committed rows in a short transaction, then performs remote work
// outside the customer transaction. Lease fencing prevents stale workers from
// overwriting a newer worker's checkpoint. An uncertain acceptance is retried.
func (r *Relay) Tick(ctx context.Context) (int, error) {
	if r.Pool == nil || r.Acceptor == nil || (r.ContractVersion == 3 && r.SourceID == "") {
		return 0, errors.New("commit: relay dependencies missing")
	}
	batch := r.Batch
	if batch == 0 {
		batch = 32
	}
	if batch < 1 || batch > 128 {
		return 0, errors.New("commit: batch must be 1-128")
	}
	if r.PayloadLimit < 0 {
		return 0, errors.New("commit: payload limit must be non-negative")
	}
	lease := r.Lease
	if lease == 0 {
		lease = time.Minute
	}
	if lease < time.Second || lease > 5*time.Minute {
		return 0, errors.New("commit: lease must be 1s-5m")
	}
	delay := r.RetryDelay
	if delay == 0 {
		delay = 5 * time.Second
	}
	if delay < time.Second {
		return 0, errors.New("commit: retry delay must be at least 1s")
	}
	var source any
	if r.SourceID != "" {
		if err := QualifySource(ctx, r.Pool, r.SourceID, r.CaptureID); err != nil {
			return 0, err
		}
		source = r.SourceID
	}
	columns, err := readOutboxColumns(ctx, r.Pool)
	if err != nil {
		return 0, err
	}
	// A round claims at most one change per key, so a grouped outbox keeps
	// claiming rounds while changes are accepted: a row changed several times
	// drains in one tick, still in order and within batch.
	accepted, claimedTotal := 0, 0
	var failures []error
	for claimedTotal < batch {
		roundSize := batch - claimedTotal
		if columns.leaseRefreshesHead {
			// Older customer schemas write the group head on a lease update.
			// Claim one group per transaction until capture is reinstalled.
			roundSize = 1
		}
		claimed, n, err := r.tickRound(ctx, roundSize, lease, delay, source, columns)
		claimedTotal += claimed
		accepted += n
		if err != nil {
			failures = append(failures, err)
		}
		if !columns.groupKey || claimed == 0 || (n == 0 && !columns.leaseRefreshesHead) {
			break
		}
	}
	return accepted, errors.Join(failures...)
}

// tickRound leases up to batch claimable changes and offers each to the
// acceptor, returning how many it claimed and accepted.
func (r *Relay) tickRound(ctx context.Context, batch int, lease, delay time.Duration, source any, columns outboxColumns) (int, int, error) {
	// A grouped change waits for every older unaccepted change of its key,
	// whether pending, leased, retrying or blocked (ADR-20261112193306): one
	// row's changes commit in created_at order under its row lock.
	headOnly := ""
	if columns.groupKey {
		headOnly = `
 AND (group_key IS NULL OR NOT EXISTS(SELECT 1 FROM public.gregale_outbox p
   WHERE p.group_key=gregale_outbox.group_key AND p.accepted_at IS NULL
   AND p.blocked_code IS DISTINCT FROM 'capture_superseded'
   AND (p.created_at,p.event_id)<(gregale_outbox.created_at,gregale_outbox.event_id)))`
	}
	routing, schemaVersion, groupKey := "NULL::jsonb", "''::text", "''::text"
	if columns.routing {
		routing = "CASE WHEN $5::int > 0 AND octet_length(o.routing::text) > 4096 THEN 'true'::jsonb ELSE o.routing END"
	}
	if columns.schemaVersion {
		schemaVersion = "COALESCE(CASE WHEN $5::int > 0 AND octet_length(o.schema_version) > 64 THEN '!' ELSE o.schema_version END,'')"
	}
	if columns.groupKey {
		groupKey = "COALESCE(o.group_key,'')"
	}
	captureColumn := "''::text"
	if columns.captureID && r.CaptureActivated != nil {
		captureColumn = "COALESCE(o.changes_capture_id::text,'')"
	}
	token := uuid.NewString()
	binding := `($4::uuid IS NULL OR EXISTS(SELECT 1 FROM public.gregale_commit_binding b WHERE singleton AND source_id=$4::uuid
  AND ($6::text IS NULL OR COALESCE(to_jsonb(b)->>'changes_capture_id','')=$6)))`
	candidates := `SELECT event_id FROM public.gregale_outbox
 WHERE accepted_at IS NULL AND blocked_code IS NULL AND ` + binding + `
 AND next_attempt_at <= statement_timestamp()
 AND (lease_until IS NULL OR lease_until <= statement_timestamp())` + headOnly + `
 ORDER BY next_attempt_at,created_at,event_id FOR UPDATE SKIP LOCKED LIMIT $1`
	if columns.groupHeads {
		// The heads index skips blocked and leased lanes without walking their
		// tails. Legacy outboxes keep the original query until reinstalled.
		candidates = `WITH ungrouped AS MATERIALIZED (
 SELECT o.event_id,o.next_attempt_at,o.created_at FROM public.gregale_outbox o
  WHERE ` + binding + ` AND o.accepted_at IS NULL AND o.blocked_code IS NULL AND o.group_key IS NULL
    AND o.next_attempt_at<=statement_timestamp() AND (o.lease_until IS NULL OR o.lease_until<=statement_timestamp())
  ORDER BY o.next_attempt_at,o.created_at,o.event_id FOR UPDATE OF o SKIP LOCKED LIMIT $1
 ), grouped AS MATERIALIZED (
  SELECT o.event_id,h.next_attempt_at,h.created_at FROM public.gregale_changes_heads h
  JOIN public.gregale_outbox o ON o.event_id=h.event_id
  WHERE ` + binding + ` AND NOT h.blocked AND h.ready_at<=statement_timestamp()
   AND o.accepted_at IS NULL AND o.blocked_code IS NULL
   AND o.next_attempt_at<=statement_timestamp() AND (o.lease_until IS NULL OR o.lease_until<=statement_timestamp())
  ORDER BY h.ready_at,h.created_at,h.event_id FOR UPDATE OF o SKIP LOCKED LIMIT $1
 )
 SELECT eligible.event_id FROM (
  SELECT * FROM ungrouped UNION ALL SELECT * FROM grouped
 ) eligible ORDER BY eligible.next_attempt_at,eligible.created_at,eligible.event_id LIMIT $1`
	}
	rows, err := r.Pool.Query(ctx, `WITH candidates AS (`+candidates+` ), claimed AS (
 UPDATE public.gregale_outbox o SET lease_token=$2::uuid,
 lease_until=clock_timestamp()+($3::bigint * interval '1 millisecond'), attempts=attempts+1
 FROM candidates c WHERE o.event_id=c.event_id
 RETURNING o.event_id,CASE WHEN $5::int > 0 AND char_length(o.event_type) > 256 THEN '' ELSE o.event_type END AS event_type,
 CASE WHEN $5::int = 0 OR octet_length(convert_to(o.payload::text,'UTF8')) <= $5 THEN o.payload END AS payload,
 `+routing+` AS routing,`+schemaVersion+` AS schema_version,`+groupKey+` AS group_key,`+captureColumn+` AS capture_id,o.next_attempt_at,o.created_at
 )
 SELECT event_id::text,event_type,payload,routing,schema_version,group_key,capture_id
 FROM claimed
 ORDER BY claimed.next_attempt_at,claimed.created_at,claimed.event_id`, batch, token, lease.Milliseconds(), source, r.PayloadLimit, r.CaptureID)
	if err != nil {
		return 0, 0, fmt.Errorf("commit: claim events: %w", err)
	}
	type claimedEvent struct {
		event          Event
		invalidRouting bool
		captureID      string
	}
	var events []claimedEvent
	for rows.Next() {
		var e Event
		var routing json.RawMessage
		var captureID string
		if err := rows.Scan(&e.ID, &e.Type, &e.Data, &routing, &e.SchemaVersion, &e.GroupKey, &captureID); err != nil {
			rows.Close()
			return 0, 0, err
		}
		invalid := false
		if len(routing) > 0 && string(routing) != "null" {
			decoder := json.NewDecoder(bytes.NewReader(routing))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&e.Routing); err != nil {
				invalid = true
			}
			if _, err := NormalizeRouting(e.Routing); err != nil {
				invalid = true
			}
		}
		events = append(events, claimedEvent{event: e, invalidRouting: invalid, captureID: captureID})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, 0, err
	}
	accepted := 0
	var failures []error
	for _, claimed := range events {
		e := claimed.event
		ordered := columns.groupHeads && e.GroupKey != ""
		var receipt Receipt
		var acceptErr error
		if claimed.captureID != "" {
			var activated bool
			activated, acceptErr = r.CaptureActivated(ctx, claimed.captureID)
			if acceptErr == nil && !activated {
				acceptErr = &PermanentError{Code: "capture_superseded"}
			}
		}
		if acceptErr == nil && claimed.invalidRouting {
			acceptErr = &PermanentError{Code: "invalid_routing"}
		}
		if acceptErr == nil {
			if e.Data == nil && r.PayloadLimit > 0 {
				e.Data, acceptErr = r.retainedPayload(ctx, e.ID, token, source)
			}
			if acceptErr == nil {
				receipt, acceptErr = r.Acceptor.Accept(ctx, e)
			}
		}
		if acceptErr == nil {
			if _, err := uuid.Parse(receipt.ID); err != nil {
				acceptErr = errors.New("commit: invalid acceptance receipt")
			}
			if receipt.Publication != nil {
				pub := receipt.Publication
				if r.ContractVersion != 3 || receipt.OperationID != "" || receipt.InvocationID != "" || pub.AcceptanceID <= 0 || !r.publicationMatches(e, pub) || pub.AcceptedAt.IsZero() || pub.ReceiptURL == "" {
					acceptErr = errors.New("commit: invalid publication identity")
				}
			} else {
				workID := receipt.OperationID
				if workID == "" {
					workID = receipt.InvocationID
				}
				if _, err := uuid.Parse(workID); err != nil || (receipt.OperationID != "" && receipt.InvocationID != "") || r.ContractVersion == 3 {
					acceptErr = errors.New("commit: invalid acceptance work identity")
				}
			}
		}
		if acceptErr != nil {
			var permanent *PermanentError
			var code any
			if errors.As(acceptErr, &permanent) && permanent.Code != "" {
				code = permanent.Code
			}
			_, err := r.checkpoint(ctx, ordered, `UPDATE public.gregale_outbox SET lease_token=NULL,lease_until=NULL,
    next_attempt_at=clock_timestamp()+($3::bigint * interval '1 millisecond'),blocked_code=$4
    WHERE event_id=$1::uuid AND lease_token=$2::uuid AND accepted_at IS NULL`, e.ID, token, delay.Milliseconds(), code)
			failures = append(failures, acceptErr)
			if err != nil {
				failures = append(failures, err)
			}
			continue
		}
		var resultRows int64
		var checkpointErr error
		if receipt.Publication != nil {
			tag, err := r.checkpoint(ctx, ordered, `UPDATE public.gregale_outbox SET accepted_at=clock_timestamp(),receipt_id=$3::uuid,
    publication_acceptance_id=$4,invocation_id=NULL,operation_id=NULL,lease_token=NULL,lease_until=NULL
    WHERE event_id=$1::uuid AND lease_token=$2::uuid AND accepted_at IS NULL`, e.ID, token, receipt.ID, receipt.Publication.AcceptanceID)
			resultRows, checkpointErr = tag.RowsAffected(), err
		} else {
			tag, err := r.checkpoint(ctx, ordered, `UPDATE public.gregale_outbox SET accepted_at=clock_timestamp(),
    receipt_id=$3::uuid,invocation_id=NULLIF($4,'')::uuid,operation_id=NULLIF($5,'')::uuid,lease_token=NULL,lease_until=NULL
    WHERE event_id=$1::uuid AND lease_token=$2::uuid AND accepted_at IS NULL`, e.ID, token, receipt.ID, receipt.InvocationID, receipt.OperationID)
			resultRows, checkpointErr = tag.RowsAffected(), err
		}
		err = checkpointErr
		if err != nil {
			failures = append(failures, err)
			continue
		}
		accepted += int(resultRows)
	}
	return len(events), accepted, errors.Join(failures...)
}

// Customer writers hold the ordering head until their transaction commits.
// Bound that lock wait for each group so its checkpoint cannot consume the
// poll deadline of the other groups already leased in this batch.
func (r *Relay) checkpoint(ctx context.Context, ordered bool, query string, args ...any) (pgconn.CommandTag, error) {
	if !ordered {
		return r.Pool.Exec(ctx, query, args...)
	}
	// pgx sends both commands in one implicit transaction, so the lock
	// timeout applies only to this checkpoint.
	var tag pgconn.CommandTag
	var batch pgx.Batch
	batch.Queue("SET LOCAL lock_timeout = '100ms'")
	batch.Queue(query, args...).Exec(func(result pgconn.CommandTag) error {
		tag = result
		return nil
	})
	err := r.Pool.SendBatch(ctx, &batch).Close()
	return tag, err
}

// An old acceptance may predate the size limit. Recover it outside the
// claimed batch and bound the fetch by the trusted retained payload size.
func (r *Relay) retainedPayload(ctx context.Context, id, token string, source any) (json.RawMessage, error) {
	tooLarge := &PermanentError{Code: "payload_too_large"}
	sizer, ok := r.Acceptor.(retainedPayloadSizer)
	if !ok {
		return nil, tooLarge
	}
	size, err := sizer.RetainedPayloadBytes(ctx, id)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return nil, tooLarge
	}
	var data json.RawMessage
	// PostgreSQL JSONB equality ignores numeric scale, but JSONB's text output
	// preserves it. For longer historical retries, reduce numeric tokens in
	// the customer database. Quoted JSON strings pass through unchanged.
	err = r.Pool.QueryRow(ctx, `SELECT CASE WHEN octet_length(convert_to(raw,'UTF8')) <= $3 THEN payload
 ELSE (
   SELECT CASE WHEN octet_length(convert_to(normalized,'UTF8')) <= $3 THEN normalized::jsonb END
   FROM (
     SELECT string_agg(CASE WHEN parts[2] IS NULL THEN parts[1] ELSE trim_scale(parts[2]::numeric)::text END,
                       '' ORDER BY position) AS normalized
     FROM regexp_matches(raw,$token$("(?:[^"\\]|\\.)*"|(-?[0-9]+(?:[.][0-9]+)?)|[^"0-9-]+)$token$,'g')
       WITH ORDINALITY AS tokens(parts,position)
   ) AS compact
 ) END
 FROM public.gregale_outbox CROSS JOIN LATERAL (SELECT payload::text AS raw) AS json_text
 WHERE event_id=$1::uuid AND lease_token=$2::uuid AND accepted_at IS NULL
 AND ($4::uuid IS NULL OR EXISTS(SELECT 1 FROM public.gregale_commit_binding WHERE singleton AND source_id=$4::uuid))`, id, token, size, source).Scan(&data)
	if err == nil && data == nil {
		return nil, tooLarge
	}
	return data, err
}

type outboxColumns struct {
	routing, schemaVersion, groupKey, groupHeads, leaseRefreshesHead, captureID bool
}

// Optional columns distinguish old installs and the routing, publication and
// Changes upgrades. Read only those fields instead of serializing the full row.
func readOutboxColumns(ctx context.Context, pool *pgxpool.Pool) (outboxColumns, error) {
	var columns outboxColumns
	err := pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE attname='routing')>0,
 count(*) FILTER(WHERE attname='schema_version')>0,COALESCE(bool_or(attname='group_key'),false),
 COALESCE(has_table_privilege(to_regclass('public.gregale_changes_heads'),'SELECT'),false),
 EXISTS(SELECT 1 FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_attribute a ON a.attrelid=t.tgrelid
   WHERE t.tgrelid='public.gregale_outbox'::regclass AND t.tgname='gregale_outbox_sync_changes_head'
   AND a.attname='lease_until' AND a.attnum=ANY(t.tgattr)), count(*) FILTER(WHERE attname='changes_capture_id')>0
 FROM pg_catalog.pg_attribute WHERE attrelid='public.gregale_outbox'::regclass AND NOT attisdropped`).
		Scan(&columns.routing, &columns.schemaVersion, &columns.groupKey, &columns.groupHeads, &columns.leaseRefreshesHead, &columns.captureID)
	if err != nil {
		return outboxColumns{}, fmt.Errorf("commit: read outbox columns: %w", err)
	}
	return columns, nil
}

// Cleanup removes only accepted rows older than the owner's retention window.
// Acceptance identities must remain durable in Gregale after source cleanup.
func (r *Relay) Cleanup(ctx context.Context, before time.Time, limit int) (int64, error) {
	if r.Pool == nil || limit < 1 || limit > 128 {
		return 0, errors.New("commit: invalid cleanup configuration")
	}
	if r.SourceID == "" {
		// Standalone relays may operate without a managed source binding.
		tag, err := r.Pool.Exec(ctx, `DELETE FROM public.gregale_outbox WHERE event_id IN (
 SELECT event_id FROM public.gregale_outbox WHERE accepted_at IS NOT NULL AND accepted_at<$1
 ORDER BY accepted_at,event_id FOR UPDATE SKIP LOCKED LIMIT $2)`, before, limit)
		return tag.RowsAffected(), err
	}
	var count int64
	var bound bool
	err := r.Pool.QueryRow(ctx, `WITH binding AS MATERIALIZED (
 SELECT EXISTS (SELECT 1 FROM public.gregale_commit_binding b WHERE singleton AND source_id=$3::uuid
  AND ($4::text IS NULL OR COALESCE(to_jsonb(b)->>'changes_capture_id','')=$4)) AS ok
 ), removed AS (
 DELETE FROM public.gregale_outbox WHERE event_id IN (
 SELECT event_id FROM public.gregale_outbox WHERE accepted_at IS NOT NULL AND accepted_at<$1
 AND (SELECT ok FROM binding) ORDER BY accepted_at,event_id FOR UPDATE SKIP LOCKED LIMIT $2
 ) RETURNING event_id
 ) SELECT (SELECT count(*) FROM removed), ok FROM binding`, before, limit, r.SourceID, r.CaptureID).Scan(&count, &bound)
	if err == nil && !bound {
		return 0, ErrSourceBindingChanged
	}
	return count, err
}

// A publication checkpoint must identify this source's exact outbox event, not
// merely contain a syntactically valid acceptance from a different publication.
func (r *Relay) publicationMatches(event Event, publication *api.CommitEventPublication) bool {
	source, err := uuid.Parse(r.SourceID)
	if err != nil {
		return false
	}
	if publication.ID != "commit."+source.String()+"."+event.ID {
		return false
	}
	if !strings.HasPrefix(publication.Source, "app.") {
		return false
	}
	app, err := uuid.Parse(strings.TrimPrefix(publication.Source, "app."))
	return err == nil && app != uuid.Nil && publication.Source == "app."+app.String()
}
