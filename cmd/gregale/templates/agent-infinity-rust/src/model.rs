// A scripted model, so the starter runs with no provider key: a user message
// calls `lookup` with the message as its query, and the tool's result is the
// answer. When Gregale's toolset is loaded, "sleep N" calls gregale_sleep for
// N seconds instead, "run AGENT PROMPT" starts that agent with gregale_run,
// and "watch OWNER/NAME" subscribes the thread to that repository's pull
// request events with gregale_github_subscribe; each event then comes back
// as a result of that call. See event_command for platform events and webhooks.
// Replace it with any Infinity provider, for example
// infinity-provider-rig pointed at your Gregale AI integration.

use std::sync::Arc;

use async_trait::async_trait;
use infinity_agent_core::message::InfinityMessage;
use infinity_agent_core::system::StaticModel;
use infinity_provider_protocol::{
    AssistantContent, CompletionError, CompletionModel, CompletionRequest, FinalResponse, Message,
    ModelEntry, ModelStream, SingleModelProvider, StreamChunk, ToolCall, ToolResultContent,
    UserContent,
};

pub struct ScriptedModel {
    pool_worker: bool,
}

pub const MODEL_ID: &str = "scripted";
/// Gregale's sleep tool (ADR-20261030125501 `4).
pub const SLEEP_TOOL: &str = "gregale_sleep";
/// Gregale's agent-run tool (ADR-20261030125501 `4).
pub const RUN_TOOL: &str = "gregale_run";
/// Gregale's GitHub subscription tool (ADR-20261030125501 `4).
pub const GITHUB_SUBSCRIBE_TOOL: &str = "gregale_github_subscribe";

pub fn scripted(thread_id: &str) -> StaticModel {
    let entry = ModelEntry {
        model_id: MODEL_ID.to_owned(),
        display_name: "Scripted lookup".to_owned(),
        context_window: 200_000,
        max_output_tokens: None,
        supports_image_input: false,
    };
    StaticModel::from_entry(
        Arc::new(SingleModelProvider::new(
            entry.clone(),
            ScriptedModel {
                pool_worker: thread_id.starts_with("pool-worker-"),
            },
        )),
        &entry,
    )
}

/// The next step for a history: answer the last tool result, or act on the
/// last user text.
pub fn next_step(request: &CompletionRequest) -> StreamChunk {
    let last = request.chat_history.iter().rev().find_map(|m| match m {
        Message::User { content } => content.last().cloned(),
        Message::Assistant { .. } => None,
    });
    match last {
        Some(UserContent::ToolResult(result)) => {
            let text: Vec<String> = result
                .content
                .iter()
                .filter_map(|c| match c {
                    ToolResultContent::Text(t) => Some(t.text.clone()),
                    ToolResultContent::Image(_) => None,
                })
                .collect();
            let tool = tool_name(request, &result.id).unwrap_or("tool");
            StreamChunk::Text(format!("{tool} answered: {}", text.join("\n")))
        }
        Some(UserContent::Text(t)) => {
            let id = format!("call_{}", &uuid::Uuid::new_v4().simple().to_string()[..24]);
            let offered = |name: &str| request.tools.iter().any(|tool| tool.name == name);
            if let Some((name, args)) = handoff_command(&t.text)
                .or_else(|| lock_command(&t.text))
                .or_else(|| workspace_command(&t.text))
                .or_else(|| artifact_command(&t.text))
                .or_else(|| schedule_command(&t.text))
                .or_else(|| memory_command(&t.text))
                .or_else(|| worker_pool_command(&t.text))
                .or_else(|| queue_command(&t.text))
                .or_else(|| input_command(&t.text))
                .or_else(|| event_command(&t.text))
                .filter(|(name, _)| offered(name))
            {
                return StreamChunk::ToolCall(ToolCall::new(id, name, args));
            }
            if let Some(seconds) = sleep_seconds(&t.text).filter(|_| offered(SLEEP_TOOL)) {
                return StreamChunk::ToolCall(ToolCall::new(
                    id,
                    SLEEP_TOOL,
                    serde_json::json!({ "seconds": seconds, "reason": "asked to sleep" }),
                ));
            }
            if let Some((agent, prompt)) = run_request(&t.text).filter(|_| offered(RUN_TOOL)) {
                let mut args = serde_json::json!({ "agent": agent });
                if !prompt.is_empty() {
                    args["prompt"] = serde_json::Value::String(prompt.to_owned());
                }
                return StreamChunk::ToolCall(ToolCall::new(id, RUN_TOOL, args));
            }
            if let Some(repository) =
                watch_repository(&t.text).filter(|_| offered(GITHUB_SUBSCRIBE_TOOL))
            {
                return StreamChunk::ToolCall(ToolCall::new(
                    id,
                    GITHUB_SUBSCRIBE_TOOL,
                    serde_json::json!({ "repository": repository }),
                ));
            }
            StreamChunk::ToolCall(ToolCall::new(
                id,
                "lookup",
                serde_json::json!({ "query": t.text }),
            ))
        }
        _ => StreamChunk::Text("Send a question to start.".to_owned()),
    }
}

/// The tool a result answers: the name on the history's call of that ID.
fn tool_name<'a>(request: &'a CompletionRequest, id: &str) -> Option<&'a str> {
    request.chat_history.iter().rev().find_map(|m| match m {
        Message::Assistant { content } => content.iter().find_map(|c| match c {
            AssistantContent::ToolCall(call) if call.id == id => Some(call.function.name.as_str()),
            _ => None,
        }),
        Message::User { .. } => None,
    })
}

// Preserve whitespace inside JSON strings and literal search terms.
fn word(input: &str) -> Option<(&str, &str)> {
    let input = input.trim_start();
    if input.is_empty() {
        return None;
    }
    let (word, rest) = input.split_once(char::is_whitespace).unwrap_or((input, ""));
    Some((word, rest.trim_start()))
}

fn work_ids(text: &str, max: usize) -> Option<Vec<&str>> {
    let mut ids = Vec::new();
    for id in text.split(',') {
        if id.is_empty() || ids.len() >= max || ids.contains(&id) {
            return None;
        }
        ids.push(id);
    }
    Some(ids)
}

fn worker_pool_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let mut words = text.split_whitespace();
    let cmd = words.next()?;
    let id = words.next()?;
    let positive = |s: &str| s.parse::<u32>().ok().filter(|n| *n > 0);
    let mut args = json!({"pool_id":id});
    let name = match cmd {
        "create-worker-pool" => {
            let worker = words.next()?;
            let max_workers = positive(words.next()?)?;
            let max_jobs = positive(words.next()?)?;
            args =
                json!({"queue":id, "worker":worker,"max_workers":max_workers,"max_jobs":max_jobs});
            for key in ["ttl_seconds", "visibility_seconds"] {
                if let Some(n) = words.next() {
                    args[key] = json!(positive(n)?);
                }
            }
            "gregale_create_worker_pool"
        }
        "scale-worker-pool" => {
            args["max_workers"] = json!(positive(words.next()?)?);
            "gregale_scale_worker_pool"
        }
        "get-worker-pool" => "gregale_get_worker_pool",
        "pause-worker-pool" => "gregale_pause_worker_pool",
        "delete-worker-pool" => "gregale_delete_worker_pool",
        _ => return None,
    };
    words.next().is_none().then_some((name, args))
}

