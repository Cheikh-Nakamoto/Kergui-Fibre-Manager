// The automatic backup to the hub (issue #89, parent #70): the core's export
// goes to the hub after a change (debounced) and at most once a day for the
// consumption; a phone that signs in, or has no backup of its box, gets the
// hub's back when it is newer.
import { HubError } from '../licensing/api';
import { BackupUnavailable, createHubBackup, type HubBackupDeps } from '../features/hubBackup';

const DAY = 24 * 3600_000;

function setup(over: Partial<HubBackupDeps> = {}) {
  let clock = Date.parse('2026-11-24T10:00:00Z');
  let stored: string | null = null;
  const hubCopy = { at: '' as string, archive: '' };
  const core = {
    export: jest.fn(async () => ({ archive: 'UEsDBA-phone', name: 'kergui-sauvegarde-2026-11-24.zip', boxId: '192-168-1-1' })),
    import: jest.fn(async (_: string) => ({ devices: 3, named: 2, usage: 1 })),
  };
  const hub = {
    get: jest.fn(async (_box: string) =>
      hubCopy.at ? { boxId: '192-168-1-1', updatedAt: hubCopy.at, archive: hubCopy.archive, name: 'kergui-192-168-1-1.zip' } : null,
    ),
    put: jest.fn(async (_box: string, archive: string) => {
      hubCopy.at = new Date(clock).toISOString();
      hubCopy.archive = archive;
      return { boxId: '192-168-1-1', updatedAt: hubCopy.at, merged: false };
    }),
  };
  const deps: HubBackupDeps = {
    available: () => true,
    core,
    hub,
    store: { load: async () => stored, save: async (v) => void (stored = v) },
    now: () => clock,
    ...over,
  };
  return {
    backup: createHubBackup(deps),
    core,
    hub,
    hubCopy,
    advance: async (ms: number) => {
      clock += ms;
      await jest.advanceTimersByTimeAsync(ms);
    },
    stored: () => stored,
  };
}

beforeEach(() => jest.useFakeTimers());
afterEach(() => jest.useRealTimers());

test('sign-in on an empty phone fetches the box backup and imports it', async () => {
  const s = setup();
  s.hubCopy.at = '2026-11-20T08:00:00Z';
  s.hubCopy.archive = 'UEsDBA-hub';
  s.backup.signedIn();
  await s.backup.tick();
  expect(s.hub.get).toHaveBeenCalledWith('192-168-1-1');
  expect(s.core.import).toHaveBeenCalledWith('UEsDBA-hub');
  expect((await s.backup.status()).lastAt).toBe('2026-11-20T08:00:00Z');
  // In step with the hub: no send just after the import, nor a second import.
  await s.backup.tick();
  expect(s.core.import).toHaveBeenCalledTimes(1);
  expect(s.hub.put).not.toHaveBeenCalled();
});

test('a phone whose backup is as recent as the hub’s keeps its data', async () => {
  const s = setup();
  await s.backup.sendNow(); // this phone's backup is the hub's
  s.backup.signedIn();
  await s.backup.tick();
  expect(s.hub.get).toHaveBeenCalled();
  expect(s.core.import).not.toHaveBeenCalled();
});

test('a newer backup on the hub (another phone, the PC) is imported at the next sign-in', async () => {
  const s = setup();
  await s.backup.sendNow();
  await s.advance(3600_000);
  s.hubCopy.at = new Date(Date.parse(s.hubCopy.at) + 3600_000).toISOString();
  s.hubCopy.archive = 'UEsDBA-pc';
  s.backup.signedIn();
  await s.backup.tick();
  expect(s.core.import).toHaveBeenCalledWith('UEsDBA-pc');
});

test('nothing on the hub: nothing imported, the phone sends its own', async () => {
  const s = setup();
  s.backup.signedIn();
  await s.backup.tick();
  expect(s.core.import).not.toHaveBeenCalled();
  expect(s.hub.put).toHaveBeenCalledWith('192-168-1-1', 'UEsDBA-phone');
});

test('« Sauvegarder maintenant » sends the core export to the hub and records when', async () => {
  const s = setup();
  const out = await s.backup.sendNow();
  expect(s.core.export).toHaveBeenCalled();
  expect(s.hub.put).toHaveBeenCalledWith('192-168-1-1', 'UEsDBA-phone');
  expect(out.updatedAt).toBe('2026-11-24T10:00:00.000Z');
  expect((await s.backup.status()).lastAt).toBe('2026-11-24T10:00:00.000Z');
  // Kept across launches.
  expect(JSON.parse(s.stored()!).boxes['192-168-1-1'].at).toBe('2026-11-24T10:00:00.000Z');
});

test('« Sauvegarder maintenant » refuses without a hub (the demo, no account)', async () => {
  const s = setup({ available: () => false });
  await expect(s.backup.sendNow()).rejects.toBeInstanceOf(BackupUnavailable);
  expect(s.core.export).not.toHaveBeenCalled();
  expect(s.hub.put).not.toHaveBeenCalled();
});

test('changes are sent once, 30 s after the last one', async () => {
  const s = setup();
  s.backup.changed();
  await s.advance(20_000);
  s.backup.changed();
  await s.advance(20_000);
  s.backup.changed();
  await s.advance(29_000);
  expect(s.hub.put).not.toHaveBeenCalled();
  await s.advance(1_000);
  expect(s.hub.put).toHaveBeenCalledTimes(1);
});

