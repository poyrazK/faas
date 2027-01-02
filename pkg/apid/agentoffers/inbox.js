// The inbox where a seller's people take over chats (ADR-20270101104445).
// Static: everything it shows comes from the same-origin JSON API. Customers
// and agents write what it shows, so all text goes through textContent and
// nothing here parses HTML; the page's policy refuses it too.
"use strict";

(function () {
  const base = "/v1/agent-inbox";
  const pollMs = 4000;
  const $ = (id) => document.getElementById(id);
  let session = null;
  let link = ""; // an emailed link, until its button is pressed
  let timer = 0;
  let shown = 0; // counts views, so a late answer cannot draw over a newer one

  function el(tag, props, ...children) {
    const node = document.createElement(tag);
    Object.assign(node, props || {});
    node.append(...children.filter(Boolean));
    return node;
  }

  function say(node, message) {
    node.textContent = message || "";
    node.hidden = !message;
  }

  const when = (iso) => new Date(iso).toLocaleString();
  const chatPath = (id) => "/chats/" + encodeURIComponent(id);

  function show(id) {
    for (const view of ["gate", "list", "chat"]) $(view).hidden = view !== id;
    $("sign-out").hidden = !session;
  }

  function gate(title, text, opens) {
    clearTimeout(timer);
    shown++;
    $("seller").textContent = "Inbox";
    $("person").textContent = "Chats that need a person";
    $("gate-title").textContent = title;
    $("gate-text").textContent = text;
    $("open").hidden = !opens;
    $("ask-link").hidden = opens;
    show("gate");
  }

  async function call(method, path, body) {
    const headers = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (method !== "GET" && session) headers["X-Gregale-CSRF"] = session.csrf_token;
    let res;
    try {
      res = await fetch(base + path, { method: method, headers: headers, body: body === undefined ? undefined : JSON.stringify(body), credentials: "same-origin", cache: "no-store" });
    } catch (e) {
      return { ok: false, status: 0, data: {}, error: "Could not reach the server. Check your connection and try again." };
    }
    let data = {};
    try {
      data = (await res.json()) || {};
    } catch (e) {
      data = {};
    }
    if (res.status === 401 && session) {
      session = null;
      gate("Your session has ended", "Enter your email address to get a new link.", false);
    }
    return { ok: res.ok, status: res.status, data: data, error: res.ok ? "" : data.detail || "Something went wrong. Try again." };
  }

  // --- the chats ----------------------------------------------------------

  function stateText(chat) {
    if (chat.state === "waiting") return "Waiting";
    if (chat.state === "joined") return chat.mine ? "You answer" : "With " + chat.person;
    return "With the agent";
  }

  function chatRow(chat) {
    const who = chat.visitor ? "Website visitor" : chat.customer;
    const asked = { customer: "the customer asked", agent: "the agent asked", seller: "" }[chat.asked_by];
    return el("li", {}, el("div", { className: "row" }, el("a", { href: "#chat=" + chat.id, textContent: who + " · " + chat.title }), el("span", { className: "state", textContent: stateText(chat) })),
      el("span", { className: "muted", textContent: [when(chat.asked_at || chat.last_message_at || chat.created_at), asked].filter(Boolean).join(" · ") }),
      chat.reason ? el("p", { className: "text", textContent: chat.reason }) : null);
  }

  async function list() {
    const view = ++shown;
    clearTimeout(timer);
    async function load() {
      const res = await call("GET", "/chats?all=" + $("all").checked);
      if (view !== shown) return;
      say($("error"), res.error);
      if (res.ok) {
        // Redrawing what did not change would take the focus from a link.
        const now = JSON.stringify(res.data.items);
        if ($("chats").dataset.drawn !== now) {
          $("chats").dataset.drawn = now;
          $("chats").replaceChildren(...(res.data.items.length ? res.data.items.map(chatRow) : [el("li", { className: "muted", textContent: "No chat needs a person now." })]));
        }
        $("more").hidden = !res.data.more;
        const waiting = res.data.items.filter((c) => c.state === "waiting").length;
        document.title = (waiting ? "(" + waiting + ") " : "") + "Inbox";
        show("list");
      }
      timer = setTimeout(load, pollMs * 2);
    }
    await load();
  }

  function messageItem(message) {
    const customer = message.role === "user";
    const author = customer ? "Customer" : message.role === "person" ? message.author : "Agent";
    return el("li", { className: customer ? "agent" : "user" }, message.content || "(no text)", el("span", { className: "muted", textContent: author + " · " + when(message.created_at) }));
  }

  async function chat(id) {
    const view = ++shown;
    clearTimeout(timer);
    $("messages").replaceChildren();
    $("message").value = "";
    say($("chat-problem"), "");
    for (const part of ["composer", "join", "leave"]) $(part).hidden = true;
    let last = 0;
    let key = "";
    let sent = "";
    let busy = false;

    async function load() {
      if (busy || view !== shown) return;
      busy = true;
      clearTimeout(timer);
      await draw();
      busy = false;
      if (view === shown) timer = setTimeout(load, pollMs);
    }

    async function draw() {
      const res = await call("GET", chatPath(id));
      if (view !== shown) return;
      say($("error"), res.error);
      if (!res.ok) return;
      const person = res.data.person || {};
      const open = person.state === "joined";
      const mine = open && person.name === session.name;
      $("chat-title").textContent = res.data.title;
      $("chat-state").textContent = open ? "With " + person.name : person.state === "waiting" ? "Waiting" : "With the agent";
      $("chat-about").textContent = (res.data.state === "working" ? "The agent is answering. " : "") + (mine ? "" : "You can read along. The customer writes to the agent until somebody takes the chat over.");
      $("composer").hidden = !mine;
      $("leave").hidden = !mine;
      $("join").hidden = open;
      show("chat");
      for (let more = true; more; ) {
        const page = await call("GET", chatPath(id) + "/messages?limit=100&after=" + last);
        if (view !== shown || !page.ok) return;
        for (const message of page.data.items) {
          $("messages").append(messageItem(message));
          last = message.seq;
        }
        more = Boolean(page.data.next_after);
      }
    }

    const act = (button, path) => async () => {
      button.disabled = true;
      const res = await call("POST", chatPath(id) + path, {});
      button.disabled = false;
      if (view !== shown) return;
      say($("chat-problem"), res.error);
      load();
    };
    $("join").onclick = act($("join"), "/join");
    $("leave").onclick = act($("leave"), "/leave");
    $("composer").onsubmit = async (event) => {
      event.preventDefault();
      const message = $("message").value;
      if (!message.trim()) return;
      // The same key on every retry, so a lost answer sends nothing twice.
      if (!key || sent !== message) key = crypto.randomUUID();
      sent = message;
      const button = $("composer").querySelector("button");
      button.disabled = true;
      const res = await call("POST", chatPath(id) + "/messages", { message: message, dedupe_key: key });
      button.disabled = false;
      if (view !== shown) return;
      say($("chat-problem"), res.error);
      if (res.ok) {
        key = "";
        $("message").value = "";
      }
      load();
    };
    $("message").onkeydown = (event) => {
      if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) $("composer").requestSubmit();
    };
    await load();
  }

  function route() {
    if (!session) return;
    const id = new URLSearchParams(location.hash.slice(1)).get("chat");
    if (id) chat(id);
    else list();
  }

  // --- the session --------------------------------------------------------

  function signedIn(data) {
    session = data;
    $("seller").textContent = data.seller_name || "Inbox";
    $("person").textContent = "Hello, " + data.name;
    say($("error"), "");
    route();
  }

  // takeLink moves a link's secret out of the address bar and history. Using
  // it waits for the button: mail scanners open links too.
  function takeLink() {
    const params = new URLSearchParams(location.hash.slice(1));
    link = params.get("link") || "";
    if (!link) return;
    const id = params.get("chat");
    history.replaceState(null, "", location.pathname + (id ? "#chat=" + encodeURIComponent(id) : ""));
  }

  async function start() {
    takeLink();
    // Also in a browser that is signed in: the link may be another inbox's.
    if (link) return gate("Open the inbox", "The link signs in this browser for 8 hours.", true);
    const res = await call("GET", "/session");
    if (res.ok) return signedIn(res.data);
    if (res.status !== 401) say($("error"), res.error);
    gate("Sign in", "Enter the email address the seller added you with.", false);
  }

  $("open").onclick = async () => {
    $("open").disabled = true;
    session = null;
    const res = await call("POST", "/session", { link: link });
    const now = res.status === 401 ? await call("GET", "/session") : res; // an old link, but still signed in
    $("open").disabled = false;
    if (now.ok) {
      link = "";
      signedIn(now.data);
    } else if (res.status === 401) gate("This link no longer works", res.error, false);
    else say($("error"), res.error);
  };
  $("ask-link").onsubmit = async (event) => {
    event.preventDefault();
    const res = await call("POST", "/link", { email: $("email").value });
    say($("asked"), res.ok ? "If the address belongs to an inbox, a link is on its way. It works for an hour." : res.error);
  };
  $("sign-out").onclick = async () => {
    const res = await call("DELETE", "/session");
    if (!res.ok && res.status !== 401) return say($("error"), res.error);
    session = null;
    gate("Signed out", "Enter your email address to get a new link.", false);
  };
  $("all").onchange = list;
  addEventListener("hashchange", () => {
    takeLink();
    if (link) gate("Open the inbox", "The link signs in this browser for 8 hours.", true);
    else route();
  });
  start();
})();
