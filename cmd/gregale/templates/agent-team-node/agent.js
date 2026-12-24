// One slice of a stateless agent (ADR-20261030125501 §1), as in the
// agent-stateless-node starter: load the thread, ask the role for the next
// step, persist it, dispatch at most one tool call, return. Nothing runs
// while the thread waits for a tool, another agent or a person.
//
// Beyond that starter, a slice can also end with { wait: true }: the thread
// stays open for a later message, such as a handoff's result.

// parseRecord reads a realtime trigger record. kind=user is your backend's
// message, a handoff offer or a worker assignment; kind=tool_result is a
// Gregale tool's answer; kind=event tells of a change to earlier work, such
// as a completed handoff.
export function parseRecord(record) {
  const md = record?.metadata ?? {};
  if (typeof record?.endpoint_id !== "string" || typeof md.thread_id !== "string" ||
      typeof md.message_id !== "string" || !["user", "tool_result", "event"].includes(md.kind)) {
    return null;
  }
  let data;
  try {
    data = JSON.parse(Buffer.from(record.data_base64 ?? "", "base64").toString("utf8"));
  } catch {
    return null;
  }
  if (md.kind === "event" && typeof data?.gregale_inbox_payload !== "string" && data?.type !== "subscription_event") return null;
  const attempt = Number.isInteger(record.attempt) && record.attempt > 0 ? record.attempt : 1;
  return { endpointId: record.endpoint_id, threadId: md.thread_id, messageId: md.message_id, kind: md.kind,
    role: md.kind === "user" ? "user" : "tool", content: data, attempt };
}

// maxAttempts matches the groups' max_attempts in gregale.yaml. Their
// dead-letter policy is block, so the last attempt closes the thread with a
// failed turn instead of failing, which would stop the thread for good.
export function maxAttempts(env = process.env) {
  const n = Number.parseInt(env.AGENT_MAX_ATTEMPTS ?? "", 10);
  return Number.isInteger(n) && n >= 1 && n <= 10 ? n : 5;
}

export async function handleSlice(message, deps, { attempts = maxAttempts(), log = console } = {}) {
  try {
    return await runSlice(message, deps);
  } catch (err) {
    if (message.attempt < attempts) throw err;
    return failSlice(message, err, deps, log);
  }
}

// failSlice records the failure as the thread's final turn and revokes the
// thread's callback URLs. An open mission ends at its deadline.
export async function failSlice(message, err, { store, platform }, log = console) {
  const reason = String(err?.message ?? err).slice(0, 500);
  await store.transaction(message.threadId, async (tx) => {
    if (!(await tx.seen(message.messageId))) await tx.append(message.messageId, message.role, message.content);
    if (!(await tx.seen(failedID(message.messageId)))) {
      await tx.append(failedID(message.messageId), "assistant", { text: `This thread stopped: ${reason}`, final: true, failed: true });
    }
  });
  try {
    await platform.revokeCallbacks(message.endpointId, message.threadId);
  } catch (revokeErr) {
    // The URLs still expire on their own; completing matters more.
    log.warn?.("revoking a failed thread's callback URLs failed", { thread_id: message.threadId, error: String(revokeErr?.message ?? revokeErr) });
  }
  return { failed: true, final: true, reason };
}

export async function runSlice(message, { store, next, platform, tools }) {
  const turn = await store.transaction(message.threadId, async (tx) => {
    if (await tx.seen(message.messageId)) {
      // A redelivery: finish what the first delivery may have stopped before.
      return { skipped: true, pending: await tx.undispatched(message.messageId), final: await tx.answered(message.messageId) };
    }
    if (message.role === "tool" && typeof message.content?.gregale_inbox_payload === "string") {
      const content = await platform.resolveInbox(message);
      if (content === null) return { skipped: true };
      message = { ...message, content };
    }
    const history = await tx.history();
    await tx.append(message.messageId, message.role, message.content);
    const step = next(message.threadId, history, message);
    if (step.wait) return { waiting: true };
    if (step.call) {
      const callback = await platform.issueCallback(message.endpointId, message.threadId);
      const call = { id: assistantID(message.messageId), tool: step.call.tool, input: step.call.input,
        callback_url: callback.url, expires_at: callback.expires_at, dispatched: false };
      await tx.append(assistantID(message.messageId), "assistant", { tool_call: call });
      return { pending: call };
    }
    const final = step.final === true;
    await tx.append(assistantID(message.messageId), "assistant", { text: step.text, final, ...(step.result ? { result: step.result } : {}) });
    return { final };
  });
  if (turn.pending) {
    // The call ID is the message's, so a repeated dispatch acts once.
    await tools.dispatch(message.threadId, turn.pending);
    await store.markDispatched(message.threadId, assistantID(message.messageId));
  }
  if (turn.final) await platform.revokeCallbacks(message.endpointId, message.threadId);
  return turn;
}

function assistantID(messageID) {
  return `assistant:${messageID}`;
}

function failedID(messageID) {
  return `failed:${messageID}`;
}
