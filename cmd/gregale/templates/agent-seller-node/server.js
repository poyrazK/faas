// agent-seller-node — sell a hosted agent to your own customers.
//
//   GET  /         your site, for a signed-in customer
//   POST /agents   makes a single-use link and sends the browser to the
//                  customer's agents page, hosted by Gregale
//   GET  /healthz
//
// Settings: SELLER_API_KEY, CUSTOMERS (JSON: your customer's name to its
// Gregale tenant ID), DEMO_PASSWORD, SELLER_NAME, CUSTOMER_KEYS=1 when the
// offer uses the customer's own model key, CUSTOMER_ACCOUNTS=1 when it asks
// for a customer's account at another service.
import { timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import { pathToFileURL } from "node:url";
import { Gregale } from "./gregale.js";

// customerOf returns the signed-in customer, or null. REPLACE IT with your
// own login: this one is HTTP Basic with one shared password, for trying the
// starter. Its answer decides whose agents, results and bill the browser
// gets, so never take a tenant ID from the request.
export function customerOf(req, { customers, password }) {
  const [scheme, value] = String(req.headers.authorization ?? "").split(" ");
  if (!password || scheme !== "Basic" || !value) return null;
  const text = Buffer.from(value, "base64").toString();
  const cut = text.indexOf(":");
  const name = text.slice(0, cut);
  const got = Buffer.from(text.slice(cut + 1));
  const want = Buffer.from(password);
  if (cut < 1 || got.length !== want.length || !timingSafeEqual(got, want) || !Object.hasOwn(customers, name)) return null;
  return { name, tenantID: customers[name] };
}

const escapeHTML = (s) => String(s).replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

export function createApp({ gregale, customers, password, sellerName, customerKeys = false, customerAccounts = false, log = console }) {
  const scopes = ["platform_tenant:agents:run", "platform_tenant:agents:approve"];
  if (customerKeys) scopes.push("platform_tenant:agents:keys");
  if (customerAccounts) scopes.push("platform_tenant:agents:connect");

  function send(res, status, body, headers = {}) {
    res.writeHead(status, { "content-type": "text/html; charset=utf-8", "cache-control": "no-store", "referrer-policy": "no-referrer",
      "content-security-policy": "default-src 'none'; frame-ancestors 'none'", ...headers });
    res.end(body);
  }

  return async function handle(req, res) {
    const path = req.url.split("?")[0];
    if (req.method === "GET" && path === "/healthz") return send(res, 200, "ok", { "content-type": "text/plain" });
    if (!["GET /", "POST /agents"].includes(`${req.method} ${path}`)) return send(res, 404, "Not found");
    const customer = customerOf(req, { customers, password });
    if (!customer) return send(res, 401, "Sign in", { "www-authenticate": 'Basic realm="customer", charset="UTF-8"' });
    if (path === "/") {
      return send(res, 200, `<!doctype html><title>${escapeHTML(sellerName ?? "Example Seller")}</title><h1>Hello ${escapeHTML(customer.name)}</h1>
<form method="post" action="/agents"><button>Open your agents</button></form>`);
    }
    try {
      const url = await gregale.agentsLink(customer.tenantID, { sellerName, scopes });
      return send(res, 303, "", { location: url });
    } catch (err) {
      log.error(err.message); // the message never holds the link or the key
      return send(res, 502, "Your agents are not available right now. Try again in a minute.");
    }
  };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const handle = createApp({ gregale: new Gregale(), customers: JSON.parse(process.env.CUSTOMERS || "{}"), password: process.env.DEMO_PASSWORD,
    sellerName: process.env.SELLER_NAME || undefined, customerKeys: process.env.CUSTOMER_KEYS === "1",
    customerAccounts: process.env.CUSTOMER_ACCOUNTS === "1" });
  createServer((req, res) => {
    handle(req, res).catch((err) => { console.error(err); res.destroy(); });
  }).listen(process.env.PORT || 8080);
}
