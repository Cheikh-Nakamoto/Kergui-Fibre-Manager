import { useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { Keyboard, RefreshControl, ScrollView, StyleSheet, View } from 'react-native';
import { Button, Card, HelperText, Icon, Switch, Text, TextInput, useTheme } from 'react-native-paper';

import { home } from '../../core/client';
import { RemoteCommandError } from '../../core/remote';
import type { WiFiSSID } from '../../core/types';
import { useDemoRemote } from '../../features/demoRemote';
import { useBlockedDevices, useDevices, useRemoteMode, useSSIDsView, useUpdateSSID } from '../../features/queries';
import { refreshFromBox } from '../../features/relaySnapshot';
import { usePublishStatus } from '../../features/status';
import { lockKeys, useWiFiLock } from '../../features/wifiLock';
import { t } from '../../i18n';
import { wifiPasswordProblem } from '../../lib/boxPassword';
import { onNetwork } from '../../lib/format';
import { useGate } from '../../licensing/useGate';
import { ActionError } from '../../ui/ActionError';
import { confirm } from '../../ui/confirm';
import { LockedButton } from '../../ui/LockedButton';
import { Muted } from '../../ui/Muted';
import { PasswordInput } from '../../ui/PasswordInput';
import { useSession } from '../../session/store';
import { ErrorBanner } from '../../ui/ErrorBanner';
import { WifiSkeleton } from '../../ui/Skeleton';
import { UnblockAll } from '../../ui/UnblockAll';
import { useSemantic } from '../../ui/theme';
import { KCard } from '../../ui/KCard';
import { WiFiLockCard } from '../../ui/WiFiLockCard';
import { type NewWifiPassword, WifiPasswordDone } from '../../ui/WifiPasswordDone';

/**
 * One network. thisPhone: this phone is on it; last: it is the last one on.
 * Neither is turned off from here (#113): the app would lose the box, and
 * the core refuses it anyway.
 */
function SSIDCard({ ssid, remote, thisPhone, last }: { ssid: WiFiSSID; remote: boolean; thisPhone: boolean; last: boolean }) {
  const update = useUpdateSSID();
  // The relay refused it as not validated on this box model (#50): the
  // controls stay off and the sentence says why.
  const unverified = update.error instanceof RemoteCommandError && update.error.reason === 'unverified';
  const { guard, can } = useGate();
  const tones = useSemantic();
  const { colors } = useTheme();
  const [name, setName] = useState(ssid.name);
  const [editingPassword, setEditingPassword] = useState(false);
  const [password, setPassword] = useState('');
  const [passwordChanged, setPasswordChanged] = useState(false);
  // The screen after a new password (#123): what was just typed, in this
  // card's state only, dropped when that screen closes.
  const [newPassword, setNewPassword] = useState<NewWifiPassword | null>(null);
  const passwordProblem = wifiPasswordProblem(password);
  const locked = !!ssid.locked;
  const id = ssid.id;
  const keptOn = ssid.enabled && (thisPhone || last);
  // Shown locked before the tap (#120, audit H4): turning off and renaming
  // (SSID management), and the password, each its own Max feature.
  const manageLocked = !can('ssid_manage');
  const passwordLocked = !can('wifi_password');
  const offLocked = ssid.enabled && !keptOn && manageLocked;

  // The box's name wins once it changes (a rename here or elsewhere), but
  // only over a field nobody is editing: a refresh landing mid-typing (the
  // one after a rename, say) must not throw away what is being typed — with
  // selectTextOnFocus, the rest of the typing then replaced the whole name.
  const [boxName, setBoxName] = useState(ssid.name);
  if (boxName !== ssid.name) {
    setBoxName(ssid.name);
    if (name === boxName) setName(ssid.name);
  }

  // Turning a network off is Max (SSID management); turning it back on is
  // free forever, so a lapsed pass never leaves the Wi-Fi off. Only turning
  // it off is asked first (#119): it cuts the devices on it.
  const toggle = () => {
    if (keptOn) return;
    if (!ssid.enabled) return guard('network_on', () => update.mutate({ id, change: { enabled: true } }), t('wifi.enable'));
    return guard(
      'ssid_manage',
      async () => {
        const yes = await confirm({
          title: t('wifi.disableTitle', { name: ssid.name }),
          message: t('wifi.disableConfirm'),
          confirmLabel: t('wifi.disableYes'),
          destructive: true,
          icon: 'wifi-off',
        });
        if (yes) update.mutate({ id, change: { enabled: false } });
      },
      t('wifi.disable'),
    );
  };

  const newName = name.trim();
  const renaming = !!newName && newName !== ssid.name;
  const rename = () =>
    guard(
      'ssid_manage',
      async () => {
        // Leave the name field: the next tap on it selects the name again.
        Keyboard.dismiss();
        if (await confirm(t('wifi.renameConfirm', { name: ssid.name, newName }), t('wifi.renameYes'))) {
          update.mutate({ id, change: { name: newName } });
        }
      },
      t('wifi.rename'),
    );

  // The password is its own Max feature; the editor opens only when it is
  // unlocked, and the box's password is never shown.
  const openPassword = () =>
    guard(
      'wifi_password',
      () => {
        setPasswordChanged(false);
        setEditingPassword(true);
      },
      t('wifi.passwordChange'),
    );
  const closePassword = () => {
    setEditingPassword(false);
    setPassword('');
  };
  const savePassword = () =>
    guard(
      'wifi_password',
      async () => {
        if (passwordProblem) return;
        // Every device of the house must type it again (#123, audit H8);
        // this phone loses the Wi-Fi too (#113): the screen after it is
        // rarely seen then, so the next step is said first.
        const yes = await confirm({
          title: t('wifi.passwordTitle', { name: ssid.name }),
          message: thisPhone
            ? `${t('wifi.passwordConfirmThisPhone')} ${t('wifi.passwordThisPhone')}`
            : t('wifi.passwordConfirm'),
          confirmLabel: t('wifi.passwordYes'),
          destructive: true,
          icon: 'key-variant',
        });
        if (!yes) return;
        const sent = { name: ssid.name, password, hidden: ssid.hidden };
        update.mutate(
          { id, change: { password } },
          {
            onSuccess: () => {
              closePassword();
              setPasswordChanged(true);
              setNewPassword(sent);
            },
          },
        );
      },
      t('wifi.passwordChange'),
    );

  return (
    <KCard style={styles.card} testID={`wifi-ssid-${id}`}>
      <Card.Title
        titleVariant="titleMedium"
        title={ssid.name}
        subtitle={[ssid.band, ssid.security, ssid.hidden && t('wifi.hidden'), !ssid.enabled && t('wifi.disabled')]
          .filter(Boolean)
          .join(' · ')}
        right={() => (
          <View style={[styles.row, styles.switch]}>
            {/* Turning it off is locked: the lock on the switch itself (#120). */}
            {offLocked && !locked ? (
              <View testID={`wifi-ssid-switch-${id}-locked`}>
                <Icon source="lock" size={16} color={colors.onSurfaceVariant} />
              </View>
            ) : null}
            <Switch
              testID={`wifi-ssid-switch-${id}`}
              value={ssid.enabled}
              // Green: the network is on (#75).
              color={tones.connected.color}
              onValueChange={toggle}
              disabled={locked || unverified || update.isPending || keptOn}
              accessibilityLabel={ssid.name}
              accessibilityHint={offLocked && !locked ? t('pro.lockedShort') : undefined}
            />
          </View>
        )}
        subtitleNumberOfLines={2}
      />
      <Card.Content style={styles.content}>
        {thisPhone ? (
          <Text variant="bodySmall" testID={`wifi-ssid-this-phone-${id}`}>
            {t('wifi.thisPhone')}
          </Text>
        ) : last && ssid.enabled ? (
          <Text variant="bodySmall" testID={`wifi-ssid-last-${id}`}>
            {t('wifi.lastNetwork')}
          </Text>
        ) : null}
        {locked ? (
          <Text variant="bodySmall">{ssid.locked}</Text>
        ) : (
          <>
            <View style={styles.row}>
              <TextInput
                dense
                style={styles.grow}
                testID={`wifi-ssid-name-${id}`}
                label={t('wifi.name')}
                value={name}
                onChangeText={setName}
                autoCorrect={false}
                // Renaming usually replaces the whole name: select it.
                selectTextOnFocus
              />
              {manageLocked ? (
                <LockedButton label={t('wifi.rename')} onPress={rename} testID={`wifi-ssid-rename-${id}`} />
              ) : (
                <Button
                  mode="outlined"
                  testID={`wifi-ssid-rename-${id}`}
                  onPress={rename}
                  disabled={!renaming || unverified || update.isPending}
                >
                  {t('wifi.rename')}
                </Button>
              )}
            </View>
            {remote ? (
              <HelperText type="info" testID={`wifi-ssid-password-local-${id}`}>
                {t('remote.passwordLocal')}
              </HelperText>
            ) : editingPassword ? (
              <>
                {/* Shown while typing (#123): the household must type it again on every device. */}
                <PasswordInput
                  dense
                  shownAtFirst
                  testID={`wifi-ssid-password-${id}`}
                  label={t('wifi.newPassword')}
                  value={password}
                  onChangeText={setPassword}
                />
                {passwordProblem === 'ascii' || passwordProblem === 'long' ? (
                  <HelperText type="error" testID={`wifi-ssid-password-rule-${id}`}>
                    {passwordProblem === 'ascii' ? t('boxFirst.rule.ascii') : t('wifi.passwordLong')}
                  </HelperText>
                ) : null}
                <View style={styles.actions}>
                  <Button testID={`wifi-ssid-password-cancel-${id}`} onPress={closePassword} disabled={update.isPending}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    mode="contained"
                    testID={`wifi-ssid-password-save-${id}`}
                    onPress={savePassword}
                    loading={update.isPending}
                    disabled={update.isPending || !!passwordProblem}
                  >
                    {t('common.save')}
                  </Button>
                </View>
              </>
            ) : passwordLocked ? (
              <LockedButton
                label={t('wifi.passwordChange')}
                onPress={openPassword}
                testID={`wifi-ssid-password-open-${id}`}
                style={styles.start}
              />
            ) : (
              <Button
                mode="text"
                icon="key-variant"
                testID={`wifi-ssid-password-open-${id}`}
                onPress={openPassword}
                style={styles.start}
              >
                {t('wifi.passwordChange')}
              </Button>
            )}
            {passwordChanged ? (
              <HelperText type="info" testID={`wifi-ssid-password-done-${id}`}>
                {t('wifi.passwordChanged')}
              </HelperText>
            ) : null}
          </>
        )}
        <ActionError error={update.error} />
      </Card.Content>
      <WifiPasswordDone shown={newPassword} onClose={() => setNewPassword(null)} />
    </KCard>
  );
}

export default function WiFi() {
  const view = useSSIDsView();
  const ssids = { ...view, data: view.data?.ssids };
  // Through the household's relay (#50): the networks as the relay read
  // them; « Débloquer tous » and the Wi-Fi password stay at home.
  const remote = !!useRemoteMode().data;
  const demo = useSession((s) => s.session?.mode === 'demo');
  const demoRelay = useDemoRemote((s) => s.relay);
  // The network this phone is on, by the device list (#113): the device the
  // core marked Self. None through the relay: this phone is away.
  const devices = useDevices();
  const selfSSID = remote ? '' : (devices.data?.find((d) => d.Mark === 'Self')?.SSID ?? '');
  const enabledCount = (ssids.data ?? []).filter((s) => s.enabled).length;
  // The box's deny lists, for « Débloquer tous » (read at home only).
  const held = useBlockedDevices();
  // The closed Wi-Fi (#108, #134): its card lives here, always there (#145);
  // the visitors' networks are in its « Gérer » panel (#146). Its state is
  // read again with the networks at home.
  const lock = useWiFiLock();
  const qc = useQueryClient();
  const refresh = () => {
    // At home, the box's lists in one call to the core (#154).
    if (!remote) home.arm();
    void ssids.refetch();
    if (!remote) {
      void held.refetch();
      void lock.refetch();
    } else {
      // The relay reads the box for it, not the hub's snapshot (#151).
      refreshFromBox(qc, 'wifi_lock');
      void qc.invalidateQueries({ queryKey: lockKeys.remote });
    }
  };

  // The pill in the top bar (#147): through the relay, when it read the
  // networks (the relay's state comes from Appareils); a read that failed
  // while the networks stay on screen.
  const error = ssids.error;
  usePublishStatus(
    'wifi',
    view.data === undefined && !error
      ? null
      : remote
        ? { where: 'relay', readAt: view.data?.asOf ?? null, error, retry: refresh }
        : demo && demoRelay
          ? { where: 'demoRelay', readAt: view.dataUpdatedAt || null, relay: { state: 'active', name: demoRelay }, error, retry: refresh }
          : { where: 'home', readAt: view.heldAt ?? (view.dataUpdatedAt || null), held: !!view.heldAt, relay: null, error, retry: refresh },
  );

  // The first load (#135): the reserved Wi-Fi's card and the networks'
  // shape. A refresh keeps the networks (keepPreviousData), never this.
  const firstLoad = view.isPending && !view.error;

  return (
    <ScrollView refreshControl={<RefreshControl refreshing={ssids.isFetching} onRefresh={refresh} />}>
      {/* The top of the tab, for the Maestro flows to scroll back to. */}
      <View testID="wifi-top" style={styles.topMark} />
      {/* Where the networks were read and when: the pill in the top bar
          (#147); a banner only when there are none to show. */}
      {view.data === undefined ? <ErrorBanner error={ssids.error} onRetry={ssids.refetch} /> : null}
      {firstLoad ? (
        <WifiSkeleton />
      ) : (
        <>
          {/* « Wi-Fi réservé à la maison »: its state, its action and panel,
              « Voir les appareils de la maison » (#134: no more at the top of
              Appareils); through the relay, read-only (#145). */}
          <WiFiLockCard />
          {/* No switch for the box's filter (#115): Kergui keeps it on itself.
              The way to undo every block reads the box's lists, at home only. */}
          {remote ? (
            <HelperText type="info" testID="wifi-unblock-all-local">
              {t('remote.unblockAllLocal')}
            </HelperText>
          ) : (
            <UnblockAll />
          )}
          <View style={styles.list} testID="wifi-screen">
            {(ssids.data ?? []).map((s) => (
              <SSIDCard key={s.id} ssid={s} remote={remote} thisPhone={onNetwork(selfSSID, s)} last={s.enabled && enabledCount <= 1} />
            ))}
            {ssids.data && ssids.data.length === 0 ? <Muted style={styles.empty}>{t('wifi.empty')}</Muted> : null}
            {/* « Réseaux des visiteurs » left the bottom of the tab for the
                « Gérer » panel (#146), with « Appareils de la maison ». */}
          </View>
        </>
      )}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  topMark: { height: 1 },
  list: { padding: 12, gap: 12 },
  card: {},
  content: { gap: 8 },
  row: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  grow: { flex: 1 },
  actions: { flexDirection: 'row', justifyContent: 'flex-end', gap: 8 },
  start: { alignSelf: 'flex-start' },
  switch: { marginRight: 16 },
  empty: { textAlign: 'center', marginTop: 32 },
});
