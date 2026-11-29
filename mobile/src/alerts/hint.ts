import { t } from '../i18n';

/**
 * How often the Android watch reads the box (#140): a device that joins
 * just after a reading rings at the next one, and the household must hear of
 * it in under a minute. The device list takes about 1.5 s on the F6600P.
 * The service never goes below 10 s (WatchConfig.kt).
 */
export const WATCH_INTERVAL_SEC = 30;

/**
 * The sentence under « Alerter à chaque nouvel appareil » (#148): how often
 * the box is really checked. The Android watch (WatchService) reads it every
 * WATCH_INTERVAL_SEC seconds, app closed. About 15 minutes only where it is
 * true: Android may stop the watch while the battery optimisation holds the
 * app, and a phone without the watch checks from the background task, which
 * the system runs at most every 15 minutes.
 */
export function alertsHint({ nativeWatch, restricted }: { nativeWatch: boolean; restricted: boolean }): string {
  if (!nativeWatch) return t('settings.alertsHintPeriodic');
  if (restricted) return t('settings.alertsHintRestricted');
  return t('settings.alertsHint', { sec: WATCH_INTERVAL_SEC });
}
