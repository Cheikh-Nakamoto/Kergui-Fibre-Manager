/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The app's long poll on a command (#153): once the hub has queued a
// command, the app asks GET router/commands/{id}?wait=25 and the hub holds
// the request until the relay's result is in. One request per command
// instead of one every 1.5 s. A hub older than #153 ignores wait and answers
// at once without `waited`: the app then polls every 1.5 s, as before.
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../licensing/household', () => ({
  withHousehold: (run: (tok: string, id: string) => Promise<unknown>) => run('tok', 'T1'),
}));
const mockHub = {
  relayStatus: jest.fn(),
  deviceCommand: jest.fn(),
  command: jest.fn(),
  routerCommand: jest.fn(),
};
jest.mock('../licensing/hub', () => ({
  get hub() {
    return mockHub;
  },
}));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test' } }));

import KerguiCore from '../../modules/kergui-core';
import { RemoteCommandError } from '../core/remote';
import { forgetReadLots, LONG_POLL_S, remoteSetBlocked, remoteSSIDs, remoteUsage, type RemoteHousehold } from '../features/remote';
import { createHubClient, HubError } from '../licensing/api';

const core = KerguiCore as unknown as Record<'signDeviceCommand' | 'signRemoteRequest' | 'verifyCommandResult', jest.Mock>;
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const HOUSEHOLD: RemoteHousehold = { tenantId: 'T1', bundle: BUNDLE, relays: [{ agentId: 'A1', kind: 'pc' }] };
const MAC = 'ac:bb:cc:00:00:22';
const T0 = Date.parse('2026-11-30T10:00:00Z');
const EXPIRES = '2026-11-30T10:01:00Z';
const RESULT = { payload: 'cg==', sig: 'cw==' };

let sleep: jest.Mock;
const opts = (extra: Record<string, unknown> = {}) => ({ boxId: 'ZTEG00000001', now: () => T0, sleep, ...extra });

beforeEach(() => {
  forgetReadLots();
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['signDeviceCommand', 'signRemoteRequest', 'verifyCommandResult'] as const) core[k].mockReset();
  sleep = jest.fn(async () => undefined);
  mockHub.relayStatus.mockResolvedValue({ state: 'active', agentId: 'A1', lastSeenAt: '2026-11-30T09:59:58Z', ageSeconds: 2 });
  core.signDeviceCommand.mockResolvedValue(JSON.stringify({ payload: 'Q01E', sig: 'U0lH', cmdId: 'c1', mac: MAC, expiresAt: EXPIRES }));
  core.signRemoteRequest.mockImplementation(async (_t: string, _b: string, method: string, path: string, body: string) =>
    JSON.stringify({ payload: 'UA==', sig: 'Uw==', body: body ? Buffer.from(body).toString('base64') : '', cmdId: `c:${path}`, method, path, expiresAt: EXPIRES }),
  );
  core.verifyCommandResult.mockImplementation(async (_t: string, cmdId: string) => {
    if (cmdId === 'c:/api/batch') {
      return JSON.stringify({
        agentId: 'A1',
        status: 200,
        executedAt: '2026-11-30T10:00:04Z',
        reads: [
          { path: '/api/usage', status: 200, body: [] },
          { path: '/api/wifi/ssids', status: 200, body: [] },
        ],
      });
    }
    return JSON.stringify({ agentId: 'A1', status: 200, body: { status: 'blocked' }, executedAt: '2026-11-30T10:00:04Z' });
  });
  // Nobody answered within the POST's own wait.
  mockHub.deviceCommand.mockResolvedValue({ commandId: 'c1', status: 'queued' });
  mockHub.routerCommand.mockResolvedValue({ commandId: 'c:/api/batch', status: 'queued' });
});

