// What leaves the phone in an error report (#175) is cleaned first: the
// password the household typed, wherever it appears; the device part of a
// MAC (its maker stays); a phone number (its country code and last two
// digits stay); and the value of password=, token=, "pwd": "…", Bearer….
import { scrub } from '../diagnostics/scrub';

test('the password passed as a secret is removed everywhere, raw, JSON-escaped and URL-encoded', () => {
  const secret = 'Ab"c d&9';
  const text = [
    `login with Ab"c d&9 refused`,
    `body {"user":"user","x":"Ab\\"c d&9"}`,
    `query x=${encodeURIComponent(secret)}`,
  ].join('\n');
  const out = scrub(text, [secret]);
  expect(out).not.toContain(secret);
  expect(out).not.toContain('Ab\\"c d&9');
  expect(out).not.toContain(encodeURIComponent(secret));
  expect(out).toContain('login with *** refused');
});

test('an empty secret changes nothing', () => {
  expect(scrub('nothing here', ['', '   '.trim()])).toBe('nothing here');
});

test('a MAC keeps its first three bytes', () => {
  expect(scrub('device aa:bb:cc:dd:ee:ff joined, then 11-22-33-44-55-66', [])).toBe(
    'device AA:BB:CC:xx:xx:xx joined, then 11-22-33-xx-xx-xx',
  );
});

test('a phone number keeps its country code and last two digits', () => {
  expect(scrub('owner +221 77 123 45 67 asked', [])).toBe('owner +221••••67 asked');
  expect(scrub('call 771234567 now', [])).toBe('call +221••••67 now');
  expect(scrub('or 00221 76 123 45 89', [])).toBe('or +221••••89');
});

test('secret values are masked: assignments, JSON keys and bearer tokens', () => {
  expect(scrub('password=hunter2&user=admin', [])).toBe('password=***&user=admin');
  expect(scrub('newPassword = "x y" pwd=abc', [])).toBe('newPassword = *** pwd=***');
  expect(scrub('{"password": "s3cret", "user": "user"}', [])).toBe('{"password": "***", "user": "user"}');
  expect(scrub('Authorization: Bearer kgs_abcdef.123', [])).toBe('Authorization: Bearer ***');
  expect(scrub('access_token=zzz', [])).toBe('access_token=***');
});

test('an address, a duration and a status are left alone', () => {
  const line = '2026-12-03T10:15:00.000Z INFO  HTTP GET https://192.168.1.1/api/devices -> 502 (3012ms)';
  expect(scrub(line, [])).toBe(line);
});
