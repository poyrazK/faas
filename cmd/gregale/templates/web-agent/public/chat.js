// The chat page. Everything the agent writes is set as text, never as HTML.
const $ = (id) => document.getElementById(id);
const key = "web-agent";
const toolTimeout = 120_000;
const maxResultChars = 20_000;
const quietAfter = 30 * 60_000; // when nobody writes, stop asking for news
let config = { name: "Chat", greeting: "", links: [] };
// chat.turn is an answer that waits for tools in the page around this frame.
// chat.team is set while a person from the site's team has the chat.
let chat = load();
let busy = false;
let page = null; // the site's page, once its script tag has connected

function empty() {
  return { state: null, user: null, messages: [], turn: null, team: false };
}

// Storage can be blocked inside another site's page; the chat still works
// until the page is closed.
function load() {
  try {
    return JSON.parse(sessionStorage.getItem(key)) ?? empty();
  } catch {
    return empty();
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
  write(el, text);
  $("log").append(el);
  el.scrollIntoView({ block: "end" });
  return el;
}

// write sets text and turns the addresses of your own site into links. Any
// other address stays text: something the agent read may have put it there.
function write(el, text) {
  const parts = text.split(/(https?:\/\/[^\s<>"'()[\]]*[^\s<>"'()[\].,;:!?])/);
  el.replaceChildren(...parts.map((part, i) => {
    if (i % 2 === 0 || !config.links.some((origin) => part === origin || part.startsWith(`${origin}/`))) return part;
    const link = document.createElement("a");
    Object.assign(link, { href: part, textContent: part, target: "_blank", rel: "noopener" });
    return link;
  }));
}

function render() {
  $("log").replaceChildren();
  if (config.greeting) show("agent", config.greeting);
  for (const m of chat.messages) show(m.role, m.text);
  if (chat.turn) show("user", chat.turn.message);
  if (chat.turn?.reply) show("agent", chat.turn.reply);
  $("team").hidden = !chat.team;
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

// connectPage starts the channel to the site's page. The browser lets only the
// sites in agent.json show this frame, so the parent is one of them.
function connectPage(port) {
  const waiting = new Map();
  let calls = 0;
  let first = true;
  const connected = { tools: [], hasUser: false, tell: (about) => port.postMessage(about), ask(call, timeout) {
    return new Promise((resolve, reject) => {
      const id = ++calls;
      const timer = setTimeout(() => {
        waiting.delete(id);
        reject(new Error("The page did not finish this in time. It may still be working on it."));
      }, timeout);
      waiting.set(id, (data) => {
        clearTimeout(timer);
        waiting.delete(id);
        if (data.error != null) reject(new Error(data.error));
        else resolve(data.result);
      });
      port.postMessage({ ...call, id });
    });
  } };
  port.onmessage = async ({ data }) => {
    if (data.id) return waiting.get(data.id)?.(data);
    Object.assign(connected, { tools: data.tools, hasUser: data.hasUser });
    page = connected;
    if (busy) return;
    if (!first) return void userToken().catch(() => {});
    first = false;
    // The visitor came from a page where the agent was using a tool.
    if (chat.turn) work(null);
    else userToken().catch(() => {});
  };
}

// userToken asks the page who is signed in. Another user never sees this chat.
async function userToken() {
  const token = page?.hasUser ? await page.ask({ type: "user" }, 15_000) : null;
  const user = token ? subject(token) : null;
  if (chat.user && chat.user !== user) {
    chat = empty();
    render();
  }
  chat.user = user;
  save();
  return token;
}

function subject(token) {
  try {
    const body = atob(token.split(".")[1].replace(/-/g, "+").replace(/_/g, "/"));
    return JSON.parse(new TextDecoder().decode(Uint8Array.from(body, (c) => c.charCodeAt(0)))).sub;
  } catch {
    return "unknown";
  }
}

// approve asks the visitor. It shows the values the tool will get, not the
// agent's description of them.
function approve(tool, input) {
  return new Promise((resolve) => {
    const card = document.createElement("div");
    card.className = "msg ask";
    card.setAttribute("role", "group");
    card.setAttribute("aria-label", `Allow: ${tool.title}`);
    const title = document.createElement("strong");
    title.textContent = tool.title;
    card.append(title);
    for (const [name, value] of Object.entries(input ?? {}).flatMap(([name, value]) => (name === "body" && value && typeof value === "object" && !Array.isArray(value) ? Object.entries(value) : [[name, value]]))) {
      const line = document.createElement("div");
      line.textContent = `${name}: ${typeof value === "string" ? value : JSON.stringify(value)}`;
      card.append(line);
    }
    const buttons = document.createElement("div");
    for (const [text, answer] of [["Allow", true], ["Don't allow", false]]) {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = text;
      button.addEventListener("click", () => {
        buttons.remove();
        const said = document.createElement("div");
        said.textContent = answer ? "Allowed" : "Not allowed";
        card.append(said);
        resolve(answer);
      });
      buttons.append(button);
    }
    card.append(buttons);
    $("log").append(card);
    card.scrollIntoView({ block: "end" });
    $("status").textContent = "Waiting for your answer…";
  });
}

// pageTool finds a tool. A page that has just loaded may still be adding them.
async function pageTool(name) {
  for (let i = 0; ; i++) {
    const tool = page?.tools.find((t) => t.name === name);
    if (tool || i >= 30) return tool;
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}

async function runCall(turn, { id, name, input, approve: asks, title }) {
  // This one runs on the server, once the visitor has said yes.
  if (asks) return { approved: await approve({ title }, input) };
  // Saved before it runs: the tool may leave this page, and then it must not
  // run again on the next one.
  if (turn.started.includes(id)) return { content: "The page changed while this ran, so it has probably finished. Do not run it again unless the visitor asks." };
  const tool = await pageTool(name);
  if (!tool) return { content: "This page does not have that tool.", is_error: true };
  if (!tool.readOnly && !(await approve(tool, input))) return { content: "The visitor did not allow this.", is_error: true };
  $("status").textContent = "Working on it…";
  turn.started.push(id);
  save();
  try {
    return { content: (await page.ask({ type: "tool", name, input }, toolTimeout)).slice(0, maxResultChars) };
  } catch (err) {
    return { content: err.message, is_error: true };
  }
}

// stream sends one request and shows the answer as it comes. It returns null
// when the agent is done or waits for the page, or else the problem.
async function stream(body, turn) {
  try {
    const token = await userToken();
    if (chat.turn !== turn && turn.calls) return { message: "You are signed in differently now. Please ask again." };
    const about = body.results ? {} : { tools: page?.tools.map(({ name, description, input_schema }) => ({ name, description, input_schema })) };
    const res = await fetch("/v1/chat", { method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ ...body, ...about, state: chat.state, user_token: token ?? undefined }) });
    if (!res.ok) return await res.json();
    for await (const { name, data } of events(res.body)) {
      if (name === "text") {
        $("status").textContent = "";
        turn.reply += data.text;
        if (!turn.bubble?.isConnected) turn.bubble = show("agent", "");
        write(turn.bubble, turn.reply.slice(turn.shown).trimStart());
        turn.bubble.scrollIntoView({ block: "end" });
      } else if (name === "tool") {
        $("status").textContent = "Looking that up…";
      } else if (name === "error") {
        return data;
      } else if (name === "state") {
        chat.state = data.state;
        chat.team = Boolean(data.team);
        save();
      } else if (name === "page_tools") {
        chat.state = data.state;
        Object.assign(turn, { calls: data.calls, results: [], started: [] });
        chat.turn = turn;
        save();
        return null;
      } else if (name === "done") {
        chat.state = data.state;
        chat.team = Boolean(data.team);
        keep(turn);
        return null;
      }
    }
  } catch {}
  return { message: "The connection was lost. Please try again." };
}

// keep moves an answer into the conversation. An unfinished one stays there
// too: chat.state remembers what the page was asked to do.
function keep(turn) {
  chat.messages.push({ role: "user", text: turn.message });
  if (turn.reply) chat.messages.push({ role: "agent", text: turn.reply });
  chat.turn = null;
  save();
}

// work answers a message, or goes on with chat.turn when message is null.
async function work(message) {
  busy = true;
  $("send").disabled = $("reset").disabled = true;
  $("status").textContent = "Thinking…";
  let turn = chat.turn;
  let problem = null;
  // Clears the chat first if someone else has signed in since.
  await userToken().catch(() => {});
  if (message !== null) {
    show("user", message);
    turn = { message, reply: "", shown: 0, calls: null };
    problem = await stream({ message }, turn);
  }
  while (!problem && turn && chat.turn === turn) {
    for (const call of turn.calls.slice(turn.results.length)) {
      turn.results.push({ id: call.id, ...(await runCall(turn, call)) });
      save();
    }
    $("status").textContent = "Thinking…";
    // Text after the tools goes below their cards.
    Object.assign(turn, { bubble: null, shown: turn.reply.length });
    problem = await stream({ results: turn.results }, turn);
    if (problem && chat.turn === turn) keep(turn);
  }
  if (problem) {
    show("error", problem.message);
    if (!turn.calls && !$("input").value) $("input").value = message;
  }
  $("status").textContent = "";
  $("send").disabled = $("reset").disabled = false;
  busy = false;
  if (chat.team) listen();
}

// While a person from the team has the chat, messages go to them and the chat
// asks for what they wrote. One request at a time: each answer has the state
// that the next one sends.
let visits = Promise.resolve();
let timer = null;
let lastNews = Date.now();

const visitTeam = (extra = {}) => (visits = visits.then(() => visit(extra)).catch(() => ({ message: "The connection was lost. Please try again." })));

// visit returns null, or the problem.
async function visit(extra) {
  clearTimeout(timer);
  const mine = chat;
  const token = await userToken().catch(() => null);
  if (chat !== mine || !chat.team) return null;
  let problem = null;
  let next = 15_000;
  try {
    const res = await fetch("/v1/team", { method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ ...extra, state: chat.state, user_token: token ?? undefined }) });
    const data = await res.json();
    if (chat !== mine) return null; // a new chat was started meanwhile
    if (res.ok) {
      chat.state = data.state;
      if (data.next) next = data.next;
      for (const text of data.messages) say("team", text);
      if (data.messages.length) {
        lastNews = Date.now();
        page?.tell({ type: "news" });
      }
      if (!data.team) {
        endTeam(extra.leave ? "You are talking to the assistant again." : "Our team has left. You are talking to the assistant again.");
        if (extra.message && !data.sent) return { again: extra.message };
      }
    } else if (res.status === 409) {
      endTeam(data.message);
    } else {
      problem = data;
    }
  } catch {
    problem = { message: "The connection was lost. Please try again." };
  }
  save();
  if (chat.team) {
    if (Date.now() - lastNews < quietAfter) timer = setTimeout(visitTeam, document.hidden ? Math.max(next, 15_000) : next);
    else $("status").textContent = "It is quiet here. Write a message to go on.";
  }
  return problem;
}

function say(role, text) {
  chat.messages.push({ role, text });
  show(role, text);
}

function endTeam(text) {
  chat.team = false;
  $("team").hidden = true;
  $("status").textContent = "";
  say("note", text);
  save();
}

function listen() {
  lastNews = Date.now();
  $("team").hidden = false;
  visitTeam();
}

async function writeToTeam(message) {
  busy = true;
  $("send").disabled = true;
  $("status").textContent = "";
  lastNews = Date.now();
  const bubble = show("user", message);
  const mine = chat;
  const problem = await visitTeam({ message });
  $("send").disabled = false;
  busy = false;
  if (chat !== mine) return;
  if (!problem) {
    // What the team wrote before it stands above it.
    chat.messages.push({ role: "user", text: message });
    return save();
  }
  bubble.remove();
  if (problem.again) return work(message);
  show("error", problem.message);
  if (!$("input").value) $("input").value = message;
}

$("form").addEventListener("submit", (e) => {
  e.preventDefault();
  const message = $("input").value.trim();
  if (!message || $("send").disabled) return;
  $("input").value = "";
  if (chat.team) writeToTeam(message);
  else work(message);
});
$("input").addEventListener("keydown", (e) => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing) {
    e.preventDefault();
    $("form").requestSubmit();
  }
});
$("leave").addEventListener("click", () => visitTeam({ leave: true }).then((problem) => problem && show("error", problem.message)));
$("reset").addEventListener("click", async () => {
  // Nobody should keep writing to a chat that is gone.
  if (chat.team) await visitTeam({ leave: true });
  chat = { ...empty(), user: chat.user };
  save();
  render();
});

if (window.parent !== window) {
  window.addEventListener("message", (e) => {
    if (e.source === window.parent && e.data?.type === "gregale-agent" && e.ports[0]) connectPage(e.ports[0]);
  });
}
render();
// The visitor reloaded while the agent waited for their answer.
if (window.parent === window && chat.turn) work(null);
else if (chat.team && !chat.turn) listen();
// The visitor may already be chatting when this answers, so it only adds to
// the page.
fetch("/config.json").then((r) => r.json()).then((c) => {
  config = c;
  if (c.color) document.documentElement.style.setProperty("--accent", c.color);
  document.title = $("name").textContent = c.name;
  $("notice").textContent = c.notice ?? "";
  $("notice").hidden = !c.notice;
  // What was shown before this answer has no links yet.
  for (const el of document.querySelectorAll(".msg.agent")) write(el, el.textContent);
  if (c.greeting) $("log").prepend(show("agent", c.greeting));
}).catch(() => {});
