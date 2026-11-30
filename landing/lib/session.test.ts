// The site's header (issue #165): with a customer session (the kg_client
// cookie), « Se connecter » becomes the « Mon compte » icon, on every page
// that has the header. The cookie is only read: no call to the hub.
// Run: node --test lib/session.test.ts
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { CLIENT_COOKIE, clientCookieOptions, headerAccount, moveClientSession } from './session.ts';

/** A cookie jar as next/headers' cookies() gives it, with only these cookies. */
const jar = (cookies: Record<string, string>) => ({
  get: (name: string) => (name in cookies ? { name, value: cookies[name] } : undefined),
});

test('with the customer session cookie: the account icon, to /compte, named « Mon compte »', () => {
  assert.equal(CLIENT_COOKIE, 'kg_client');
  assert.deepEqual(headerAccount(jar({ kg_client: 'kgs_abc' })), { signedIn: true, href: '/compte', label: 'Mon compte' });
});

test('without it: « Se connecter », to /compte', () => {
  assert.deepEqual(headerAccount(jar({})), { signedIn: false, href: '/compte', label: 'Se connecter' });
});

test('an empty cookie, or only the back-office’s or the phone’s, is no customer session', () => {
  assert.equal(headerAccount(jar({ kg_client: '' })).signedIn, false);
  assert.equal(headerAccount(jar({ kg_admin_at: 'jwt', kg_admin_rt: 'rt' })).signedIn, false);
  assert.equal(headerAccount(jar({ kg_client_phone: '+221771234567' })).signedIn, false);
});

test('the session cookie reaches every page of the site, not only /compte', () => {
  // Scoped to /compte, the browser would never send it to the home page.
  assert.equal(clientCookieOptions.path, '/');
  assert.equal(clientCookieOptions.httpOnly, true);
  assert.equal(clientCookieOptions.sameSite, 'lax');
});

test('a session opened before, scoped to /compte, moves to / and the old one is erased', () => {
  const [moved, erased] = moveClientSession('kgs_old', false);
  assert.match(moved, /^kg_client=kgs_old; Path=\/; Max-Age=\d+; HttpOnly; SameSite=Lax$/);
  assert.equal(erased, 'kg_client=; Path=/compte; Max-Age=0; HttpOnly; SameSite=Lax');
  const [movedTls, erasedTls] = moveClientSession('kgs_old', true);
  assert.match(movedTls, /; Secure$/);
  assert.match(erasedTls, /; Secure$/);
});

test('a token that is not a plain cookie value is never written into a header', () => {
  assert.deepEqual(moveClientSession('kgs_a;b', false), []);
  assert.deepEqual(moveClientSession('kgs a', false), []);
  assert.deepEqual(moveClientSession('', false), []);
});
