// The calls this app makes to Gregale. The API key can change your account:
// it stays on the server and never reaches a browser.
export class Gregale {
  constructor({ apiURL = process.env.GREGALE_API_URL || "https://api.gregale.dev", key = process.env.CHAT_API_KEY, fetchImpl = fetch } = {}) {
    this.apiURL = apiURL.replace(/\/+$/, "");
    this.key = key;
    this.fetch = fetchImpl;
  }

  // startConversation starts an empty conversation. Its messages come from
  // visitors, so the agent's sensitive tools wait for your approval.
  // budgetUSD, when set, is all that its model calls may cost.
  async startConversation(agent, budgetUSD) {
    const made = await this.#call("POST", `/v1/agents/${encodeURIComponent(agent)}/conversations`, { input_untrusted: true, ...(budgetUSD > 0 && { ai_budget_millicents: Math.round(budgetUSD * 100_000) }) });
    return made.id;
  }

  // createToken lets a page talk in this conversation, and do nothing else.
  createToken(id, { origin, maxMessages, ttlSeconds, files }) {
    return this.#call("POST", `/v1/agent-conversations/${encodeURIComponent(id)}/tokens`,
      { allowed_origins: [origin], max_messages: maxMessages, ttl_seconds: ttlSeconds, ...(files && { files }) });
  }

  deleteConversation(id) {
    return this.#call("DELETE", `/v1/agent-conversations/${encodeURIComponent(id)}`);
  }

  async #call(method, path, body) {
    // Checked here, not at startup: the first deploy runs before the key is set.
    if (!this.key) throw new Error("CHAT_API_KEY is not set");
    const res = await this.fetch(this.apiURL + path, {
      method, redirect: "error", signal: AbortSignal.timeout(10_000),
      headers: { authorization: `Bearer ${this.key}`, "content-type": "application/json" },
      body: body && JSON.stringify(body),
    });
    if (!res.ok) {
      const problem = await res.json().catch(() => ({}));
      throw Object.assign(new Error(`${method} conversation: HTTP ${res.status} ${problem.code ?? ""}`.trim()), { status: res.status });
    }
    return res.status === 204 ? null : res.json();
  }
}
