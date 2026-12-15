-- name: ReadExactBuildLogs :many
WITH exact_build AS (
    SELECT b.deployment_id
      FROM builds b
     WHERE b.deployment_id = sqlc.arg(deployment_id)::uuid
       AND b.id = sqlc.arg(build_id)::uuid
       AND NOT EXISTS (
           SELECT 1 FROM builds other WHERE other.deployment_id = b.deployment_id AND other.id <> b.id
       )
)
SELECT coalesce(l.seq, 0)::bigint AS seq,
       coalesce(l.line, '')::text AS line,
       coalesce(l.written_at, 'epoch'::timestamptz)::timestamptz AS written_at
  FROM exact_build b
  LEFT JOIN LATERAL (
      SELECT dl.seq, dl.line, dl.written_at
        FROM deployment_logs dl
       WHERE dl.deployment_id = b.deployment_id AND dl.stream = 'build'
         AND (sqlc.arg(before_seq)::bigint = 0 OR dl.seq < sqlc.arg(before_seq)::bigint)
       ORDER BY dl.seq DESC
       LIMIT sqlc.arg(max_rows)::integer
  ) l ON true
 ORDER BY l.seq DESC;
