// The agent in Discord: people write /ask and the answer appears below. Each
// /ask stands alone; Discord sends a command without the messages around it.
//
// Set up by `gregale agent connect discord`, which stores DISCORD_PUBLIC_KEY.
// That key only checks requests. The bot's token is not needed here.
import { createPublicKey, verify } from "node:crypto";
import { split } from "./answer.js";
import { deliver, json, parseJSON, readBody } from "./http.js";
import { userID } from "./state.js";

const api = "https://discord.com/api/v10";
const maxSkewSeconds = 300;
const messageChars = 2_000;
const note = `This question was asked with a command in Discord, not in the chat on our website. The person cannot answer you, so do not ask a question back. Write plain text without Markdown, and write a link as its plain address.`;

export function createDiscord({ publicKey, secret, answer, hand, fetch = globalThis.fetch, now = Date.now }) {
  const key = publicKey ? readKey(publicKey) : null;

  function signed(req, body) {
    const at = req.headers["x-signature-timestamp"];
    if (!(Math.abs(now() / 1000 - Number(at)) < maxSkewSeconds)) return false;
    const signature = Buffer.from(String(req.headers["x-signature-ed25519"] ?? ""), "hex");
    return signature.length === 64 && verify(null, Buffer.from(at + body), key, signature);
  }

  // interactions serves POST /discord/interactions.
  async function interactions(req, res) {
    const raw = await readBody(req);
    if (!key) return json(res, 503, { code: "not_connected", message: "Run gregale agent connect discord." });
    // Discord tests this with bad signatures before it accepts the address.
    if (!signed(req, raw)) return json(res, 401, { code: "bad_signature", message: "This request is not signed by Discord." });
    const body = parseJSON(raw);
    if (body.type === 1) return json(res, 200, { type: 1 });
    const text = body.data?.options?.find((option) => option.name === "question")?.value;
    if (body.type !== 2 || typeof text !== "string") return json(res, 400, { code: "unknown_command", message: "Unknown command." });
    json(res, 200, { type: 5 }); // "is thinking..."
    await hand(req, { kind: "discord", app: body.application_id, token: body.token, user: (body.member?.user ?? body.user)?.id, text });
  }

  // reply answers one command. Its token works for 15 minutes.
  async function reply({ app, token, user, text }) {
    const send = async (method, path, content) => {
      const res = await deliver(fetch, `${api}/webhooks/${encodeURIComponent(app)}/${encodeURIComponent(token)}${path}`, {
        method,
        headers: { "content-type": "application/json", "user-agent": "DiscordBot (https://gregale.dev, 1)" },
        // Whatever the model wrote, the answer notifies nobody.
        body: JSON.stringify({ content, allowed_mentions: { parse: [] }, flags: 4 }), // 4: no link previews
      }, { repeatable: method === "PATCH" });
      if (!res.ok) throw new Error(`Discord answered ${res.status}`);
    };
    const reply = await answer({ message: text.trim(), who: userID(secret, `discord:${user}`), surface: "discord", note });
    const question = text.trim().replace(/\s+/g, " ");
    const [first, ...more] = split(`> ${question.length > 200 ? `${question.slice(0, 200)}…` : question}\n${reply}`, messageChars);
    const update = (text) => send("PATCH", "/messages/@original", text);
    let shown = false;
    try {
      await update(first);
      shown = true;
      for (const part of more) await send("POST", "", part);
    } catch (err) {
      // Nobody should wait for the rest, or take half an answer for a whole one.
      await (shown ? send("POST", "", "The rest of my answer did not arrive. Please ask again.") : update("I couldn't post my answer. Please ask again.")).catch(() => {});
      throw err;
    }
  }

  return { interactions, reply };
}

function readKey(hex) {
  if (!/^[0-9a-f]{64}$/i.test(hex)) throw new Error("DISCORD_PUBLIC_KEY must be 64 hexadecimal characters");
  // The fixed bytes say "an Ed25519 key follows" (RFC 8410).
  return createPublicKey({ key: Buffer.from(`302a300506032b6570032100${hex}`, "hex"), format: "der", type: "spki" });
}
