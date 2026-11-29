import { router } from 'expo-router';
import { useMemo, useState } from 'react';
import { FlatList, Pressable, RefreshControl, StyleSheet, View } from 'react-native';
import { IconButton, Searchbar, Text, useTheme } from 'react-native-paper';

import { useDemoRemote } from '../../features/demoRemote';
import { useBlockedDevices, useDevices, useHouseholdLabels, useRemoteMode, useUsage, useUsageMonth } from '../../features/queries';
import { usePublishStatus } from '../../features/status';
import { t } from '../../i18n';
import { formatBytes } from '../../lib/format';
import {
  measuredBy,
  monthLabel,
  OLDEST_MONTHS_BACK,
  periodOf,
  shiftPeriod,
  splitLine,
  totalBytes,
  usageRows,
  type KnownDevice,
  type UsageRow,
} from '../../lib/usage';
import { useNow } from '../../lib/useNow';
import { useGate } from '../../licensing/useGate';
import { useSession } from '../../session/store';
import { ErrorBanner } from '../../ui/ErrorBanner';
import { Mono } from '../../ui/Mono';
import { Muted } from '../../ui/Muted';
import { UsageSkeleton } from '../../ui/Skeleton';

// The Conso tab (RFC-006): the current month per device, most first, is
// free. Going back to an earlier month (up to the 13 the core keeps) is the
// Max monthly filter: without it the arrow shows a lock, the screen reader
// says « pas disponible pour votre compte », and a tap the one neutral
// sentence, titled « Mois précédent » (#120). The figures are what Kergui
// counted while it ran, a minimum, and the screen says so and who counted:
// this phone, the relay, or both — at home and through the relay alike, the
// core merges the two day by day, a day both saw counted once (#149).

function Row({ r, measurable }: { r: UsageRow; measurable: boolean }) {
  const theme = useTheme();
  const open = r.device ? () => router.push({ pathname: '/device/[mac]', params: { mac: r.mac } }) : undefined;
  const figures = measurable ? formatBytes(r.bytes) : '—';
  // ↑ / ↓ alone only when they cover the whole figure (#149): the direction
  // is kept since late November, and figures from an older backup have none.
  const split = splitLine(r);
  const detail =
    !measurable || r.bytes === 0
      ? t('usage.nothing')
      : split.kind === 'all'
        ? t('usage.split', { sent: formatBytes(split.sent), received: formatBytes(split.received) })
        : split.kind === 'part'
          ? split.since
            ? t('usage.splitSince', { sent: formatBytes(split.sent), received: formatBytes(split.received), date: split.since })
            : t('usage.splitPart', { sent: formatBytes(split.sent), received: formatBytes(split.received) })
          : '';
  // Read aloud as it is titled (#133): its name, never its MAC.
  return (
    <Pressable
      onPress={open}
      disabled={!open}
      style={styles.row}
      testID={`usage-row-${r.mac}`}
      accessibilityRole="button"
      accessibilityLabel={detail ? `${r.name}, ${figures}, ${detail}` : `${r.name}, ${figures}`}
    >
      <View style={styles.rowHead}>
        <Text variant="titleMedium" numberOfLines={1} style={styles.name} testID={`usage-name-${r.mac}`}>
          {r.name}
        </Text>
        <Text variant="titleMedium" testID={`usage-bytes-${r.mac}`}>
          {figures}
        </Text>
      </View>
      <View style={[styles.track, { backgroundColor: theme.colors.surfaceVariant }]}>
        <View style={[styles.bar, { width: `${Math.round(r.share * 100)}%`, backgroundColor: theme.colors.primary }]} />
      </View>
      {r.bare ? (
        // Only its MAC tells it apart (#133): under the title, as in the
        // « Bloqués, absents du réseau » rows (#121).
        <Text variant="bodySmall" style={{ color: theme.colors.onSurfaceVariant }} testID={`usage-mac-${r.mac}`}>
          <Mono>{r.mac}</Mono>
        </Text>
      ) : null}
      {detail ? (
        <Text variant="bodySmall" style={{ color: theme.colors.onSurfaceVariant }} testID={`usage-split-${r.mac}`}>
          {detail}
        </Text>
      ) : null}
    </Pressable>
  );
}

