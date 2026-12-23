// Inbox records to Infinity input (ADR-20261030125501 §2). The realtime
// trigger posts one record per invocation: the endpoint, the message's
// metadata (thread_id, message_id, kind) and its data.
//
// - kind user: your backend's message, data {"text": "..."}.
// - kind tool_result or event from a RAP tool: data is the RAP callback
//   itself, converted with Infinity's own RAP bridge.
// - kind event with data {"infinity_input": ...}: the runtime's loopback
//   (platform.rs), an InputMessage it sent itself.

use crate::platform::{Platform, PlatformError};
use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use infinity_agent_core::message::InputMessage;
use infinity_rap_bridge::{CallbackDelivery, prepare_callback};
use rap_protocol::RapCallback;
use serde::Deserialize;

#[derive(Deserialize)]
struct RawRecord {
    endpoint_id: String,
    #[serde(default)]
    metadata: std::collections::HashMap<String, String>,
    #[serde(default)]
    data_base64: String,
}

pub struct Record {
    pub endpoint_id: String,
    pub thread_id: String,
    /// The inbox message_id. It is stable across redeliveries, so it is the
    /// input's dedup ID.
    pub message_id: String,
    pub input: Option<InputMessage>,
}

fn decode(body: &[u8]) -> Option<(RawRecord, serde_json::Value)> {
    let raw: RawRecord = serde_json::from_slice(body).ok()?;
    let data = serde_json::from_slice(&STANDARD.decode(&raw.data_base64).ok()?).ok()?;
    Some((raw, data))
}

fn private_request(raw: &RawRecord, data: &serde_json::Value) -> Option<serde_json::Value> {
    let kind = raw.metadata.get("kind")?.as_str();
    if !matches!(kind, "tool_result" | "event") {
        return None;
    }
    Some(serde_json::json!({
        "gregale_inbox_payload": data.get("gregale_inbox_payload")?.as_str()?,
        "endpoint_id": raw.endpoint_id,
        "thread_id": raw.metadata.get("thread_id")?,
        "message_id": raw.metadata.get("message_id")?,
        "kind": kind,
    }))
}

// A transient failure must retry the trigger instead of acknowledging a
// reference which has never reached the RAP bridge.
pub async fn resolve(body: &[u8], platform: &Platform) -> Result<Option<Record>, PlatformError> {
    let Some((raw, mut data)) = decode(body) else {
        return Ok(None);
    };
    if let Some(request) = private_request(&raw, &data) {
        let Some(opened) = platform.resolve_inbox(request).await? else {
            return Ok(None);
        };
        data = opened;
    }
    Ok(parse_input(raw, data))
}

#[cfg(test)]
fn parse(body: &[u8]) -> Option<Record> {
    let (raw, data) = decode(body)?;
    parse_input(raw, data)
}

fn parse_input(raw: RawRecord, data: serde_json::Value) -> Option<Record> {
    let thread_id = raw.metadata.get("thread_id")?.clone();
    let message_id = raw.metadata.get("message_id")?.clone();
    let kind = raw.metadata.get("kind")?.as_str();
    let input = match kind {
        "user" => Some(InputMessage::user_text(
            thread_id.clone(),
            user_text(&data)?,
        )),
        "tool_result" | "event" => runtime_input(data)?,
        _ => return None,
    };
    // A message names its own thread; it must be the lane it arrived in.
    if input
        .as_ref()
        .is_some_and(|m| m.group_id.as_str() != thread_id)
    {
        return None;
    }
    Some(Record {
        endpoint_id: raw.endpoint_id,
        thread_id,
        message_id,
        input,
    })
}

fn user_text(data: &serde_json::Value) -> Option<String> {
    match data {
        serde_json::Value::String(s) => Some(s.clone()),
        other => other.get("text")?.as_str().map(str::to_owned),
    }
}

