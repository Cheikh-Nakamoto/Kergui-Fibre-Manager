// The back-office's « Erreurs » pages (issue #176): the app's error reports
// grouped by the hub (#174), read and sorted by the team. What comes from a
// report was typed on an anonymous phone: it is shown as text, never as HTML.
// Run: node --test lib/error-groups.test.ts
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';

import {
  buildRange,
  detailsChange,
  errorFilter,
  groupView,
  journalFileName,
  networkLabel,
  osLabel,
  phoneLabel,
  prettyContext,
  statusChange,
  type ErrorGroup,
  type ErrorReport,
} from './error-groups.ts';
import { actionLabel, targetLabel } from './format.ts';

const group = (over: Partial<ErrorGroup> = {}): ErrorGroup => ({
  id: '5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00',
  fingerprint: 'android/reach/LOCAL_NETWORK_DENIED',
  platform: 'android',
  stage: 'reach',
  code: 'LOCAL_NETWORK_DENIED',
  title: 'reach · LOCAL_NETWORK_DENIED',
  status: 'new',
  fixedInBuild: 0,
  note: '',
  firstSeen: '2026-12-03T10:15:00Z',
  lastSeen: '2026-12-04T08:00:00Z',
  minBuild: 38,
  maxBuild: 41,
  reports: 12,
  reports24h: 3,
  phones: 4,
  ...over,
});

const report = (over: Partial<ErrorReport> = {}): ErrorReport => ({
  id: '8d1e2f3a-4b5c-4d6e-8f70-81a2b3c4d5e6',
  groupId: '5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00',
  installationId: '0b7d3c2e-5f1a-4e8b-9c6d-2a4f8e1b3c5d',
  stage: 'reach',
  code: 'LOCAL_NETWORK_DENIED',
  message: 'Kergui n’a pas accès au réseau local.',
  app: { version: '0.3.7', build: 38, channel: 'play' },
  device: { platform: 'android', os: '14', manufacturer: 'OPPO', model: 'CPH2307', locale: 'fr-SN' },
  context: { network: 'wifi', attempt: 2 },
  journal: '10:15:00 reach https://192.168.1.1: refused',
  occurredAt: '2026-12-03T10:15:07Z',
  createdAt: '2026-12-03T10:15:09Z',
  ...over,
});

test('a group reads as its title, its stage and code, its builds and its status', () => {
  assert.deepEqual(groupView(group()), {
    title: 'reach · LOCAL_NETWORK_DENIED',
    stage: 'Accès à la box',
    code: 'LOCAL_NETWORK_DENIED',
    builds: '38 → 41',
    status: 'Nouveau',
    tone: 'warn',
    regression: false,
  });
  assert.equal(groupView(group({ title: '  ' })).title, 'reach · LOCAL_NETWORK_DENIED');
  assert.equal(groupView(group({ title: 'Le réseau local est refusé' })).title, 'Le réseau local est refusé');
  assert.equal(groupView(group({ stage: 'later_stage' })).stage, 'later_stage');
  assert.deepEqual(
    [groupView(group({ status: 'fixing' })), groupView(group({ status: 'fixed', fixedInBuild: 42 })), groupView(group({ status: 'ignored' }))].map(
      (v) => [v.status, v.tone],
    ),
    [
      ['En cours', ''],
      ['Corrigé dans le build 42', 'ok'],
      ['Ignoré', 'off'],
    ],
  );
});

test('the builds seen: one build, or the lowest → the highest', () => {
  assert.equal(buildRange(38, 38), '38');
  assert.equal(buildRange(38, 41), '38 → 41');
  assert.equal(buildRange(0, 0), '—');
});

test('a group fixed and back is a « Régression », until someone takes it', () => {
  // The hub sends a fixed group back to new and keeps its fixed build (#174).
  assert.equal(groupView(group({ status: 'new', fixedInBuild: 40 })).regression, true);
  assert.equal(groupView(group({ status: 'new', fixedInBuild: 0 })).regression, false);
  assert.equal(groupView(group({ status: 'fixed', fixedInBuild: 40 })).regression, false);
  assert.equal(groupView(group({ status: 'fixing', fixedInBuild: 40 })).regression, false);
});

test('the list’s filter: Nouveaux by default, Tous asks the hub for every status', () => {
  assert.deepEqual(errorFilter(undefined), { value: 'new', query: 'new' });
  assert.deepEqual(errorFilter(''), { value: 'new', query: 'new' });
  assert.deepEqual(errorFilter('fixed'), { value: 'fixed', query: 'fixed' });
  assert.deepEqual(errorFilter('all'), { value: 'all', query: '' });
  assert.deepEqual(errorFilter('<script>'), { value: 'new', query: 'new' });
});

