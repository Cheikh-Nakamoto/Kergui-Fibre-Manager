/* eslint-disable import/first -- the mocks must come before the modules they replace */
// A lot of reads (#152): through the relay, the reads of one refresh that
// start within READ_LOT_WINDOW_MS leave as one signed command (GET
// /api/batch), followed once; its verified result answers each read. A read
// alone, a write, or a hub or relay that does not know the lot: one command
// per call, as before.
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
import {
  forgetReadLots,
  remoteSetWiFiCut,
  remoteSSIDs,
  remoteUsage,
  remoteWiFiDenied,
  type RemoteHousehold,
} from '../features/remote';
import { HubError } from '../licensing/api';

const core = KerguiCore as unknown as Record<'signRemoteRequest' | 'verifyCommandResult', jest.Mock>;
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const HOUSEHOLD: RemoteHousehold = { tenantId: 'T1', bundle: BUNDLE, relays: [{ agentId: 'A1', kind: 'pc' }] };
const opts = { boxId: 'ZTEG00000001', now: () => Date.parse('2026-11-29T10:00:00Z'), sleep: async () => undefined };
const EXECUTED = '2026-11-29T10:00:02Z';

/** Each signed command gets the id of its path: c:/api/usage, c:/api/batch. */
const idOf = (path: string) => `c:${path}`;
/** What each single read answers. */
const ALONE: Record<string, unknown> = {
  '/api/usage': [{ mac: 'ac:bb:cc:00:00:22', bytes: 10 }],
  '/api/wifi/ssids': [{ id: 'DEV.WIFI.AP1', name: 'Maison' }],
  '/api/wifi/blocked': ['AC:BB:CC:00:00:33'],
};

let lotResult: unknown;

beforeEach(() => {
  forgetReadLots();
  for (const m of Object.values(mockHub)) m.mockReset();
  core.signRemoteRequest.mockReset();
  core.verifyCommandResult.mockReset();
  mockHub.relayStatus.mockResolvedValue({ state: 'active', agentId: 'A1', lastSeenAt: '2026-11-29T09:59:58Z', ageSeconds: 2 });
  core.signRemoteRequest.mockImplementation(async (_t: string, _b: string, method: string, path: string, body: string) =>
    JSON.stringify({ payload: 'UA==', sig: 'Uw==', body: body ? Buffer.from(body).toString('base64') : '', cmdId: idOf(path), method, path, expiresAt: '2026-11-29T10:01:00Z' }),
  );
  mockHub.routerCommand.mockImplementation(async () => ({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } }));
  lotResult = {
    agentId: 'A1',
    status: 200,
    executedAt: EXECUTED,
    reads: [
      { path: '/api/usage', status: 200, body: ALONE['/api/usage'], servedFrom: 'snapshot', asOf: '2026-11-29T09:58:00Z' },
      { path: '/api/wifi/ssids', status: 200, body: ALONE['/api/wifi/ssids'] },
      { path: '/api/wifi/blocked', status: 200, body: ALONE['/api/wifi/blocked'] },
    ],
  };
  core.verifyCommandResult.mockImplementation(async (_t: string, cmdId: string) => {
    if (cmdId === idOf('/api/batch')) return JSON.stringify(lotResult);
    const path = cmdId.slice(2);
    return JSON.stringify({ agentId: 'A1', status: 200, body: ALONE[path] ?? { ok: true }, executedAt: EXECUTED });
  });
});

const signedPaths = () => core.signRemoteRequest.mock.calls.map((c) => `${c[2]} ${c[3]}`);

const threeReads = () =>
  Promise.all([remoteUsage(HOUSEHOLD, opts), remoteSSIDs(HOUSEHOLD, opts), remoteWiFiDenied(HOUSEHOLD, opts)]);

test('three reads in the same window leave as one signed command', async () => {
  const [usage, ssids, denied] = await threeReads();

  expect(signedPaths()).toEqual(['GET /api/batch']);
  const [, bundle, , , body, boxId] = core.signRemoteRequest.mock.calls[0];
  expect(bundle).toBe(JSON.stringify(BUNDLE));
  expect(boxId).toBe('ZTEG00000001');
  expect(JSON.parse(body)).toEqual({
    reads: [
      { method: 'GET', path: '/api/usage' },
      { method: 'GET', path: '/api/wifi/ssids' },
      { method: 'GET', path: '/api/wifi/blocked' },
    ],
  });
  // One command carried, one relay check, one result verified.
  expect(mockHub.routerCommand).toHaveBeenCalledTimes(1);
  expect(mockHub.relayStatus).toHaveBeenCalledTimes(1);
  expect(core.verifyCommandResult).toHaveBeenCalledTimes(1);
  expect(core.verifyCommandResult).toHaveBeenCalledWith('T1', idOf('/api/batch'), JSON.stringify(BUNDLE), JSON.stringify({ payload: 'cg==', sig: 'cw==' }));

  // Each read gets its own answer, with when the relay read it.
  expect(usage).toEqual({ data: ALONE['/api/usage'], asOf: '2026-11-29T09:58:00Z' });
  expect(ssids).toEqual({ data: ALONE['/api/wifi/ssids'], asOf: EXECUTED });
  expect(denied).toEqual(['ac:bb:cc:00:00:33']);
});

