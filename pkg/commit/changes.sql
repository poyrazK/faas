-- Row-change capture for Gregale changes sources (ADR-20261112140000).
-- Installed after schema.sql by the database owner (BYO) or by Gregale as the
-- customer schema owner (managed PostgreSQL). Re-running it is safe.
--
-- group_key orders one row's changes (ADR-20261112193306): the relay accepts
-- a change only after every older change with its key. Generic Commit
-- outboxes leave it NULL.
ALTER TABLE public.gregale_commit_binding ADD COLUMN IF NOT EXISTS changes_capture_id uuid;
ALTER TABLE public.gregale_outbox ADD COLUMN IF NOT EXISTS changes_capture_id uuid;

-- Stamp new rows even if an older installer replaces a feed's capture function.
CREATE OR REPLACE FUNCTION public.gregale_changes_stamp_capture() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    SELECT changes_capture_id INTO NEW.changes_capture_id FROM public.gregale_commit_binding WHERE singleton;
    RETURN NEW;
END;
$$;
REVOKE ALL ON FUNCTION public.gregale_changes_stamp_capture() FROM PUBLIC;
DROP TRIGGER IF EXISTS gregale_outbox_stamp_capture ON public.gregale_outbox;
CREATE TRIGGER gregale_outbox_stamp_capture BEFORE INSERT ON public.gregale_outbox
 FOR EACH ROW EXECUTE FUNCTION public.gregale_changes_stamp_capture();
ALTER TABLE public.gregale_outbox ADD COLUMN IF NOT EXISTS group_key text
    CHECK (group_key IS NULL OR pg_catalog.octet_length(group_key) BETWEEN 1 AND 128);
CREATE INDEX IF NOT EXISTS gregale_outbox_group_pending
    ON public.gregale_outbox(group_key, created_at, event_id)
    WHERE accepted_at IS NULL AND group_key IS NOT NULL;

ALTER TABLE public.gregale_outbox ADD COLUMN IF NOT EXISTS changes_lane_fixed boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS gregale_outbox_ungrouped_due
    ON public.gregale_outbox(next_attempt_at,created_at,event_id)
    WHERE accepted_at IS NULL AND blocked_code IS NULL AND group_key IS NULL;
CREATE TABLE IF NOT EXISTS public.gregale_changes_row_lanes (
    feed text NOT NULL,
    row_key text NOT NULL,
    lane text NOT NULL,
    PRIMARY KEY (feed,row_key)
);
-- Feed names are unique among the installed triggers. Keep live aliases when
-- upgrading their old relation OIDs to the portable feed identity.
DO $aliases$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_attribute
               WHERE attrelid='public.gregale_changes_row_lanes'::regclass AND attname='target' AND NOT attisdropped) THEN
        DELETE FROM public.gregale_changes_row_lanes a WHERE NOT EXISTS (
            SELECT 1 FROM pg_catalog.pg_trigger t WHERE NOT t.tgisinternal
             AND t.tgname='gregale_changes_'||a.feed
             AND t.tgfoid=to_regprocedure('public.gregale_changes_capture()'));
        -- On a live database prefer the current relation over aliases left
        -- by a previous feed move. A dump restored elsewhere may have no
        -- OID match, but its unique aliases can still be recovered.
        DELETE FROM public.gregale_changes_row_lanes a USING public.gregale_changes_row_lanes b
         WHERE a.feed=b.feed AND a.row_key=b.row_key AND a.target<>b.target AND EXISTS (
            SELECT 1 FROM pg_catalog.pg_trigger t WHERE t.tgrelid=b.target
             AND NOT t.tgisinternal AND t.tgname='gregale_changes_'||b.feed
             AND t.tgfoid=to_regprocedure('public.gregale_changes_capture()'));
        DELETE FROM public.gregale_changes_row_lanes a USING public.gregale_changes_row_lanes b
         WHERE a.feed=b.feed AND a.row_key=b.row_key AND a.lane=b.lane AND a.target>b.target;
        IF EXISTS (SELECT 1 FROM public.gregale_changes_row_lanes GROUP BY feed,row_key HAVING count(*)>1) THEN
            RAISE EXCEPTION 'Gregale cannot safely recover conflicting ordering aliases for a restored feed';
        END IF;
        ALTER TABLE public.gregale_changes_row_lanes DROP CONSTRAINT gregale_changes_row_lanes_pkey,
            DROP COLUMN target, ADD PRIMARY KEY (feed,row_key);
    END IF;
