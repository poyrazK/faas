// trigger_record_storage.go — how a broker record that is not JSON is kept in
// trigger_records, whose payload, headers and metadata are jsonb, and what
// becomes of a record its broker no longer has (ADR-20261231180000).

package sched

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/net/http/httpguts"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	// payloadEncodingKey in a stored record's metadata says its payload is
	// a JSON string holding the record's bytes in that encoding. Metadata is
	// written by the platform, so a record cannot claim it.
	payloadEncodingKey    = "payload_encoding"
	payloadEncodingBase64 = "base64"
	// payloadMissingKey marks a dead-lettered record whose broker dropped it
	// before Gregale could store it.
	payloadMissingKey = "payload_missing"
	// payloadOmittedKey holds the size of a payload too large to keep.
	payloadOmittedKey = "payload_omitted_bytes"
	recordKeyKey      = "key"
	recordKeyB64Key   = "key_base64"
	recordSubjectKey  = "subject"
)

// storeTriggerRecord passes insert the jsonb columns of rec. A payload that
// is JSON is stored as it is; any other (text, Avro, Protobuf, an empty body),
// and JSON that jsonb refuses, such as a string with \u0000, is stored as
// base64. Before this such a record failed its insert on every delivery: it
// never reached the app, spent no attempt and never dead-lettered, and a
// Kafka partition stopped committing at it.
func storeTriggerRecord(rec SourceRecord, insert func(payload, headers, metadata []byte) error) error {
	headers := storedHeaders(rec.Headers)
	if json.Valid(rec.Payload) {
		err := insert(rec.Payload, headers, marshalJSON(rec.Metadata))
		if !refusedAsJSONB(err) {
			return err
		}
	}
	encoded, err := json.Marshal(base64.StdEncoding.EncodeToString(rec.Payload))
	if err != nil {
		return fmt.Errorf("encode record payload: %w", err)
	}
	metadata := make(map[string]any, len(rec.Metadata)+1)
	for k, v := range rec.Metadata {
		metadata[k] = v
	}
	metadata[payloadEncodingKey] = payloadEncodingBase64
	return insert(encoded, headers, marshalJSON(metadata))
}

// refusedAsJSONB reports whether Postgres rejected a value it was given
// (class 22, data exception) or one too complex to parse (class 54), rather
// than failing for a reason a retry could pass.
func refusedAsJSONB(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "54"))
}

// storedHeaders encodes headers for jsonb, which cannot hold a NUL. It
// becomes U+FFFD, as json.Marshal makes bytes that are not UTF-8.
func storedHeaders(headers map[string]string) []byte {
	clean := headers
	for k, v := range headers {
		if strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
			clean = make(map[string]string, len(headers))
			for k, v := range headers {
				clean[strings.ReplaceAll(k, "\x00", "\uFFFD")] = strings.ReplaceAll(v, "\x00", "\uFFFD")
			}
			break
		}
	}
	return marshalJSON(clean)
}

