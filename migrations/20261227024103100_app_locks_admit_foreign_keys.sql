-- filename: 20261227024103100_app_locks_admit_foreign_keys.sql
-- migration-compat: expand

-- +goose Up
-- A project release writes several apps in one transaction, and these triggers
-- lock each app row. FOR UPDATE conflicts with the KEY SHARE lock of every
-- foreign-key check that names the app, so a request journal insert covering
-- two of the apps and the release each waited for the other: a release under
-- steady traffic lost that race again and again until it timed out
-- (ADR-20261223170000). FOR NO KEY UPDATE still excludes every
-- other writer that locks the app, and lets foreign-key checks through. Only
-- the lock mode changes.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_runtime_config_change_lock_app() returns trigger
language plpgsql as $$
begin
    perform 1 from apps where id = new.app_id FOR NO KEY UPDATE;
    return new;
end;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION reject_pinned_release_secret_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE selected_app uuid; selected_scope text;
BEGIN
 selected_app:=coalesce(NEW.app_id,OLD.app_id); selected_scope:=coalesce(NEW.scope,OLD.scope);
 PERFORM 1 FROM apps WHERE id=selected_app AND status<>'deleted' FOR NO KEY UPDATE;
 IF EXISTS(SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id=r.id
  JOIN deployment_release_secret_snapshots s ON s.deployment_id=m.deployment_id JOIN apps a ON a.id=m.app_id AND a.status<>'deleted'
  WHERE r.active AND r.environment_slug=selected_scope AND m.app_id=selected_app) THEN
  IF TG_OP='UPDATE' AND current_setting('faas.release_secret_rekey',true)='on'
   AND to_jsonb(OLD)-ARRAY['kid','ciphertext']=to_jsonb(NEW)-ARRAY['kid','ciphertext'] THEN RETURN NEW; END IF;
  IF TG_OP='UPDATE' AND NEW.ciphertext=OLD.ciphertext AND NEW.kid IS NOT DISTINCT FROM OLD.kid
   AND NEW.value_hash IS NOT DISTINCT FROM OLD.value_hash AND NEW.secret_version IS NOT DISTINCT FROM OLD.secret_version
   AND NEW.delivery_version=OLD.delivery_version AND NEW.app_id=OLD.app_id AND NEW.account_id=OLD.account_id AND NEW.scope=OLD.scope AND NEW.key=OLD.key
   AND NEW.managed_credential_ref IS NOT DISTINCT FROM OLD.managed_credential_ref AND NEW.managed_credential_generation IS NOT DISTINCT FROM OLD.managed_credential_generation
   AND NEW.secret_class=OLD.secret_class AND NEW.managed_postgres_binding_id IS NOT DISTINCT FROM OLD.managed_postgres_binding_id
   AND NEW.managed_object_storage_credential_id IS NOT DISTINCT FROM OLD.managed_object_storage_credential_id THEN RETURN NEW; END IF;
  RAISE EXCEPTION 'release secrets require an atomic secret deployment' USING ERRCODE='23514',CONSTRAINT='release_secret_snapshot_owned';
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_route_removal_traffic() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p app_route_removal_policies%ROWTYPE; result jsonb; fence jsonb;
BEGIN
 IF NEW.status<>'live' OR NEW.traffic_percent<=0 OR
 (TG_OP='UPDATE' AND OLD.status='live' AND NEW.traffic_percent<=OLD.traffic_percent AND NEW.scope IS NOT DISTINCT FROM OLD.scope AND NEW.app_id=OLD.app_id) THEN RETURN NEW; END IF;
 -- Policy setters and deployment activation already take the app lock. This
 -- additionally fences direct SQL/worker/canary transitions with the policy.
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR NO KEY UPDATE;
 SELECT * INTO p FROM app_route_removal_policies WHERE app_id=NEW.app_id;
 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 -- Captures update the policy observation clock after locking their document.
 -- Keep that document-before-policy order while holding the application lock.
 IF fence IS NOT NULL THEN
 PERFORM 1 FROM deployment_openapi_docs WHERE deployment_id IN (NEW.id,p.baseline_deployment_id) ORDER BY deployment_id FOR SHARE;
 PERFORM 1 FROM deployment_openapi_snapshots WHERE deployment_id IN (NEW.id,p.baseline_deployment_id) ORDER BY deployment_id FOR SHARE;
 END IF;
 SELECT * INTO p FROM app_route_removal_policies WHERE app_id=NEW.app_id FOR UPDATE;
 IF coalesce(nullif(NEW.scope,''),'default') NOT IN ('default','prod','production') THEN RETURN NEW; END IF;
 IF NOT FOUND THEN
 IF EXISTS(SELECT 1 FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb) WHERE value->>'deployment_id'=NEW.id::text) THEN
 RAISE EXCEPTION 'route removal policy disappeared after contract preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required'; END IF;
 RETURN NEW; END IF;
 PERFORM lock_route_removal_coverage(NEW.app_id);
 result:=route_removal_check(NEW.id,coalesce(NEW.scope,''),NEW.app_id);
 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 IF fence IS NOT NULL AND (p.mode<>'enforce' OR result->>'status'<>'passed' OR
 p.revision::text IS DISTINCT FROM fence->>'policy_revision' OR
 p.baseline_deployment_id::text IS DISTINCT FROM fence->>'baseline_deployment_id' OR
 result->>'approval_id' IS DISTINCT FROM fence->>'approval_id' OR
 result->>'baseline_contract_sha256' IS DISTINCT FROM fence->>'baseline_sha256' OR
 result->>'candidate_contract_sha256' IS DISTINCT FROM fence->>'candidate_sha256') THEN
 RAISE EXCEPTION 'route removal approval changed after contract preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required';
 END IF;
 IF fence IS NOT NULL AND (
 (coalesce(fence->>'baseline_snapshot_sha256','')<>'' AND NOT EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=p.baseline_deployment_id AND sha256=fence->>'baseline_snapshot_sha256')) OR
 (coalesce(fence->>'candidate_snapshot_sha256','')<>'' AND (EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=NEW.id AND sha256 IS DISTINCT FROM fence->>'candidate_snapshot_sha256') OR (TG_OP='UPDATE' AND OLD.status='live' AND NOT EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=NEW.id AND sha256=fence->>'candidate_snapshot_sha256'))))) THEN
 RAISE EXCEPTION 'route removal contract snapshot changed after preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required'; END IF;
 IF p.mode='enforce' AND result->>'status'='blocked' THEN
 RAISE EXCEPTION 'route removal blocked' USING ERRCODE='23514',CONSTRAINT='route_removal_required',DETAIL=result::text;
 END IF;
 -- Keep a durable baseline even if callers zero/supersede its row first.
 -- Partial canaries keep the original baseline until a full cutover.
 IF NEW.traffic_percent=100 AND p.baseline_deployment_id IS DISTINCT FROM NEW.id THEN
 UPDATE app_route_removal_policies SET baseline_deployment_id=NEW.id,baseline_since=clock_timestamp() WHERE app_id=NEW.app_id;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_production_lifecycle() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE gate canary_route_gates%ROWTYPE; fence jsonb;
