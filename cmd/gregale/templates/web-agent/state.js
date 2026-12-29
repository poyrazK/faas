// A conversation lives in the visitor's browser, signed by this app, so the
// starter needs no database and any instance can continue any chat. The
// signature stops a visitor from forging what the agent said earlier; it does
// not hide the text, which holds only what the visitor already saw.
import { createCipheriv, createDecipheriv, createHmac, randomBytes, timingSafeEqual } from "node:crypto";

const maxAgeMS = 24 * 60 * 60 * 1000;

function mac(secret, purpose, value) {
  return createHmac("sha256", secret).update(`${purpose}\0${value}`).digest();
}

export function newConversation(now = Date.now()) {
  return { v: 1, id: randomBytes(8).toString("hex"), at: now, turns: 0, messages: [] };
}

export function sealState(secret, state) {
  const body = Buffer.from(JSON.stringify(state)).toString("base64url");
  return `${body}.${mac(secret, "state", body).toString("base64url")}`;
}

// openState returns the conversation, or null when it was changed, was signed
// with another secret, or is older than a day.
export function openState(secret, token, now = Date.now()) {
  if (typeof token !== "string") return null;
  const [body, signature, extra] = token.split(".");
  if (!body || !signature || extra !== undefined) return null;
  const got = Buffer.from(signature, "base64url");
  const want = mac(secret, "state", body);
  if (got.length !== want.length || !timingSafeEqual(got, want)) return null;
  const state = JSON.parse(Buffer.from(body, "base64url").toString("utf8"));
  return state.v === 1 && now - state.at < maxAgeMS ? state : null;
}

// sealPending encrypts an answer that waits for the visitor's page. It holds
// tool results and the model's thinking, which the visitor must not read.
export function sealPending(secret, conversation, pending) {
  const iv = randomBytes(12);
  const cipher = createCipheriv("aes-256-gcm", mac(secret, "pending", ""), iv).setAAD(Buffer.from(conversation));
  const body = Buffer.concat([cipher.update(JSON.stringify(pending), "utf8"), cipher.final()]);
  return Buffer.concat([iv, cipher.getAuthTag(), body]).toString("base64url");
}

// openPending reads what sealPending wrote. The state around it is signed, so
// it fails only if this app wrote something else.
export function openPending(secret, conversation, token) {
  const bytes = Buffer.from(token, "base64url");
  const decipher = createDecipheriv("aes-256-gcm", mac(secret, "pending", ""), bytes.subarray(0, 12), { authTagLength: 16 });
  decipher.setAAD(Buffer.from(conversation)).setAuthTag(bytes.subarray(12, 28));
  return JSON.parse(Buffer.concat([decipher.update(bytes.subarray(28)), decipher.final()]).toString("utf8"));
}

// userID names a signed-in user the same way. Their limits follow them from
// one network to another, and they do not share them with an office.
export function userID(secret, id) {
  return `u-${mac(secret, "user", id).toString("hex").slice(0, 32)}`;
}

// visitorID names a visitor by network address without storing the address.
// Clearing cookies does not change it, so the AI gateway's per-user limit
// holds. Visitors behind one address share it. IPv6 counts by /64.
export function visitorID(secret, address) {
  return `v-${mac(secret, "visitor", networkOf(address)).toString("hex").slice(0, 32)}`;
}

export function networkOf(address) {
  const ip = String(address ?? "").toLowerCase();
  if (!ip.includes(":")) return ip;
  if (ip.startsWith("::ffff:") && ip.includes(".")) return ip.slice(7);
  const [head, tail] = ip.split("::");
  const left = head ? head.split(":") : [];
  const right = tail ? tail.split(":") : [];
  const groups = tail === undefined ? left : [...left, ...Array(Math.max(0, 8 - left.length - right.length)).fill("0"), ...right];
  return groups.slice(0, 4).map((g) => g.replace(/^0+(?=.)/, "")).join(":");
}
