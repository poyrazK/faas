// Private helper for a server running behind the verified Gregale relay.
// Never send an operator token or a provider key to these endpoints.
const id = (value) => {
  if (!/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(value)) throw new Error("Expected a UUID")
  return value
}

export function taskCanary(rollout, task, {url = process.env.GREGALE_OUTBOUND_URL, send = fetch} = {}) {
  if (!url) throw new Error("Missing Gregale relay URL")
  const base = url.replace(/\/+$/, "") + "/ai-rollouts/" + id(rollout) + "/tasks/" + id(task)
  async function request(suffix, method, body) {
    const res = await send(base + suffix, {
      method, redirect: "error", headers: {"Content-Type": "application/json"},
      body: body === undefined ? undefined : JSON.stringify(body)
    })
    if (!res.ok) throw new Error("Task canary returned HTTP " + res.status)
    return res.status === 204 ? undefined : res.json()
  }
  return {
    receipt: () => request("", "GET"),
    enroll: () => request("", "PUT"),
    call: (variables) => request("/call", "POST", {variables}),
    outcome: (event, passed) => request("/outcome", "PUT", {
      event_id: id(event),
      ...(passed === null ? {status:"failed"} : {status:"completed", quality_passed:passed})
    })
  }
}