// decodeStoredPayload returns the bytes a stored payload stands for and takes
// its encoding out of metadata.
func decodeStoredPayload(payload []byte, metadata map[string]any) ([]byte, error) {
	if metadata[payloadEncodingKey] != payloadEncodingBase64 {
		return payload, nil
	}
	var encoded string
	if err := json.Unmarshal(payload, &encoded); err != nil {
		return nil, fmt.Errorf("stored record payload: %w", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("stored record payload: %w", err)
	}
	delete(metadata, payloadEncodingKey)
	return decoded, nil
}

// setRecordKey puts a record's key in its metadata: as text, or as base64
// when it is not text jsonb can hold.
func setRecordKey(metadata map[string]any, key []byte) {
	if utf8.Valid(key) && !strings.ContainsRune(string(key), 0) {
		metadata[recordKeyKey] = string(key)
		return
	}
	metadata[recordKeyB64Key] = base64.StdEncoding.EncodeToString(key)
}

// recordDeliveryHeaders are the request headers of a broker record delivered
// on its own. A record header HTTP cannot carry is left out: with it every
// delivery failed before it reached the app. The record's key and a NATS
// message's subject, which only batch delivery shows in the metadata, are
// added.
func recordDeliveryHeaders(rec SourceRecord) map[string]string {
	headers := make(map[string]string, len(rec.Headers)+1)
	for k, v := range rec.Headers {
		if httpguts.ValidHeaderFieldName(k) && httpguts.ValidHeaderFieldValue(v) {
			headers[k] = v
		}
	}
	if subject, ok := rec.Metadata[recordSubjectKey].(string); ok && printableASCII(subject) {
		headers[api.TriggerRecordSubjectHeader] = subject
	}
	if key, ok := rec.Metadata[recordKeyKey].(string); ok {
		if printableASCII(key) {
			headers[api.TriggerRecordKeyHeader] = key
		} else {
			headers[api.TriggerRecordKeyBase64Header] = base64.StdEncoding.EncodeToString([]byte(key))
		}
	} else if key, ok := rec.Metadata[recordKeyB64Key].(string); ok {
		headers[api.TriggerRecordKeyBase64Header] = key
	}
	return headers
}

// printableASCII reports whether s survives as a header value unchanged:
// HTTP trims surrounding spaces, and other bytes have no agreed encoding.
func printableASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return s != "" && strings.TrimSpace(s) == s
}

// brokerRecordKind reports a kind whose records come from a customer's own
// broker.
func brokerRecordKind(kind string) bool {
	switch api.TriggerKind(kind) {
	case api.TriggerKindKafka, api.TriggerKindNATS, api.TriggerKindRedisStreams:
		return true
	}
	return false
}

// settleMissingTriggerRecords takes the records out of a poll whose broker no
// longer has them (SourceRecord.Missing). One Gregale has stored goes on from
// storage, with the attempts it has left, like an operator's replay. One it
// has not is dead-lettered without a payload, so its loss is visible.
func (l *Loop) settleMissingTriggerRecords(ctx context.Context, store storeLike, t sqlc.Trigger, poller triggerSource, polled []SourceRecord) []SourceRecord {
	present := polled[:0:0]
	var missing []SourceRecord
	for _, rec := range polled {
		if rec.Missing {
			missing = append(missing, rec)
		} else {
			present = append(present, rec)
		}
	}
	if len(missing) == 0 {
		return polled
	}
	items := batchItemIDs(missing)
	stored, err := missingRecordsFromStorage(ctx, store, t, items)
	if err != nil {
		l.log.Warn("sched trigger tick: records gone from the broker", "trigger_id", t.ID.String(), "records", len(items), "err", err)
		l.releaseTriggerItems(ctx, t, poller, items, nil)
		return present
	}
	var acked []string
	var lost []SourceRecord
	for _, rec := range missing {
		if stored[rec.ItemIdentifier] {
			acked = append(acked, rec.ItemIdentifier)
			continue
		}
		metadata := map[string]any{payloadMissingKey: true}
		for k, v := range rec.Metadata {
			metadata[k] = v
		}
		rec.Payload, rec.Metadata = []byte("{}"), metadata
		lost = append(lost, rec)
	}
	if len(acked) > 0 {
		if err := poller.Ack(ctx, t, acked); err != nil {
			l.log.Warn("sched trigger tick: settle records gone from the broker", "trigger_id", t.ID.String(), "err", err)
		}
	}
	if len(lost) > 0 {
		l.deadLetterTriggerRecords(ctx, store, t, poller, lost, triggerReasonPoisonRecord, recordRemovedDetail)
	}
	return present
}