// Keep the producer's recovery window and the worker's lease usable after
// an answer. Only matching platform replies count, never user text.
pub fn has_live_work(history: &[InfinityMessage], now: u64) -> bool {
    use std::collections::{HashMap, HashSet};
    let mut calls = HashMap::new();
    let mut live = HashSet::new();
    for msg in history {
        let result = match msg {
            InfinityMessage::ToolCall { call, .. }
                if matches!(
                    call.function.name.as_str(),
                    "gregale_create_worker_pool"
                        | "gregale_get_worker_pool"
                        | "gregale_pause_worker_pool"
                        | "gregale_scale_worker_pool"
                        | "gregale_delete_worker_pool"
                        | "gregale_enqueue"
                        | "gregale_enqueue_batch"
                        | "gregale_enqueue_after"
                        | "gregale_claim_work"
                        | "gregale_extend_work"
                        | "gregale_validate_work_output"
                        | "gregale_complete_work"
                        | "gregale_retry_work"
                ) =>
            {
                calls.insert(call.id.as_str(), call.function.name.as_str());
                continue;
            }
            InfinityMessage::ToolResult { result, .. }
            | InfinityMessage::User {
                content: UserContent::ToolResult(result),
            } => result,
            _ => continue,
        };
        let Some(tool) = calls.remove(result.id.as_str()) else {
            continue;
        };
        let Some(ToolResultContent::Text(text)) = result.content.first() else {
            continue;
        };
        let Ok(reply) = serde_json::from_str::<serde_json::Value>(&text.text) else {
            continue;
        };
        let retained = reply["retain_until_unix"]
            .as_u64()
            .is_some_and(|until| until > now);
        if matches!(
            tool,
            "gregale_enqueue" | "gregale_enqueue_batch" | "gregale_enqueue_after"
        ) {
            if reply["status"] == "queued" && retained {
                return true;
            }
            continue;
        }
        if let Some(id) = reply["claim_id"].as_str() {
            if retained {
                live.insert(id.to_owned());
            } else {
                live.remove(id);
            }
            continue;
        }
        let pool = reply;
        let Some(id) = pool["pool_id"].as_str() else {
            continue;
        };
        if pool["expires_unix"]
            .as_u64()
            .is_some_and(|until| until > now)
            && (matches!(
                pool["status"].as_str(),
                Some("active" | "paused" | "unavailable" | "draining")
            ) || pool["active_workers"].as_u64().is_some_and(|n| n > 0))
        {
            live.insert(id.to_owned());
        } else {
            live.remove(id);
        }
    }
    !live.is_empty()
}

// Example worker. Dispatch can only request a claim. The returned job is
// data, never input to the normal command parser or the lookup fallback.
fn worker_step(request: &CompletionRequest) -> StreamChunk {
    let finished = || StreamChunk::Text("Worker finished.".to_owned());
    let Some(Message::User { content }) = request.chat_history.last() else {
        return finished();
    };
    let action = match content.last() {
        Some(UserContent::Text(t)) => {
            let mut words = t.text.split_whitespace();
            match (words.next(), words.next(), words.next()) {
                (Some("claim-work"), Some(queue), None) => {
                    Some(("gregale_claim_work", serde_json::json!({"queue":queue})))
                }
                _ => None,
            }
        }
        Some(UserContent::ToolResult(result))
            if tool_name(request, &result.id) == Some("gregale_claim_work") =>
        {
            match result.content.first() {
                Some(ToolResultContent::Text(t)) => word_count_result(&t.text),
                _ => None,
            }
        }
        _ => None,
    };
    let Some((name, args)) =
        action.filter(|(name, _)| request.tools.iter().any(|t| t.name == *name))
    else {
        return finished();
    };
    let id = format!("call_{}", &uuid::Uuid::new_v4().simple().to_string()[..24]);
    StreamChunk::ToolCall(ToolCall::new(id, name, args))
}

fn word_count_result(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let claim: serde_json::Value = serde_json::from_str(text).ok()?;
    if claim["status"] != "claimed" {
        return None;
    }
    let queue = claim["queue"].as_str()?;
    let id = claim["claim_id"].as_str()?;
    Some(match claim["payload"].as_str() {
        Some(body) => (
            "gregale_complete_work",
            json!({"queue":queue, "claim_id":id, "result":{"words":body.split_whitespace().count()}}),
        ),
        None => (
            "gregale_retry_work",
            json!({"queue":queue, "claim_id":id,"reason":"word count expects a JSON string"}),
        ),
    })
}

// An explicit prefix keeps arbitrary job JSON (including objects with a
// "result_schema" key) distinct from the producer's output requirements.
fn enqueue_body(
    body: &str,
    field: &str,
    args: &mut serde_json::Value,
) -> Option<serde_json::Value> {
    let Some(("contract", envelope)) = word(body) else {
        return serde_json::from_str(body).ok();
    };
    let mut fields: serde_json::Map<String, serde_json::Value> =
        serde_json::from_str(envelope).ok()?;
    let payload = fields.remove(field)?;
    if fields.is_empty() {
        return None;
    }
    for (key, value) in fields {
        match key.as_str() {
            "result_schema" if value.is_object() || value.is_boolean() => (),
            "required_artifacts"
                if value.as_array().is_some_and(|names| {
                    (1..=4).contains(&names.len()) && names.iter().all(|name| name.is_string())
                }) =>
            {
                ()
            }
            _ => return None,
        }
        args[key] = value;
    }
    Some(payload)
}

