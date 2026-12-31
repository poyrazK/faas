// Who the page's visitor is: a random anonymous identifier kept on the
// device, and the user it was identified as.

const STORE = 'gregale_analytics';
const COOKIE_SECONDS = 365 * 24 * 60 * 60;

export interface Saved {
  anonymous: string;
  user?: string;
}

export interface Identity {
  /** The identifier events carry: the user when known, else the anonymous one. */
  subject(): string;
  user(): string | undefined;
  /** What is kept, to carry over to another openIdentity. */
  saved(): Saved;
  /** Records the user and returns the anonymous identifier to link to them. */
  identify(user: string): string;
  reset(): void;
}

// openIdentity reads who the visitor is. from is the identity to go on with
// when the device holds none, for a page that starts storing it later.
export function openIdentity(persist: boolean, from?: Saved): Identity {
  let saved = (persist && !from?.user && read()) || from || { anonymous: newID() };
  const save = () => { if (persist) write(saved); };
  // Another tab may have signed the user in or out since the last call.
  const current = () => (saved = (persist && read()) || saved);
  save();
  return {
    subject: () => current().user ?? saved.anonymous,
    user: () => current().user,
    saved: () => ({ ...current() }),
    identify(user) {
      current();
      // Another user on the same device without a reset() in between: an
      // anonymous identifier belongs to one user, so start a new one.
      if (saved.user !== undefined && saved.user !== user) saved = { anonymous: newID() };
      saved.user = user;
      save();
      return saved.anonymous;
    },
    reset() {
      saved = { anonymous: newID() };
      save();
    },
  };
}

function newID(): string {
  // randomUUID exists only on secure origins; getRandomValues everywhere.
  const raw = crypto.getRandomValues(new Uint8Array(16));
  return `anon_${Array.from(raw, (b) => b.toString(16).padStart(2, '0')).join('')}`;
}

function parse(text: string | null | undefined): Saved | undefined {
  try {
    const v = JSON.parse(text ?? '');
    if (typeof v?.anonymous !== 'string' || !v.anonymous.startsWith('anon_')) return undefined;
    return { anonymous: v.anonymous, ...(typeof v.user === 'string' ? { user: v.user } : {}) };
  } catch {
    return undefined;
  }
}

function read(): Saved | undefined {
  try {
    const found = parse(localStorage.getItem(STORE));
    if (found) return found;
  } catch { /* storage is blocked: try the cookie */ }
  try {
    const cookie = document.cookie.split('; ').find((c) => c.startsWith(`${STORE}=`));
    return cookie ? parse(decodeURIComponent(cookie.slice(STORE.length + 1))) : undefined;
  } catch {
    return undefined;
  }
}

function write(saved: Saved): void {
  const text = JSON.stringify(saved);
  try {
    localStorage.setItem(STORE, text);
    return;
  } catch { /* storage is blocked or full: use a cookie */ }
  try {
    localStorage.removeItem(STORE); // an old value would hide the cookie
  } catch { /* blocked */ }
  try {
    const secure = location.protocol === 'https:' ? '; Secure' : '';
    document.cookie = `${STORE}=${encodeURIComponent(text)}; Path=/; Max-Age=${COOKIE_SECONDS}; SameSite=Lax${secure}`;
  } catch { /* no cookies either: the identifier lasts as long as the page */ }
}
