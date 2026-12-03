// The app's error reports (#175): a blocking failure is cleaned, queued in a
// file, then sent to the hub (POST /diagnostics/v1/reports, #174) without a
// question. The hub, the clock, the file and the journal are fakes.
import { createDiagnostics, REPORT_ONCE_EVERY_MS, type DiagnosticsDeps, type ReportBody } from '../diagnostics/reports';
import { HubError } from '../licensing/api';

const PASSWORD = 'Ma-Box-2026!';
const T0 = Date.parse('2026-12-03T10:00:00Z');

type Fakes = {
  now: number;
  file: string | null;
  sent: ReportBody[];
  /** What the hub answers next: an answer, or an error thrown. */
  answer: () => { id: string; group: string };
  blocked: boolean;
};

function setup(over: Partial<Fakes> = {}) {
  const f: Fakes = {
    now: T0,
    file: null,
    sent: [],
    answer: () => ({ id: `r${f.sent.length}`, group: 'g-reach' }),
    blocked: false,
    ...over,
  };
  const deps: DiagnosticsDeps = {
    now: () => f.now,
    storage: { read: () => f.file, write: (s) => void (f.file = s) },
    send: async (body) => {
      const a = f.answer();
      f.sent.push(body);
      return a;
    },
    installationId: async () => 'install-1234',
    blocked: () => f.blocked,
    environment: () => ({
      app: { version: '0.3.8', build: 38, channel: 'website' },
      device: { platform: 'android', os: '14', manufacturer: 'OPPO', model: 'CPH2307', locale: 'fr-SN' },
    }),
    network: () => 'wifi',
    extras: async () => ({ localNetwork: 'granted' }),
    journal: async () => `2026-12-03T09:59:58.000Z INFO  connexion: essai de https://192.168.1.1\nlogin password=${PASSWORD} for aa:bb:cc:dd:ee:ff`,
  };
  return { f, d: createDiagnostics(deps) };
}

const unreachable = {
  stage: 'reach' as const,
  code: 'BOX_UNREACHABLE',
  message: `Box injoignable (mot de passe ${PASSWORD})`,
  context: { tried: ['https://192.168.1.1', 'http://192.168.1.1'], typed: PASSWORD },
  secrets: [PASSWORD],
};

const offline = () => {
  throw new HubError(0, 'NETWORK', 'Network request failed');
};

test('a failure is queued, then sent with its stage, code, build, phone and journal, never the password', async () => {
  const { f, d } = setup();
  expect(await d.report(unreachable)).toBe('sent');
  expect(f.sent).toHaveLength(1);
  const body = f.sent[0];
  expect(body).toMatchObject({
    installationId: 'install-1234',
    occurredAt: '2026-12-03T10:00:00.000Z',
    stage: 'reach',
    code: 'BOX_UNREACHABLE',
    app: { version: '0.3.8', build: 38, channel: 'website' },
    device: { platform: 'android', os: '14', manufacturer: 'OPPO', model: 'CPH2307', locale: 'fr-SN' },
    context: { network: 'wifi', localNetwork: 'granted', tried: ['https://192.168.1.1', 'http://192.168.1.1'] },
  });
  expect(body.journal).toContain('connexion: essai de https://192.168.1.1');
  expect(body.journal).toContain('AA:BB:CC:xx:xx:xx');
  expect(JSON.stringify(body)).not.toContain(PASSWORD);
  expect(f.file ?? '').not.toContain(PASSWORD);
  // Sent: the queue is empty, the hub's group is kept with its date (#177).
  expect(JSON.parse(f.file!).queue).toEqual([]);
  expect(d.groups()).toEqual([
    { group: 'g-reach', id: 'r0', stage: 'reach', code: 'BOX_UNREACHABLE', build: 38, at: '2026-12-03T10:00:00.000Z' },
  ]);
});

test('without Internet the report stays in the file, and goes at the next flush', async () => {
  const { f, d } = setup({ answer: offline });
  expect(await d.report(unreachable)).toBe('queued');
  expect(f.sent).toHaveLength(0);
  const queued = JSON.parse(f.file!).queue;
  expect(queued).toHaveLength(1);
  expect(f.file).not.toContain(PASSWORD);

  f.answer = () => ({ id: 'r9', group: 'g-reach' });
  await d.flush();
  expect(f.sent.map((b) => b.code)).toEqual(['BOX_UNREACHABLE']);
  expect(JSON.parse(f.file!).queue).toEqual([]);
});

test('the queue survives a restart: a new launch sends what the last one could not', async () => {
  const { f, d } = setup({ answer: offline });
  await d.report(unreachable);
  // The next launch: a fresh module, the same file.
  const next = setup({ file: f.file });
  await next.d.flush();
  expect(next.f.sent.map((b) => b.code)).toEqual(['BOX_UNREACHABLE']);
});

test('the same stage and code go once an hour at most', async () => {
  const { f, d } = setup();
  expect(await d.report(unreachable)).toBe('sent');
  f.now += 10 * 60_000;
  // Already with the team: said again, not sent again.
  expect(await d.report(unreachable)).toBe('sent');
  expect(f.sent).toHaveLength(1);
  // Another code goes.
  expect(await d.report({ ...unreachable, code: 'BOX_NOT_RECOGNISED' })).toBe('sent');
  expect(f.sent).toHaveLength(2);
  f.now = T0 + REPORT_ONCE_EVERY_MS;
  expect(await d.report(unreachable)).toBe('sent');
  expect(f.sent).toHaveLength(3);
});