fn queue_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let (cmd, rest) = word(text.trim())?;
    let (queue, rest) = word(rest)?;
    let mut args = json!({"queue":queue});
    let seconds = |s: &str| s.parse::<u32>().ok().filter(|v| *v > 0);
    match cmd {
        "enqueue" | "enqueue-after" => {
            let rest = if cmd == "enqueue-after" {
                let (parents, tail) = word(rest)?;
                args["depends_on"] = json!(work_ids(parents, 16)?);
                tail
            } else {
                rest
            };
            let body = if let Some(inputs) = rest.strip_prefix("inputs=") {
                let (refs, body) = word(inputs)?;
                args["input_artifact_ids"] = json!(work_ids(refs, 4)?);
                body
            } else {
                rest
            };
            args["payload"] = enqueue_body(body, "payload", &mut args)?;
            let name = if cmd == "enqueue-after" {
                "gregale_enqueue_after"
            } else {
                "gregale_enqueue"
            };
            Some((name, args))
        }
        "enqueue-batch" => {
            let (refs, body) = match rest.strip_prefix("inputs=") {
                Some(inputs) => word(inputs)?,
                None => ("", rest),
            };
            let items = enqueue_body(body, "items", &mut args)?;
            let count = items.as_array()?.len();
            if !(1..=16).contains(&count) {
                return None;
            }
            if !refs.is_empty() {
                let mut groups = Vec::new();
                for group in refs.split('/') {
                    groups.push(if group == "-" {
                        vec![]
                    } else {
                        work_ids(group, 4)?
                    });
                }
                if groups.len() != count {
                    return None;
                }
                args["input_artifact_ids"] = json!(groups);
            }
            args["items"] = items;
            Some(("gregale_enqueue_batch", args))
        }
        "publish-work-artifact" => {
            let (claim, tail) = word(rest)?;
            let (name, tail) = word(tail)?;
            let (file, tail) = word(tail)?;
            args["claim_id"] = json!(claim);
            args["name"] = json!(name);
            args["artifact_id"] = json!(file);
            tail.is_empty()
                .then_some(("gregale_publish_work_artifact", args))
        }
        "import-dependency-artifact" => {
            let (claim, tail) = word(rest)?;
            let (publication, tail) = word(tail)?;
            let (session, path) = word(tail)?;
            args["claim_id"] = json!(claim);
            args["publication_id"] = json!(publication);
            args["session_id"] = json!(session);
            args["path"] = json!(path);
            (!path.is_empty()).then_some(("gregale_import_dependency_artifact", args))
        }
        "list-dependency-artifacts" | "get-artifact-lineage" => {
            let (id, mut tail) = word(rest)?;
            let name = if cmd == "list-dependency-artifacts" {
                args["claim_id"] = json!(id);
                "gregale_list_dependency_artifacts"
            } else {
                args["message_id"] = json!(id);
                if let Some(filter) = tail.strip_prefix("artifact=") {
                    let (file, rest) = word(filter)?;
                    args["artifact_id"] = json!(file);
                    tail = rest;
                }
                "gregale_get_artifact_lineage"
            };
            if !tail.is_empty() {
                args["after"] = json!(tail.parse::<u32>().ok()?);
            }
            Some((name, args))
        }
        "get-work-dependencies" | "get-dependency-results" | "cancel-work" => {
            let (id, tail) = word(rest)?;
            let name = match cmd {
                "get-dependency-results" => {
                    args["claim_id"] = json!(id);
                    "gregale_get_dependency_results"
                }
                "get-work-dependencies" => {
                    args["message_id"] = json!(id);
                    "gregale_get_work_dependencies"
                }
                _ => {
                    args["message_id"] = json!(id);
                    return tail.is_empty().then_some(("gregale_cancel_work", args));
                }
            };
            if !tail.is_empty() {
                args["after"] = json!(tail.parse::<u32>().ok().filter(|n| *n <= 16)?);
            }
            Some((name, args))
        }
        "get-work-progress" => {
            let (id, tail) = word(rest)?;
            args["message_id"] = json!(id);
            tail.is_empty()
                .then_some(("gregale_get_work_progress", args))
        }
        "checkpoint-work" | "get-work-checkpoint" | "clear-work-checkpoint" => {
            let (claim, tail) = word(rest)?;
            args["claim_id"] = json!(claim);
            if cmd == "get-work-checkpoint" {
                return tail
                    .is_empty()
                    .then_some(("gregale_get_work_checkpoint", args));
            }
            let (version, tail) = word(tail)?;
            args["if_version"] = json!(version.parse::<i64>().ok().filter(|v| *v >= 0)?);
            if cmd == "clear-work-checkpoint" {
                return tail
                    .is_empty()
                    .then_some(("gregale_clear_work_checkpoint", args));
            }
            let (done, tail) = word(tail)?;
            let (total, body) = word(tail)?;
            let done = done.parse::<i32>().ok()?;
            let total = total.parse::<i32>().ok()?;
            let data: serde_json::Value = serde_json::from_str(body).ok()?;
            if total <= 0 || !(0..=total).contains(&done) || !data.is_object() {
                return None;
            }
            args["completed"] = json!(done);
            args["total"] = json!(total);
            args["checkpoint"] = data;
            Some(("gregale_checkpoint_work", args))
        }
        "get-work-result" | "get-batch" | "cancel-batch" | "wait-for-results" => {
            let (id, tail) = word(rest)?;
            match cmd {
                "get-work-result" if tail.is_empty() => {
                    args["message_id"] = json!(id);
                    Some(("gregale_get_work_result", args))
                }
                "get-batch" => {
                    args["batch_id"] = json!(id);
                    if !tail.is_empty() {
                        args["after"] = json!(tail.parse::<u32>().ok()?);
                    }
                    Some(("gregale_get_batch", args))
                }
                "cancel-batch" if tail.is_empty() => {
                    args["batch_id"] = json!(id);
                    Some(("gregale_cancel_batch", args))
                }
                "wait-for-results" => {
                    if let Some(ids) = id.strip_prefix("ids=") {
                        args["message_ids"] = json!(work_ids(ids, 16)?);
                    } else {
                        args["batch_id"] = json!(id);
                    }
                    if let Some((mode, wait)) = word(tail) {
                        if !matches!(mode, "any" | "all") {
                            return None;
                        }
                        args["mode"] = json!(mode);
                        if !wait.is_empty() {
                            args["wait_seconds"] = json!(wait.parse::<u32>().ok()?);
                        }
                    }
                    Some(("gregale_wait_for_results", args))
                }
                _ => None,
            }
        }
        "list-failed-work" => {
            if let Some((batch, before)) = word(rest) {
                if batch != "-" {
                    args["batch_id"] = json!(batch);
                }
                if !before.is_empty() {
                    let (cursor, extra) = word(before)?;
                    if !extra.is_empty() {
                        return None;
                    }
                    args["before_message_id"] = json!(cursor);
                }
            }
            Some(("gregale_list_failed_work", args))
        }
        "get-work-failure" | "replay-work" => {
            let (id, tail) = word(rest)?;
            args["message_id"] = json!(id);
            if cmd == "replay-work" {
                args["replay_generation"] = json!(tail.parse::<u32>().ok()?);
                Some(("gregale_replay_work", args))
            } else {
                if !tail.is_empty() {
                    args["before_attempt_id"] = json!(tail.parse::<i64>().ok().filter(|x| *x > 0)?);
                }
                Some(("gregale_get_work_failure", args))
            }
        }
        "replay-failed-batch" => {
            let (id, tail) = word(rest)?;
            if !tail.is_empty() {
                return None;
            }
            args["batch_id"] = json!(id);
            Some(("gregale_replay_failed_batch", args))
        }
        "queue-status" if rest.is_empty() => Some(("gregale_queue_status", args)),
        "claim-work" => {
            if let Some((lease, wait)) = word(rest) {
                args["visibility_seconds"] = json!(seconds(lease)?);
                if !wait.is_empty() {
                    args["wait_seconds"] = json!(wait.parse::<u32>().ok()?);
                }
            }
            Some(("gregale_claim_work", args))
        }
        "get-work-contract"
        | "get-work-validation-errors"
        | "extend-work"
        | "complete-work"
        | "validate-work-output"
        | "retry-work" => {
            let (claim, rest) = word(rest)?;
            args["claim_id"] = json!(claim);
            match cmd {
                "get-work-contract" if rest.is_empty() => Some(("gregale_get_work_contract", args)),
                "get-work-validation-errors" if rest.is_empty() => {
                    Some(("gregale_get_work_validation_errors", args))
                }
                "complete-work" | "validate-work-output" => {
                    let body = if let Some(refs) = rest
                        .strip_prefix("artifacts=")
                        .or_else(|| rest.strip_prefix("share="))
                    {
                        let (ids, body) = word(refs)?;
                        args["artifact_ids"] = json!(work_ids(ids, 4)?);
                        if rest.starts_with("share=") {
                            args["share_artifacts"] = json!(true);
                        }
                        body
                    } else {
                        rest
                    };
                    if !body.is_empty() {
                        args["result"] = serde_json::from_str(body).ok()?;
                    }
                    let tool = if cmd == "validate-work-output" {
                        "gregale_validate_work_output"
                    } else {
                        "gregale_complete_work"
                    };
                    Some((tool, args))
                }
                "extend-work" => {
                    args["visibility_seconds"] = json!(seconds(rest)?);
                    Some(("gregale_extend_work", args))
                }
                "retry-work" => {
                    if let Some((delay, reason)) = word(rest) {
                        args["delay_seconds"] = json!(delay.parse::<u32>().ok()?);
                        if !reason.is_empty() {
                            args["reason"] = json!(reason);
                        }
                    }
                    Some(("gregale_retry_work", args))
                }
                _ => None,
            }
        }
        _ => None,
    }
}

fn memory_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let (cmd, rest) = word(text.trim())?;
    let (scope, rest) = word(rest)?;
    if !matches!(scope, "thread" | "agent" | "project") {
        return None;
    }
    let mut args = json!({"scope":scope});
    if cmd == "list-memories" {
        if !rest.is_empty() {
            let (after, extra) = word(rest)?;
            if !extra.is_empty() {
                return None;
            }
            args["after"] = json!(after);
        }
        return Some(("gregale_list_memories", args));
    }
    if cmd == "search-memory" || cmd == "search-memory-after" {
        let query = if cmd == "search-memory-after" {
            let (after, query) = word(rest)?;
            args["after"] = json!(after);
            query
        } else {
            rest
        };
        args["query"] = json!(query);
        return (!query.is_empty()).then_some(("gregale_search_memory", args));
    }
    let (key, rest) = word(rest)?;
    args["key"] = json!(key);
    let rest = if matches!(cmd, "update-memory" | "update-memory-for" | "forget") {
        let (version, rest) = word(rest)?;
        args["if_version"] = json!(version);
        rest
    } else {
        rest
    };
    match cmd {
        "recall" if rest.is_empty() => Some(("gregale_recall", args)),
        "forget" if rest.is_empty() => Some(("gregale_forget", args)),
        "remember" | "remember-for" | "update-memory" | "update-memory-for" => {
            let value = if cmd.ends_with("-for") {
                let (ttl, value) = word(rest)?;
                args["ttl"] = json!(ttl);
                value
            } else {
                rest
            };
            args["value"] = serde_json::from_str(value).ok()?;
            Some(("gregale_remember", args))
        }
        _ => None,
    }
}

