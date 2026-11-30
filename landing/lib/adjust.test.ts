// The household page's correction of a running pass (issue #163): the end is
// typed in Dakar's time (UTC all year) and sent as an RFC 3339 time, and the
// confirmation shows the end a conversion gives, as the hub computes it.
// Run: node --test lib/adjust.test.ts
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { dakarInput, fromDakarInput, maxToBasicHours, basicToMaxHours } from './passes.ts';

test('the end field holds Dakar’s time, and is sent back as UTC', () => {
  assert.equal(dakarInput('2026-12-12T18:30:45.123Z'), '2026-12-12T18:30');
  assert.equal(dakarInput('2026-12-12T19:30:00+01:00'), '2026-12-12T18:30');
  assert.equal(fromDakarInput('2026-12-05T18:00'), '2026-12-05T18:00:00Z');
  assert.equal(fromDakarInput(dakarInput('2026-12-12T18:30:00Z')), '2026-12-12T18:30:00Z');
  for (const bad of ['', 'demain', '2026-12-05', '2026-13-05T18:00', '2026-12-05T25:00']) {
    assert.equal(fromDakarInput(bad), '', bad);
  }
});

test('Max time left becomes Basic time at the monthly prices, down to the hour', () => {
  const now = Date.parse('2026-11-21T12:00:00Z');
  const in20Days = new Date(now + 20 * 86_400_000).toISOString();
  // As domain.ConvertMaxToBasic: 20 Max days are 1476.9 Basic hours.
  assert.equal(maxToBasicHours(in20Days, { basicXof: 650, maxXof: 2000 }, now), 1476);
  // And domain.ConvertBasicToMax: 20 Basic days are 156 Max hours.
  assert.equal(basicToMaxHours(in20Days, { basicXof: 650, maxXof: 2000 }, now), 156);
  assert.equal(maxToBasicHours(in20Days, { basicXof: 1000, maxXof: 2000 }, now), 960);
  assert.equal(maxToBasicHours(in20Days, { basicXof: 0, maxXof: 2000 }, now), 0);
  assert.equal(maxToBasicHours(new Date(now - 1000).toISOString(), { basicXof: 650, maxXof: 2000 }, now), 0);
});