END;
$aliases$;
CREATE INDEX IF NOT EXISTS gregale_changes_row_lanes_lane
    ON public.gregale_changes_row_lanes(feed,lane);
CREATE TABLE IF NOT EXISTS public.gregale_changes_heads (
    group_key text PRIMARY KEY,
    event_id uuid,
    created_at timestamptz,
    next_attempt_at timestamptz,
    ready_at timestamptz,
    blocked boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS gregale_changes_heads_due
    ON public.gregale_changes_heads(ready_at,created_at,event_id) WHERE NOT blocked;

-- Serialize changes to each materialized head. Reload the outbox after taking
-- that lane's lock so a concurrent insert or checkpoint cannot hide its head.
CREATE OR REPLACE FUNCTION public.gregale_changes_refresh_head(lane text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $head$
DECLARE
    head record;
BEGIN
    IF lane IS NULL THEN RETURN; END IF;
    LOOP
        PERFORM 1 FROM public.gregale_changes_heads WHERE group_key=lane FOR UPDATE;
        EXIT WHEN FOUND;
        INSERT INTO public.gregale_changes_heads(group_key) VALUES(lane) ON CONFLICT DO NOTHING;
        EXIT WHEN FOUND;
    END LOOP;
    SELECT event_id,created_at,next_attempt_at,blocked_code INTO head
      FROM public.gregale_outbox WHERE group_key=lane AND accepted_at IS NULL
       AND blocked_code IS DISTINCT FROM 'capture_superseded' ORDER BY created_at,event_id LIMIT 1;
    IF NOT FOUND THEN
        DELETE FROM public.gregale_changes_heads WHERE group_key=lane;
    ELSE
        UPDATE public.gregale_changes_heads SET event_id=head.event_id,created_at=head.created_at,
               next_attempt_at=head.next_attempt_at,ready_at=head.next_attempt_at,
               blocked=head.blocked_code IS NOT NULL
         WHERE group_key=lane
           AND (event_id,created_at,next_attempt_at,ready_at,blocked) IS DISTINCT FROM
               (head.event_id,head.created_at,head.next_attempt_at,head.next_attempt_at,
                head.blocked_code IS NOT NULL);
    END IF;
END;
$head$;
REVOKE ALL ON FUNCTION public.gregale_changes_refresh_head(text) FROM PUBLIC;

CREATE OR REPLACE FUNCTION public.gregale_changes_sync_head() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $head$
BEGIN
    IF TG_OP = 'TRUNCATE' THEN
        TRUNCATE public.gregale_changes_heads;
    ELSIF TG_OP = 'INSERT' THEN
        IF NEW.accepted_at IS NULL THEN PERFORM public.gregale_changes_refresh_head(NEW.group_key); END IF;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.accepted_at IS NULL THEN PERFORM public.gregale_changes_refresh_head(OLD.group_key); END IF;
    ELSE
        IF OLD.group_key IS DISTINCT FROM NEW.group_key AND OLD.accepted_at IS NULL THEN
            PERFORM public.gregale_changes_refresh_head(OLD.group_key);
        END IF;
        IF OLD.accepted_at IS NULL OR NEW.accepted_at IS NULL THEN
            PERFORM public.gregale_changes_refresh_head(NEW.group_key);
        END IF;
    END IF;
    RETURN NULL;
END;
$head$;
REVOKE ALL ON FUNCTION public.gregale_changes_sync_head() FROM PUBLIC;

-- Claiming a batch changes leases only. Check those on the outbox row rather
-- than locking several ordering groups in a single lease transaction.
-- Rebuild this derived index on reinstall, including after a replication or
-- restore that loaded outbox rows with ordinary triggers disabled.
DROP TRIGGER IF EXISTS gregale_outbox_sync_changes_head ON public.gregale_outbox;
DELETE FROM public.gregale_changes_heads h
 WHERE NOT EXISTS (SELECT 1 FROM public.gregale_outbox o WHERE o.group_key=h.group_key AND o.accepted_at IS NULL
                    AND o.blocked_code IS DISTINCT FROM 'capture_superseded');
INSERT INTO public.gregale_changes_heads AS h(group_key,event_id,created_at,next_attempt_at,ready_at,blocked)
SELECT DISTINCT ON (group_key) group_key,event_id,created_at,next_attempt_at,next_attempt_at,blocked_code IS NOT NULL
  FROM public.gregale_outbox WHERE accepted_at IS NULL AND group_key IS NOT NULL
   AND blocked_code IS DISTINCT FROM 'capture_superseded'
 ORDER BY group_key,created_at,event_id
ON CONFLICT (group_key) DO UPDATE SET event_id=excluded.event_id,created_at=excluded.created_at,
  next_attempt_at=excluded.next_attempt_at,ready_at=excluded.ready_at,blocked=excluded.blocked
 WHERE (h.event_id,h.created_at,h.next_attempt_at,h.ready_at,h.blocked)
    IS DISTINCT FROM (excluded.event_id,excluded.created_at,excluded.next_attempt_at,excluded.ready_at,excluded.blocked);
CREATE TRIGGER gregale_outbox_sync_changes_head
 AFTER INSERT OR DELETE OR UPDATE OF group_key,accepted_at,next_attempt_at,blocked_code
 ON public.gregale_outbox FOR EACH ROW EXECUTE FUNCTION public.gregale_changes_sync_head();

DO $head$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_trigger WHERE tgrelid='public.gregale_outbox'::regclass
                    AND tgname='gregale_outbox_truncate_changes_heads' AND NOT tgisinternal) THEN
        CREATE TRIGGER gregale_outbox_truncate_changes_heads AFTER TRUNCATE ON public.gregale_outbox
        FOR EACH STATEMENT EXECUTE FUNCTION public.gregale_changes_sync_head();
    END IF;
END;
$head$;

-- Normalize numeric primary-key values before deriving the lane. PostgreSQL
-- can preserve scale in JSON text even when the database keys compare equal.
DO $upgrade$
BEGIN
    IF pg_catalog.to_regprocedure('public.gregale_changes_group_key(text,jsonb)') IS NOT NULL THEN
        RETURN;
    END IF;

    CREATE FUNCTION public.gregale_changes_normalize_key(value jsonb) RETURNS jsonb
    LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog, pg_temp AS $normalize$
        SELECT CASE pg_catalog.jsonb_typeof(value)
            WHEN 'number' THEN pg_catalog.to_jsonb(pg_catalog.trim_scale((value #>> '{}')::numeric))
            WHEN 'object' THEN COALESCE((
                SELECT pg_catalog.jsonb_object_agg(k, public.gregale_changes_normalize_key(v))
                FROM pg_catalog.jsonb_each(value) AS component(k, v)
            ), '{}'::jsonb)
            WHEN 'array' THEN COALESCE((
                SELECT pg_catalog.jsonb_agg(public.gregale_changes_normalize_key(v) ORDER BY position)
                FROM pg_catalog.jsonb_array_elements(value) WITH ORDINALITY AS component(v, position)
            ), '[]'::jsonb)
            ELSE value END
    $normalize$;
    REVOKE ALL ON FUNCTION public.gregale_changes_normalize_key(jsonb) FROM PUBLIC;

    CREATE FUNCTION public.gregale_changes_group_key(feed text, row_key jsonb) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog, pg_temp AS $key$
        WITH canonical AS (
            SELECT public.gregale_changes_normalize_key(row_key)::text AS key
        )
        SELECT CASE
            WHEN pg_catalog.octet_length(feed || ':' || key) > 128 OR (feed || ':' || key) !~ '^[ -~]+$'
            THEN feed || ':sha256:' || pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to(key, 'UTF8')), 'hex')
            ELSE feed || ':' || key END
        FROM canonical
    $key$;
    REVOKE ALL ON FUNCTION public.gregale_changes_group_key(text, jsonb) FROM PUBLIC;

    -- Keep existing delivery identities and payloads. Only queued capture
    -- rows need to move to the canonical key.
    WITH candidates AS MATERIALIZED (
        SELECT event_id, public.gregale_changes_group_key(payload ->> 'feed', payload -> 'key') AS normalized
        FROM public.gregale_outbox
        WHERE accepted_at IS NULL AND group_key IS NOT NULL AND NOT changes_lane_fixed
          AND pg_catalog.jsonb_typeof(payload -> 'key') = 'object'
          AND (payload ->> 'feed') ~ '^[a-z][a-z0-9_]{0,39}$'
          AND (payload ->> 'operation') IN ('insert','update','delete')
          AND event_type = 'database.' || (payload ->> 'feed') || '.' || (payload ->> 'operation')
    )
    UPDATE public.gregale_outbox o SET group_key = candidates.normalized
    FROM candidates WHERE o.event_id = candidates.event_id AND o.accepted_at IS NULL
      AND candidates.normalized IS NOT NULL AND o.group_key IS DISTINCT FROM candidates.normalized;
END;
$upgrade$;

-- The capture function is SECURITY DEFINER so writers of a tracked table need
-- no grant on the outbox: a role created after installation must never have
-- its writes refused by capture. A trigger function cannot be called directly,
-- its argument is fixed by the installer, and search_path is pinned with every
-- customer object schema-qualified.
CREATE OR REPLACE FUNCTION public.gregale_changes_capture() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp
SET timezone = 'UTC' AS $$
DECLARE
    cfg jsonb := TG_ARGV[0]::jsonb;
    op text := pg_catalog.lower(TG_OP);
    before_row jsonb;
    after_row jsonb;
    present jsonb;
    selected_before jsonb;
    selected_after jsonb;
    row_key jsonb;
    old_key jsonb;
    key_lane text;
    old_lane text;
    missing jsonb;
    payload jsonb;
    change_group text;
BEGIN
    IF TG_OP <> 'INSERT' THEN before_row := pg_catalog.to_jsonb(OLD); END IF;
    IF TG_OP <> 'DELETE' THEN after_row := pg_catalog.to_jsonb(NEW); END IF;
    present := COALESCE(after_row, before_row);
    -- A dropped allowlisted column is reported, never raised: capture must not
    -- refuse the customer's write.
    SELECT COALESCE(pg_catalog.jsonb_object_agg(k, before_row -> k) FILTER (WHERE present ? k), '{}'::jsonb),
           COALESCE(pg_catalog.jsonb_object_agg(k, after_row -> k) FILTER (WHERE present ? k), '{}'::jsonb),
           pg_catalog.jsonb_agg(k) FILTER (WHERE NOT present ? k)
      INTO selected_before, selected_after, missing
      FROM pg_catalog.jsonb_array_elements_text(cfg -> 'columns') AS c(k);
    IF TG_OP = 'UPDATE' AND selected_before IS NOT DISTINCT FROM selected_after THEN
        RETURN NULL;
    END IF;
    SELECT pg_catalog.jsonb_object_agg(k, present -> k),pg_catalog.jsonb_object_agg(k, before_row -> k)
      INTO row_key,old_key FROM pg_catalog.jsonb_array_elements_text(cfg -> 'keyColumns') AS c(k);
    key_lane := public.gregale_changes_group_key(cfg ->> 'name', row_key);
    change_group := key_lane;
    IF TG_OP = 'INSERT' THEN
        DELETE FROM public.gregale_changes_row_lanes
         WHERE feed=cfg->>'name' AND gregale_changes_row_lanes.row_key=key_lane;
        -- A live alias or an older row's undelivered events can still own
        -- the natural lane after its primary key becomes available again.
        IF EXISTS (SELECT 1 FROM public.gregale_changes_row_lanes WHERE feed=cfg->>'name' AND lane=key_lane)
           OR EXISTS (SELECT 1 FROM public.gregale_outbox WHERE group_key=key_lane AND accepted_at IS NULL) THEN
            change_group := (cfg->>'name') || ':row:' || pg_catalog.gen_random_uuid()::text;
            INSERT INTO public.gregale_changes_row_lanes(feed,row_key,lane)
            VALUES(cfg->>'name',key_lane,change_group);
        END IF;
    ELSE
        old_lane := public.gregale_changes_group_key(cfg ->> 'name', old_key);
        SELECT lane INTO change_group FROM public.gregale_changes_row_lanes
         WHERE feed=cfg->>'name' AND gregale_changes_row_lanes.row_key=old_lane;
        change_group := COALESCE(change_group, old_lane);
        IF TG_OP = 'DELETE' OR key_lane <> old_lane THEN
            DELETE FROM public.gregale_changes_row_lanes
             WHERE feed=cfg->>'name' AND gregale_changes_row_lanes.row_key=old_lane;
        END IF;
        IF TG_OP = 'UPDATE' AND key_lane <> old_lane THEN
            INSERT INTO public.gregale_changes_row_lanes(feed,row_key,lane)
            VALUES(cfg->>'name',key_lane,change_group)
            ON CONFLICT ON CONSTRAINT gregale_changes_row_lanes_pkey DO UPDATE SET lane=excluded.lane;
        END IF;
    END IF;
    IF cfg ? 'operations' AND NOT (cfg->'operations' ? op) THEN RETURN NULL; END IF;
    payload := pg_catalog.jsonb_build_object(
        'feed', cfg ->> 'name',
        'table', cfg ->> 'table',
        'operation', op,
        'key', row_key,
        'before', CASE WHEN TG_OP = 'INSERT' THEN NULL ELSE selected_before END,
        'after', CASE WHEN TG_OP = 'DELETE' THEN NULL ELSE selected_after END);
    IF missing IS NOT NULL THEN
        payload := payload || pg_catalog.jsonb_build_object('missing_columns', missing);
    END IF;
    INSERT INTO public.gregale_outbox(event_id, event_type, payload, group_key, changes_lane_fixed)
    VALUES (pg_catalog.gen_random_uuid(), 'database.' || (cfg ->> 'name') || '.' || op, payload, change_group,true);
    RETURN NULL;
END;
$$;
REVOKE ALL ON FUNCTION public.gregale_changes_capture() FROM PUBLIC;

-- Convert the typed timestamp keys of already pending capture rows.
-- Historical payloads remain byte-for-byte available for receipt replay.
CREATE OR REPLACE FUNCTION public.gregale_changes_key_utc(row_key jsonb, columns text[]) RETURNS jsonb
LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp SET timezone = 'UTC' AS $$
DECLARE
    col text;
BEGIN
    FOREACH col IN ARRAY columns LOOP
        IF pg_catalog.jsonb_typeof(row_key -> col) = 'string' THEN
            BEGIN
                row_key := pg_catalog.jsonb_set(row_key, ARRAY[col],
                    pg_catalog.to_jsonb((row_key ->> col)::timestamptz));
            EXCEPTION WHEN invalid_datetime_format OR datetime_field_overflow THEN
                CONTINUE;
            END;
        END IF;
    END LOOP;
    RETURN row_key;
END;
$$;
REVOKE ALL ON FUNCTION public.gregale_changes_key_utc(jsonb, text[]) FROM PUBLIC;

-- One trigger per feed, named gregale_changes_<feed>. Installing a feed again
-- replaces its configuration.
CREATE OR REPLACE FUNCTION public.gregale_changes_install_feed(target regclass, config jsonb) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    feed text := config ->> 'name';
    cols jsonb := config -> 'columns';
    ops jsonb := COALESCE(config -> 'operations', '["insert","update","delete"]'::jsonb);
    keys jsonb;
    zone_keys text[];
    col text;
    table_schema name;
    table_name name;
BEGIN
    IF pg_catalog.jsonb_typeof(config) IS DISTINCT FROM 'object'
       OR feed IS NULL OR feed !~ '^[a-z][a-z0-9_]{0,39}$'
       OR pg_catalog.jsonb_typeof(cols) IS DISTINCT FROM 'array'
       OR pg_catalog.jsonb_array_length(cols) NOT BETWEEN 1 AND 100
       OR pg_catalog.jsonb_typeof(ops) IS DISTINCT FROM 'array'
       OR pg_catalog.jsonb_array_length(ops) NOT BETWEEN 1 AND 3
       OR EXISTS (SELECT 1 FROM pg_catalog.jsonb_array_elements(cols) AS c(v) WHERE pg_catalog.jsonb_typeof(v) <> 'string')
       OR EXISTS (SELECT 1 FROM pg_catalog.jsonb_array_elements(ops) AS o(v)
                   WHERE pg_catalog.jsonb_typeof(v) <> 'string' OR v #>> '{}' NOT IN ('insert','update','delete')) THEN
        RAISE EXCEPTION 'invalid Gregale changes feed configuration';
    END IF;
    SELECT n.nspname, c.relname INTO table_schema, table_name
      FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
     WHERE c.oid = target AND c.relkind = 'r';
    IF table_name IS NULL OR table_schema IN ('pg_catalog', 'information_schema', 'pg_toast')
       OR (table_schema = 'public' AND table_name LIKE 'gregale\_%') THEN
        RAISE EXCEPTION 'Gregale changes feed requires an ordinary application table';
    END IF;
    SELECT pg_catalog.jsonb_agg(a.attname ORDER BY ord.ordinality),
           pg_catalog.array_agg(a.attname::text) FILTER(WHERE a.atttypid='timestamptz'::regtype)
      INTO keys, zone_keys
      FROM pg_catalog.pg_index i
      CROSS JOIN LATERAL pg_catalog.unnest(i.indkey) WITH ORDINALITY AS ord(attnum, ordinality)
      JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ord.attnum
     WHERE i.indrelid = target AND i.indisprimary AND ord.ordinality <= i.indnkeyatts;
    IF keys IS NULL THEN
        RAISE EXCEPTION 'Gregale changes feed table requires a primary key';
    END IF;
    -- Every emitted field, primary key included, must be explicitly allowed.
    FOR col IN SELECT pg_catalog.jsonb_array_elements_text(cols || keys) LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute
                        WHERE attrelid = target AND attname = col AND attnum > 0 AND NOT attisdropped)
           OR NOT (cols ? col) THEN
            RAISE EXCEPTION 'Gregale changes feed column missing or not allowlisted: %', col;
        END IF;
    END LOOP;
    EXECUTE pg_catalog.format('DROP TRIGGER IF EXISTS %I ON %I.%I', 'gregale_changes_' || feed, table_schema, table_name);
    EXECUTE pg_catalog.format(
        'CREATE TRIGGER %I AFTER INSERT OR UPDATE OR DELETE ON %I.%I FOR EACH ROW EXECUTE FUNCTION public.gregale_changes_capture(%L)',
        'gregale_changes_' || feed, table_schema, table_name,
        pg_catalog.jsonb_build_object('name', feed,
            'table', pg_catalog.format('%I.%I', table_schema, table_name),
            'columns', cols, 'keyColumns', keys, 'operations', ops)::text);
    IF zone_keys IS NOT NULL THEN
        WITH candidates AS MATERIALIZED (
            SELECT event_id, public.gregale_changes_group_key(feed,
                public.gregale_changes_key_utc(payload -> 'key', zone_keys)) AS normalized
            FROM public.gregale_outbox WHERE accepted_at IS NULL AND group_key IS NOT NULL AND NOT changes_lane_fixed
              AND (payload ->> 'feed') = feed
              AND (payload ->> 'table') = pg_catalog.format('%I.%I', table_schema, table_name)
              AND pg_catalog.jsonb_typeof(payload -> 'key') = 'object'
        )
        UPDATE public.gregale_outbox o SET group_key=candidates.normalized
        FROM candidates WHERE o.event_id=candidates.event_id AND o.accepted_at IS NULL
          AND candidates.normalized IS NOT NULL AND o.group_key IS DISTINCT FROM candidates.normalized;
    END IF;
END;
$$;
REVOKE ALL ON FUNCTION public.gregale_changes_install_feed(regclass, jsonb) FROM PUBLIC;

CREATE OR REPLACE FUNCTION public.gregale_changes_remove_feed(target regclass, feed text) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF feed IS NULL OR feed !~ '^[a-z][a-z0-9_]{0,39}$' THEN
        RAISE EXCEPTION 'invalid Gregale changes feed name';
    END IF;
    EXECUTE pg_catalog.format('DROP TRIGGER IF EXISTS %I ON %s', 'gregale_changes_' || feed, target);
    DELETE FROM public.gregale_changes_row_lanes WHERE gregale_changes_row_lanes.feed=gregale_changes_remove_feed.feed;
END;
$$;
REVOKE ALL ON FUNCTION public.gregale_changes_remove_feed(regclass, text) FROM PUBLIC;