fn schedule_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let words: Vec<_> = text.split_whitespace().collect();
    Some(match words.as_slice() {
        ["schedule", every, count, task @ ..] if !task.is_empty() => {
            let runs = count.parse::<u32>().ok()?;
            (
                "gregale_create_schedule",
                json!({"every":every,"max_runs":runs,"task":task.join(" ")}),
            )
        }
        ["list-schedules"] => ("gregale_list_schedules", json!({})),
        ["list-schedules", cursor] => ("gregale_list_schedules", json!({"after":cursor})),
        ["get-schedule", id] => ("gregale_get_schedule", json!({"schedule_id":id})),
        ["get-schedule", id, cursor] => {
            let version = cursor.parse::<u64>().ok()?;
            (
                "gregale_get_schedule",
                json!({"schedule_id":id,"after_version":version}),
            )
        }
        ["cancel-schedule", id] => ("gregale_cancel_schedule", json!({"schedule_id":id})),
        _ => return None,
    })
}

/// Files are exchanged by ID. Only an explicit handoff grant shares a file.
fn artifact_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let words: Vec<_> = text.split_whitespace().collect();
    Some(match words.as_slice() {
        ["save-artifact", session, path] => (
            "gregale_save_artifact",
            json!({"session_id":session,"path":path}),
        ),
        ["save-artifact", session, path, name] => (
            "gregale_save_artifact",
            json!({"session_id":session,"path":path,"name":name}),
        ),
        ["list-artifacts"] => ("gregale_list_artifacts", json!({})),
        ["list-artifacts", before] => ("gregale_list_artifacts", json!({"before":before})),
        ["get-artifact", id] => ("gregale_get_artifact", json!({"artifact_id":id})),
        ["get-artifact", id, session, path] => (
            "gregale_get_artifact",
            json!({"artifact_id":id,"session_id":session,"path":path}),
        ),
        ["share-artifact", id, handoff] => (
            "gregale_share_artifact",
            json!({"artifact_id":id,"handoff_id":handoff}),
        ),
        ["share-artifact", id, handoff, ttl] => (
            "gregale_share_artifact",
            json!({"artifact_id":id,"handoff_id":handoff,"expires_in":ttl}),
        ),
        ["delete-artifact", id] => ("gregale_delete_artifact", json!({"artifact_id":id})),
        _ => return None,
    })
}

/// One tool call per user message. Fork again to start an independent copy.
fn workspace_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    if let Some(rest) = text.trim_start().strip_prefix("sandbox-write ") {
        let mut fields = rest.splitn(3, ' ');
        let (id, path, content) = (fields.next()?, fields.next()?, fields.next()?);
        return Some((
            "gregale_sandbox",
            json!({"action":"write_file","session_id":id,"path":path,"content":content}),
        ));
    }
    let words: Vec<_> = text.split_whitespace().collect();
    let args = match words.as_slice() {
        ["sandbox-open"] => json!({"action":"open"}),
        ["sandbox-close", id] => json!({"action":"close","session_id":id}),
        ["checkpoint", id] => json!({"action":"checkpoint","session_id":id}),
        ["list-checkpoints"] => json!({"action":"list_checkpoints"}),
        ["list-checkpoints", cursor] => json!({"action":"list_checkpoints","before":cursor}),
        ["restore", id] => json!({"action":"restore","checkpoint_id":id}),
        ["fork", id] => json!({"action":"fork","checkpoint_id":id}),
        _ => return None,
    };
    Some(("gregale_sandbox", args))
}

/// A grant is data. Only explicit user messages operate a lease.
fn lock_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let words: Vec<_> = text.split_whitespace().collect();
    Some(match words.as_slice() {
        ["acquire-lock", resource, rest @ ..] if rest.len() <= 2 => {
            let mut args = json!({"resource": resource});
            if let Some(ttl) = rest.first() {
                args["ttl"] = json!(ttl);
            }
            if let Some(wait) = rest.get(1) {
                args["wait_for"] = json!(wait);
            }
            ("gregale_acquire_lock", args)
        }
        ["renew-lock", id] => ("gregale_renew_lock", json!({"lock_id": id})),
        ["renew-lock", id, ttl] => ("gregale_renew_lock", json!({"lock_id": id, "ttl": ttl})),
        ["release-lock", id] => ("gregale_release_lock", json!({"lock_id": id})),
        ["lock-status", id] => ("gregale_get_lock", json!({"lock_id": id})),
        ["lock-holder", resource] => ("gregale_get_lock", json!({"resource": resource})),
        _ => return None,
    })
}

/// Only a person can answer from the dashboard or CLI. A reply is a tool
/// result, never new command text.
fn input_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let (command, rest) = text.trim().split_once(char::is_whitespace)?;
    let rest = rest.trim();
    match command {
        "ask-human" => {
            let mut parts = rest.split('|').map(str::trim);
            let question = parts.next().filter(|q| !q.is_empty())?;
            let choices: Vec<_> = parts.collect();
            let mut args = json!({"question":question});
            if !choices.is_empty() {
                if choices.len() < 2 || choices.iter().any(|v| v.is_empty()) {
                    return None;
                }
                args["choices"] = json!(choices);
            }
            Some(("gregale_ask_human", args))
        }
        "input-status" if !rest.contains(char::is_whitespace) => {
            Some(("gregale_get_input", json!({"input_id":rest})))
        }
        "cancel-input" if !rest.contains(char::is_whitespace) => {
            Some(("gregale_cancel_input", json!({"input_id":rest})))
        }
        _ => None,
    }
}

/// The platform-generated offer only inspects the handoff. The operator
/// must independently choose to accept it. Tool results never enter here.
fn handoff_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let (command, rest) = text.trim().split_once(char::is_whitespace)?;
    let rest = rest.trim_start();
    let (id, body) = rest.split_once(char::is_whitespace).unwrap_or((rest, ""));
    let body = body.trim();
    Some(match (command, body.is_empty()) {
        ("handoff", false) => ("gregale_handoff", json!({"agent": id, "task": body})),
        ("gregale_get_handoff" | "handoff-status", true) => {
            ("gregale_get_handoff", json!({"handoff_id": id}))
        }
        ("accept-handoff", true) => ("gregale_accept_handoff", json!({"handoff_id": id})),
        ("complete-handoff", false) => (
            "gregale_complete_handoff",
            json!({"handoff_id": id, "result": body}),
        ),
        ("cancel-handoff", true) => ("gregale_cancel_handoff", json!({"handoff_id": id})),
        _ => return None,
    })
}

/// Offer only the five event operations. Signing keys stay outside the model.
fn event_command(text: &str) -> Option<(&'static str, serde_json::Value)> {
    use serde_json::json;
    let words: Vec<_> = text.split_whitespace().collect();
    Some(match words.as_slice() {
        ["subscribe", source, event] if source.starts_with("gregale.") => (
            "gregale_subscribe_event",
            json!({ "source": source, "event": event }),
        ),
        ["subscribe", source, event, app] if source.starts_with("gregale.") => (
            "gregale_subscribe_event",
            json!({ "source": source, "event": event, "app": app }),
        ),
        ["webhook", source @ ("external" | "web-watch")] => {
            ("gregale_create_webhook", json!({ "source": source }))
        }
        ["subscribe", hook, "watch.changed", watch] => (
            "gregale_subscribe_event",
            json!({ "webhook_id": hook, "event": "watch.changed", "watch_id": watch }),
        ),
        ["subscribe", hook, event] if *event != "watch.changed" => (
            "gregale_subscribe_event",
            json!({ "webhook_id": hook, "event": event }),
        ),
        ["subscriptions"] => ("gregale_list_subscriptions", json!({})),
        ["subscriptions", after] => ("gregale_list_subscriptions", json!({ "after": after })),
        ["events", id] => ("gregale_get_events", json!({ "subscription_id": id })),
        ["unsubscribe", id] => (
            "gregale_cancel_subscription",
            json!({ "subscription_id": id }),
        ),
        _ => return None,
    })
}

