// The back-office session: the hub's access and refresh tokens, in httpOnly
// cookies scoped to /admin. Page scripts never see them; only the Next
// server reads them to call the hub.

export const ACCESS_COOKIE = 'kg_admin_at';
export const REFRESH_COOKIE = 'kg_admin_rt';

export const cookieOptions = {
  httpOnly: true,
  secure: process.env.NODE_ENV === 'production',
  sameSite: 'strict' as const,
  path: '/admin',
};

/** The refresh token lives as long as the hub keeps it (30 days by default). */
export const REFRESH_MAX_AGE = 30 * 24 * 3600;

/** The hub, as the Next server reaches it (runtime env, not baked in the build). */
export function hubURL(): string {
  const raw = process.env.KERGUI_HUB_URL || process.env.NEXT_PUBLIC_HUB_URL || 'http://localhost:8090';
  return raw.replace(/\/+$/, '');
}

/** Seconds until the JWT expires (negative when it has), or null if unreadable. */
export function secondsLeft(jwt: string | undefined): number | null {
  if (!jwt) return null;
  const part = jwt.split('.')[1];
  if (!part) return null;
  try {
    const json = JSON.parse(Buffer.from(part.replace(/-/g, '+').replace(/_/g, '/'), 'base64').toString('utf8'));
    return typeof json.exp === 'number' ? json.exp - Math.floor(Date.now() / 1000) : null;
  } catch {
    return null;
  }
}

// The customer area's session (/compte): the hub's kgs_ licensing token
// (signed in with a WhatsApp code), in an httpOnly cookie. It lasts as long as
// the hub keeps it (a year); there is no refresh. Scoped to the whole site
// (issue #165): the header of every page shows « Mon compte » when it is there.
// Only the Next server reads it; only /compte calls the hub with it.
export const CLIENT_COOKIE = 'kg_client';
/** The signed-in number, for display only (never trusted for access). Stays scoped to /compte. */
export const CLIENT_PHONE_COOKIE = 'kg_client_phone';
/** Where the session cookie was scoped before issue #165. */
export const CLIENT_LEGACY_PATH = '/compte';
/** The hub keeps a customer session a year. */
export const CLIENT_MAX_AGE = 365 * 24 * 3600;

export const clientCookieOptions = {
  httpOnly: true,
  secure: process.env.NODE_ENV === 'production',
  sameSite: 'lax' as const, // lax: NabooPay sends the payer back with a top-level GET
  path: '/',
};

export const clientPhoneCookieOptions = { ...clientCookieOptions, path: CLIENT_LEGACY_PATH };

/** What the site's header shows: the account icon with a customer session, « Se connecter » without. */
export type HeaderAccount = { signedIn: boolean; href: '/compte'; label: 'Mon compte' | 'Se connecter' };

/**
 * Reads the session cookie only, never the hub: a session the hub has ended
 * still shows the icon, and /compte then sends to the sign-in page.
 */
export function headerAccount(jar: { get(name: string): { value: string } | undefined }): HeaderAccount {
  return jar.get(CLIENT_COOKIE)?.value
    ? { signedIn: true, href: '/compte', label: 'Mon compte' }
    : { signedIn: false, href: '/compte', label: 'Se connecter' };
}

/**
 * The Set-Cookie headers that move a session opened before issue #165 (its
 * cookie scoped to /compte) to the whole site, and erase the old one. Both
 * carry the same name, so the proxy writes them as raw headers (Next's cookie
 * API keeps one cookie per name). Nothing for a value that is not a plain token.
 */
export function moveClientSession(token: string, secure: boolean): string[] {
  if (!/^[A-Za-z0-9_\-.~]+$/.test(token)) return [];
  const tail = `HttpOnly; SameSite=Lax${secure ? '; Secure' : ''}`;
  return [
    `${CLIENT_COOKIE}=${token}; Path=/; Max-Age=${CLIENT_MAX_AGE}; ${tail}`,
    `${CLIENT_COOKIE}=; Path=${CLIENT_LEGACY_PATH}; Max-Age=0; ${tail}`,
  ];
}