BEGIN
 IF NEW.status<>'live' OR NEW.traffic_percent<=0 OR coalesce(nullif(NEW.scope,''),'default') NOT IN ('default','prod','production') OR
 (TG_OP='UPDATE' AND OLD.status='live' AND NEW.traffic_percent<=OLD.traffic_percent AND NEW.app_id=OLD.app_id AND NEW.scope IS NOT DISTINCT FROM OLD.scope) THEN RETURN NEW; END IF;
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR NO KEY UPDATE;
 SELECT * INTO gate FROM canary_route_gates WHERE app_id=NEW.app_id;

 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.lifecycle_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 IF coalesce(gate.mode,'report')='enforce' AND (fence IS NULL OR fence->>'scope' IS DISTINCT FROM coalesce(nullif(NEW.scope,''),'default') OR fence->'inputs' IS DISTINCT FROM lifecycle_traffic_inputs(NEW.app_id)) THEN
 RAISE EXCEPTION 'production lifecycle review required' USING ERRCODE='23514',CONSTRAINT='production_lifecycle_required'; END IF;
 -- Expiry and capture invalidation are rechecked at the actual traffic write.
 PERFORM 1 FROM route_lifecycle_approvals r WHERE r.id::text IN (SELECT jsonb_array_elements_text(coalesce(nullif(fence->'approval_ids','null'::jsonb),'[]'::jsonb))) ORDER BY r.id FOR SHARE;
 IF coalesce(gate.mode,'report')='enforce' AND EXISTS(SELECT 1 FROM jsonb_array_elements_text(coalesce(nullif(fence->'approval_ids','null'::jsonb),'[]'::jsonb)) x(id)
 WHERE NOT EXISTS(SELECT 1 FROM route_lifecycle_approvals r WHERE r.id::text=x.id AND r.app_id=NEW.app_id
 AND r.invalidated_at IS NULL AND r.valid_until>clock_timestamp()
 AND r.successor_snapshot=lifecycle_approval_successor_bindings(r.app_id,r.receipt))) THEN
 RAISE EXCEPTION 'production lifecycle receipt expired or invalidated' USING ERRCODE='23514',CONSTRAINT='production_lifecycle_required'; END IF;
 INSERT INTO production_lifecycle_reviews(app_id,deployment_id,decision,recovery,scope,evidence) VALUES(NEW.app_id,NEW.id,coalesce(fence->'decision',jsonb_build_object('mode','report','status','report_only','reasons',jsonb_build_array('lifecycle_transaction_review_unavailable'))),coalesce((fence->>'recovery')::boolean,false),coalesce(nullif(NEW.scope,''),'default'),lifecycle_history_evidence(NEW.app_id,NEW.id,coalesce(fence->'decision','{}'::jsonb)));
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_staged_github_job() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    requirement jsonb;
    revision jsonb;
    policy deployment_check_policies%ROWTYPE;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        requirement := OLD.stage_state->'staged_github_check';
        IF requirement IS NOT NULL THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_github_check}', requirement, true);
        END IF;
        IF OLD.stage_state ? 'staged_check_policy_revision' THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_check_policy_revision}', OLD.stage_state->'staged_check_policy_revision', true);
        END IF;
        IF OLD.serving_ended_at IS NOT NULL OR (OLD.status = 'live' AND OLD.traffic_percent > 0) THEN
            RETURN NEW;
        END IF;
    ELSE
        requirement := NEW.stage_state->'staged_github_check';
    END IF;
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 THEN
        RETURN NEW;
    END IF;
    IF NEW.kind = 'github' AND NEW.scope = 'default' THEN
        -- Policy edits and ordinary promotions take this same app lock.
        PERFORM 1 FROM apps WHERE id = NEW.app_id FOR NO KEY UPDATE;
        SELECT * INTO policy FROM deployment_check_policies WHERE app_id = NEW.app_id;
        revision := coalesce(requirement #> '{policy,revision}', NEW.stage_state->'staged_check_policy_revision', '0'::jsonb);
        IF (requirement ? 'policy' OR cardinality(policy.required_checks) > 0
                OR coalesce(NEW.stage_state->>'staged_response_path', '') <> '')
            AND (revision IS DISTINCT FROM to_jsonb(coalesce(policy.revision, 0))
                OR (cardinality(policy.required_checks) > 0
                    AND requirement #> '{policy,required_checks}' IS DISTINCT FROM to_jsonb(policy.required_checks))) THEN
            RAISE EXCEPTION 'the staged deployment needs the current deployment check policy'
                USING ERRCODE = '23514', CONSTRAINT = 'deployment_check_policy_current';
        END IF;
    END IF;
    IF requirement IS NOT NULL
        AND current_setting('faas.staged_github_checked_deployment', true) IS DISTINCT FROM NEW.id::text THEN
        RAISE EXCEPTION 'the staged deployment needs a passing GitHub Actions job'
            USING ERRCODE = '23514', CONSTRAINT = 'deployment_staged_github_job_required';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_environment_secret_reference_baseline() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE old_app uuid; new_app uuid; old_scope text; new_scope text; src environment_git_sources%ROWTYPE;
BEGIN
 IF TG_OP='UPDATE' AND OLD.environment_workload_runtime IS NOT NULL AND NEW.environment_workload_runtime IS NOT NULL
  AND OLD.environment_workload_held AND OLD.status='snapshotting'
  AND NOT NEW.environment_workload_held AND NEW.status='live'
  AND environment_workload_activation_authorized(NEW) THEN
  RETURN NEW;
 END IF;
 IF TG_OP<>'INSERT' AND OLD.status='live' THEN old_app:=OLD.app_id; old_scope:=OLD.scope; END IF;
 IF TG_OP<>'DELETE' AND NEW.status='live' THEN new_app:=NEW.app_id; new_scope:=NEW.scope; END IF;
 IF old_app IS NULL AND new_app IS NULL THEN
  IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
 END IF;
 FOR src IN SELECT s.* FROM environment_git_sources s JOIN project_environments e ON e.id=s.environment_id
  JOIN apps a ON a.project_id=s.project_id AND a.account_id=s.account_id
  WHERE (a.id=old_app AND e.slug=old_scope) OR (a.id=new_app AND e.slug=new_scope)
  ORDER BY s.id FOR UPDATE OF s LOOP
  PERFORM 1 FROM apps a WHERE (a.id=old_app OR a.id=new_app) AND a.project_id=src.project_id ORDER BY a.id FOR NO KEY UPDATE;
  UPDATE environment_git_sources SET intent_version=intent_version+1,updated_at=now() WHERE id=src.id;
  IF src.generation>0 THEN
   INSERT INTO environment_gitops_jobs(source_id,desired_generation,next_attempt_at) VALUES(src.id,src.generation,now())
   ON CONFLICT(source_id) DO UPDATE SET next_attempt_at=least(environment_gitops_jobs.next_attempt_at,excluded.next_attempt_at);
  END IF;
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_runtime_config_change_lock_app() returns trigger
language plpgsql as $$
begin
    perform 1 from apps where id = new.app_id for update;
    return new;
end;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION reject_pinned_release_secret_mutation() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE selected_app uuid; selected_scope text;
BEGIN
 selected_app:=coalesce(NEW.app_id,OLD.app_id); selected_scope:=coalesce(NEW.scope,OLD.scope);
 PERFORM 1 FROM apps WHERE id=selected_app AND status<>'deleted' FOR UPDATE;
 IF EXISTS(SELECT 1 FROM project_release_sets r JOIN project_release_members m ON m.release_id=r.id
  JOIN deployment_release_secret_snapshots s ON s.deployment_id=m.deployment_id JOIN apps a ON a.id=m.app_id AND a.status<>'deleted'
  WHERE r.active AND r.environment_slug=selected_scope AND m.app_id=selected_app) THEN
  IF TG_OP='UPDATE' AND current_setting('faas.release_secret_rekey',true)='on'
   AND to_jsonb(OLD)-ARRAY['kid','ciphertext']=to_jsonb(NEW)-ARRAY['kid','ciphertext'] THEN RETURN NEW; END IF;
  IF TG_OP='UPDATE' AND NEW.ciphertext=OLD.ciphertext AND NEW.kid IS NOT DISTINCT FROM OLD.kid
   AND NEW.value_hash IS NOT DISTINCT FROM OLD.value_hash AND NEW.secret_version IS NOT DISTINCT FROM OLD.secret_version
   AND NEW.delivery_version=OLD.delivery_version AND NEW.app_id=OLD.app_id AND NEW.account_id=OLD.account_id AND NEW.scope=OLD.scope AND NEW.key=OLD.key
   AND NEW.managed_credential_ref IS NOT DISTINCT FROM OLD.managed_credential_ref AND NEW.managed_credential_generation IS NOT DISTINCT FROM OLD.managed_credential_generation
   AND NEW.secret_class=OLD.secret_class AND NEW.managed_postgres_binding_id IS NOT DISTINCT FROM OLD.managed_postgres_binding_id
   AND NEW.managed_object_storage_credential_id IS NOT DISTINCT FROM OLD.managed_object_storage_credential_id THEN RETURN NEW; END IF;
  RAISE EXCEPTION 'release secrets require an atomic secret deployment' USING ERRCODE='23514',CONSTRAINT='release_secret_snapshot_owned';
 END IF;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_route_removal_traffic() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p app_route_removal_policies%ROWTYPE; result jsonb; fence jsonb;
BEGIN
 IF NEW.status<>'live' OR NEW.traffic_percent<=0 OR
 (TG_OP='UPDATE' AND OLD.status='live' AND NEW.traffic_percent<=OLD.traffic_percent AND NEW.scope IS NOT DISTINCT FROM OLD.scope AND NEW.app_id=OLD.app_id) THEN RETURN NEW; END IF;
 -- Policy setters and deployment activation already take the app lock. This
 -- additionally fences direct SQL/worker/canary transitions with the policy.
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR UPDATE;
 SELECT * INTO p FROM app_route_removal_policies WHERE app_id=NEW.app_id;
 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 -- Captures update the policy observation clock after locking their document.
 -- Keep that document-before-policy order while holding the application lock.
 IF fence IS NOT NULL THEN
 PERFORM 1 FROM deployment_openapi_docs WHERE deployment_id IN (NEW.id,p.baseline_deployment_id) ORDER BY deployment_id FOR SHARE;
 PERFORM 1 FROM deployment_openapi_snapshots WHERE deployment_id IN (NEW.id,p.baseline_deployment_id) ORDER BY deployment_id FOR SHARE;
 END IF;
 SELECT * INTO p FROM app_route_removal_policies WHERE app_id=NEW.app_id FOR UPDATE;
 IF coalesce(nullif(NEW.scope,''),'default') NOT IN ('default','prod','production') THEN RETURN NEW; END IF;
 IF NOT FOUND THEN
 IF EXISTS(SELECT 1 FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb) WHERE value->>'deployment_id'=NEW.id::text) THEN
 RAISE EXCEPTION 'route removal policy disappeared after contract preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required'; END IF;
 RETURN NEW; END IF;
 PERFORM lock_route_removal_coverage(NEW.app_id);
 result:=route_removal_check(NEW.id,coalesce(NEW.scope,''),NEW.app_id);
 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.route_removal_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 IF fence IS NOT NULL AND (p.mode<>'enforce' OR result->>'status'<>'passed' OR
 p.revision::text IS DISTINCT FROM fence->>'policy_revision' OR
 p.baseline_deployment_id::text IS DISTINCT FROM fence->>'baseline_deployment_id' OR
 result->>'approval_id' IS DISTINCT FROM fence->>'approval_id' OR
 result->>'baseline_contract_sha256' IS DISTINCT FROM fence->>'baseline_sha256' OR
 result->>'candidate_contract_sha256' IS DISTINCT FROM fence->>'candidate_sha256') THEN
 RAISE EXCEPTION 'route removal approval changed after contract preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required';
 END IF;
 IF fence IS NOT NULL AND (
 (coalesce(fence->>'baseline_snapshot_sha256','')<>'' AND NOT EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=p.baseline_deployment_id AND sha256=fence->>'baseline_snapshot_sha256')) OR
 (coalesce(fence->>'candidate_snapshot_sha256','')<>'' AND (EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=NEW.id AND sha256 IS DISTINCT FROM fence->>'candidate_snapshot_sha256') OR (TG_OP='UPDATE' AND OLD.status='live' AND NOT EXISTS(SELECT 1 FROM deployment_openapi_snapshots WHERE deployment_id=NEW.id AND sha256=fence->>'candidate_snapshot_sha256'))))) THEN
 RAISE EXCEPTION 'route removal contract snapshot changed after preflight' USING ERRCODE='23514',CONSTRAINT='route_removal_required'; END IF;
 IF p.mode='enforce' AND result->>'status'='blocked' THEN
 RAISE EXCEPTION 'route removal blocked' USING ERRCODE='23514',CONSTRAINT='route_removal_required',DETAIL=result::text;
 END IF;
 -- Keep a durable baseline even if callers zero/supersede its row first.
 -- Partial canaries keep the original baseline until a full cutover.
 IF NEW.traffic_percent=100 AND p.baseline_deployment_id IS DISTINCT FROM NEW.id THEN
 UPDATE app_route_removal_policies SET baseline_deployment_id=NEW.id,baseline_since=clock_timestamp() WHERE app_id=NEW.app_id;
 END IF;
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_production_lifecycle() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE gate canary_route_gates%ROWTYPE; fence jsonb;
BEGIN
 IF NEW.status<>'live' OR NEW.traffic_percent<=0 OR coalesce(nullif(NEW.scope,''),'default') NOT IN ('default','prod','production') OR
 (TG_OP='UPDATE' AND OLD.status='live' AND NEW.traffic_percent<=OLD.traffic_percent AND NEW.app_id=OLD.app_id AND NEW.scope IS NOT DISTINCT FROM OLD.scope) THEN RETURN NEW; END IF;
 PERFORM 1 FROM apps WHERE id=NEW.app_id FOR UPDATE;
 SELECT * INTO gate FROM canary_route_gates WHERE app_id=NEW.app_id;

 SELECT value INTO fence FROM jsonb_array_elements(coalesce(nullif(current_setting('faas.lifecycle_fences',true),''),'[]')::jsonb)
 WHERE value->>'deployment_id'=NEW.id::text LIMIT 1;
 IF coalesce(gate.mode,'report')='enforce' AND (fence IS NULL OR fence->>'scope' IS DISTINCT FROM coalesce(nullif(NEW.scope,''),'default') OR fence->'inputs' IS DISTINCT FROM lifecycle_traffic_inputs(NEW.app_id)) THEN
 RAISE EXCEPTION 'production lifecycle review required' USING ERRCODE='23514',CONSTRAINT='production_lifecycle_required'; END IF;
 -- Expiry and capture invalidation are rechecked at the actual traffic write.
 PERFORM 1 FROM route_lifecycle_approvals r WHERE r.id::text IN (SELECT jsonb_array_elements_text(coalesce(nullif(fence->'approval_ids','null'::jsonb),'[]'::jsonb))) ORDER BY r.id FOR SHARE;
 IF coalesce(gate.mode,'report')='enforce' AND EXISTS(SELECT 1 FROM jsonb_array_elements_text(coalesce(nullif(fence->'approval_ids','null'::jsonb),'[]'::jsonb)) x(id)
 WHERE NOT EXISTS(SELECT 1 FROM route_lifecycle_approvals r WHERE r.id::text=x.id AND r.app_id=NEW.app_id
 AND r.invalidated_at IS NULL AND r.valid_until>clock_timestamp()
 AND r.successor_snapshot=lifecycle_approval_successor_bindings(r.app_id,r.receipt))) THEN
 RAISE EXCEPTION 'production lifecycle receipt expired or invalidated' USING ERRCODE='23514',CONSTRAINT='production_lifecycle_required'; END IF;
 INSERT INTO production_lifecycle_reviews(app_id,deployment_id,decision,recovery,scope,evidence) VALUES(NEW.app_id,NEW.id,coalesce(fence->'decision',jsonb_build_object('mode','report','status','report_only','reasons',jsonb_build_array('lifecycle_transaction_review_unavailable'))),coalesce((fence->>'recovery')::boolean,false),coalesce(nullif(NEW.scope,''),'default'),lifecycle_history_evidence(NEW.app_id,NEW.id,coalesce(fence->'decision','{}'::jsonb)));
 RETURN NEW;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_staged_github_job() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    requirement jsonb;
    revision jsonb;
    policy deployment_check_policies%ROWTYPE;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        requirement := OLD.stage_state->'staged_github_check';
        IF requirement IS NOT NULL THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_github_check}', requirement, true);
        END IF;
        IF OLD.stage_state ? 'staged_check_policy_revision' THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_check_policy_revision}', OLD.stage_state->'staged_check_policy_revision', true);
        END IF;
        IF OLD.serving_ended_at IS NOT NULL OR (OLD.status = 'live' AND OLD.traffic_percent > 0) THEN
            RETURN NEW;
        END IF;
    ELSE
        requirement := NEW.stage_state->'staged_github_check';
    END IF;
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 THEN
        RETURN NEW;
    END IF;
    IF NEW.kind = 'github' AND NEW.scope = 'default' THEN
        -- Policy edits and ordinary promotions take this same app lock.
        PERFORM 1 FROM apps WHERE id = NEW.app_id FOR UPDATE;
        SELECT * INTO policy FROM deployment_check_policies WHERE app_id = NEW.app_id;
        revision := coalesce(requirement #> '{policy,revision}', NEW.stage_state->'staged_check_policy_revision', '0'::jsonb);
        IF (requirement ? 'policy' OR cardinality(policy.required_checks) > 0
                OR coalesce(NEW.stage_state->>'staged_response_path', '') <> '')
            AND (revision IS DISTINCT FROM to_jsonb(coalesce(policy.revision, 0))
                OR (cardinality(policy.required_checks) > 0
                    AND requirement #> '{policy,required_checks}' IS DISTINCT FROM to_jsonb(policy.required_checks))) THEN
            RAISE EXCEPTION 'the staged deployment needs the current deployment check policy'
                USING ERRCODE = '23514', CONSTRAINT = 'deployment_check_policy_current';
        END IF;
    END IF;
    IF requirement IS NOT NULL
        AND current_setting('faas.staged_github_checked_deployment', true) IS DISTINCT FROM NEW.id::text THEN
        RAISE EXCEPTION 'the staged deployment needs a passing GitHub Actions job'
            USING ERRCODE = '23514', CONSTRAINT = 'deployment_staged_github_job_required';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_environment_secret_reference_baseline() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE old_app uuid; new_app uuid; old_scope text; new_scope text; src environment_git_sources%ROWTYPE;
BEGIN
 IF TG_OP='UPDATE' AND OLD.environment_workload_runtime IS NOT NULL AND NEW.environment_workload_runtime IS NOT NULL
  AND OLD.environment_workload_held AND OLD.status='snapshotting'
  AND NOT NEW.environment_workload_held AND NEW.status='live'
  AND environment_workload_activation_authorized(NEW) THEN
  RETURN NEW;
 END IF;
 IF TG_OP<>'INSERT' AND OLD.status='live' THEN old_app:=OLD.app_id; old_scope:=OLD.scope; END IF;
 IF TG_OP<>'DELETE' AND NEW.status='live' THEN new_app:=NEW.app_id; new_scope:=NEW.scope; END IF;
 IF old_app IS NULL AND new_app IS NULL THEN
  IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
 END IF;
 FOR src IN SELECT s.* FROM environment_git_sources s JOIN project_environments e ON e.id=s.environment_id
  JOIN apps a ON a.project_id=s.project_id AND a.account_id=s.account_id
  WHERE (a.id=old_app AND e.slug=old_scope) OR (a.id=new_app AND e.slug=new_scope)
  ORDER BY s.id FOR UPDATE OF s LOOP
  PERFORM 1 FROM apps a WHERE (a.id=old_app OR a.id=new_app) AND a.project_id=src.project_id ORDER BY a.id FOR UPDATE;
  UPDATE environment_git_sources SET intent_version=intent_version+1,updated_at=now() WHERE id=src.id;
  IF src.generation>0 THEN
   INSERT INTO environment_gitops_jobs(source_id,desired_generation,next_attempt_at) VALUES(src.id,src.generation,now())
   ON CONFLICT(source_id) DO UPDATE SET next_attempt_at=least(environment_gitops_jobs.next_attempt_at,excluded.next_attempt_at);
  END IF;
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$;
-- +goose StatementEnd
