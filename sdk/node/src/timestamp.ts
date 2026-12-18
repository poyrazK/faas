/** Parse RFC3339 without discarding sub-millisecond observation ordering. */
export function timestamp(raw: unknown): bigint | undefined {
  if (typeof raw !== 'string') return undefined;
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|([+-])(\d{2}):(\d{2}))$/.exec(raw);
  if (!m) return undefined;
  const base = Date.parse(`${m[1]}T${m[2]}.000Z`);
  if (!Number.isFinite(base) || new Date(base).toISOString() !== `${m[1]}T${m[2]}.000Z`) return undefined;
  const hours = Number(m[6] ?? 0), minutes = Number(m[7] ?? 0);
  if (hours > 23 || minutes > 59) return undefined;
  const offset = (hours * 60 + minutes) * 60_000 * (m[5] === '-' ? -1 : 1);
  return BigInt(base - offset) * 1_000_000n + BigInt((m[3] ?? '').padEnd(9, '0'));
}
