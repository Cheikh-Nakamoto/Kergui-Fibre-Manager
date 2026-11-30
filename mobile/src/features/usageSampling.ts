import { focusManager, useQueryClient } from '@tanstack/react-query';
import { useEffect } from 'react';

import KerguiCore from '../../modules/kergui-core';
import { useSession } from '../session/store';
import { boxLinkOf } from './atHome';
import { EVERY } from './cadence';
import { keys, relaySampledWithin, sampleUsage, usageMeasurability, useRemoteMode } from './queries';

/**
 * Whether the Android watch (WatchService) samples the box's counters: it
 * does at each of its rounds, every WATCH_INTERVAL_SEC, app open or not.
 */
function watchSamples(): boolean {
  return typeof KerguiCore.watchEnabled === 'function' && KerguiCore.watchEnabled() === true;
}

/**
 * The open app's consumption sample (#155): one timer, every
 * EVERY.usageSample, once at the start, at home only. Never with a refresh
 * of a list. Nothing while the app is in the background, while the Android
 * watch samples (the demo's box is not the watch's) — but the one sample
 * that tells whether the box has counters at all, for Conso —, when the
 * relay sampled less than a minute ago (#139), or while the box was just
 * found gone. The month on screen is read again after a sample. Mounted
 * once, by the tabs.
 */
export function useUsageSampling() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const session = useSession((s) => s.session?.mode ?? null);
  const local = mode.decided && !mode.data && !!session;
  const demo = session === 'demo';
  useEffect(() => {
    if (!local) return;
    const round = async () => {
      if (!focusManager.isFocused()) return;
      const known = usageMeasurability();
      if (!demo && known !== null && watchSamples()) return;
      if (relaySampledWithin(EVERY.usageSample)) return;
      if (boxLinkOf(qc).skip()) return;
      const took = await sampleUsage();
      if (took || usageMeasurability() !== known) void qc.invalidateQueries({ queryKey: keys.usage });
    };
    void round();
    const id = setInterval(() => void round(), EVERY.usageSample);
    return () => clearInterval(id);
  }, [qc, local, demo]);
}
