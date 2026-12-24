// The chat page. Everything the agent writes is set as text, never as HTML.
const $ = (id) => document.getElementById(id);
const key = "web-agent";
let config = { name: "Chat", greeting: "" };
let chat = load();

// Storage can be blocked inside another site's page; the chat still works
// until the page is closed.
function load() {
  try {
    return JSON.parse(sessionStorage.getItem(key)) ?? { state: null, messages: [] };
  } catch {
    return { state: null, messages: [] };
  }
}

function save() {
  try {
    sessionStorage.setItem(key, JSON.stringify(chat));
  } catch {}
}

function show(role, text) {
  const el = document.createElement("div");
  el.className = `msg ${role}`;
  el.textContent = text;
  $("log").append(el);
  el.scrollIntoView({ block: "end" });
  return el;
}

function render() {
  $("log").replaceChildren();
  if (config.greeting) show("agent", config.greeting);
  for (const m of chat.messages) show(m.role, m.text);
}

// events yields each Server-Sent Event of a response.
async function* events(body) {
  const reader = body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = "";
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return;
    buffer += value;
    for (let end; (end = buffer.indexOf("\n\n")) >= 0; buffer = buffer.slice(end + 2)) {
      const lines = buffer.slice(0, end).split("\n");
      const data = lines.find((l) => l.startsWith("data: "));
      if (data) yield { name: lines.find((l) => l.startsWith("event: "))?.slice(7), data: JSON.parse(data.slice(6)) };
    }
  }
}

async function send(message) {
  show("user", message);
  $("status").textContent = "Thinking…";
  $("send").disabled = $("reset").disabled = true;
  let bubble = null;
  let reply = "";
  let problem = { message: "The connection was lost. Please try again." };
  try {
    const res = await fetch("/v1/chat", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ message, state: chat.state }) });
    if (!res.ok) problem = await res.json();
    else for await (const { name, data } of events(res.body)) {
      if (name === "text") {
        $("status").textContent = "";
        reply += data.text;
        bubble ??= show("agent", "");
        bubble.textContent = reply;
        bubble.scrollIntoView({ block: "end" });
      } else if (name === "tool") {
        $("status").textContent = "Looking that up…";
      } else if (name === "error") {
        problem = data;
      } else if (name === "done") {
        problem = null;
        chat.state = data.state;
        chat.messages.push({ role: "user", text: message }, { role: "agent", text: reply });
        save();
      }
    }
  } catch {}
  if (problem) {
    show("error", problem.message);
    if (!$("input").value) $("input").value = message;
  }
  $("status").textContent = "";
  $("send").disabled = $("reset").disabled = false;
}

$("form").addEventListener("submit", (e) => {
  e.preventDefault();
  const message = $("input").value.trim();
  if (!message || $("send").disabled) return;
  $("input").value = "";
  send(message);
});
$("input").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    $("form").requestSubmit();
  }
});
$("reset").addEventListener("click", () => {
  chat = { state: null, messages: [] };
  save();
  render();
});

render();
// The visitor may already be chatting when this answers, so it only adds to
// the page.
fetch("/config.json").then((r) => r.json()).then((c) => {
  config = c;
  document.title = $("name").textContent = c.name;
  if (c.greeting) $("log").prepend(show("agent", c.greeting));
}).catch(() => {});
