import { useMemo, useState } from 'react';
import { Pressable, ScrollView, StyleSheet, View } from 'react-native';
import { Button, Icon, Modal, Portal, Text, useTheme } from 'react-native-paper';

import { ageWords } from '../features/remote';
import { statusOf, pillAgo, sourceFor, useStatus, type PillStatus, type StatusSource, type TabName } from '../features/status';
import { errorMessage, t } from '../i18n';
import { clockTime } from '../lib/format';
import { useNow } from '../lib/useNow';
import { useSession } from '../session/store';
import { ErrorText } from './ErrorText';
import { Muted } from './Muted';
import { TARGET } from './targets';
import { radius, useSemantic } from './theme';

// The pill in each tab's top bar (#147): where the phone reads the box from
// and how long ago, in a rounded pill beside the bell — the only place that
// says it; the content keeps its room for the lists. Its icon and words say
// the state, never its colour alone; the screen reader reads its words and
// that a touch opens the detail. Touched, a small panel: when it was read,
// the relay used, a read that failed (« Réessayer »), and what is set only
// at home.

/** The pill of the tab shown, as its screen told it (features/status.ts). */
export function TabStatus({ tab }: { tab: TabName }) {
  // The store's map, stable between changes; the tab's source made from it.
  const byTab = useStatus((s) => s.byTab);
  const source = useMemo(() => sourceFor(byTab, tab), [byTab, tab]);
  if (!source) return null;
  return <StatusPill source={source} />;
}

/** One pill and, touched, its panel. */
export function StatusPill({ source }: { source: StatusSource }) {
  const tones = useSemantic();
  const now = useNow(15_000);
  const [open, setOpen] = useState(false);
  const status = statusOf(source, now);
  const tone = tones[status.role];
  return (
    <>
      <Pressable
        onPress={() => setOpen(true)}
        style={styles.target}
        accessibilityRole="button"
        accessibilityLabel={status.label}
        accessibilityHint={t('pill.hint')}
        testID="status-pill"
      >
        <View style={[styles.pill, { backgroundColor: tone.container, borderColor: tone.color }]}>
          <Icon source={status.icon} size={16} color={tone.onContainer} />
          <Text variant="labelMedium" numberOfLines={2} style={[styles.label, { color: tone.onContainer }]} testID={`status-pill-${status.key}`}>
            {status.label}
          </Text>
        </View>
      </Pressable>
      {open ? <StatusPanel source={source} status={status} now={now} onClose={() => setOpen(false)} /> : null}
    </>
  );
}

function StatusPanel({ source, status, now, onClose }: { source: StatusSource; status: PillStatus; now: number; onClose: () => void }) {
  const { colors } = useTheme();
  const demo = useSession((s) => s.session?.mode === 'demo');
  const relay = source.relay ?? null;
  const readAt = source.readAt ? new Date(source.readAt).toISOString() : null;
  const retry = source.error && source.retry ? source.retry : null;
  return (
    <Portal>
      <Modal
        visible
        onDismiss={onClose}
        style={styles.modal}
        contentContainerStyle={[styles.sheet, { backgroundColor: colors.elevation.level2, borderColor: colors.outlineVariant }]}
        testID="status-panel"
      >
        <ScrollView contentContainerStyle={styles.body}>
          <Text variant="titleMedium" testID="status-panel-title">
            {status.label}
          </Text>
          {source.error ? <ErrorText message={errorMessage(source.error)} padding="none" testID="status-panel-error" /> : null}
          <Text variant="bodyMedium" testID="status-panel-read">
            {readAt && status.ageS !== null
              ? t('pill.readAt', { time: clockTime(readAt), ago: pillAgo(status.ageS) })
              : source.where === 'relay'
                ? t('remote.noList')
                : t('pill.notRead')}
          </Text>
          {status.stale && status.ageS !== null ? (
            <Text variant="bodyMedium" testID="status-panel-stale">
              {t('remote.stale', { age: ageWords(status.ageS) })}
            </Text>
          ) : null}
          {source.where === 'home' ? <Text variant="bodyMedium">{t(demo ? 'pill.demoHome' : 'pill.homeDetail')}</Text> : null}
          {source.where === 'demoRelay' ? (
            <>
              {relay?.name ? <Text variant="bodyMedium" testID="status-panel-relay">{t('pill.relayUsed', { name: relay.name })}</Text> : null}
              <Text variant="bodyMedium">{t('remote.demoNote')}</Text>
            </>
          ) : null}
          {source.where === 'relay' ? <RelayLines relay={relay} /> : null}
          {source.where === 'relay' ? (
            <View style={styles.homeOnly} testID="status-panel-home-only">
              <Text variant="titleSmall">{t('pill.homeOnlyTitle')}</Text>
              {(['pill.homeOnly.unblockAll', 'pill.homeOnly.password', 'pill.homeOnly.history'] as const).map((k) => (
                <View key={k} style={styles.bullet}>
                  <Icon source="home-outline" size={16} color={colors.onSurfaceVariant} />
                  <Muted variant="bodyMedium">{t(k)}</Muted>
                </View>
              ))}
            </View>
          ) : null}
          <View style={styles.actions}>
            {retry ? (
              <Button
                mode="contained"
                icon="refresh"
                onPress={() => {
                  onClose();
                  retry();
                }}
                testID="status-panel-retry"
              >
                {t('common.retry')}
              </Button>
            ) : null}
            <Button mode="text" onPress={onClose} testID="status-panel-close">
              {t('common.close')}
            </Button>
          </View>
        </ScrollView>
      </Modal>
    </Portal>
  );
}

/** The relay used, and its state in a sentence when it is not active. */
function RelayLines({ relay }: { relay: StatusSource['relay'] }) {
  const name = relay?.name;
  let state: string | null = null;
  switch (relay?.state) {
    case 'paused':
      state = t('remote.paused');
      break;
    case 'standby':
      state = t('remote.standby');
      break;
    case 'offline':
      state = t('remote.offline', { time: clockTime(relay.lastSeenAt), age: ageWords(relay.ageSeconds ?? 0) });
      break;
    case 'none':
      state = t('remote.none');
      break;
    default:
      state = null;
  }
  return (
    <>
      {name ? (
        <Text variant="bodyMedium" testID="status-panel-relay">
          {t('pill.relayUsed', { name })}
        </Text>
      ) : null}
      {state ? (
        <Text variant="bodyMedium" testID={`status-panel-relay-${relay?.state}`}>
          {state}
        </Text>
      ) : (
        <Text variant="bodyMedium">{t('pill.relayDetail')}</Text>
      )}
    </>
  );
}

const styles = StyleSheet.create({
  // 48 dp to touch (#125), however small the pill drawn in it.
  target: { minHeight: TARGET, justifyContent: 'center', flexShrink: 1, paddingHorizontal: 4 },
  pill: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    paddingHorizontal: 10,
    paddingVertical: 4,
    minHeight: 28,
    borderRadius: 999,
    borderWidth: 1,
    flexShrink: 1,
  },
  label: { flexShrink: 1 },
  modal: { justifyContent: 'flex-end', margin: 0 },
  sheet: { borderTopLeftRadius: radius.lg, borderTopRightRadius: radius.lg, borderWidth: 1, maxHeight: '80%' },
  body: { padding: 16, gap: 12 },
  homeOnly: { gap: 6 },
  bullet: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  actions: { flexDirection: 'row', justifyContent: 'flex-end', flexWrap: 'wrap', gap: 8 },
});
