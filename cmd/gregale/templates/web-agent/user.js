// Signed-in visitors. Your site's backend signs a short JWT (HS256) with
// AGENT_USER_SECRET, and the page hands it to the chat (README.md). Without a
// token a visitor is anonymous.
import { createHmac, timingSafeEqual } from "node:crypto";

const skewSeconds = 30;
const maxLifeSeconds = 24 * 60 * 60;

export class UserTokenError extends Error {}

const decode = (part) => JSON.parse(Buffer.from(part, "base64url").toString("utf8"));

// readUser returns the user a token names, or throws a UserTokenError whose
// message is for your log.
export function readUser(secret, token, now = Date.now()) {
  if (!secret) throw new UserTokenError("a page sent a user token, but AGENT_USER_SECRET is not set");
  const parts = typeof token === "string" ? token.split(".") : [];
  if (parts.length !== 3) throw new UserTokenError("the user token is not a JWT");
  const got = Buffer.from(parts[2], "base64url");
  const want = createHmac("sha256", secret).update(`${parts[0]}.${parts[1]}`).digest();
  if (got.length !== want.length || !timingSafeEqual(got, want)) throw new UserTokenError("the user token is not signed with AGENT_USER_SECRET");
  let header, claims;
  try {
    [header, claims] = [decode(parts[0]), decode(parts[1])];
  } catch {
    throw new UserTokenError("the user token is not a JWT");
  }
  if (header?.alg !== "HS256") throw new UserTokenError("the user token must use HS256");
  if (typeof claims?.sub !== "string" || !claims.sub || claims.sub.length > 200) throw new UserTokenError("the user token needs sub, your ID for the user, as text");
  const seconds = now / 1000;
  if (!Number.isFinite(claims.exp)) throw new UserTokenError("the user token needs exp");
  if (claims.exp + skewSeconds < seconds) throw new UserTokenError("the user token has expired");
  if (claims.exp - skewSeconds > seconds + maxLifeSeconds) throw new UserTokenError("the user token must expire within a day");
  return { id: claims.sub, name: typeof claims.name === "string" ? claims.name.slice(0, 100) : "", claims };
}
