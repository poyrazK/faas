/** A browser session's recording (ADR-20261201081510). */
export type GregaleBrowserRecording = {
  sandboxId: string;
  state: 'recording' | 'finished';
  /** It reached its size and kept only its timeline after that. */
  truncated: boolean;
  bytes: number;
  frames: number;
  durationMs: number;
  startedAt: string;
  endedAt?: string;
  expiresAt?: string;
  /** The replay page, relative to the API base. */
  playerUrl: string;
  segments: { n: number; startMs: number; endMs: number; frames: number; bytes: number; url: string }[];
};

/** One recording timeline event: t is milliseconds since it started. */
export type GregaleRecordingEvent = {
  t: number;
  type: string;
  fields?: Record<string, unknown>;
  action?: { seq: number; kind: string; state: string; exit_code?: number; result_url: string };
};

export type BrowserRecordingView = {
  sandbox_id: string;
  state: 'recording' | 'finished';
  truncated: boolean;
  bytes: number;
  frames: number;
  duration_ms: number;
  started_at: string;
  ended_at?: string;
  expires_at?: string;
  player_url: string;
  segments?: { n: number; start_ms: number; end_ms: number; frames: number; bytes: number; url: string }[];
};

export function browserRecording(v: BrowserRecordingView): GregaleBrowserRecording {
  return {
    sandboxId: v.sandbox_id,
    state: v.state,
    truncated: v.truncated,
    bytes: v.bytes,
    frames: v.frames,
    durationMs: v.duration_ms,
    startedAt: v.started_at,
    ...(v.ended_at ? { endedAt: v.ended_at } : {}),
    ...(v.expires_at ? { expiresAt: v.expires_at } : {}),
    playerUrl: v.player_url,
    segments: (v.segments ?? []).map((s) => ({ n: s.n, startMs: s.start_ms, endMs: s.end_ms, frames: s.frames, bytes: s.bytes, url: s.url })),
  };
}