test('the lot is followed until the relay answers', async () => {
  mockHub.routerCommand.mockResolvedValueOnce({ commandId: 'x', status: 'queued' });
  mockHub.command.mockResolvedValueOnce({ commandId: 'x', status: 'running' }).mockResolvedValueOnce({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } });
  const [usage] = await threeReads();
  expect(mockHub.command).toHaveBeenCalledTimes(2);
  expect(mockHub.command).toHaveBeenCalledWith('tok', 'T1', idOf('/api/batch'));
  expect(usage.data).toEqual(ALONE['/api/usage']);
});

test('each read of the lot is judged on its own answer', async () => {
  lotResult = {
    agentId: 'A1',
    status: 200,
    executedAt: EXECUTED,
    reads: [
      { path: '/api/usage', status: 503, body: { error: 'x', code: 'owner_at_home' } },
      { path: '/api/wifi/ssids', status: 200, body: ALONE['/api/wifi/ssids'] },
      // A box that cannot cut Wi-Fi access: the screen says so, no error.
      { path: '/api/wifi/blocked', status: 501, body: { error: 'not implemented' } },
    ],
  };
  const [usage, ssids, denied] = await Promise.allSettled([
    remoteUsage(HOUSEHOLD, opts),
    remoteSSIDs(HOUSEHOLD, opts),
    remoteWiFiDenied(HOUSEHOLD, opts),
  ]);
  expect(usage).toMatchObject({ status: 'rejected', reason: expect.objectContaining({ reason: 'relay_paused' }) });
  expect(ssids).toMatchObject({ status: 'fulfilled', value: { data: ALONE['/api/wifi/ssids'] } });
  expect(denied).toEqual({ status: 'fulfilled', value: null });
});

test('the same read twice in a window is asked once', async () => {
  const [a, b] = await Promise.all([remoteUsage(HOUSEHOLD, opts), remoteUsage(HOUSEHOLD, opts)]);
  expect(signedPaths()).toEqual(['GET /api/usage']);
  expect(a).toEqual(b);
});

test('a read alone and a write are one command each, as before', async () => {
  await remoteSSIDs(HOUSEHOLD, opts);
  expect(signedPaths()).toEqual(['GET /api/wifi/ssids']);

  core.signRemoteRequest.mockClear();
  await Promise.all([remoteSSIDs(HOUSEHOLD, opts), remoteSetWiFiCut(HOUSEHOLD, 'AC:BB:CC:00:00:44', true, opts)]);
  expect(signedPaths().sort()).toEqual(['GET /api/wifi/ssids', 'POST /api/devices/ac:bb:cc:00:00:44/wifi-block']);
});

test('a relay that does not know the lot: each read is sent alone, and the next refresh too', async () => {
  lotResult = { agentId: 'A1', status: 403, executedAt: EXECUTED, body: { error: "agent: this call is not on the relay's allow-list: GET /api/batch" } };
  const [usage, ssids, denied] = await threeReads();
  expect(signedPaths()).toEqual(['GET /api/batch', 'GET /api/usage', 'GET /api/wifi/ssids', 'GET /api/wifi/blocked']);
  expect(usage.data).toEqual(ALONE['/api/usage']);
  expect(ssids.data).toEqual(ALONE['/api/wifi/ssids']);
  expect(denied).toEqual(['ac:bb:cc:00:00:33']);

  // It is not asked for a lot again on every refresh.
  core.signRemoteRequest.mockClear();
  await threeReads();
  expect(signedPaths()).toEqual(['GET /api/usage', 'GET /api/wifi/ssids', 'GET /api/wifi/blocked']);
});

test('a hub that does not carry the lot: each read is sent alone', async () => {
  mockHub.routerCommand.mockImplementationOnce(async () => {
    throw new HubError(403, 'FORBIDDEN', 'the relay does not run this route');
  });
  const [usage, ssids] = await threeReads();
  expect(signedPaths()).toEqual(['GET /api/batch', 'GET /api/usage', 'GET /api/wifi/ssids', 'GET /api/wifi/blocked']);
  expect(usage.data).toEqual(ALONE['/api/usage']);
  expect(ssids.data).toEqual(ALONE['/api/wifi/ssids']);
});

test('a relay the hub does not hear: every read of the lot says so, nothing is sent', async () => {
  mockHub.relayStatus.mockResolvedValue({ state: 'offline', lastSeenAt: '2026-11-29T09:00:00Z' });
  const out = await Promise.allSettled([remoteUsage(HOUSEHOLD, opts), remoteSSIDs(HOUSEHOLD, opts)]);
  for (const r of out) {
    expect(r.status).toBe('rejected');
    expect((r as PromiseRejectedResult).reason).toBeInstanceOf(RemoteCommandError);
    expect(((r as PromiseRejectedResult).reason as RemoteCommandError).reason).toBe('relay_offline');
  }
  expect(mockHub.routerCommand).not.toHaveBeenCalled();
});
