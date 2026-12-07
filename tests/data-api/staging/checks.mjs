export class CanaryFailure extends Error {
  // cliCode is the stable RFC 7807 code a failed CLI command printed, never
  // its message: evidence keeps codes only.
  constructor(code, cliCode) { super(code); this.code = code; if (cliCode) this.cliCode = cliCode }
}

// problemCode returns the `code` of the last RFC 7807 problem the CLI printed
// with --json, when it is a plain identifier; anything else gives undefined.
export function problemCode(output) {
  for (const line of String(output).trim().split('\n').reverse()) {
    try {
      const code = JSON.parse(line)?.code
      if (typeof code === 'string' && /^[a-z][a-z0-9_]{0,63}$/.test(code)) return code
    } catch {}
  }
  return undefined
}
// inState compares an instance's state as the API spells it ("parked",
// "running", "failed").
export const inState = (instance, state) => String(instance?.state ?? '').toLowerCase() === state

// parkedInstance returns the parked instance of deployment once the app is
// parked, else null. A parked app has no live instance, so the default list
// is empty and the parked row shows only with ?history=true; history alone
// is not enough, since it keeps parked rows from before the app last woke.
export async function parkedInstance(request, slug, deployment, init = {}) {
  const live = await request(`/v1/apps/${slug}/instances`, init)
  if (!Array.isArray(live) || live.length > 0) return null
  const history = await request(`/v1/apps/${slug}/instances?history=true`, init)
  return (Array.isArray(history) ? history : []).find(x => inState(x, 'parked') && x.deployment_id === deployment) ?? null
}

export const requireValue = (condition, code) => { if (!condition) throw new CanaryFailure(code) }
