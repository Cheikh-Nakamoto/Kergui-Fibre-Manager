// « Kergui en vidéo »: a video without an ID gets no card and no JSON-LD;
// every online video gets exactly one VideoObject.
// Run: node --test lib/videos.test.ts
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { VIDEOS, VIDEO_TABS, CHANNEL_URL, embedUrl, thumbnailUrl, watchUrl, videoJsonLd, visibleVideos, type Video } from './videos.ts';

const fake: Video[] = [
  { n: '01', tab: 'tuto', id: 'abc', short: 'A', title: 'A long', uploadDate: '2026-12-05' },
  { n: '02', tab: 'tuto', id: '', short: 'B', title: 'B long' },
  { n: '03', tab: 'tuto', id: '  ', short: 'C', title: 'C long' },
  { n: '04', tab: 'short', id: 'def', short: 'D', title: 'D long', uploadDate: '2026-12-05' },
];

test('a card without an ID is not shown', () => {
  assert.deepEqual(visibleVideos('tuto', fake).map((v) => v.n), ['01']);
  assert.deepEqual(visibleVideos('short', fake).map((v) => v.n), ['04']);
});

test('8 videos in « En 30 secondes », 3 in « Tutoriels »', () => {
  assert.equal(visibleVideos('short').length, 8);
  assert.equal(visibleVideos('tuto').length, 3);
});

test('JSON-LD: exactly one VideoObject per online video, with every field', () => {
  const ld = videoJsonLd() as Record<string, unknown>[];
  assert.equal(ld.length, 11);
  for (const o of ld) {
    assert.equal(o['@type'], 'VideoObject');
    for (const k of ['name', 'description', 'thumbnailUrl', 'uploadDate', 'embedUrl']) assert.ok(o[k], `${k} missing`);
    assert.match(String(o.uploadDate), /^\d{4}-\d{2}-\d{2}$/);
  }
  assert.equal(ld[0].uploadDate, '2026-12-04');
});

test('JSON-LD: no entry for a video without an ID', () => {
  const ld = videoJsonLd(fake) as Record<string, unknown>[];
  assert.deepEqual(ld.map((o) => o.name), ['A long', 'D long']);
});

test('embed URL: youtube-nocookie with the four parameters', () => {
  const u = new URL(embedUrl('eo4JZfOdss4'));
  assert.equal(u.hostname, 'www.youtube-nocookie.com');
  assert.equal(u.pathname, '/embed/eo4JZfOdss4');
  for (const [k, v] of [['autoplay', '1'], ['playsinline', '1'], ['rel', '0'], ['modestbranding', '1']]) assert.equal(u.searchParams.get(k), v);
});

test('thumbnails and public link', () => {
  assert.equal(thumbnailUrl('x'), 'https://i.ytimg.com/vi/x/hqdefault.jpg');
  assert.equal(thumbnailUrl('x', 'vertical'), 'https://i.ytimg.com/vi/x/oar2.jpg');
  assert.equal(watchUrl('x'), 'https://youtube.com/shorts/x');
});

test('video IDs are unique', () => {
  const ids = VIDEOS.map((v) => v.id).filter((id) => id.trim() !== '');
  assert.equal(new Set(ids).size, ids.length);
});

test('no internet provider is ever named', () => {
  const text = JSON.stringify([VIDEOS, VIDEO_TABS, CHANNEL_URL, videoJsonLd()]);
  assert.doesNotMatch(text, /orange|sonatel|\bfree\b|expresso/i);
});
