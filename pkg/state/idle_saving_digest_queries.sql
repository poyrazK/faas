-- Weekly idle-savings email (ADR-20261107122928 amendment 10).

-- name: IdleSavingDigestRecorded :one
-- Whether meterd already looked at the subject this ISO week.
SELECT EXISTS (SELECT 1 FROM idle_saving_digests WHERE subject_id = $1 AND week = $2);

-- name: RecordIdleSavingDigest :exec
-- Records the week's look: the apps listed (0 when nothing was sent) and the
-- sent email's unsubscribe token hash. The first record of a week stands.
INSERT INTO idle_saving_digests (subject_id, week, app_count, unsubscribe_token_sha256)
VALUES ($1, $2, $3, sqlc.narg('unsubscribe_token_sha256'))
ON CONFLICT (subject_id, week) DO NOTHING;

-- name: PruneIdleSavingDigests :execrows
-- Forgets weeks before cutoff, and with them their unsubscribe tokens.
DELETE FROM idle_saving_digests WHERE week < $1;

-- name: IdleSavingDigestOptedOut :one
SELECT EXISTS (SELECT 1 FROM idle_saving_digest_opt_outs WHERE subject_id = $1);

-- name: OptOutIdleSavingDigestByToken :one
-- Turns the email off for the subject a sent email's token names; the first
-- opt-out time stands.
INSERT INTO idle_saving_digest_opt_outs (subject_id)
SELECT d.subject_id FROM idle_saving_digests d WHERE d.unsubscribe_token_sha256 = $1
ON CONFLICT (subject_id) DO UPDATE SET opted_out_at = idle_saving_digest_opt_outs.opted_out_at
RETURNING subject_id;

-- name: OptOutIdleSavingDigest :exec
INSERT INTO idle_saving_digest_opt_outs (subject_id) VALUES ($1)
ON CONFLICT (subject_id) DO NOTHING;

-- name: OptInIdleSavingDigest :exec
DELETE FROM idle_saving_digest_opt_outs WHERE subject_id = $1;

-- name: ForgetIdleSavingDigest :exec
-- Undoes a week's record whose email could not be sent, so the next tick
-- tries again.
DELETE FROM idle_saving_digests WHERE subject_id = $1 AND week = $2;

-- name: IdleSavingDigestSubjectByToken :one
-- The subject a sent email's unsubscribe token names.
SELECT subject_id FROM idle_saving_digests WHERE unsubscribe_token_sha256 = $1;