export default function UsageTab() {
  const theme = useTheme();
  const devices = useDevices();
  const { guard, can } = useGate();
  const now = useNow();
  const locked = !can('monthly_filter');
  // Through the household's relay (#50): this month, as the relay measured
  // it; the past months are read at home.
  const remote = !!useRemoteMode().data;
  const demo = useSession((s) => s.session?.mode === 'demo');
  const demoRelay = useDemoRemote((s) => s.relay);
  // How many months back the screen shows: 0 is this month (free). A pass
  // that lapses while a past month is shown brings the screen back to this one.
  const [picked, setBack] = useState(0);
  const back = locked ? 0 : picked;
  const period = shiftPeriod(periodOf(new Date(now)), -back);
  const current = useUsage();
  const past = useUsageMonth(period, back > 0 && can('monthly_filter'));
  const usage = back > 0 ? past : current;
  const [query, setQuery] = useState('');

  // Devices the box no longer lists (blocked, away) keep a name (#133): the
  // household's, else the one the box's blocked list knows.
  const labels = useHouseholdLabels();
  const held = useBlockedDevices();
  const known = useMemo<KnownDevice[]>(
    () => [
      ...(labels.data ?? []).map((l) => ({ mac: l.mac, CustomName: l.name })),
      ...(held.data ?? []).map((b) => ({ mac: b.mac, Hostname: b.name })),
    ],
    [labels.data, held.data],
  );

  const measurable = usage.data?.measurable ?? true;
  const all = usage.data?.usage;
  const rows = useMemo(() => usageRows(devices.data ?? [], all ?? [], query, known), [devices.data, all, query, known]);
  const total = totalBytes(all ?? []);
  // Who measured (#149): this phone, the relay, or both merged day by day.
  const by = measuredBy(all ?? [], !!usage.data?.relayOnly);

  const refresh = () => {
    void usage.refetch();
    void devices.refetch();
  };
  // The pill in the top bar (#147): through the relay, when it measured
  // this month (the relay's state comes from Appareils); a read that failed
  // while the figures stay on screen.
  const error = usage.error ?? devices.error;
  // A past month is read once: only this month's figures are kept through a switch.
  const heldAt = back > 0 ? null : current.heldAt;
  usePublishStatus(
    'usage',
    usage.data === undefined && !error
      ? null
      : remote
        ? { where: 'relay', readAt: current.data?.asOf ?? null, error, retry: refresh }
        : demo && demoRelay
          ? { where: 'demoRelay', readAt: current.dataUpdatedAt || null, relay: { state: 'active', name: demoRelay }, error, retry: refresh }
          : { where: 'home', readAt: heldAt ?? (usage.dataUpdatedAt || null), held: !!heldAt, relay: null, error, retry: refresh },
  );

  const previous = () =>
    guard('monthly_filter', () => setBack((b) => Math.min(b + 1, OLDEST_MONTHS_BACK)), t('usage.prevMonth'));
  // Coming back towards this month needs nothing: this month is free.
  const next = () => setBack((b) => Math.max(b - 1, 0));

  // The month's first load (#135): its total and rows' shape under the
  // search and the month. A refresh keeps the figures (keepPreviousData);
  // a past month the screen does not ask for (idle) is not loading.
  const firstLoad = usage.isPending && !usage.error && (back === 0 || usage.fetchStatus !== 'idle');

  const empty = usage.isFetching || devices.isFetching ? undefined : query.trim() ? t('usage.noMatch') : t('devices.empty');

  return (
    <View style={{ flex: 1 }} testID="usage-screen">
      {/* Where the figures were measured and when: the pill in the top bar
          (#147); a banner only when there are none to show. */}
      {usage.data === undefined ? <ErrorBanner error={error} onRetry={refresh} /> : null}
      <Searchbar
        placeholder={t('devices.search')}
        accessibilityLabel={t('devices.search')}
        value={query}
        onChangeText={setQuery}
        style={styles.search}
        testID="usage-search"
      />
      <View style={styles.months}>
        <IconButton
          icon={locked ? 'lock' : 'chevron-left'}
          onPress={previous}
          disabled={remote || back >= OLDEST_MONTHS_BACK}
          accessibilityLabel={t(locked ? 'usage.prevMonthLocked' : 'usage.prevMonth')}
          testID="usage-month-prev"
        />
        <Text variant="titleSmall" style={styles.month} testID="usage-month">
          {monthLabel(period)}
        </Text>
        <IconButton
          icon="chevron-right"
          onPress={next}
          disabled={back === 0}
          accessibilityLabel={t('usage.nextMonth')}
          testID="usage-month-next"
        />
      </View>
      {firstLoad ? (
        <UsageSkeleton />
      ) : (
        <>
          <View style={styles.header}>
            {remote ? (
              <Text variant="bodySmall" testID="usage-remote-history">
                {t('remote.historyLocal')}
              </Text>
            ) : null}
            {measurable ? (
              <Text variant="titleMedium" testID={back > 0 ? 'usage-month-past' : 'usage-total'}>
                {back > 0
                  ? t('usage.totalMonth', { month: monthLabel(period), total: formatBytes(total) })
                  : t('usage.total', { total: formatBytes(total) })}
              </Text>
            ) : (
              <Text variant="bodyMedium" testID="usage-unsupported">
                {t('usage.unsupported')}
              </Text>
            )}
            <Text variant="bodySmall" style={{ color: theme.colors.onSurfaceVariant }} testID="usage-estimate">
              {t(by === 'both' ? 'usage.estimateBoth' : by === 'relay' ? 'usage.estimateRelay' : 'usage.estimate')}
            </Text>
            {measurable && usage.data && total === 0 ? (
              <Text variant="bodySmall" style={{ color: theme.colors.onSurfaceVariant }} testID="usage-empty">
                {t(back > 0 ? 'usage.emptyMonth' : 'usage.empty')}
              </Text>
            ) : null}
          </View>
          <FlatList
            data={rows}
            keyExtractor={(r) => r.mac}
            renderItem={({ item }) => <Row r={item} measurable={measurable} />}
            refreshControl={<RefreshControl refreshing={usage.isFetching} onRefresh={refresh} />}
            ListEmptyComponent={empty ? <Muted style={styles.emptyList}>{empty}</Muted> : undefined}
          />
        </>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  search: { margin: 12, marginBottom: 0 },
  months: { flexDirection: 'row', alignItems: 'center', justifyContent: 'center' },
  month: { minWidth: 140, textAlign: 'center' },
  header: { marginHorizontal: 16, marginBottom: 8, gap: 4 },
  row: { paddingHorizontal: 16, paddingVertical: 10, gap: 6 },
  rowHead: { flexDirection: 'row', alignItems: 'center', gap: 12 },
  name: { flex: 1 },
  track: { height: 6, borderRadius: 3, overflow: 'hidden' },
  bar: { height: 6, borderRadius: 3 },
  emptyList: { textAlign: 'center', marginTop: 32 },
});