describe('a hub that long-polls', () => {
  test('one request per command: it waits for the relay, the app does not sleep', async () => {
    mockHub.command.mockResolvedValue({ commandId: 'c1', status: 'done', result: RESULT, waited: true });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.command).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', 'c1', { waitS: LONG_POLL_S });
    expect(LONG_POLL_S).toBe(25);
    expect(sleep).not.toHaveBeenCalled();
  });

  test('a wait that runs out is asked again at once, never polled', async () => {
    mockHub.command
      .mockResolvedValueOnce({ commandId: 'c1', status: 'delivered', waited: true })
      .mockResolvedValueOnce({ commandId: 'c1', status: 'done', result: RESULT, waited: true });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.command).toHaveBeenCalledTimes(2);
    expect(mockHub.command.mock.calls.every((c) => c[3]?.waitS === LONG_POLL_S)).toBe(true);
    expect(sleep).not.toHaveBeenCalled();
  });

  test('the wait never outlasts the command', async () => {
    mockHub.command.mockResolvedValue({ commandId: 'c1', status: 'done', result: RESULT, waited: true });
    // 7 s left before the signed command expires.
    await remoteSetBlocked(HOUSEHOLD, MAC, true, opts({ now: () => Date.parse(EXPIRES) - 7_000 }));
    expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', 'c1', { waitS: 7 });
  });

  test('past its expiry on the phone’s clock, the command is given up', async () => {
    let t = T0;
    mockHub.command.mockResolvedValue({ commandId: 'c1', status: 'queued', waited: true });
    const e = await remoteSetBlocked(HOUSEHOLD, MAC, true, opts({ now: () => (t += 25_000) })).catch((x: unknown) => x);
    expect((e as RemoteCommandError).reason).toBe('expired');
    expect(mockHub.command.mock.calls.length).toBeLessThanOrEqual(3);
  });

  test('a lot of reads is followed by the same long poll', async () => {
    mockHub.command.mockResolvedValue({ commandId: 'c:/api/batch', status: 'done', result: RESULT, waited: true });
    await Promise.all([remoteUsage(HOUSEHOLD, opts()), remoteSSIDs(HOUSEHOLD, opts())]);
    expect(mockHub.routerCommand).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', 'c:/api/batch', { waitS: LONG_POLL_S });
    expect(sleep).not.toHaveBeenCalled();
  });
});

describe('an older hub, or a proxy that cuts the wait', () => {
  test('a hub that does not say it waited is polled every 1.5 s, without wait', async () => {
    mockHub.command
      .mockResolvedValueOnce({ commandId: 'c1', status: 'queued' })
      .mockResolvedValueOnce({ commandId: 'c1', status: 'delivered' })
      .mockResolvedValueOnce({ commandId: 'c1', status: 'done', result: RESULT });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.command).toHaveBeenCalledTimes(3);
    // Asked to wait once; ignored, so the next ones are plain polls.
    expect(mockHub.command.mock.calls.map((c) => c[3])).toEqual([{ waitS: LONG_POLL_S }, undefined, undefined]);
    expect(sleep.mock.calls).toEqual([[1500], [1500]]);
  });

  test('a gateway that cuts the long poll: polled instead', async () => {
    mockHub.command
      .mockRejectedValueOnce(new HubError(504, 'HTTP_504', 'HTTP 504'))
      .mockResolvedValueOnce({ commandId: 'c1', status: 'done', result: RESULT });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.command.mock.calls.map((c) => c[3])).toEqual([{ waitS: LONG_POLL_S }, undefined]);
    expect(sleep.mock.calls).toEqual([[1500]]);
  });

  test('any other refusal is the command’s', async () => {
    mockHub.command.mockRejectedValue(new HubError(404, 'NOT_FOUND', 'no such command'));
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).rejects.toMatchObject({ status: 404 });
    expect(mockHub.command).toHaveBeenCalledTimes(1);
  });
});

describe('the hub client', () => {
  function fakeFetch(body: unknown) {
    const calls: { url: string; init: RequestInit }[] = [];
    const fn = jest.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
    });
    return { fn: fn as unknown as typeof fetch, calls };
  }

  test('asks the hub to wait, and waits longer than the hub', async () => {
    jest.useFakeTimers();
    try {
      const { fn, calls } = fakeFetch({ commandId: 'c1', status: 'done', waited: true });
      // Hold the answer past the client's usual 15 s.
      let release!: () => void;
      const held = new Promise<void>((r) => (release = r));
      const slow = jest.fn(async (url: string, init: RequestInit) => {
        await held;
        if (init.signal?.aborted) throw new Error('aborted');
        return fn(url, init);
      }) as unknown as typeof fetch;
      const c = createHubClient({ baseUrl: 'https://hub.test', fetch: slow, session: () => null });
      const out = c.command('tok', 'T1', 'c1', { waitS: 25 });
      await jest.advanceTimersByTimeAsync(30_000);
      release();
      await expect(out).resolves.toMatchObject({ status: 'done', waited: true });
      expect(calls[0].url).toBe('https://hub.test/api/v1/tenants/T1/router/commands/c1?wait=25');
    } finally {
      jest.useRealTimers();
    }
  });

  test('without wait, the plain route', async () => {
    const { fn, calls } = fakeFetch({ commandId: 'c1', status: 'queued' });
    await createHubClient({ baseUrl: 'https://hub.test', fetch: fn, session: () => null }).command('tok', 'T1', 'c1');
    expect(calls[0].url).toBe('https://hub.test/api/v1/tenants/T1/router/commands/c1');
  });
});
