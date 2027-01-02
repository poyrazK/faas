// What one message may carry; the API refuses more.
const MAX_FILES = 5;
const MAX_BYTES = 10 << 20;

// Chat follows one conversation and sends to it. It knows no page: it calls
// changed() when there is something new to show, so you can use it with any
// framework.
export class Chat {
  messages = new Map(); // by seq, oldest first
  draft = ""; // what the agent is writing; its saved reply replaces it
  working = false;
  activity = ""; // the kind of tool the agent uses now, such as "browsing"
  waitingFor = ""; // "approval" while a call waits for your team's decision
  online = false;
  #access = null;
  #uploaded = new WeakMap(); // file ID by File, until a message takes it
  #last = 0; // the newest message seen: a stream goes on after it
  #closed = new AbortController();

  // getAccess resolves to { api_url, token }. It is called again when the
  // token is not accepted any more.
  constructor({ getAccess, changed, fetchImpl = (...args) => fetch(...args), wait = (ms) => new Promise((done) => setTimeout(done, ms)) }) {
    Object.assign(this, { getAccess, changed, fetch: fetchImpl, wait });
  }

  // run follows the conversation until close.
  async run() {
    for (let failures = 0; !this.#closed.signal.aborted;) {
      try {
        const res = await this.#call("GET", `/stream?after=${this.#last}`, undefined, this.#closed.signal);
        if (!res.ok) throw await problem(res);
        this.online = true;
        this.changed();
        // The stream closes every few minutes; that is not a failure.
        for await (const event of events(res.body)) {
          failures = 0;
          await this.#on(event);
        }
        failures++;
      } catch {
        failures++;
      }
      if (this.#closed.signal.aborted) return;
      if (failures > 1) {
        this.online = false;
        this.changed();
      }
      await this.wait(Math.min(1000 * 2 ** (failures - 1), 30_000));
    }
  }

  close() {
    this.#closed.abort();
  }

  // send uploads the files (File objects) and resolves once the message is
  // saved. A file that is up already is not uploaded again when the message
  // is sent again. The same dedupe key on a retry keeps a lost answer from
  // sending it twice.
  async send(content, files = [], replaces = 0) {
    checkFiles(files);
    const ids = [];
    for (const file of files) {
      if (this.#uploaded.has(file)) {
        ids.push(this.#uploaded.get(file));
        continue;
      }
      const res = await this.#call("POST", `/files?name=${encodeURIComponent(file.name)}`, file);
      if (!res.ok) throw await problem(res);
      const { id } = await res.json();
      this.#uploaded.set(file, id);
      ids.push(id);
    }
    const body = { ...(content && { content }), ...(replaces && { replaces }), dedupe_key: crypto.randomUUID(), ...(ids.length && { files: ids }) };
    let res;
    try {
      res = await this.#call("POST", "/messages", body);
    } catch {
      await this.wait(1000);
      res = await this.#call("POST", "/messages", body);
    }
    if (!res.ok) {
      const refused = await problem(res);
      // They are too old, or went with a message whose answer was lost.
      if (refused.code === "agent_conversation_file_not_found") for (const file of files) this.#uploaded.delete(file);
      throw refused;
    }
    for (const file of files) this.#uploaded.delete(file); // a message takes a file once
    const sent = await res.json();
    // The stream may have been faster, and know more.
    if (!this.messages.has(sent.seq)) this.#put(sent);
    this.changed();
  }

  // file resolves to the contents of a message's file, as a Blob.
  async file(seq, name) {
    const res = await this.#call("GET", `/messages/${seq}/files/${name.split("/").map(encodeURIComponent).join("/")}`);
    if (!res.ok) throw await problem(res);
    return res.blob();
  }

  async stop() {
    const res = await this.#call("POST", "/stop");
    if (!res.ok) throw await problem(res);
  }

  // retry asks for another answer to the visitor's last message, or sends
  // content in its place. The agent forgets the earlier answer, and starts
  // from the files it had before. The message keeps its files unless you give
  // others. Give seq when content was written for a message that may not be the
  // last one any more: the API then refuses it.
  async retry(content = "", files = [], seq = this.last()?.seq) {
    await this.send(content, files, seq);
  }

  // last is the visitor's last message.
  last() {
    return [...this.messages.values()].findLast((m) => m.role === "user");
  }

  // unanswered are the messages without a reply, oldest first.
  unanswered() {
    const answered = new Set([...this.messages.values()].map((m) => m.reply_to));
    return [...this.messages.values()].filter((m) => m.role === "user" && !answered.has(m.seq));
  }

  // question is what the agent asked and nobody has answered: { text, choices }.
  question() {
    const last = [...this.messages.values()].at(-1);
    return this.working ? undefined : last?.question;
  }

  async #on({ name, data }) {
    if (name === "message") {
      this.#put(data);
      this.#last = Math.max(this.#last, data.seq);
      if (data.role === "assistant") this.draft = "";
    } else if (name === "state") {
      this.working = data.state === "working";
      this.waitingFor = data.waiting_for ?? "";
      if (!this.working) {
        this.draft = this.activity = "";
        await this.#refresh();
      }
    } else if (name === "draft" && this.working) {
      this.draft = data.reset ? data.text : this.draft + data.text;
    } else if (name === "activity") {
      this.activity = data.kind;
    }
    this.changed();
  }

  // A message cancelled or refused while it waited gets no reply, and the
  // stream does not say so.
  async #refresh() {
    const open = this.unanswered().filter((m) => m.state === "queued" || m.state === "working");
    if (!open.length) return;
    const res = await this.#call("GET", `/messages?after=${open[0].seq - 1}`);
    if (!res.ok) return;
    for (const m of (await res.json()).items) if (this.messages.has(m.seq)) this.messages.set(m.seq, m);
  }

  #put(message) {
    const { seq, replaces } = message;
    // It took the place of the messages from there on, and of their replies.
    if (replaces) for (const m of this.messages.values()) if (m.seq < seq && (m.reply_to || m.seq) >= replaces) this.messages.delete(m.seq);
    this.messages.set(message.seq, message);
    this.messages = new Map([...this.messages].sort(([a], [b]) => a - b));
  }

  // body is a Blob to upload, or a value to send as JSON.
  async #call(method, path, body, signal) {
    const upload = body instanceof Blob;
    for (let renewed = false; ; renewed = true) {
      this.#access ??= await this.getAccess(renewed);
      const { api_url, token } = this.#access;
      const res = await this.fetch(`${api_url}/v1/agent-chat${path}`, { method, signal, body: upload ? body : body && JSON.stringify(body),
        headers: { authorization: `Bearer ${token}`, ...(body && { "content-type": upload ? "application/octet-stream" : "application/json" }) } });
      if (res.status !== 401 || renewed) return res;
      if (this.#access?.token === token) this.#access = null;
    }
  }
}

// checkFiles refuses what the API would, before anything is uploaded.
function checkFiles(files) {
  if (files.length > MAX_FILES) throw new Error(`Send at most ${MAX_FILES} files with a message.`);
  if (files.some((f) => f.size === 0)) throw new Error("One of the files is empty.");
  if (files.reduce((sum, f) => sum + f.size, 0) > MAX_BYTES) throw new Error(`The files of a message may hold at most ${MAX_BYTES >> 20} MB together.`);
  if (new Set(files.map((f) => f.name)).size < files.length) throw new Error("Two of the files have the same name.");
}

async function problem(res) {
  const body = await res.json().catch(() => ({}));
  return Object.assign(new Error(body.detail || body.title || "The message was not sent."), { code: body.code, status: res.status });
}

// events yields each Server-Sent Event of a response.
export async function* events(body) {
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
