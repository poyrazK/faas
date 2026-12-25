// The one Gregale call this app makes. Its API key can change your account:
// it stays on the server and never reaches a browser.
export class Gregale {
  constructor({ apiURL = process.env.GREGALE_API_URL || "https://api.gregale.dev", key = process.env.SELLER_API_KEY,
    fetchImpl = fetch } = {}) {
    this.apiURL = apiURL.replace(/\/+$/, "");
    this.key = key;
    this.fetch = fetchImpl;
  }

  // agentsLink returns a URL that opens this customer's agents page once,
  // within 10 minutes. Whoever opens it acts as the customer: send it only to
  // the customer's own browser, and do not log it.
  async agentsLink(tenantID, { sellerName, scopes }) {
    // Checked here, not at startup: the first deploy runs before the key is set.
    if (!this.key) throw new Error("SELLER_API_KEY is not set");
    const res = await this.fetch(`${this.apiURL}/v1/account/platform-tenants/${encodeURIComponent(tenantID)}/agents-link`, {
      method: "POST", redirect: "error", signal: AbortSignal.timeout(10_000),
      headers: { authorization: `Bearer ${this.key}`, "content-type": "application/json" },
      body: JSON.stringify({ seller_name: sellerName, scopes }),
    });
    if (!res.ok) {
      const problem = await res.json().catch(() => ({}));
      throw new Error(`agents link: HTTP ${res.status} ${problem.code ?? ""}`.trim());
    }
    return (await res.json()).url;
  }
}
