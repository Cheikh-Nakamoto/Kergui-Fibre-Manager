/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The POST that carries a command (#157). The hub holds POST
// router/devices/{mac}/block|unblock and POST router/commands up to 20 s for
// the relay's answer; the phone gave up at 15 s, so a relay answering
// between 15 and 20 s gave a network error on a command that may well have
// been applied. The POST now waits as long as the hub and some more. And a
// POST cut after it left (a network drop, a gateway) is not a failure: the
// command's id is signed in the core before it leaves, so the app finds it
// on the hub and follows it by the long poll (?wait=25), never posting it a
// second time.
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
import { forgetReadLots, LONG_POLL_S, remoteRequest, remoteSetBlocked, remoteSSIDs, remoteUsage, type RemoteHousehold } from '../features/remote';
import { createHubClient, HUB_COMMAND_WAIT_S, HubError } from '../licensing/api';

const core = KerguiCore as unknown as Record<'signDeviceCommand' | 'signRemoteRequest' | 'verifyCommandResult', jest.Mock>;
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const HOUSEHOLD: RemoteHousehold = { tenantId: 'T1', bundle: BUNDLE, relays: [{ agentId: 'A1', kind: 'pc' }] };
const MAC = 'ac:bb:cc:00:00:22';
const T0 = Date.parse('2026-11-30T10:00:00Z');
const EXPIRES = '2026-11-30T10:01:00Z';
const RESULT = { payload: 'cg==', sig: 'cw==' };
const NETWORK = () => new HubError(0, 'NETWORK', 'Network request failed');

let sleep: jest.Mock;
const opts = (extra: Record<string, unknown> = {}) => ({ boxId: 'ZTEG00000001', now: () => T0, sleep, ...extra });

describe('the hub client waits for the POST as long as the hub', () => {
  // A fetch that answers after `afterMs`, or fails like React Native's
  // fetch once its signal is aborted.
  function slowFetch(afterMs: number, body: unknown) {
    return jest.fn(
      (_url: string, init: RequestInit) =>
        new Promise<Response>((resolve, reject) => {
          const t = setTimeout(
            () => resolve(new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })),
            afterMs,
          );
          init.signal?.addEventListener('abort', () => {
            clearTimeout(t);
            reject(new Error('Aborted'));
          });
        }),
    ) as unknown as typeof fetch;
  }

  beforeEach(() => jest.useFakeTimers());
  afterEach(() => jest.useRealTimers());

  test('the hub holds a command 20 s', () => {
    expect(HUB_COMMAND_WAIT_S).toBe(20);
  });

  test('a relay that answers in 18 s is a success, not a network error (block / unblock)', async () => {
    const done = { commandId: 'c1', status: 'done', result: RESULT };
    const c = createHubClient({ baseUrl: 'https://hub.test', fetch: slowFetch(18_000, done), session: () => null });
    const out = c.deviceCommand('tok', 'T1', MAC, 'block', { payload: 'P', sig: 'S' });
    const settled = out.then(
      (v) => ({ ok: v }),
      (e: unknown) => ({ ko: e }),
    );
    await jest.advanceTimersByTimeAsync(18_000);
    await expect(settled).resolves.toEqual({ ok: done });
  });

  test('a relay that answers in 18 s is a success, not a network error (any command)', async () => {
    const done = { commandId: 'c2', status: 'done', result: RESULT };
    const c = createHubClient({ baseUrl: 'https://hub.test', fetch: slowFetch(18_000, done), session: () => null });
    const settled = c.routerCommand('tok', 'T1', { payload: 'P', sig: 'S' }).then(
      (v) => ({ ok: v }),
      (e: unknown) => ({ ko: e }),
    );
    await jest.advanceTimersByTimeAsync(18_000);
    await expect(settled).resolves.toEqual({ ok: done });
  });

  test('the POST still gives up, past the hub’s wait and its margin', async () => {
    const c = createHubClient({ baseUrl: 'https://hub.test', fetch: slowFetch(60_000, {}), session: () => null });
    const settled = c.routerCommand('tok', 'T1', { payload: 'P', sig: 'S' }).then(
      (v) => ({ ok: v }),
      (e: unknown) => ({ ko: e }),
    );
    await jest.advanceTimersByTimeAsync(31_000);
    const r = (await settled) as { ko?: HubError };
    expect(r.ko).toBeInstanceOf(HubError);
    expect(r.ko?.code).toBe('NETWORK');
  });

  test('the other calls keep the short timeout', async () => {
    const c = createHubClient({ baseUrl: 'https://hub.test', fetch: slowFetch(18_000, { state: 'active' }), session: () => null });
    const settled = c.relayStatus('tok', 'T1').then(
      (v) => ({ ok: v }),
      (e: unknown) => ({ ko: e }),
    );
    await jest.advanceTimersByTimeAsync(18_000);
    expect(((await settled) as { ko?: HubError }).ko?.code).toBe('NETWORK');
  });
});

