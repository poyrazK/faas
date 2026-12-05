import { readFile } from "node:fs/promises";
import { createServer } from "node:http";

const mode = (await readFile(new URL("./output-mode", import.meta.url), "utf8")).trim();
const receiptURL = "http://api.svc.gregale/v1/events:publish";

createServer(async (request, response) => {
  if (request.method !== "POST") {
    response.writeHead(200).end("ready");
    return;
  }
  try {
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const { data } = JSON.parse(Buffer.concat(chunks).toString());
    const invocation = request.headers["x-faas-invocation-id"];
    const attempt = Number(request.headers["x-faas-invocation-attempt"]);
    if (!invocation || !Number.isInteger(attempt) || attempt < 1) {
      response.writeHead(400).end("fixture invocation headers required");
      return;
    }
    const stableID = `recorded-${data.invoice_id}`;
    const capture = await fetch(receiptURL, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Gregale-Fixture-Invocation-Id": invocation,
      },
      body: JSON.stringify({
        id: mode === "distinct" ? `${stableID}-${attempt}` : stableID,
        source: "invoice-retry-drill",
        type: "invoice.recorded",
        data: { invoice_id: data.invoice_id },
      }),
    });
    if (capture.status !== 202 || capture.headers.get("X-Gregale-Rehearsal") !== "captured") {
      response.writeHead(502).end("capture did not accept the output");
      return;
    }
    await capture.json();
    if (attempt === 1) {
      response.writeHead(500).end("retry after publishing");
      return;
    }
    response.writeHead(200, { "Content-Type": "application/json" }).end('{"recorded":true}');
  } catch (error) {
    response.writeHead(500).end(error.message);
  }
}).listen(Number(process.env.PORT || 8080), "0.0.0.0");
