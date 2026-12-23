// Cohort event subscriber for TestFlagsCustomerTargeting (tests/journeys).
// Zero dependencies. It logs one line per cohort event so the journey can see
// which customer entered or left which cohort.

export async function handler(event) {
  let envelope = event?.body;
  if (typeof envelope === "string") {
    try {
      envelope = JSON.parse(envelope);
    } catch {
      envelope = null;
    }
  }
  if (envelope && typeof envelope === "object" && typeof envelope.type === "string") {
    const data = envelope.data ?? {};
    console.log(`e2e-cohort-event type=${envelope.type} cohort=${data.cohort_id ?? ""} key=${data.cohort ?? ""} tenant=${data.tenant_id ?? ""}`);
  }
  return { statusCode: 200, headers: { "content-type": "application/json" }, body: JSON.stringify({ ok: true }) };
}