test('a repeat while the first is still waiting for Internet says it is ready, and queues nothing more', async () => {
  const { f, d } = setup({ answer: offline });
  await d.report(unreachable);
  expect(await d.report(unreachable)).toBe('queued');
  expect(JSON.parse(f.file!).queue).toHaveLength(1);
});

test('the demo and a build without a hub collect nothing', async () => {
  const { f, d } = setup({ blocked: true });
  expect(await d.report(unreachable)).toBeNull();
  await d.flush();
  expect(f.sent).toEqual([]);
  expect(f.file).toBeNull();
});

test('turned off: nothing collected nor kept, and turning it off empties the queue', async () => {
  const { f, d } = setup({ answer: offline });
  expect(d.enabled()).toBe(true);
  await d.report(unreachable);
  expect(JSON.parse(f.file!).queue).toHaveLength(1);

  d.setEnabled(false);
  expect(d.enabled()).toBe(false);
  expect(JSON.parse(f.file!).queue).toEqual([]);
  f.answer = () => ({ id: 'r1', group: 'g' });
  expect(await d.report({ ...unreachable, code: 'OTHER' })).toBeNull();
  await d.flush();
  expect(f.sent).toEqual([]);
  expect(JSON.parse(f.file!).queue).toEqual([]);

  // Remembered across launches, and back on.
  expect(setup({ file: f.file }).d.enabled()).toBe(false);
  d.setEnabled(true);
  expect(await d.report({ ...unreachable, code: 'OTHER' })).toBe('sent');
});

test('a 400 or the installation’s 429 drop the report; the per-address 429 and a 5xx keep it', async () => {
  const cases: [HubError, number][] = [
    [new HubError(400, 'REPORT_INVALID', 'stage'), 0],
    [new HubError(429, 'REPORT_RATE_LIMITED', 'too many'), 0],
    [new HubError(429, 'HTTP_429', 'rate_limit_exceeded'), 1],
    [new HubError(503, 'HTTP_503', 'down'), 1],
  ];
  for (const [err, left] of cases) {
    const { f, d } = setup({
      answer: () => {
        throw err;
      },
    });
    expect(await d.report(unreachable)).toBe(left ? 'queued' : null);
    expect(JSON.parse(f.file!).queue).toHaveLength(left);
  }
});

test('ten reports at most wait: the oldest goes first', async () => {
  const { f, d } = setup({ answer: offline });
  for (let i = 0; i < 12; i++) await d.report({ ...unreachable, code: `CODE_${i}` });
  const codes = JSON.parse(f.file!).queue.map((e: { body: ReportBody }) => e.body.code);
  expect(codes).toEqual(['CODE_2', 'CODE_3', 'CODE_4', 'CODE_5', 'CODE_6', 'CODE_7', 'CODE_8', 'CODE_9', 'CODE_10', 'CODE_11']);
});

test('a code the hub would refuse is made one it takes; the message is cut at 300 characters', async () => {
  const { f, d } = setup();
  await d.report({ stage: 'first_password', code: 'password_rejected', message: 'x'.repeat(500) });
  expect(f.sent[0].code).toBe('PASSWORD_REJECTED');
  expect([...f.sent[0].message]).toHaveLength(300);
  await d.report({ stage: 'setup', code: '', message: '' });
  expect(f.sent[1].code).toBe('UNKNOWN');
});

test('the global handler queues JS_FATAL with the stack before the previous handler, which still runs', () => {
  const { f, d } = setup({ answer: offline });
  const previous = jest.fn();
  let handler: ((e: unknown, fatal?: boolean) => void) | null = null;
  const utils = {
    getGlobalHandler: () => previous,
    setGlobalHandler: (h: (e: unknown, fatal?: boolean) => void) => void (handler = h),
  };
  d.installCrashHandler(utils);
  const boom = new Error(`render failed for ${PASSWORD}`);
  boom.stack = 'Error: render failed\n    at Devices (devices.tsx:12)';
  previous.mockImplementation(() => {
    // The app may die right here: the report is already on disk.
    const queued = JSON.parse(f.file!).queue;
    expect(queued).toHaveLength(1);
    expect(queued[0].body).toMatchObject({ stage: 'crash_js', code: 'JS_FATAL' });
    expect(queued[0].body.context.stack).toContain('at Devices (devices.tsx:12)');
  });
  handler!(boom, true);
  expect(previous).toHaveBeenCalledWith(boom, true);
});

test('a non-fatal error goes to the previous handler only', () => {
  const { f, d } = setup();
  const previous = jest.fn();
  let handler: ((e: unknown, fatal?: boolean) => void) | null = null;
  d.installCrashHandler({ getGlobalHandler: () => previous, setGlobalHandler: (h) => void (handler = h) });
  handler!(new Error('warning'), false);
  expect(previous).toHaveBeenCalledTimes(1);
  expect(f.file).toBeNull();
});
