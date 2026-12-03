// The app already connected, at home (#175): the local reads of the box
// (readBox, never the relay's) tell when the box refuses the saved password
// (session, AUTH_FAILED) or stops answering three times in a row while the
// phone is on Wi-Fi (session, BOX_UNREACHABLE). Nothing more is read for it.
import { ApiError } from '../core/client';
import type { Failure } from '../diagnostics/reports';
import { createSessionWatch, UNREACHABLE_IN_A_ROW } from '../diagnostics/session';

const gone = () => new ApiError(502, 'router unreachable: dial tcp 192.168.1.1:443: i/o timeout');

function setup(network = 'wifi') {
  const reports: Failure[] = [];
  const net = { kind: network };
  const watch = createSessionWatch({ report: async (f) => void reports.push(f), network: () => net.kind });
  return { reports, watch, net };
}

test('three reads in a row that miss the box, on Wi-Fi, report it once', () => {
  const { reports, watch } = setup();
  expect(UNREACHABLE_IN_A_ROW).toBe(3);
  watch.failed(gone());
  watch.failed(gone());
  expect(reports).toEqual([]);
  watch.failed(gone());
  expect(reports).toHaveLength(1);
  expect(reports[0]).toMatchObject({ stage: 'session', code: 'BOX_UNREACHABLE', context: { inARow: 3, dial: true } });
  expect(reports[0].message).toBeTruthy();
});

test('a read that reaches the box starts the count over', () => {
  const { reports, watch } = setup();
  watch.failed(gone());
  watch.failed(gone());
  watch.reached();
  watch.failed(gone());
  watch.failed(gone());
  expect(reports).toEqual([]);
});

test('on mobile data the box is not expected to answer: nothing', () => {
  const { reports, watch, net } = setup('cellular');
  for (let i = 0; i < 5; i++) watch.failed(gone());
  net.kind = 'none';
  for (let i = 0; i < 5; i++) watch.failed(gone());
  expect(reports).toEqual([]);
});

test('the saved password refused by the box is reported at once', () => {
  const { reports, watch } = setup('cellular');
  watch.failed(new ApiError(401, 'authentication failed'));
  expect(reports).toHaveLength(1);
  expect(reports[0]).toMatchObject({ stage: 'session', code: 'AUTH_FAILED' });
});

test('another certificate, or an error that is not about reaching the box, counts for nothing', () => {
  const { reports, watch } = setup();
  for (let i = 0; i < 3; i++) watch.failed(new ApiError(502, 'tls: certificate does not match the pinned fingerprint'));
  for (let i = 0; i < 3; i++) watch.failed(new ApiError(409, 'list full', 'access_list_full'));
  expect(reports).toEqual([]);
});