test('« Corrigé dans le build » sends the build, and is refused without one', () => {
  assert.deepEqual(statusChange('fixed', '42'), { body: { status: 'fixed', fixedInBuild: 42 } });
  assert.deepEqual(statusChange('fixed', ' 42 '), { body: { status: 'fixed', fixedInBuild: 42 } });
  for (const bad of ['', '0', '-3', '4.2', 'build 42', '99999999999']) {
    assert.ok('error' in statusChange('fixed', bad), bad);
  }
  assert.deepEqual(statusChange('fixing', ''), { body: { status: 'fixing' } });
  assert.deepEqual(statusChange('ignored', '42'), { body: { status: 'ignored' } });
  assert.ok('error' in statusChange('new', ''));
  assert.ok('error' in statusChange('deleted', ''));
});

test('the title and the note keep the group’s status, and its build when fixed', () => {
  assert.deepEqual(detailsChange({ status: 'fixed', fixedInBuild: 42 }, ' Réseau local refusé ', ' Voir #180 '), {
    body: { status: 'fixed', fixedInBuild: 42, title: 'Réseau local refusé', note: 'Voir #180' },
  });
  assert.deepEqual(detailsChange({ status: 'new', fixedInBuild: 40 }, '', ''), {
    body: { status: 'new', title: '', note: '' },
  });
  assert.ok('error' in detailsChange({ status: 'new', fixedInBuild: 0 }, 'x'.repeat(121), ''));
  assert.ok('error' in detailsChange({ status: 'new', fixedInBuild: 0 }, '', 'x'.repeat(2001)));
});

test('the journal downloads as a .txt named after the error, the build and the time', () => {
  assert.equal(journalFileName(report()), 'kergui-journal-reach-local_network_denied-build38-20261203-101507.txt');
  assert.equal(
    journalFileName(report({ stage: 'crash_js', code: 'TYPE:ERROR/../x', occurredAt: 'hier' })),
    'kergui-journal-crash_js-type-error-x-build38-8d1e2f3a.txt',
  );
});

test('the phone and its system, as people say them', () => {
  const d = report().device;
  assert.equal(phoneLabel(d), 'OPPO CPH2307');
  assert.equal(phoneLabel({ ...d, manufacturer: 'OnePlus', model: 'OnePlus 8' }), 'OnePlus 8');
  assert.equal(phoneLabel({ ...d, manufacturer: '', model: '' }), '—');
  assert.equal(osLabel(d), 'Android 14');
  assert.equal(osLabel({ ...d, platform: 'ios', os: '18.1' }), 'iOS 18.1');
  assert.equal(osLabel({ ...d, os: '' }), 'Android');
});

test('the network and the context read as plain text', () => {
  assert.equal(networkLabel({ network: 'wifi' }), 'Wi-Fi');
  assert.equal(networkLabel({ network: 'cellular' }), 'Données mobiles');
  assert.equal(networkLabel({ network: 'satellite' }), 'satellite');
  assert.equal(networkLabel({}), '—');
  assert.equal(networkLabel({ network: { kind: 'wifi' } }), '—');
  assert.equal(prettyContext({ network: 'wifi', attempt: 2 }), '{\n  "network": "wifi",\n  "attempt": 2\n}');
  assert.equal(prettyContext({}), '{}');
});

test('the action log names the error groups’ gestures (#174)', () => {
  assert.equal(actionLabel.ERROR_GROUP_STATUS_SET, 'Erreur de l’app : statut, titre ou note changé');
  assert.equal(actionLabel.ERROR_GROUP_REGRESSED, 'Erreur de l’app revenue après correction');
  assert.equal(targetLabel.error_group, 'Erreur de l’app');
});

test('no page of « Erreurs » renders HTML: what a report says stays text', () => {
  const dir = join(import.meta.dirname, '..', 'app', 'admin', '(app)', 'erreurs');
  const files = (function walk(d: string): string[] {
    return readdirSync(d, { withFileTypes: true }).flatMap((e) =>
      e.isDirectory() ? walk(join(d, e.name)) : /\.tsx?$/.test(e.name) ? [join(d, e.name)] : [],
    );
  })(dir);
  assert.ok(files.length >= 3, `the pages: ${files.join(', ')}`);
  for (const f of [...files, join(import.meta.dirname, 'error-groups.ts')]) {
    const src = readFileSync(f, 'utf8');
    assert.doesNotMatch(src, /dangerouslySetInnerHTML|innerHTML|outerHTML|insertAdjacentHTML|document\.write/, f);
  }
});
