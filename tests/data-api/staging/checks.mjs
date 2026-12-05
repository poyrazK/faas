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
export const requireValue = (condition, code) => { if (!condition) throw new CanaryFailure(code) }