/// Some(None) is a valid callback with no agent input.
fn runtime_input(mut data: serde_json::Value) -> Option<Option<InputMessage>> {
    if let Some(input) = data.get_mut("infinity_input") {
        return serde_json::from_value(input.take()).ok().map(Some);
    }
    let callback: RapCallback = serde_json::from_value(data).ok()?;
    match prepare_callback(callback) {
        CallbackDelivery::Input { message, .. } => Some(Some(*message)),
        CallbackDelivery::ViewUpdate(_) => Some(None),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use infinity_agent_core::message::InputMessageContent;
    use infinity_provider_protocol::UserContent;

    fn record(kind: &str, thread: &str, data: serde_json::Value) -> Vec<u8> {
        serde_json::to_vec(&serde_json::json!({
            "endpoint_id": "ep-1",
            "channel": "agent-inbox",
            "metadata": { "thread_id": thread, "message_id": "m-1", "kind": kind },
            "data_base64": STANDARD.encode(serde_json::to_vec(&data).unwrap()),
        }))
        .unwrap()
    }

    #[test]
    fn resolve_only_private_callbacks_on_their_original_lane() {
        for kind in ["event", "tool_result", "user"] {
            let body = record(
                kind,
                "t-1",
                serde_json::json!({"gregale_inbox_payload":"ref"}),
            );
            let (raw, data) = decode(&body).unwrap();
            let req = private_request(&raw, &data);
            if kind == "user" {
                assert!(req.is_none());
            } else {
                assert_eq!(
                    req.unwrap(),
                    serde_json::json!({"gregale_inbox_payload":"ref",
                    "endpoint_id":"ep-1","thread_id":"t-1","message_id":"m-1","kind":kind})
                );
            }
        }
    }

    #[test]
    fn user_text_and_rap_results_become_input() {
        let user = parse(&record("user", "t-1", serde_json::json!({ "text": "hi" }))).unwrap();
        assert_eq!(
            (
                user.endpoint_id.as_str(),
                user.thread_id.as_str(),
                user.message_id.as_str()
            ),
            ("ep-1", "t-1", "m-1")
        );
        assert!(
            matches!(user.input.unwrap().content, InputMessageContent::User(UserContent::Text(t)) if t.text == "hi")
        );

        let rap = serde_json::json!({ "type": "tool_result", "group_id": "t-1", "id": "call_1", "text": "Valletta" });
        let result = parse(&record("tool_result", "t-1", rap))
            .unwrap()
            .input
            .unwrap();
        assert!(
            matches!(result.content, InputMessageContent::User(UserContent::ToolResult(r)) if r.id == "call_1")
        );

        let looped =
            serde_json::json!({ "infinity_input": InputMessage::user_text("t-1", "again") });
        assert!(
            parse(&record("event", "t-1", looped))
                .unwrap()
                .input
                .is_some()
        );
    }

    #[test]
    fn repeated_schedule_events_keep_distinct_inbox_ids() {
        let tick = serde_json::json!({
            "type":"subscription_event","group_id":"t-1","tool_call_id":"c",
            "text":serde_json::json!({"type":"schedule.tick","schedule_id":"agent-sched-a","task":"report"}).to_string()
        });
        for n in 1..=2 {
            let mut raw: serde_json::Value =
                serde_json::from_slice(&record("event", "t-1", tick.clone())).unwrap();
            let id = format!("agent-sched-a-{n}");
            raw["metadata"]["message_id"] = serde_json::json!(id);
            raw["metadata"]["schedule_id"] = serde_json::json!("agent-sched-a");
            raw["metadata"]["schedule_occurrence"] = serde_json::json!(n.to_string());
            let parsed = parse(&serde_json::to_vec(&raw).unwrap()).unwrap();
            assert_eq!(parsed.message_id, id);
            assert!(parsed.input.is_some());
        }
    }

    #[test]
    fn other_lanes_and_shapes_are_refused() {
        let rap =
            serde_json::json!({ "type": "tool_result", "group_id": "t-2", "id": "c", "text": "x" });
        assert!(
            parse(&record("tool_result", "t-1", rap)).is_none(),
            "a message for another thread"
        );
        assert!(
            parse(&record("shell", "t-1", serde_json::json!({}))).is_none(),
            "an unknown kind"
        );
        assert!(parse(b"{\"method\":\"GET\"}").is_none(), "not a record");
        let view = serde_json::json!({ "type": "view_update", "group_id": "t-1", "view_type": "p", "content": {} });
        assert!(
            parse(&record("event", "t-1", view))
                .unwrap()
                .input
                .is_none(),
            "display-only"
        );
    }
}
