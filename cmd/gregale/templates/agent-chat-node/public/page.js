// The page around Chat. Everything the agent writes is set as text, never as
// HTML.
import { Chat } from "./chat.js";

const $ = (id) => document.getElementById(id);
const stored = "agent-chat";
let chat;
let current = null; // the conversation on the page

// getAccess returns the token of the visitor's conversation. It is kept until
// the tab closes, so a reload does not make another: a conversation has at
// most 20 live tokens.
async function getAccess(renew, path = "/chat/token") {
  if (!renew) {
    const kept = JSON.parse(sessionStorage.getItem(stored) ?? "null");
    if (kept && Date.parse(kept.expires_at) - Date.now() > 60_000) {
      current = kept.chat;
      return kept;
    }
  }
  const res = await fetch(path, { method: "POST" });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || "The chat is not available right now.");
  sessionStorage.setItem(stored, JSON.stringify(body));
  if (current && body.chat !== current && path === "/chat/token") {
    // The conversation expired or was deleted: show the new, empty one.
    setTimeout(open);
    throw new Error("This chat has ended, and a new one has started.");
  }
  current = body.chat;
  return body;
}

const errors = { timed_out: "The agent took too long to answer.", failed: "The agent could not answer." };
const activities = { reading_files: "Reading files…", editing_files: "Editing files…", running_commands: "Running commands…",
  browsing: "Browsing…", planning: "Planning…", using_tool: "Using a tool…" };
const ends = { cancelled: "Stopped.", failed: "This message was not answered." };

function bubble(kind, text) {
  const el = document.createElement("div");
  el.className = `msg ${kind}`;
  el.textContent = text;
  return el;
}

function render() {
  const log = $("log");
  const atEnd = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  const rows = [];
  const unanswered = new Set(chat.unanswered());
  for (const m of chat.messages.values()) {
    if (m.content.trim()) rows.push(bubble(m.role === "user" ? "user" : "agent", m.content));
    if (m.question) rows.push(bubble("agent", m.question.text));
    if (m.role === "assistant" && m.state !== "done") rows.push(bubble("problem", m.state === "cancelled" ? ends.cancelled : errors[m.error_code] ?? errors.failed));
    else if (unanswered.has(m) && ends[m.state]) rows.push(bubble("problem", ends[m.state]));
  }
  if (chat.draft.trim()) rows.push(bubble("draft", chat.draft));
  const choices = chat.question()?.choices;
  if (choices) rows.push(answers(choices));
  log.replaceChildren(...rows);
  if (atEnd) log.scrollTop = log.scrollHeight;
  $("stop").hidden = !chat.working;
  $("status").textContent = doing();
}

function doing() {
  if (!chat.online) return "Connecting…";
  if (!chat.working) return "";
  if (chat.waitingFor === "approval") return "Waiting for our team to approve a step…";
  return activities[chat.activity] ?? (chat.draft ? "" : "Thinking…");
}

// answers are buttons that send one of the agent's choices. The visitor may
// still write something else.
function answers(choices) {
  const row = document.createElement("div");
  row.className = "choices";
  for (const choice of choices) {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = choice;
    button.addEventListener("click", () => send(choice));
    row.append(button);
  }
  return row;
}

// send returns whether the message was sent.
async function send(text) {
  if ($("send").disabled) return false;
  $("send").disabled = true;
  try {
    await chat.send(text);
    return true;
  } catch (err) {
    $("status").textContent = err.message;
    return false;
  } finally {
    $("send").disabled = false;
    $("input").focus();
  }
}

function open() {
  chat?.close();
  current = null;
  chat = new Chat({ getAccess, changed() { if (this === chat) render(); } });
  render();
  chat.run();
}

$("form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const text = $("input").value.trim();
  if (text && await send(text)) $("input").value = ""; // else it stays, to send again
});
$("input").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    $("form").requestSubmit();
  }
});
$("stop").addEventListener("click", () => {
  chat.stop().catch((err) => { $("status").textContent = err.message; });
});
$("new").addEventListener("click", async () => {
  if (chat.messages.size && !confirm("Delete this chat and start a new one?")) return;
  $("new").disabled = true;
  try {
    await getAccess(true, "/chat/new");
    open();
  } catch (err) {
    $("status").textContent = err.message;
  }
  $("new").disabled = false;
});
open();
