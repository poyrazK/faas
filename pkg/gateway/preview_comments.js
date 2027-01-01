const base = "/.well-known/gregale/preview-comments";
const $ = (id) => document.getElementById(id);
const frame = $("frame"), layer = $("layer"), list = $("list"), form = $("form"), status = $("status");
let me = { external: true, author: "" }, comments = [], placing = false, draft = null, drawn = "";

const say = (text) => { status.textContent = text; };
const el = (tag, text, name) => {
  const node = document.createElement(tag);
  if (text) node.textContent = text;
  if (name) node.className = name;
  return node;
};
async function call(path, body) {
  const options = body ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) } : {};
  const response = await fetch(base + path, options);
  const answer = response.status === 204 ? null : await response.json().catch(() => null);
  if (!response.ok) throw new Error((answer && (answer.detail || answer.title)) || "Something went wrong. Try again.");
  return answer;
}
function page() {
  // The preview can lead to another site, whose page cannot be read.
  try { return frame.contentDocument && frame.contentWindow.location.pathname; } catch { return null; }
}
function selectorOf(node) {
  const doc = node.ownerDocument, parts = [];
  for (let at = node; at && at.nodeType === 1 && at !== doc.documentElement && parts.length < 12; at = at.parentElement) {
    if (at.id && doc.querySelectorAll("#" + CSS.escape(at.id)).length === 1) { parts.unshift("#" + CSS.escape(at.id)); return parts.join(" > "); }
    const same = at.parentElement ? [...at.parentElement.children].filter((c) => c.localName === at.localName) : [at];
    parts.unshift(CSS.escape(at.localName) + (same.length > 1 ? ":nth-of-type(" + (same.indexOf(at) + 1) + ")" : ""));
  }
  return parts.join(" > ");
}
function setPlacing(on) {
  placing = on;
  layer.classList.toggle("placing", on);
  $("add").setAttribute("aria-pressed", String(on));
  say(on ? "Click the part of the page you want to comment on." : "");
}
layer.addEventListener("click", (event) => {
  if (!placing) return;
  const path = page();
  if (!path) { say("This page is on another site, so it cannot have comments."); return; }
  const box = frame.getBoundingClientRect(), x = event.clientX - box.left, y = event.clientY - box.top;
  const node = frame.contentDocument.elementFromPoint(x, y) || frame.contentDocument.body, at = node.getBoundingClientRect();
  const percent = (value, size) => (size > 0 ? Math.min(100, Math.max(0, (value / size) * 100)) : 0);
  draft = { page: path, selector: selectorOf(node), element_text: (node.innerText || node.getAttribute("aria-label") || node.getAttribute("alt") || "").slice(0, 400),
    x_percent: percent(x - at.left, at.width), y_percent: percent(y - at.top, at.height), viewport_width: Math.max(1, Math.round(box.width)) };
  setPlacing(false);
  $("place").textContent = draft.element_text.trim().slice(0, 80) || draft.page;
  form.hidden = false;
  $("body").focus();
});
form.addEventListener("submit", async (event) => {
  event.preventDefault();
  $("send").disabled = true;
  try {
    comments.unshift(await call("/comments", { ...draft, author: $("author").value, body: $("body").value }));
    $("body").value = "";
    form.hidden = true;
    say("Comment added. It also goes on the pull request.");
    show();
  } catch (error) { say(error.message); }
  $("send").disabled = false;
});
$("cancel").addEventListener("click", () => { form.hidden = true; });
$("add").addEventListener("click", () => setPlacing(!placing));
addEventListener("keydown", (event) => { if (event.key === "Escape") { setPlacing(false); form.hidden = true; } });

function show() {
  list.replaceChildren(...comments.map((c, i) => {
    const item = el("li"), open = el("button", (comments.length - i) + ". " + c.page, "link");
    open.type = "button";
    open.addEventListener("click", () => {
      if (page() === c.page) { const node = find(c); if (node) node.scrollIntoView({ block: "center" }); } else frame.src = c.page;
    });
    item.append(open, el("p", c.body), el("small", c.author + (c.external ? " (invited)" : "")));
    return item;
  }));
  if (!comments.length) list.append(el("li", "No open comments yet."));
}
function find(c) {
  try { return c.selector ? frame.contentDocument.querySelector(c.selector) : null; } catch { return null; }
}
function pins() {
  const path = page(), box = frame.getBoundingClientRect(), out = [];
  if (path) comments.forEach((c, i) => {
    const node = c.page === path && find(c);
    if (!node) return;
    const at = node.getBoundingClientRect(), x = at.left + at.width * c.x_percent / 100, y = at.top + at.height * c.y_percent / 100;
    if (x < 0 || y < 0 || x > box.width || y > box.height) return;
    const pin = el("span", String(comments.length - i), "pin");
    pin.title = c.author + ": " + c.body;
    pin.style.left = x + "px";
    pin.style.top = y + "px";
    out.push(pin);
  });
  // A pin that did not move stays, so its tooltip does too.
  const now = out.map((pin) => [pin.textContent, pin.title, pin.style.left, pin.style.top].join()).join();
  if (now !== drawn) layer.replaceChildren(...out);
  drawn = now;
}
async function start() {
  const token = location.hash.slice(1);
  if (token) {
    history.replaceState(null, "", location.pathname);
    await call("/session", { token });
  }
  const answer = await call("/comments");
  me = answer;
  comments = answer.comments;
  $("title").textContent = "Pull request #" + answer.pull_request;
  $("name").hidden = !me.external;
  $("author").required = me.external;
  $("add").disabled = false;
  frame.src = "/";
  show();
  setInterval(pins, 250);
}
start().catch((error) => say(error.message));
