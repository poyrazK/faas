import { createHash, timingSafeEqual } from "node:crypto";
import { fileURLToPath } from "node:url";

const uuid = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i;
const fingerprint = /^[a-f0-9]{64}$/;
const hash = (value) => createHash("sha256").update(value).digest();
// Allow the storage API's 4 MiB completion body plus the broker envelope.
const brokerBodyLimit = 4 * 1024 * 1024 + 1024;

export function installBrowserUploads(app, express, env = process.env) {
  const { GREGALE_BROWSER_UPLOAD_TOKEN: token, GREGALE_BROWSER_API_KEY: apiKey,
    GREGALE_BROWSER_APP: slug, GREGALE_BROWSER_BUCKET_ID: bucketID } = env;
  if (![token, apiKey, slug, bucketID].some(Boolean)) return false;
  if (!token || token.length < 32 || !apiKey || !/^[a-z0-9][a-z0-9-]*$/.test(slug || "") ||
      !uuid.test(bucketID || "")) {
    throw new Error("Set GREGALE_BROWSER_UPLOAD_TOKEN (at least 32 characters), GREGALE_BROWSER_API_KEY, GREGALE_BROWSER_APP and GREGALE_BROWSER_BUCKET_ID.");
  }
  const api = new URL(env.GREGALE_BROWSER_API_URL || "https://api.gregale.dev");
  if (api.protocol !== "https:" || api.href !== api.origin + "/") {
    throw new Error("GREGALE_BROWSER_API_URL must be an HTTPS origin.");
  }
  const router = express.Router();
  router.use((_req, res, next) => {
    res.set("Cache-Control", "no-store");
    res.set("Referrer-Policy", "no-referrer");
    res.set("Content-Security-Policy", "default-src 'self'; connect-src 'self' https:; base-uri 'none'; frame-ancestors 'none'");
    next();
  });
  const broker = createBrowserBroker({
    base: api.origin + "/v1/apps/" + slug + "/buckets/" + bucketID + "/multipart-uploads",
    apiKey,
  });
  const tokenHash = hash("Bearer " + token);
  router.post("/api", (req, res, next) => {
    if (!timingSafeEqual(hash(req.get("authorization") || ""), tokenHash)) {
      res.status(401).json({ error: "The upload token is invalid." });
      return;
    }
    next();
  }, express.json({ limit: brokerBodyLimit }), async (req, res) => {
    try {
      res.json(await broker(req.body));
    } catch (err) {
      if (err.retryAfter) res.set("Retry-After", err.retryAfter);
      res.status(err.status || 502).json({ error: err.status ? err.message : "The storage API could not be reached." });
    }
  });
  router.use(express.static(fileURLToPath(new URL("./browser/", import.meta.url))));
  app.use("/browser-upload", router);
  return true;
}

export function createBrowserBroker({ base, apiKey, send = fetch }) {
  async function call(path, method = "GET", payload) {
    const response = await send(base + path, {
      method,
      headers: { Authorization: "Bearer " + apiKey, "Content-Type": "application/json" },
      body: payload === undefined ? undefined : JSON.stringify(payload),
      redirect: "error",
      signal: AbortSignal.timeout(25_000),
    });
    const result = await response.json().catch(() => null);
    if (!response.ok) {
      const reason = typeof result?.code === "string" && /^[a-z0-9_]{1,80}$/.test(result.code)
        ? " (" + result.code + ")" : "";
      throw Object.assign(new Error("The storage API returned " + response.status + reason + "."), {
        status: response.status,
        retryAfter: response.headers.get("Retry-After"),
      });
    }
    if (!result || typeof result !== "object") throw new Error("Invalid storage API response.");
    return result;
  }

  return async function broker(body) {
    if (!body || !fingerprint.test(body.fingerprint || "")) throw invalid();
    const key = "browser/" + body.fingerprint;
    if (body.action === "start") {
      if (!Number.isSafeInteger(body.size) || body.size < 1 ||
          typeof body.contentType !== "string" || body.contentType.length > 128 ||
          !/^[\x20-\x7e]+$/.test(body.contentType)) throw invalid();
      return call("", "POST", { key, size_bytes: body.size, content_type: body.contentType });
    }
    if (!["session", "parts", "sign", "complete"].includes(body.action) || !uuid.test(body.id || "")) throw invalid();
    const path = "/" + body.id;
    const session = await call(path);
    if (session.key !== key) throw Object.assign(new Error("Upload session not found."), { status: 404 });
    if (body.action === "session") return session;
    if (body.action === "parts") {
      if (!Number.isInteger(body.marker) || body.marker < 0 || body.marker > session.part_count) throw invalid();
      return call(path + "/parts?part_number_marker=" + body.marker);
    }
    if (body.action === "sign") {
      if (!Number.isInteger(body.part) || body.part < 1 || body.part > session.part_count) throw invalid();
      return call(path + "/parts/" + body.part + "/signed-url", "POST", { expires_in: 300 });
    }
    if (!Array.isArray(body.parts) || body.parts.length !== session.part_count ||
        body.parts.some((part, index) => part?.part_number !== index + 1 ||
          typeof part.etag !== "string" || part.etag.length < 1 || part.etag.length > 256)) throw invalid();
    return call(path + "/complete", "POST", { parts: body.parts });
  };
}

function invalid() {
  return Object.assign(new Error("Invalid upload request."), { status: 400 });
}