describe('a POST cut after it left', () => {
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
  });

  test('a block is found by its id and followed by the long poll, never posted twice', async () => {
    mockHub.deviceCommand.mockRejectedValue(NETWORK());
    mockHub.command.mockResolvedValue({ commandId: 'c1', status: 'done', result: RESULT, waited: true });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.deviceCommand).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', 'c1', { waitS: LONG_POLL_S });
    expect(core.signDeviceCommand).toHaveBeenCalledTimes(1);
  });

  test('a write through POST router/commands too', async () => {
    mockHub.routerCommand.mockRejectedValue(NETWORK());
    mockHub.command
      .mockResolvedValueOnce({ commandId: 'c:/api/internet/cut', status: 'delivered', waited: true })
      .mockResolvedValueOnce({ commandId: 'c:/api/internet/cut', status: 'done', result: RESULT, waited: true });
    await expect(remoteRequest(HOUSEHOLD, 'POST', '/api/internet/cut', undefined, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.routerCommand).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledTimes(2);
    expect(mockHub.command.mock.calls.every((c) => c[2] === 'c:/api/internet/cut' && c[3]?.waitS === LONG_POLL_S)).toBe(true);
  });

  test('a gateway that cuts the POST (504) is no failure either', async () => {
    mockHub.deviceCommand.mockRejectedValue(new HubError(504, 'HTTP_504', 'HTTP 504'));
    mockHub.command.mockResolvedValue({ commandId: 'c1', status: 'done', result: RESULT, waited: true });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.deviceCommand).toHaveBeenCalledTimes(1);
  });

  test('a lot of reads too', async () => {
    mockHub.routerCommand.mockRejectedValue(NETWORK());
    mockHub.command.mockResolvedValue({ commandId: 'c:/api/batch', status: 'done', result: RESULT, waited: true });
    await Promise.all([remoteUsage(HOUSEHOLD, opts()), remoteSSIDs(HOUSEHOLD, opts())]);
    expect(mockHub.routerCommand).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', 'c:/api/batch', { waitS: LONG_POLL_S });
  });

  test('a hub that never got it (404): the network error, and still one POST', async () => {
    mockHub.deviceCommand.mockRejectedValue(NETWORK());
    mockHub.command.mockRejectedValue(new HubError(404, 'NOT_FOUND', 'no such command'));
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).rejects.toMatchObject({ status: 0, code: 'NETWORK' });
    expect(mockHub.deviceCommand).toHaveBeenCalledTimes(1);
  });

  test('a gateway that cuts the long poll that looks for it: the plain poll, still one POST', async () => {
    mockHub.deviceCommand.mockRejectedValue(NETWORK());
    mockHub.command
      .mockRejectedValueOnce(new HubError(504, 'HTTP_504', 'HTTP 504'))
      .mockResolvedValueOnce({ commandId: 'c1', status: 'done', result: RESULT });
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).resolves.toMatchObject({ status: 200 });
    expect(mockHub.deviceCommand).toHaveBeenCalledTimes(1);
    expect(mockHub.command).toHaveBeenCalledTimes(2);
  });

  test('a refusal of the POST is still the command’s, not looked for', async () => {
    mockHub.deviceCommand.mockRejectedValue(new HubError(403, 'FORBIDDEN', 'revoked'));
    await expect(remoteSetBlocked(HOUSEHOLD, MAC, true, opts())).rejects.toMatchObject({ status: 403 });
    expect(mockHub.command).not.toHaveBeenCalled();
  });
});