// settleStoredWithoutPayload takes the stored records that were kept without
// their payload out of a replay and dead-letters them. They were on their way
// there when the scheduler stopped; the app would have been sent "{}".
func (l *Loop) settleStoredWithoutPayload(ctx context.Context, store storeLike, t sqlc.Trigger, poller triggerSource, stored []SourceRecord) []SourceRecord {
	whole := stored[:0:0]
	var omitted, missing []SourceRecord
	for _, rec := range stored {
		switch {
		case rec.Metadata[payloadOmittedKey] != nil:
			omitted = append(omitted, rec)
		case rec.Metadata[payloadMissingKey] != nil:
			missing = append(missing, rec)
		default:
			whole = append(whole, rec)
		}
	}
	if len(omitted) > 0 {
		l.deadLetterTriggerRecords(ctx, store, t, poller, omitted, triggerReasonPayloadTooLarge,
			fmt.Sprintf(`{"payload_max_bytes":%d}`, t.PayloadMaxBytes))
	}
	if len(missing) > 0 {
		l.deadLetterTriggerRecords(ctx, store, t, poller, missing, triggerReasonPoisonRecord, recordRemovedDetail)
	}
	return whole
}

// recordRemovedDetail is the dead letter detail of a record lost at its broker.
const recordRemovedDetail = `{"error":"the broker removed this record before it was delivered"}`

// missingRecordsFromStorage reports which of items have a record, and has the
// unfinished ones delivered from storage.
func missingRecordsFromStorage(ctx context.Context, store storeLike, t sqlc.Trigger, items []string) (map[string]bool, error) {
	reader, ok := store.(state.TriggerRecordStateReader)
	if !ok {
		return nil, nil
	}
	rows, err := reader.TriggerRecordStatesByItems(ctx, t.ID.String(), items)
	if err != nil {
		return nil, fmt.Errorf("look up stored records: %w", err)
	}
	stored := make(map[string]bool, len(rows))
	for _, row := range rows {
		stored[row.Item] = true
	}
	if len(stored) == 0 {
		return stored, nil
	}
	redeliverer, ok := store.(state.TriggerRecordStorageRedeliverer)
	if !ok {
		return nil, errors.New("the store cannot redeliver records")
	}
	if err := redeliverer.RedeliverTriggerRecordsFromStorage(ctx, t.ID.String(), items); err != nil {
		return nil, fmt.Errorf("redeliver from storage: %w", err)
	}
	return stored, nil
}

const (
	// triggerRecordOverdue is how long after a record was due its broker has
	// to hand it over again before it goes on from storage.
	triggerRecordOverdue = 2 * time.Minute
	// triggerRescueInterval is how often a trigger looks for such records.
	triggerRescueInterval = time.Minute
)

// rescueOverdueTriggerRecords has the records of a customer's broker that are
// long overdue delivered from storage (ADR-20261231200000). The broker lost
// them: a stream dropped the message, a topic's retention removed it while
// the scheduler restarted, or its consumer was deleted. They used to stay in
// retry forever.
func (l *Loop) rescueOverdueTriggerRecords(ctx context.Context, store storeLike, t sqlc.Trigger) {
	rescuer, ok := store.(state.TriggerRecordStorageRedeliverer)
	if !ok || !brokerRecordKind(t.Kind) {
		return
	}
	id, now := t.ID.String(), time.Now()
	l.triggerPollersMu.Lock()
	last, seen := l.triggerRescues[id]
	due := !seen || now.Sub(last) >= triggerRescueInterval
	if due {
		if l.triggerRescues == nil {
			l.triggerRescues = map[string]time.Time{}
		}
		l.triggerRescues[id] = now
	}
	l.triggerPollersMu.Unlock()
	if !due {
		return
	}
	n, err := rescuer.RescueOverdueTriggerRecords(ctx, id, now.Add(-triggerRecordOverdue))
	if err != nil {
		l.log.Warn("sched trigger tick: rescue overdue records", "trigger_id", id, "err", err)
		return
	}
	if n > 0 {
		l.log.Info("sched trigger tick: overdue records go on from storage", "trigger_id", id, "records", n)
	}
}
