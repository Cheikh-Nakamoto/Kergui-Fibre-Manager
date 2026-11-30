import { useEffect, useRef } from 'react';

/**
 * How often each read goes again at home, in ms (#155). The data do not
 * change at the same pace, and the box keeps one admin session: what
 * changes little is read little. Starting values, to adjust to what is
 * measured on the box. Through the relay the snapshots (#151), the lots
 * (#152) and the long poll (#153) set the pace; the device list and the
 * networks keep theirs there.
 */
export const EVERY = {
  /** The device list, while a screen that shows it is visible. */
  devices: 30_000,
  /** The box's blocked lists (« Bloqués », the Wi-Fi deny list), likewise. */
  blocked: 30_000,
  /** The Wi-Fi networks: they change when someone changes them (a write reads them again). */
  ssids: 5 * 60_000,
  /** The reserved Wi-Fi. */
  lock: 60_000,
  /** The reserved Wi-Fi while an add window or a change runs: it counts down. */
  lockWindow: 10_000,
  /** The open app's consumption sample (useUsageSampling), never with a refresh. */
  usageSample: 60_000,
  /** The month's figures, from the phone's core only (no box). */
  usageRead: 60_000,
} as const;

/**
 * A periodic read waits while its screen is not visible (useScreenVisible):
 * no `refetchInterval`, no read on the return to the app. Shown again, it
 * reads at once what is older than its rhythm: a tab left for ten minutes
 * does not wait another five for its networks. What was read a moment ago
 * is not read again.
 */
export function useCatchUp(
  visible: boolean,
  q: { dataUpdatedAt: number; isFetching: boolean; refetch: () => unknown },
  every: number | false,
  enabled = true,
) {
  const was = useRef(visible);
  const latest = useRef(q);
  // Before the effect below, in the same commit: the result it judges.
  useEffect(() => {
    latest.current = q;
  });
  useEffect(() => {
    const back = visible && !was.current;
    was.current = visible;
    const cur = latest.current;
    if (!back || !enabled || every === false || cur.isFetching || cur.dataUpdatedAt === 0) return;
    if (Date.now() - cur.dataUpdatedAt >= every) void cur.refetch();
  }, [visible, enabled, every]);
}
