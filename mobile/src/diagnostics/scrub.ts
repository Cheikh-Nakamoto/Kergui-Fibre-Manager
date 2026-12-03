// What an error report (#175) must never carry, removed on the phone before
// the report is even written to the queue: the password the household
// typed, the device part of a MAC address, a phone number, and the value of
// anything named like a secret. The hub scrubs again on receipt
// (internal/hub/diagnostics/scrub.go); these patterns are the same, so a
// text the app cleaned comes out of the hub unchanged.

const MASK = '***';

/** password, pwd, pass, token or secret, alone or ending a longer name (newPassword, access_token). */
const SECRET_NAME = '[a-z0-9_]*(?:password|passwd|pwd|pass|token|secret)';

const SECRET_ASSIGNMENT = new RegExp(`\\b(${SECRET_NAME})(\\s*=\\s*)("[^"]*"|'[^']*'|[^\\s&,;"']+)`, 'gi');
const SECRET_JSON = new RegExp(`("${SECRET_NAME}"\\s*:\\s*)"(?:[^"\\\\]|\\\\.)*"`, 'gi');
const SECRET_ESCAPED_JSON = new RegExp(`(\\\\"${SECRET_NAME}\\\\"\\s*:\\s*)\\\\"(?:[^"\\\\]|\\\\[^"])*\\\\"`, 'gi');
const BEARER = /\b(Bearer\s+)[A-Za-z0-9._~+/=-]+/gi;
/** A context key whose whole value is a secret. */
const SECRET_KEY = new RegExp(`^${SECRET_NAME}$`, 'i');

const MAC_COLONS = /\b([0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}):[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\b/g;
const MAC_DASHES = /\b([0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2})-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}-[0-9A-Fa-f]{2}\b/g;

/** An international number: a plus and 8 to 15 digits, with spaces, dots or dashes. */
const PHONE_E164 = /\+[1-9](?:[ .-]?[0-9]){7,14}/g;
/** A Senegalese number: nine digits (70, 75 to 78, 33), with or without 221 / 00221. */
const PHONE_SENEGAL = /\b(?:00221[ .-]?|221[ .-]?)?(?:7[05678]|33)(?:[ .-]?[0-9]){7}\b/g;

/** +221••••67: the country code and the last two digits, as the hub masks a number. */
function maskPhone(m: string): string {
  let digits = m.replace(/[^0-9]/g, '');
  if (digits.startsWith('00')) digits = digits.slice(2);
  if (!m.startsWith('+') && digits.length === 9) digits = `221${digits}`;
  const s = `+${digits}`;
  return s.length < 6 ? '••••' : `${s.slice(0, 4)}••••${s.slice(-2)}`;
}

/** Every way a typed secret may be written in a line: as is, JSON-escaped, URL-encoded. */
function forms(secret: string): string[] {
  const out = new Set([secret, JSON.stringify(secret).slice(1, -1)]);
  try {
    out.add(encodeURIComponent(secret));
  } catch {
    // A lone surrogate cannot be encoded: it cannot be in a URL either.
  }
  // Longest first: a shorter form inside a longer one is not left half done.
  return [...out].sort((a, b) => b.length - a.length);
}

/**
 * The text without the given secrets (the password typed on the screen),
 * full MACs, phone numbers, or secret values. Scrubbing twice changes
 * nothing more.
 */
export function scrub(text: string, secrets: readonly string[] = []): string {
  if (!text) return text;
  let s = text;
  for (const secret of secrets) {
    if (!secret) continue;
    for (const f of forms(secret)) s = s.split(f).join(MASK);
  }
  s = s.replace(SECRET_ASSIGNMENT, `$1$2${MASK}`);
  s = s.replace(SECRET_JSON, `$1"${MASK}"`);
  s = s.replace(SECRET_ESCAPED_JSON, `$1\\"${MASK}\\"`);
  s = s.replace(BEARER, `$1${MASK}`);
  s = s.replace(MAC_COLONS, (m) => `${m.slice(0, 8).toUpperCase()}:xx:xx:xx`);
  s = s.replace(MAC_DASHES, (m) => `${m.slice(0, 8).toUpperCase()}-xx-xx-xx`);
  s = s.replace(PHONE_E164, maskPhone);
  s = s.replace(PHONE_SENEGAL, maskPhone);
  return s;
}

/** JSON-like context, scrubbed: every text and key, and the whole value of a secret's key. */
export function scrubValue(v: unknown, secrets: readonly string[] = []): unknown {
  if (typeof v === 'string') return scrub(v, secrets);
  if (Array.isArray(v)) return v.map((x) => scrubValue(x, secrets));
  if (v && typeof v === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, val] of Object.entries(v)) {
      const key = scrub(k, secrets);
      out[key] = SECRET_KEY.test(k) && (typeof val === 'string' || typeof val === 'number') ? MASK : scrubValue(val, secrets);
    }
    return out;
  }
  return v;
}
