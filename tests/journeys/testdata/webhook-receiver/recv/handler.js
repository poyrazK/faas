// Inbound webhook receiver for TestInboundWebhookProviders (tests/journeys).
//
// Zero dependencies. Each verified delivery arrives as a POST to /hooks with
// Gregale's metadata headers; the handler logs one line naming the provider
// and the delivery id (the provider's own delivery id for GitHub and Shopify,
// whose event id is derived from the body; the event id otherwise), so the
// journey can see the delivery reached application code exactly once.
export default {
  async fetch(request) {
    const url = new URL(request.url);
    if (request.method === "POST" && url.pathname === "/hooks") {
      const h = request.headers;
      const body = await request.text();
      console.log(
        `e2e-webhook source=${h.get("x-faas-invocation-source") || ""} provider=${h.get("x-gregale-webhook-provider") || ""} ` +
          `delivery=${h.get("x-gregale-webhook-delivery-id") || h.get("x-gregale-webhook-event-id") || ""} bytes=${body.length}`,
      );
      return Response.json({ received: true });
    }
    return Response.json({ probe: "gregale-e2e-webhook-receiver" });
  },
};
