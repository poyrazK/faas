//! Read-only projections of tool calls recorded by Infinity. Nothing in a
//! result is trusted to be a diagnostic, even on an authenticated thread.
use crate::store::{Db, StoreError};
use serde_json::{Value, json};

const PAGE: usize = 50;

// Look for the next matching result in this thread. Stop at a new call with
// the same ID. A subscription event or user message cannot answer a call.
const CALLS: &str = r#"
WITH calls AS (
 SELECT message_order, created_at, message#>>'{call,id}' AS call_id,
        left(message#>>'{call,function,name}',65) AS tool,
        octet_length((message#>'{call,function,arguments}')::text) AS argument_bytes
 FROM infinity_messages
 WHERE thread_id=$1 AND message->>'kind'='tool_call' AND message_order<$2
 ORDER BY message_order DESC LIMIT $3
)
SELECT c.message_order, c.tool, c.argument_bytes,
       (extract(epoch FROM c.created_at)*1000)::bigint AS started_ms,
       greatest(0,(extract(epoch FROM (coalesce(r.created_at,statement_timestamp())-c.created_at))*1000)::bigint) AS elapsed_ms,
       r.kind, r.message_order AS answer_order,
       octet_length(r.body::text) AS response_bytes,
       CASE WHEN octet_length(r.body#>>'{0,text}')<=8192 THEN r.body#>>'{0,text}' END AS result_text
 FROM calls c LEFT JOIN LATERAL (
   SELECT message_order, created_at, message->>'kind' AS kind,
          CASE WHEN message->>'kind'='tool_result' THEN message#>'{result,content}'
               WHEN message->>'kind'='user' THEN message#>'{content,content}' END AS body
   FROM infinity_messages
   WHERE thread_id=$1 AND message_order>c.message_order AND (
     (message->>'kind'='tool_result' AND message#>>'{result,id}'=c.call_id)
     OR (message->>'kind'='user' AND message#>>'{content,type}'='toolresult' AND message#>>'{content,id}'=c.call_id)
     OR (message->>'kind'='tool_call' AND message#>>'{call,id}'=c.call_id))
   ORDER BY message_order LIMIT 1
 ) r ON true ORDER BY c.message_order DESC
"#;

// Return bounded status codes only. Private IDs, arguments, error detail,
// model content and callback URLs never enter the trace.
fn classify(text: Option<&str>) -> (&'static str, Vec<&'static str>) {
    let value = text
        .and_then(|v| serde_json::from_str::<Value>(v).ok())
        .unwrap_or_default();
    let mut reasons = Vec::new();
    let status = match value
        .get("status")
        .or_else(|| value.get("state"))
        .and_then(Value::as_str)
    {
        Some("invalid") => {
            let issues = &value["validation_errors"];
            if issues["result"].is_string() {
                reasons.push("result_schema");
            }
            if issues["missing_artifacts"]
                .as_array()
                .is_some_and(|v| !v.is_empty())
            {
                reasons.push("missing_artifacts");
            }
            if issues["staged_file_unavailable"] == true {
                reasons.push("staged_file_unavailable");
            }
            "invalid"
        }
        Some("failed" | "error" | "out_of_memory") => "failed",
        Some("timeout" | "timed_out") => "timeout",
        Some("dead_letter") => "dead_letter",
        Some("queued") => "queued",
        Some("pending") => "pending",
        Some("cancelled") => "cancelled",
        Some("valid") => "valid",
        Some("blocked") => "blocked",
        Some("claimed") => "claimed",
        Some("completed" | "succeeded") => "completed",
        _ => "answered",
    };
    (status, reasons)
}

impl Db {
    pub async fn thread_trace(&self, thread: &str, before: i64) -> Result<Value, StoreError> {
        let rows = self
            .0
            .query(CALLS, &[&thread, &before, &(PAGE as i64 + 1)])
            .await?;
        let mut entries = Vec::new();
        let mut waiting = 0;
        let mut attention = 0;
        for row in rows.iter().take(PAGE) {
            let tool = row
                .get::<_, Option<&str>>("tool")
                .filter(|name| {
                    *name == "lookup"
                        || (name.starts_with("gregale_")
                            && name.len() <= 64
                            && name.bytes().all(|c| c.is_ascii_lowercase() || c == b'_'))
                })
                .unwrap_or("other");
            let kind = row.get::<_, Option<&str>>("kind");
            let (status, reasons) = match kind {
                None => {
                    waiting += 1;
                    ("waiting", vec![])
                }
                Some("tool_call") => ("superseded", vec![]),
                Some(_) if tool.starts_with("gregale_") => classify(row.get("result_text")),
                _ => ("answered", vec![]),
            };
            if matches!(
                status,
                "invalid" | "failed" | "dead_letter" | "timeout" | "blocked" | "superseded"
            ) {
                attention += 1;
            }
            let result_order = if kind == Some("tool_call") {
                None
            } else {
                row.get::<_, Option<i64>>("answer_order")
            };
            entries.push(json!({
                "order": row.get::<_, i64>("message_order"),
                "result_order": result_order,
                "tool": tool,
                "status": status,
                "issues": reasons,
                "started_unix_ms": row.get::<_, i64>("started_ms"),
                "elapsed_ms": row.get::<_, i64>("elapsed_ms"),
                "argument_bytes": row.get::<_, Option<i32>>("argument_bytes"),
                "response_bytes": row.get::<_, Option<i32>>("response_bytes")
            }));
        }
        let next = (rows.len() > PAGE).then(|| rows[PAGE - 1].get::<_, i64>("message_order"));
        Ok(json!({
            "calls": entries,
            "waiting": waiting,
            "attention": attention,
            "next_before": next
        }))
    }
}
