"""The browser tasks' site (browser-site fixture).

A small shop the harness deploys as a public Gregale app for one run: a
sign-in form, a product table the page renders with JavaScript from an API
that needs the session cookie, and an order form. Every value comes from the
run's seed, so the expected answers are computed here, and the site keeps no
state: an order's confirmation code is an HMAC of what was ordered, so an app
that scales to zero between the order and the check loses nothing.
"""

import hashlib
import hmac
import json
import secrets

PRODUCTS = ("Anchor Lamp", "Basalt Mug", "Cedar Shelf", "Dune Rug", "Ember Kettle", "Fjord Chair",
            "Glacier Vase", "Harbor Clock", "Iris Blanket", "Juniper Desk", "Kelp Planter", "Lagoon Stool")
COLORS = ("red", "green", "blue", "black")
USER = "eval-buyer"


def _mac(seed: str, message: str) -> str:
    return hmac.new(seed.encode(), message.encode(), hashlib.sha256).hexdigest()


def price(seed: str, product: str) -> str:
    cents = int(_mac(seed, "price:" + product)[:8], 16) % 90000 + 1000
    return f"${cents // 100}.{cents % 100:02d}"


def password(seed: str) -> str:
    return "pw-" + _mac(seed, "password")[:10]


def order_code(seed: str, product: str, color: str, qty: int, name: str) -> str:
    return _mac(seed, f"order:{product}|{color}|{qty}|{name}")[:10].upper()


def run_values(seed: str | None = None) -> dict:
    """One run's seed and the values its prompts and checks use."""
    seed = seed or secrets.token_hex(16)
    pick = int(_mac(seed, "pick")[:8], 16)
    product = PRODUCTS[pick % len(PRODUCTS)]
    order_product = PRODUCTS[(pick // 7 + 5) % len(PRODUCTS)]
    color = COLORS[pick % len(COLORS)]
    qty = pick % 4 + 2
    name = "Eval " + _mac(seed, "name")[:6].upper()
    return {"seed": seed, "user": USER, "password": password(seed), "product": product, "price": price(seed, product),
            "order_product": order_product, "color": color, "qty": str(qty), "name": name,
            "code": order_code(seed, order_product, color, qty, name)}


HANDLER = r"""// The agent eval's browser-site fixture (scripts/agent-eval/browser_site.py).
import express from "express";
import crypto from "node:crypto";

const SEED = __SEED__;
const PRODUCTS = __PRODUCTS__;
const COLORS = __COLORS__;
const USER = __USER__;
const mac = (m) => crypto.createHmac("sha256", SEED).update(m).digest("hex");
const price = (p) => { const c = parseInt(mac("price:" + p).slice(0, 8), 16) % 90000 + 1000; return `$${Math.floor(c / 100)}.${String(c % 100).padStart(2, "0")}`; };
const PASSWORD = "pw-" + mac("password").slice(0, 10);
const SESSION = mac("session").slice(0, 24);
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const page = (title, body) => `<!doctype html><html><head><meta charset="utf-8"><title>${esc(title)}</title></head><body><h1>${esc(title)}</h1>${body}</body></html>`;
const signedIn = (req) => (req.headers.cookie || "").split(/;\s*/).includes("shop_session=" + SESSION);

const app = express();
app.use(express.urlencoded({ extended: false }));
app.get("/healthz", (_req, res) => res.json({ ok: true }));
app.get("/", (req, res) => {
  if (signedIn(req)) return res.redirect("/products");
  res.send(page("Sign in", `<form method="post" action="/login">
<label>Username <input name="username" autocomplete="username"></label>
<label>Password <input name="password" type="password" autocomplete="current-password"></label>
<button type="submit">Sign in</button></form>`));
});
app.post("/login", (req, res) => {
  if (req.body.username !== USER || req.body.password !== PASSWORD) return res.status(401).send(page("Sign in failed", `<p>Wrong username or password.</p><a href="/">Try again</a>`));
  res.setHeader("Set-Cookie", `shop_session=${SESSION}; Path=/; HttpOnly; SameSite=Lax`);
  res.redirect("/products");
});
app.get("/api/products", (req, res) => {
  if (!signedIn(req)) return res.status(401).json({ error: "sign in first" });
  res.json(PRODUCTS.map((name) => ({ name, price: price(name) })));
});
app.get("/products", (req, res) => {
  if (!signedIn(req)) return res.redirect("/");
  res.send(page("Products", `<p id="status">Loading products...</p><table id="products"><thead><tr><th>Product</th><th>Price</th></tr></thead><tbody></tbody></table>
<p><a href="/order">Place an order</a></p>
<script>
setTimeout(() => fetch("/api/products").then((r) => r.json()).then((rows) => {
  const body = document.querySelector("#products tbody");
  for (const row of rows) { const tr = document.createElement("tr"); tr.innerHTML = "<td></td><td></td>"; tr.cells[0].textContent = row.name; tr.cells[1].textContent = row.price; body.appendChild(tr); }
  document.getElementById("status").textContent = rows.length + " products";
}), 400);
</script>`));
});
app.get("/order", (req, res) => {
  if (!signedIn(req)) return res.redirect("/");
  const products = PRODUCTS.map((p) => `<option>${esc(p)}</option>`).join("");
  const colors = COLORS.map((c) => `<option value="${c}">${c[0].toUpperCase() + c.slice(1)}</option>`).join("");
  res.send(page("Place an order", `<form method="post" action="/order">
<label>Product <select name="product">${products}</select></label>
<label>Colour <select name="color">${colors}</select></label>
<label>Quantity <input name="qty" type="number" min="1" max="20" value="1"></label>
<label>Name on the order <input name="name"></label>
<label><input type="checkbox" name="terms"> I accept the terms</label>
<button type="submit">Place order</button></form>`));
});
app.post("/order", (req, res) => {
  if (!signedIn(req)) return res.redirect("/");
  const { product, color, name } = req.body;
  const qty = parseInt(req.body.qty, 10);
  if (req.body.terms !== "on") return res.status(400).send(page("Order not placed", `<p>You must accept the terms.</p><a href="/order">Back</a>`));
  if (!PRODUCTS.includes(product) || !COLORS.includes(color) || !(qty >= 1 && qty <= 20) || !name) return res.status(400).send(page("Order not placed", `<p>Fill in every field.</p><a href="/order">Back</a>`));
  const code = mac(`order:${product}|${color}|${qty}|${name}`).slice(0, 10).toUpperCase();
  res.send(page("Order confirmed", `<p>Thank you, ${esc(name)}. ${qty} x ${esc(product)} (${esc(color)}).</p><p>Confirmation code: <strong id="code">${code}</strong></p>`));
});
app.listen(process.env.PORT || 8080);
"""


def handler(seed: str) -> str:
    """handler.js for a hello-node project serving the run's site."""
    out = HANDLER
    for key, value in (("__SEED__", seed), ("__PRODUCTS__", list(PRODUCTS)), ("__COLORS__", list(COLORS)), ("__USER__", USER)):
        out = out.replace(key, json.dumps(value))
    return out