/// "sleep 30" asks for 30 seconds.
fn sleep_seconds(text: &str) -> Option<u64> {
    text.trim()
        .strip_prefix("sleep ")?
        .trim()
        .parse()
        .ok()
        .filter(|s| *s >= 1)
}

/// "run triage look at PR 7" runs the agent triage with the prompt "look at
/// PR 7".
fn run_request(text: &str) -> Option<(&str, &str)> {
    let rest = text.trim().strip_prefix("run ")?.trim_start();
    let (agent, prompt) = rest.split_once(char::is_whitespace).unwrap_or((rest, ""));
    (!agent.is_empty()).then_some((agent, prompt.trim()))
}

/// "watch acme/api" watches the repository acme/api.
fn watch_repository(text: &str) -> Option<&str> {
    let repository = text.trim().strip_prefix("watch ")?.trim();
    let (owner, name) = repository.split_once('/')?;
    (!owner.is_empty() && !name.is_empty() && !repository.contains(char::is_whitespace))
        .then_some(repository)
}

#[async_trait]
impl CompletionModel for ScriptedModel {
    async fn stream(&self, request: CompletionRequest) -> Result<ModelStream, CompletionError> {
        let chunks = vec![
            Ok(if self.pool_worker {
                worker_step(&request)
            } else {
                next_step(&request)
            }),
            Ok(StreamChunk::Final(FinalResponse { usage: None })),
        ];
        Ok(Box::pin(futures_util::stream::iter(chunks)))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use infinity_provider_protocol::{Text, ToolDefinition, ToolResult};

    fn request(content: UserContent) -> CompletionRequest {
        CompletionRequest {
            chat_history: vec![Message::User {
                content: vec![content],
            }],
            ..Default::default()
        }
    }

    /// The history after a call and its result.
    fn answered(call: ToolCall, text: &str) -> CompletionRequest {
        let result = UserContent::ToolResult(ToolResult {
            id: call.id.clone(),
            call_id: None,
            content: vec![ToolResultContent::Text(Text {
                text: text.to_owned(),
            })],
        });
        CompletionRequest {
            chat_history: vec![
                Message::Assistant {
                    content: vec![AssistantContent::ToolCall(call)],
                },
                Message::User {
                    content: vec![result],
                },
            ],
            ..Default::default()
        }
    }

    #[test]
    fn a_question_calls_lookup_and_a_result_answers() {
        let StreamChunk::ToolCall(call) =
            next_step(&request(UserContent::text("capital of Malta?")))
        else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, "lookup");
        assert_eq!(call.function.arguments["query"], "capital of Malta?");
        assert_eq!(
            next_step(&answered(call, "Valletta")),
            StreamChunk::Text("lookup answered: Valletta".to_owned())
        );
    }

    #[test]
    fn run_calls_gregale_run_when_it_is_offered() {
        let StreamChunk::ToolCall(call) = next_step(&request(UserContent::text("run triage")))
        else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, "lookup", "no toolset, no run");