test('the consumption goes at most once a day', async () => {
  const s = setup();
  await s.backup.tick();
  expect(s.hub.put).toHaveBeenCalledTimes(1);
  await s.advance(DAY - 10 * 60_000);
  await s.backup.tick();
  expect(s.hub.put).toHaveBeenCalledTimes(1);
  await s.advance(10 * 60_000);
  await s.backup.tick();
  expect(s.hub.put).toHaveBeenCalledTimes(2);
});

test('a member the hub does not let write is left alone, without noise', async () => {
  const s = setup();
  s.hub.put.mockRejectedValue(new HubError(403, 'FORBIDDEN', 'owner or admin'));
  await s.backup.tick();
  s.backup.changed();
  await s.advance(60_000);
  await s.backup.tick();
  expect(s.hub.put).toHaveBeenCalledTimes(1);
  // « Sauvegarder maintenant » still says why.
  await expect(s.backup.sendNow()).rejects.toMatchObject({ status: 403 });
});

test('an unsent change is sent at the next launch and the hub’s copy is not imported over it', async () => {
  const s = setup();
  s.hub.put.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'offline'));
  s.backup.changed();
  await s.advance(30_000);
  // Next launch, after another phone backed up.
  s.hubCopy.at = '2026-11-25T00:00:00Z';
  s.hubCopy.archive = 'UEsDBA-other';
  const again = createHubBackup({
    available: () => true,
    core: s.core,
    hub: s.hub,
    store: { load: async () => s.stored(), save: async () => undefined },
    now: () => Date.parse('2026-11-24T11:00:00Z'),
  });
  again.signedIn();
  await again.tick();
  expect(s.core.import).not.toHaveBeenCalled();
  expect(s.hub.put).toHaveBeenCalledTimes(2);
});

test('the hub’s backup is downloaded as the same zip', async () => {
  const s = setup();
  s.hubCopy.at = '2026-11-20T08:00:00Z';
  s.hubCopy.archive = 'UEsDBA-hub';
  expect(await s.backup.download()).toEqual({ archive: 'UEsDBA-hub', name: 'kergui-192-168-1-1.zip' });
  s.hubCopy.at = '';
  expect(await s.backup.download()).toBeNull();
});

// Issue #139: the daily backup of each device's consumption, day by day.
test('a backup goes every 24 h, day after day, by the phone’s clock', async () => {
  const s = setup();
  for (let day = 1; day <= 3; day++) {
    await s.backup.tick();
    expect(s.hub.put).toHaveBeenCalledTimes(day);
    await s.advance(DAY - 10 * 60_000);
    await s.backup.tick();
    expect(s.hub.put).toHaveBeenCalledTimes(day);
    await s.advance(10 * 60_000);
  }
});

test('Réglages reads when the hub got the box’s last daily backup, and from whom', async () => {
  const list = jest.fn(async () => [
    { boxId: '192-168-100-1', source: { kind: 'phone' as const, id: 'u' }, updatedAt: 'x', devices: 1, months: 1 },
    {
      boxId: '192-168-1-1',
      source: { kind: 'phone' as const, id: 'u' },
      updatedAt: '2026-11-28T09:00:00Z',
      devices: 3,
      months: 1,
      dailyAt: '2026-11-28T03:00:00Z',
      dailyBy: 'relay' as const,
    },
  ]);
  const s = setup();
  const withList = createHubBackup({
    available: () => true,
    core: s.core,
    hub: { ...s.hub, list },
    store: { load: async () => s.stored(), save: async () => undefined },
  });
  // Before this phone knows its box (no send, no import yet): nothing said.
  expect((await withList.status()).daily).toBeNull();
  await withList.sendNow();
  expect((await withList.status()).daily).toEqual({ at: '2026-11-28T03:00:00Z', by: 'relay' });
  // The hub unreachable, or an older hub without the field: nothing said.
  list.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'offline'));
  expect((await withList.status()).daily).toBeNull();
  list.mockResolvedValueOnce([{ boxId: '192-168-1-1', source: { kind: 'phone', id: 'u' }, updatedAt: 'x', devices: 1, months: 1 }]);
  expect((await withList.status()).daily).toEqual({ at: null, by: null });
});

// #149: at home the Conso tab counts the relay's days too: the phone reads
// the hub's backup of the box every 6 h (a fake clock here), its
// consumption alone — the names here stay as they are, nothing is imported.
test('the hub’s days reach the Conso tab every 6 h, consumption only', async () => {
  const usageOthers = jest.fn(async (_: string) => ({ months: 1, days: 2 }));
  const s = setup();
  let clock = Date.parse('2026-11-24T10:00:00Z');
  const backup = createHubBackup({
    available: () => true,
    core: { ...s.core, usageOthers },
    hub: s.hub,
    store: { load: async () => JSON.stringify({ boxes: { '192-168-1-1': { at: '2026-11-24T09:00:00Z', syncedAt: Date.parse('2026-11-24T09:00:00Z') } } }), save: async () => undefined },
    now: () => clock,
  });
  s.hubCopy.at = '2026-11-24T09:30:00Z';
  s.hubCopy.archive = 'UEsDBA-hub-days';
  await backup.tick();
  expect(usageOthers).toHaveBeenCalledWith('UEsDBA-hub-days');
  expect(s.core.import).not.toHaveBeenCalled();
  // Not again before 6 h…
  clock += 3 * 3600_000;
  await backup.tick();
  expect(usageOthers).toHaveBeenCalledTimes(1);
  // …then again.
  clock += 3 * 3600_000;
  await backup.tick();
  expect(usageOthers).toHaveBeenCalledTimes(2);
});
