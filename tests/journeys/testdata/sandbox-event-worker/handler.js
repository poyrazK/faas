// Sandbox event subscriber and account webhook receiver for TestSandboxEvents
// (tests/journeys). Zero dependencies. It logs one line per event with the
// path it came by, so the journey can see the same sandbox's events arrive
// from the event bus and from a signed account webhook (CloudEvents format).
// It does not verify signatures: the journey only follows delivery.

export async function handler(event) {
  let envelope = event?.body;
  if (typeof envelope === "string") {
    try {
      envelope = JSON.parse(envelope);
    } catch {
      envelope = null;
    }
  }
  if (!envelope || typeof envelope !== "object" || typeof envelope.type !== "string") {
    return { statusCode: 200, headers: { "content-type": "application/json" }, body: JSON.stringify({ ok: true }) };
  }
  const headers = event?.headers ?? {};
  const signed = headers["x-faas-webhook-signature"] ?? headers["X-Faas-Webhook-Signature"];
  const via = signed ? "webhook" : "bus";
  const data = envelope.data ?? {};
  const label = data.labels?.e2ej ?? "";
  // The bus event's id: the envelope's on the bus, the payload's event_id on
  // a webhook (whose envelope id is the delivery's).
  const eventID = via === "webhook" ? data.event_id ?? "" : envelope.id ?? "";
  console.log(`e2e-sandbox-event via=${via} type=${envelope.type} sandbox=${data.sandbox_id ?? ""} label=${label} event=${eventID}`);
  return { statusCode: 202, headers: { "content-type": "application/json" }, body: JSON.stringify({ accepted: true }) };
}
