#!/usr/bin/env bash
set -euo pipefail

printf '%s\n' "$@" >"$ACTION_TEST_ARGS"
printf '%s' "${FAAS_TOKEN:-}" >"$ACTION_TEST_TOKEN"
printf '%s' "${FAAS_API:-}" >"$ACTION_TEST_API"
if [[ "${ACTION_TEST_STATUS:-ready}" == "blocked" ]]; then
	printf '{"status":"blocked","qualification":{"id":"q-123"},"promotion_preview":{"can_promote":false,"approval_required":true},"blocking_reasons":["release is not promotable"]}\n'
	exit 1
fi
if [[ -n "${ACTION_TEST_WRITER_STATUS:-}" ]]; then
	jq -nc --arg mode "$ACTION_TEST_WRITER_STATUS" '
	  {
	    status:"ready", qualification:{id:"q-123"},
	    promotion_preview:{can_promote:true, approval_required:true, postgres_writer_preflight:{
	      qualification_id:(if $mode == "wrong_qualification" then "q-456" else "q-123" end),
	      status:(if $mode == "pending" or $mode == "stale" then $mode else "passed" end),
	      code:(if $mode == "stale" then "postgres_writer_destination_commit_mismatch"
	        elif $mode == "pending" then "writer_rehearsal_pending" else "writer_cases_passed" end),
	      retryable:($mode == "pending"), reviewed_base_sha:("a" * 40),
	      destination:{commit_sha:(if $mode == "stale" or $mode == "wrong_commit" then "c" * 40 else "a" * 40 end)},
	      next_step:"Review the writer rehearsal for this release pair.",
	      writer_run_id:"private-writer-run", cases:[{verify_args:["private-case-details"]}]
	    }}, blocking_reasons:[]
	  }
	  | if $mode == "malformed" then .promotion_preview.postgres_writer_preflight = ["passed"] else . end
	'
elif [[ -n "${ACTION_TEST_SCHEMA_MODE:-}" ]]; then
	jq -nc --arg mode "$ACTION_TEST_SCHEMA_MODE" --arg override "${ACTION_TEST_SCHEMA_FINGERPRINT:-}" '
	  (if $override == "" then "a" * 64 else $override end) as $fingerprint
	  | {
	      status:"ready", qualification:{id:"q-123"}, blocking_reasons:[],
	      promotion_preview:{can_promote:true, approval_required:true, postgres_schema_manifest_sha256:$fingerprint}
	    }
	  | .promotion_preview.postgres_schema = {
	      manifest_sha256:$fingerprint, status:"match", code:"postgres_schema_matches_baselines",
	      databases:[{database_id:"d1234567-1234-4123-8123-123456789abc", status:"match",
	        code:"postgres_schema_matches_baseline", definition:"must-not-be-published"}]
	    }
	  | if $mode == "drift" then
	      .promotion_preview.postgres_schema |= (.status = "drift" | .code = "postgres_schema_drift"
	        | .databases[0] |= (.status = "drift" | .code = "postgres_schema_drift"))
	    elif $mode == "bindings" then
	      .promotion_preview.postgres_schema |= (.status = "unknown" | .code = "postgres_schema_inventory_mismatch"
	        | .databases[0] |= (.status = "unknown" | .code = "postgres_schema_database_not_bound"))
	    elif $mode == "outage" then
	      .promotion_preview.postgres_schema |= (.status = "unknown" | .code = "postgres_schema_evidence_unavailable"
	        | .databases[0] |= (.status = "unknown" | .code = "postgres_schema_catalog_unavailable"))
	    elif $mode == "wrong_fingerprint" then
	      .promotion_preview.postgres_schema.manifest_sha256 = ("f" * 64)
	    elif $mode == "cli_mismatch" then
	      .promotion_preview.postgres_schema = {status:"unknown", code:"postgres_schema_manifest_mismatch", databases:[]}
	    elif $mode == "bad_match" then
	      .promotion_preview.postgres_schema.databases[0].status = "unknown"
	    elif $mode == "invalid_code" then
	      .promotion_preview.postgres_schema |= (.status = "unknown" | .code = "postgres_schema_fixture\n")
	    elif $mode == "missing" then
	      del(.promotion_preview.postgres_schema)
	    elif $mode == "old_cli" then
	      del(.promotion_preview.postgres_schema_manifest_sha256)
	    else . end
	'
else
	printf '{"status":"ready","qualification":{"id":"q-123"},"promotion_preview":{"can_promote":true,"approval_required":true},"blocking_reasons":[]}\n'
fi