        let mut offered = request(UserContent::text("run triage  look at PR 7 "));
        offered.tools = vec![ToolDefinition {
            name: RUN_TOOL.to_owned(),
            description: "Start an agent run.".to_owned(),
            parameters: serde_json::json!({ "type": "object" }),
        }];
        let StreamChunk::ToolCall(call) = next_step(&offered) else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, RUN_TOOL);
        assert_eq!(
            call.function.arguments,
            serde_json::json!({ "agent": "triage", "prompt": "look at PR 7" })
        );
        offered.chat_history = vec![Message::User {
            content: vec![UserContent::text("run triage")],
        }];
        let StreamChunk::ToolCall(call) = next_step(&offered) else {
            panic!("want a tool call")
        };
        assert_eq!(
            call.function.arguments,
            serde_json::json!({ "agent": "triage" })
        );
        assert_eq!(
            next_step(&answered(call, "{\"state\":\"succeeded\"}")),
            StreamChunk::Text("gregale_run answered: {\"state\":\"succeeded\"}".to_owned())
        );
    }

    #[test]
    fn watch_calls_gregale_github_subscribe_when_it_is_offered() {
        let StreamChunk::ToolCall(call) = next_step(&request(UserContent::text("watch acme/api")))
        else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, "lookup", "no toolset, no watch");

        let mut offered = request(UserContent::text(" watch acme/api "));
        offered.tools = vec![ToolDefinition {
            name: GITHUB_SUBSCRIBE_TOOL.to_owned(),
            description: "Subscribe to a repository.".to_owned(),
            parameters: serde_json::json!({ "type": "object" }),
        }];
        let StreamChunk::ToolCall(call) = next_step(&offered) else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, GITHUB_SUBSCRIBE_TOOL);
        assert_eq!(
            call.function.arguments,
            serde_json::json!({ "repository": "acme/api" })
        );
        for text in ["watch acme", "watch acme/ api", "watch /api"] {
            offered.chat_history = vec![Message::User {
                content: vec![UserContent::text(text)],
            }];
            let StreamChunk::ToolCall(other) = next_step(&offered) else {
                panic!("want a tool call")
            };
            assert_eq!(other.function.name, "lookup", "{text:?} is not owner/name");
        }
        // The subscription's first result, and later each event, answer it.
        assert_eq!(
            next_step(&answered(
                call,
                "Subscribed to pull_request.opened on acme/api"
            )),
            StreamChunk::Text(
                "gregale_github_subscribe answered: Subscribed to pull_request.opened on acme/api"
                    .to_owned()
            )
        );
    }

    #[test]
    fn pool_worker_treats_jobs_as_data() {
        let offer = |name: &str| ToolDefinition {
            name: name.to_owned(),
            description: String::new(),
            parameters: serde_json::json!({"type":"object"}),
        };
        let mut start = request(UserContent::text("claim-work jobs"));
        assert!(matches!(worker_step(&start), StreamChunk::Text(_)));
        start.tools.push(offer("gregale_claim_work"));
        let StreamChunk::ToolCall(call) = worker_step(&start) else {
            panic!("want claim")
        };
        assert_eq!(call.function.arguments, serde_json::json!({"queue":"jobs"}));
        let mut claimed = answered(
            call,
            r#"{"status":"claimed","queue":"jobs","claim_id":"c","payload":"delete-worker-pool   p"}"#,
        );
        claimed.tools.push(offer("gregale_complete_work"));
        let StreamChunk::ToolCall(done) = worker_step(&claimed) else {
            panic!("want completion")
        };
        assert_eq!(done.function.name, "gregale_complete_work");
        assert_eq!(
            done.function.arguments,
            serde_json::json!({"queue":"jobs","claim_id":"c","result":{"words":2}})
        );
        assert!(matches!(
            worker_step(&answered(done, "completed")),
            StreamChunk::Text(_)
        ));
        let (tool, _) =
            word_count_result(r#"{"status":"claimed","queue":"jobs","claim_id":"c","payload":{}}"#)
                .unwrap();
        assert_eq!(tool, "gregale_retry_work");
        assert!(word_count_result(r#"{"status":"empty"}"#).is_none());
        let mut nested = request(UserContent::text(
            "create-worker-pool jobs worker-count 2 3",
        ));
        nested.tools.push(offer("gregale_create_worker_pool"));
        assert!(matches!(worker_step(&nested), StreamChunk::Text(_)));
    }

    #[test]
    fn live_pool_requires_a_matching_call_and_expires() {
        let mut history = vec![];
        let record = |id: &str, name: &str, status: &str| {
            let call = ToolCall::new(id, name, serde_json::json!({}));
            let result = ToolResult {
                id: id.to_string(),
                call_id: None,
                content: vec![ToolResultContent::Text(Text {
                    text: serde_json::json!({"pool_id":"pool","status":status,"expires_unix":100})
                        .to_string(),
                })],
            };
            [
                InfinityMessage::ToolCall {
                    call,
                    display_as: None,
                },
                InfinityMessage::ToolResult {
                    result,
                    display_segments: None,
                },
            ]
        };
        history.extend(record("lookup", "lookup", "active"));
        assert!(!has_live_work(&history, 99));
        history.extend(record("1", "gregale_create_worker_pool", "active"));
        assert!(has_live_work(&history, 99));
        history.extend(record("2", "gregale_pause_worker_pool", "paused"));
        assert!(has_live_work(&history, 99));
        assert!(!has_live_work(&history, 100));
        history.extend(record("3", "gregale_delete_worker_pool", "deleted"));
        assert!(!has_live_work(&history, 99));
    }

    #[test]
    fn hosted_agent_commands_require_the_offered_tool() {
        for (text, name, args) in [
            (
                "publish-work-artifact jobs c dataset.csv f",
                "gregale_publish_work_artifact",
                serde_json::json!({"queue":"jobs","claim_id":"c","name":"dataset.csv","artifact_id":"f"}),
            ),
            (
                "list-dependency-artifacts jobs c 5",
                "gregale_list_dependency_artifacts",
                serde_json::json!({"queue":"jobs","claim_id":"c","after":5}),
            ),
            (
                "import-dependency-artifact jobs c p s in/my data.csv",
                "gregale_import_dependency_artifact",
                serde_json::json!({"queue":"jobs","claim_id":"c","publication_id":"p","session_id":"s","path":"in/my data.csv"}),
            ),
            (
                "get-artifact-lineage jobs m artifact=f 2",
                "gregale_get_artifact_lineage",
                serde_json::json!({"queue":"jobs","message_id":"m","artifact_id":"f","after":2}),
            ),
            (
                r#"enqueue-after jobs a,b {"step":"review"}"#,
                "gregale_enqueue_after",
                serde_json::json!({"queue":"jobs","depends_on":["a","b"],"payload":{"step":"review"}}),
            ),
            (
                "enqueue-after jobs a inputs=x,y true",
                "gregale_enqueue_after",
                serde_json::json!({"queue":"jobs","depends_on":["a"],"input_artifact_ids":["x","y"],"payload":true}),
            ),
            (
                "get-work-dependencies jobs m 2",
                "gregale_get_work_dependencies",
                serde_json::json!({"queue":"jobs","message_id":"m","after":2}),
            ),
            (
                "get-dependency-results jobs c",
                "gregale_get_dependency_results",
                serde_json::json!({"queue":"jobs","claim_id":"c"}),
            ),
            (
                "cancel-work jobs m",
                "gregale_cancel_work",
                serde_json::json!({"queue":"jobs","message_id":"m"}),
            ),
            (
                r#"checkpoint-work jobs c 0 847 1000 {"next": 848}"#,
                "gregale_checkpoint_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","if_version":0,"completed":847,"total":1000,"checkpoint":{"next":848}}),
            ),
            (
                "get-work-checkpoint jobs c",
                "gregale_get_work_checkpoint",
                serde_json::json!({"queue":"jobs","claim_id":"c"}),
            ),
            (
                "clear-work-checkpoint jobs c 3",
                "gregale_clear_work_checkpoint",
                serde_json::json!({"queue":"jobs","claim_id":"c","if_version":3}),
            ),
            (
                "get-work-progress jobs m",
                "gregale_get_work_progress",
                serde_json::json!({"queue":"jobs","message_id":"m"}),
            ),
            (
                "list-failed-work jobs",
                "gregale_list_failed_work",
                serde_json::json!({"queue":"jobs"}),
            ),
            (
                "list-failed-work jobs - cursor",
                "gregale_list_failed_work",
                serde_json::json!({"queue":"jobs","before_message_id":"cursor"}),
            ),
            (
                "list-failed-work jobs b cursor",
                "gregale_list_failed_work",
                serde_json::json!({"queue":"jobs","batch_id":"b","before_message_id":"cursor"}),
            ),
            (
                "get-work-failure jobs m 7",
                "gregale_get_work_failure",
                serde_json::json!({"queue":"jobs","message_id":"m","before_attempt_id":7}),
            ),
            (
                "replay-work jobs m 0",
                "gregale_replay_work",
                serde_json::json!({"queue":"jobs","message_id":"m","replay_generation":0}),
            ),
            (
                "replay-failed-batch jobs b",
                "gregale_replay_failed_batch",
                serde_json::json!({"queue":"jobs","batch_id":"b"}),
            ),
            (
                "create-worker-pool jobs worker-count 2 30 600 120",
                "gregale_create_worker_pool",
                serde_json::json!({"queue":"jobs","worker":"worker-count","max_workers":2,"max_jobs":30,"ttl_seconds":600,"visibility_seconds":120}),
            ),
            (
                "get-worker-pool p",
                "gregale_get_worker_pool",
                serde_json::json!({"pool_id":"p"}),
            ),
            (
                "scale-worker-pool p 2",
                "gregale_scale_worker_pool",
                serde_json::json!({"pool_id":"p","max_workers":2}),
            ),
            (
                "pause-worker-pool p",
                "gregale_pause_worker_pool",
                serde_json::json!({"pool_id":"p"}),
            ),
            (
                "delete-worker-pool p",
                "gregale_delete_worker_pool",
                serde_json::json!({"pool_id":"p"}),
            ),
            (
                r#"enqueue jobs {"path":"a  b"}"#,
                "gregale_enqueue",
                serde_json::json!({"queue":"jobs","payload":{"path":"a  b"}}),
            ),
            (
                r#"enqueue jobs inputs=a,b {"path":"a  b"}"#,
                "gregale_enqueue",
                serde_json::json!({"queue":"jobs","payload":{"path":"a  b"},"input_artifact_ids":["a","b"]}),
            ),
            (
                "enqueue-batch jobs inputs=a,b/-/c [1,2,3]",
                "gregale_enqueue_batch",
                serde_json::json!({"queue":"jobs","items":[1,2,3],"input_artifact_ids":[["a","b"],[],["c"]]}),
            ),
            (
                r#"enqueue jobs contract {"payload":"a  b", "result_schema":{"type":"integer"}}"#,
                "gregale_enqueue",
                serde_json::json!({"queue":"jobs","payload":"a  b","result_schema":{"type":"integer"}}),
            ),
            (
                r#"enqueue-after jobs a inputs=x contract {"payload":false,"required_artifacts":["out.csv"]}"#,
                "gregale_enqueue_after",
                serde_json::json!({"queue":"jobs","depends_on":["a"],"input_artifact_ids":["x"],"payload":false,"required_artifacts":["out.csv"]}),
            ),
            (
                r#"enqueue-batch jobs contract {"items":[1,2],"result_schema":true}"#,
                "gregale_enqueue_batch",
                serde_json::json!({"queue":"jobs","items":[1,2],"result_schema":true}),
            ),
            (
                "get-work-contract jobs c",
                "gregale_get_work_contract",
                serde_json::json!({"queue":"jobs","claim_id":"c"}),
            ),
            (
                "get-work-validation-errors jobs c",
                "gregale_get_work_validation_errors",
                serde_json::json!({"queue":"jobs","claim_id":"c"}),
            ),
            (
                "validate-work-output jobs c artifacts=a null",
                "gregale_validate_work_output",
                serde_json::json!({"queue":"jobs","claim_id":"c","artifact_ids":["a"],"result":null}),
            ),
            (
                "complete-work jobs c share=a,b true",
                "gregale_complete_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","artifact_ids":["a","b"],"share_artifacts":true,"result":true}),
            ),
            (
                r#"enqueue-batch jobs [{"path":"a  b"},42]"#,
                "gregale_enqueue_batch",
                serde_json::json!({"queue":"jobs","items":[{"path":"a  b"},42]}),
            ),
            (
                "get-batch jobs b 2",
                "gregale_get_batch",
                serde_json::json!({"queue":"jobs","batch_id":"b","after":2}),
            ),
            (
                "get-work-result jobs m",
                "gregale_get_work_result",
                serde_json::json!({"queue":"jobs","message_id":"m"}),
            ),
            (
                "wait-for-results jobs b all 300",
                "gregale_wait_for_results",
                serde_json::json!({"queue":"jobs","batch_id":"b","mode":"all","wait_seconds":300}),
            ),
            (
                "wait-for-results jobs ids=m,n any",
                "gregale_wait_for_results",
                serde_json::json!({"queue":"jobs","message_ids":["m","n"],"mode":"any"}),
            ),
            (
                "cancel-batch jobs b",
                "gregale_cancel_batch",
                serde_json::json!({"queue":"jobs","batch_id":"b"}),
            ),
            (
                r#"complete-work jobs c artifacts=a,b {"output":"a  b"}"#,
                "gregale_complete_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","artifact_ids":["a","b"],"result":{"output":"a  b"}}),
            ),
            (
                "complete-work jobs c false",
                "gregale_complete_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","result":false}),
            ),
            (
                "claim-work jobs",
                "gregale_claim_work",
                serde_json::json!({"queue":"jobs"}),
            ),
            (
                "claim-work jobs 120 300",
                "gregale_claim_work",
                serde_json::json!({"queue":"jobs","visibility_seconds":120,"wait_seconds":300}),
            ),
            (
                "extend-work jobs c 60",
                "gregale_extend_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","visibility_seconds":60}),
            ),
            (
                "complete-work jobs c",
                "gregale_complete_work",
                serde_json::json!({"queue":"jobs","claim_id":"c"}),
            ),
            (
                "retry-work jobs c 30 build busy",
                "gregale_retry_work",
                serde_json::json!({"queue":"jobs","claim_id":"c","delay_seconds":30,"reason":"build busy"}),
            ),
            (
                "queue-status jobs",
                "gregale_queue_status",
                serde_json::json!({"queue":"jobs"}),
            ),
            (
                r#"remember thread pref {"name":"a  b"}"#,
                "gregale_remember",
                serde_json::json!({"scope":"thread","key":"pref","value":{"name":"a  b"}}),
            ),
            (
                "remember-for agent status 1h true",
                "gregale_remember",
                serde_json::json!({"scope":"agent","key":"status","ttl":"1h","value":true}),
            ),
            (
                "update-memory agent status v false",
                "gregale_remember",
                serde_json::json!({"scope":"agent","key":"status","if_version":"v","value":false}),
            ),
            (
                "update-memory-for agent status v 2h 0",
                "gregale_remember",
                serde_json::json!({"scope":"agent","key":"status","if_version":"v","ttl":"2h","value":0}),
            ),
            (
                "recall thread pref",
                "gregale_recall",
                serde_json::json!({"scope":"thread","key":"pref"}),
            ),
            (
                "search-memory project release date",
                "gregale_search_memory",
                serde_json::json!({"scope":"project","query":"release date"}),
            ),
            (
                "search-memory-after agent k release",
                "gregale_search_memory",
                serde_json::json!({"scope":"agent","after":"k","query":"release"}),
            ),
            (
                "list-memories project",
                "gregale_list_memories",
                serde_json::json!({"scope":"project"}),
            ),
            (
                "list-memories agent k",
                "gregale_list_memories",
                serde_json::json!({"scope":"agent","after":"k"}),
            ),
            (
                "forget project pref v",
                "gregale_forget",
                serde_json::json!({"scope":"project","key":"pref","if_version":"v"}),
            ),
            (
                "schedule 15m 4 check builds",
                "gregale_create_schedule",
                serde_json::json!({"every":"15m","max_runs":4,"task":"check builds"}),
            ),
            (
                "list-schedules",
                "gregale_list_schedules",
                serde_json::json!({}),
            ),
            (
                "list-schedules s",
                "gregale_list_schedules",
                serde_json::json!({"after":"s"}),
            ),
            (
                "get-schedule s",
                "gregale_get_schedule",
                serde_json::json!({"schedule_id":"s"}),
            ),
            (
                "get-schedule s 0",
                "gregale_get_schedule",
                serde_json::json!({"schedule_id":"s","after_version":0}),
            ),
            (
                "cancel-schedule s",
                "gregale_cancel_schedule",
                serde_json::json!({"schedule_id":"s"}),
            ),
            (
                "sandbox-write s a.txt hello there",
                "gregale_sandbox",
                serde_json::json!({"action":"write_file","session_id":"s","path":"a.txt","content":"hello there"}),
            ),
            (
                "save-artifact s a",
                "gregale_save_artifact",
                serde_json::json!({"session_id":"s","path":"a"}),
            ),
            (
                "save-artifact s a out",
                "gregale_save_artifact",
                serde_json::json!({"session_id":"s","path":"a","name":"out"}),
            ),
            (
                "list-artifacts",
                "gregale_list_artifacts",
                serde_json::json!({}),
            ),
            (
                "list-artifacts a",
                "gregale_list_artifacts",
                serde_json::json!({"before":"a"}),
            ),
            (
                "get-artifact a",
                "gregale_get_artifact",
                serde_json::json!({"artifact_id":"a"}),
            ),
            (
                "get-artifact a s in",
                "gregale_get_artifact",
                serde_json::json!({"artifact_id":"a","session_id":"s","path":"in"}),
            ),
            (
                "share-artifact a h",
                "gregale_share_artifact",
                serde_json::json!({"artifact_id":"a","handoff_id":"h"}),
            ),
            (
                "share-artifact a h 30m",
                "gregale_share_artifact",
                serde_json::json!({"artifact_id":"a","handoff_id":"h","expires_in":"30m"}),
            ),
            (
                "delete-artifact a",
                "gregale_delete_artifact",
                serde_json::json!({"artifact_id":"a"}),
            ),
            (
                "sandbox-open",
                "gregale_sandbox",
                serde_json::json!({"action":"open"}),
            ),
            (
                "sandbox-close s",
                "gregale_sandbox",
                serde_json::json!({"action":"close","session_id":"s"}),
            ),
            (
                "checkpoint s",
                "gregale_sandbox",
                serde_json::json!({"action":"checkpoint","session_id":"s"}),
            ),
            (
                "list-checkpoints",
                "gregale_sandbox",
                serde_json::json!({"action":"list_checkpoints"}),
            ),
            (
                "list-checkpoints cp",
                "gregale_sandbox",
                serde_json::json!({"action":"list_checkpoints","before":"cp"}),
            ),
            (
                "restore cp",
                "gregale_sandbox",
                serde_json::json!({"action":"restore","checkpoint_id":"cp"}),
            ),
            (
                "fork cp",
                "gregale_sandbox",
                serde_json::json!({"action":"fork","checkpoint_id":"cp"}),
            ),
            (
                "acquire-lock staging",
                "gregale_acquire_lock",
                serde_json::json!({"resource":"staging"}),
            ),
            (
                "acquire-lock staging 5m 0s",
                "gregale_acquire_lock",
                serde_json::json!({"resource":"staging","ttl":"5m","wait_for":"0s"}),
            ),
            (
                "renew-lock abc 10m",
                "gregale_renew_lock",
                serde_json::json!({"lock_id":"abc","ttl":"10m"}),
            ),
            (
                "release-lock abc",
                "gregale_release_lock",
                serde_json::json!({"lock_id":"abc"}),
            ),
            (
                "lock-status abc",
                "gregale_get_lock",
                serde_json::json!({"lock_id":"abc"}),
            ),
            (
                "lock-holder staging",
                "gregale_get_lock",
                serde_json::json!({"resource":"staging"}),
            ),
            (
                "ask-human Which target? | staging | production",
                "gregale_ask_human",
                serde_json::json!({"question":"Which target?","choices":["staging","production"]}),
            ),
            (
                "ask-human What changed?",
                "gregale_ask_human",
                serde_json::json!({"question":"What changed?"}),
            ),
            (
                "input-status q",
                "gregale_get_input",
                serde_json::json!({"input_id":"q"}),
            ),
            (
                "cancel-input q",
                "gregale_cancel_input",
                serde_json::json!({"input_id":"q"}),
            ),
            (
                "handoff triage check failed build",
                "gregale_handoff",
                serde_json::json!({"agent":"triage","task":"check failed build"}),
            ),
            (
                "gregale_get_handoff h",
                "gregale_get_handoff",
                serde_json::json!({"handoff_id":"h"}),
            ),
            (
                "handoff-status h",
                "gregale_get_handoff",
                serde_json::json!({"handoff_id":"h"}),
            ),
            (
                "accept-handoff h",
                "gregale_accept_handoff",
                serde_json::json!({"handoff_id":"h"}),
            ),
            (
                "complete-handoff h tests passed",
                "gregale_complete_handoff",
                serde_json::json!({"handoff_id":"h","result":"tests passed"}),
            ),
            (
                "cancel-handoff h",
                "gregale_cancel_handoff",
                serde_json::json!({"handoff_id":"h"}),
            ),
            (
                "subscribe gregale.deployments deployment.failed my-api",
                "gregale_subscribe_event",
                serde_json::json!({"source":"gregale.deployments","event":"deployment.failed","app":"my-api"}),
            ),
            (
                "subscribe gregale.storage object.created",
                "gregale_subscribe_event",
                serde_json::json!({"source":"gregale.storage","event":"object.created"}),
            ),
            (
                "webhook external",
                "gregale_create_webhook",
                serde_json::json!({"source":"external"}),
            ),
            (
                "subscribe h watch.changed w",
                "gregale_subscribe_event",
                serde_json::json!({"webhook_id":"h","event":"watch.changed","watch_id":"w"}),
            ),
            (
                "subscribe h build.done",
                "gregale_subscribe_event",
                serde_json::json!({"webhook_id":"h","event":"build.done"}),
            ),
            (
                "subscriptions",
                "gregale_list_subscriptions",
                serde_json::json!({}),
            ),
            (
                "subscriptions s",
                "gregale_list_subscriptions",
                serde_json::json!({"after":"s"}),
            ),
            (
                "events s",
                "gregale_get_events",
                serde_json::json!({"subscription_id":"s"}),
            ),
            (
                "unsubscribe s",
                "gregale_cancel_subscription",
                serde_json::json!({"subscription_id":"s"}),
            ),
        ] {
            let mut offered = request(UserContent::text(text));
            let StreamChunk::ToolCall(fallback) = next_step(&offered) else {
                panic!("want lookup")
            };
            assert_eq!(fallback.function.name, "lookup");
            offered.tools = vec![ToolDefinition {
                name: name.to_owned(),
                description: String::new(),
                parameters: serde_json::json!({"type":"object"}),
            }];
            let StreamChunk::ToolCall(call) = next_step(&offered) else {
                panic!("want Gregale tool")
            };
            assert_eq!(call.function.name, name);
            assert_eq!(call.function.arguments, args);
        }
        assert_eq!(event_command("webhook unsupported"), None);
        assert_eq!(event_command("subscribe h watch.changed"), None);
        assert_eq!(handoff_command("handoff triage"), None);
        assert_eq!(handoff_command("accept-handoff h and run it"), None);
        assert_eq!(handoff_command("complete-handoff h"), None);
        assert_eq!(input_command("ask-human Which? | only"), None);
        assert_eq!(input_command("answer-input q yes"), None);
        assert_eq!(lock_command("acquire-lock"), None);
        assert_eq!(workspace_command("checkpoint"), None);
        assert_eq!(workspace_command("fork cp 3"), None);
        assert_eq!(artifact_command("share-artifact id"), None);
        assert_eq!(artifact_command("get-artifact a session"), None);
        assert_eq!(schedule_command("schedule 1h 3"), None);
        assert_eq!(schedule_command("schedule 1h never report"), None);
        assert_eq!(memory_command("remember agent a invalid"), None);
        assert_eq!(memory_command("forget thread k"), None);
        assert_eq!(memory_command("recall unknown k"), None);
        assert_eq!(memory_command("search-memory agent"), None);
        assert_eq!(
            worker_pool_command("create-worker-pool jobs worker-count 1"),
            None
        );
        assert_eq!(worker_pool_command("scale-worker-pool p 0"), None);
        assert_eq!(worker_pool_command("delete-worker-pool p extra"), None);
        assert_eq!(queue_command("list-failed-work jobs b c more"), None);
        for bad in [
            r#"enqueue jobs contract {"payload":1}"#,
            r#"enqueue jobs contract {"payload":1,"result_schema":true,"queue":"other"}"#,
            r#"enqueue-batch jobs contract {"items":[],"result_schema":true}"#,
            "get-work-contract jobs c extra",
            "get-work-validation-errors jobs",
            "validate-work-output jobs c bad",
            "enqueue-after jobs a,a 1",
            "enqueue-after jobs a",
            "get-work-dependencies jobs m 17",
            "get-dependency-results jobs c -1",
            "cancel-work jobs m extra",
            "checkpoint-work jobs c 0 2 1 {}",
            "checkpoint-work jobs c 0 1 2 []",
            "checkpoint-work jobs c 0 0 0 {}",
            "get-work-checkpoint jobs c extra",
            "clear-work-checkpoint jobs c",
            "clear-work-checkpoint jobs c -1",
            "get-work-progress jobs m extra",
        ] {
            assert_eq!(queue_command(bad), None);
        }
        assert_eq!(queue_command("get-work-failure jobs m 0"), None);
        assert_eq!(queue_command("replay-work jobs m"), None);
        assert_eq!(queue_command("replay-work jobs m -1"), None);
        assert_eq!(queue_command("replay-failed-batch jobs b more"), None);
        assert_eq!(queue_command("claim-work jobs 0"), None);
        assert_eq!(queue_command("complete-work jobs"), None);
        assert_eq!(queue_command("complete-work jobs c bad"), None);
        assert_eq!(queue_command("complete-work jobs c artifacts=a,a"), None);
        assert_eq!(queue_command("enqueue-batch jobs []"), None);
        assert_eq!(queue_command("enqueue jobs inputs=a,a 1"), None);
        assert_eq!(queue_command("enqueue-batch jobs inputs=a [1,2]"), None);
        assert_eq!(queue_command("enqueue-batch jobs inputs=a/ [1,2]"), None);
        assert_eq!(queue_command("complete-work jobs c share="), None);
        assert_eq!(queue_command("get-batch jobs b -1"), None);
        assert_eq!(queue_command("wait-for-results jobs ids=m, any"), None);
        assert_eq!(queue_command("wait-for-results jobs b bad"), None);
        assert_eq!(queue_command("cancel-batch jobs b extra"), None);
        assert_eq!(queue_command("enqueue jobs bad"), None);
        assert_eq!(queue_command("retry-work jobs c -2"), None);
        assert_eq!(lock_command("release-lock a b"), None);
        assert_eq!(lock_command("acquire-lock staging 5m 1s extra"), None);
    }

    #[test]
    fn sleep_calls_gregale_sleep_when_it_is_offered() {
        let StreamChunk::ToolCall(call) = next_step(&request(UserContent::text("sleep 30"))) else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, "lookup", "no toolset, no sleep");

        let mut offered = request(UserContent::text("sleep 30"));
        offered.tools = vec![ToolDefinition {
            name: SLEEP_TOOL.to_owned(),
            description: "Wake this thread later.".to_owned(),
            parameters: serde_json::json!({ "type": "object" }),
        }];
        let StreamChunk::ToolCall(call) = next_step(&offered) else {
            panic!("want a tool call")
        };
        assert_eq!(call.function.name, SLEEP_TOOL);
        assert_eq!(call.function.arguments["seconds"], 30);
        assert_eq!(
            next_step(&answered(call, "Slept for 30 seconds.")),
            StreamChunk::Text("gregale_sleep answered: Slept for 30 seconds.".to_owned())
        );
    }
}
