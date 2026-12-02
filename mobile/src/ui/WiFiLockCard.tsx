import { router } from 'expo-router';
import { useEffect, useMemo, useState } from 'react';
import { ScrollView, StyleSheet, View } from 'react-native';
import { Button, Card, Checkbox, List, Modal, Portal, Switch, Text, TouchableRipple, useTheme } from 'react-native-paper';

import { api } from '../core/client';
import type { Device, WiFiLockCloseRequest, WiFiLockStatus } from '../core/types';
import { useDevices, useRemoteMode } from '../features/queries';
import {
  useBoxKey,
  useLockAction,
  useLockCard,
  useLockPanel,
  useLockPrefs,
  useReservePreview,
  type VisitorAnswer,
} from '../features/wifiLock';
import { ageWords, freshness } from '../features/remote';
import { t } from '../i18n';
import { deviceIcon } from '../lib/deviceName';
import { displayName } from '../lib/format';
import {
  defaultSelection,
  lockView,
  networkRows,
  networkStates,
  onNetworks,
  phoneNetworks,
  reserveCheck,
  reserveConfirmBody,
  selectionCount,
  toggleNetwork,
  toggleSelection,
  visitorCandidates,
  type LockView,
  type NetworkRows,
  type Selection,
  type VisitorCandidate,
} from '../lib/trust';
import { useNow } from '../lib/useNow';
import { wifiQrValue } from '../lib/wifiQr';
import { useGate } from '../licensing/useGate';
import { ActionError } from './ActionError';
import { confirm } from './confirm';
import { Fold } from './Fold';
import { GoTo } from './GoTo';
import { KCard } from './KCard';
import { LockedButton } from './LockedButton';
import { Muted } from './Muted';
import { PasswordInput } from './PasswordInput';
import { QrCode } from './QrCode';
import { LockCardSkeleton } from './Skeleton';
import { StateBadge } from './StateMarks';
import { fontFamilies, radius, useSemantic } from './theme';

/** Minutes left in the add window, from its deadline, rounded up (R12). */
function minutesLeft(s: WiFiLockStatus, now: number): number {
  const until = Date.parse(s.window.until);
  if (Number.isNaN(until)) return s.window.minutes_left;
  return Math.max(1, Math.ceil((until - now) / 60_000));
}

/**
 * The box's Wi-Fi at the top of the Wi-Fi tab (#108; #134 moved it there
 * from the top of the device list, #111 R3): a full-width card titled
 * « Wi-Fi réservé à la maison », the box's state under it with an icon and a
 * word, and one button that says what can be done (« Réserver mon Wi-Fi »,
 * « Gérer »), which opens the panel. Nothing changes without a second gesture.
 *
 * Always there (#145): through the relay, the state it read with its time
 * and « Se règle à la maison », without a button (the relay refuses the
 * writes until the box model's are verified); on a box that cannot reserve
 * its Wi-Fi (D11), one short line; before the first read, a skeleton.
 *
 * Whether the panel is open is this card's own state: a switch between home
 * and the relay never opens it by itself, and leaves it open read-only.
 */
export function WiFiLockCard() {
  const card = useLockCard();
  const now = useNow(15_000);
  const box = useBoxKey();
  const prefs = useLockPrefs();
  const tones = useSemantic();
  const { can } = useGate();
  const [open, setOpen] = useState(false);
  // Asked to open from another screen (« Voici les appareils »): the request
  // is taken from the store at once, and served at the next render or never,
  // so the panel cannot open later by itself. Asked to close (a way out of it
  // to another tab): closed.
  const [requested, setRequested] = useState(() => useLockPanel.getState().open);
  useEffect(() => {
    if (useLockPanel.getState().open) useLockPanel.setState({ open: false });
    return useLockPanel.subscribe((p, before) => {
      if (p.closes !== before.closes) setOpen(false);
      if (p.open) {
        useLockPanel.setState({ open: false });
        setRequested(true);
      }
    });
  }, []);
  useEffect(() => {
    void prefs.load();
  }, [prefs]);
  const s = card.kind === 'home' || card.kind === 'relay' ? card.status : null;
  const away = card.kind === 'relay';
  if (requested) {
    setRequested(false);
    if (s && !away) setOpen(true);
  }
  // Nothing to show in it: it closes, and stays closed when the state comes back.
  if (open && !s) setOpen(false);

  if (card.kind === 'pending') {
    return (
      <View style={styles.cardWrap}>
        <LockCardSkeleton />
      </View>
    );
  }
  if (card.kind === 'unable') {
    return (
      <View style={styles.cardWrap}>
        <KCard testID="lock-card-unable">
          <Card.Content style={styles.content}>
            <Muted variant="bodyMedium">{t('lock.unable')}</Muted>
          </Card.Content>
        </KCard>
      </View>
    );
  }
  const asOf = card.kind === 'relay' ? card.asOf : null;
  const v = s ? lockView(s.state === 'window' ? { ...s, window: { ...s.window, minutes_left: minutesLeft(s, now) } } : s) : null;
  const reviewed = !!prefs.byBox[box]?.reviewed;
  // The one action the button names, when it is possible.
  const offer = !away && !!v && v.state === 'open' && !v.foundOpen && can('wifi_lock');
  const hide = () => setOpen(false);
  return (
    <View style={styles.cardWrap}>
      <KCard testID="lock-card">
        <Card.Content style={styles.content}>
          <View style={styles.head}>
            {v ? <StateBadge role={v.role} icon={v.icon} accessibilityLabel={v.title} testID="lock-badge" /> : null}
            <View style={styles.headText}>
              <Text variant="titleMedium" testID="lock-title">
                {t('lock.title')}
              </Text>
              {v ? (
                <Text variant="bodyLarge" style={v.role === 'connected' ? { color: tones.connected.color } : undefined} testID="lock-state">
                  {v.title}
                </Text>
              ) : null}
            </View>
          </View>
          {v ? (
            <Text variant="bodyMedium" testID="lock-line">
              {v.line}
            </Text>
          ) : null}
          {v?.state === 'closed' && s && !v.foundOpen ? <NetworkStates status={s} testID="lock-networks" /> : null}
          {v?.ended ? (
            <Text variant="bodyMedium" testID="lock-ended">
              {t('lock.ended')}
            </Text>
          ) : null}
          {v?.foundOpen && s && !away ? <FoundOpen status={s} /> : null}
          {v?.foundOpen && away ? (
            <Text variant="titleSmall" testID="lock-found-open">
              {t('lock.foundOpenAway')}
            </Text>
          ) : null}
          {away ? (
            <ReadOnly asOf={asOf} now={now} testID="lock" />
          ) : (
            <>
              <View style={styles.row}>
                <Button mode="contained" icon={offer ? 'home-lock' : 'tune-variant'} onPress={() => setOpen(true)} testID="lock-manage">
                  {t(offer ? 'lock.reserveShort' : 'lock.manage')}
                </Button>
                {prefs.loaded && !reviewed ? (
                  <Button mode="text" icon="home-account" onPress={() => router.push('/house-devices')} testID="lock-review">
                    {t('lock.review')}
                  </Button>
                ) : null}
              </View>
              {prefs.loaded && !reviewed ? <Muted variant="bodySmall">{t('lock.reviewHint')}</Muted> : null}
            </>
          )}
        </Card.Content>
      </KCard>
      {open && s && v ? <LockPanel status={s} view={v} away={away ? { asOf, now } : null} onClose={hide} /> : null}
    </View>
  );
}

/** Which network is reserved and which stays open with its password (#171). */
function NetworkStates({ status, testID }: { status: WiFiLockStatus; testID: string }) {
  const { line } = networkStates(status);
  if (!line) return null;
  return (
    <Text variant="bodyMedium" testID={testID}>
      {line}
    </Text>
  );
}

/** Through the relay (#145): when it was read, and where it is changed. */
function ReadOnly({ asOf, now, testID }: { asOf: string | null; now: number; testID: string }) {
  const { ageS } = freshness(asOf, now);
  return (
    <>
      {ageS !== null ? (
        <Muted variant="bodySmall" testID={`${testID}-remote`}>
          {t('lock.readAgo', { age: ageWords(ageS) })}
        </Muted>
      ) : null}
      <Muted variant="bodySmall" testID={`${testID}-at-home`}>
        {t('lock.atHomeOnly')}
      </Muted>
    </>
  );
}

/**
 * Reserved, then opened outside Kergui: the box's page, a phone at home
 * (#132, the owner's decision on #106). Kergui never closes it on its own:
 * it asks, and « Le refermer » is the reservation again — its preview, the
 * one confirmation, then the close — with the household's own choices of
 * visitors' networks. Max, like any reservation; the cadenas opens nothing.
 */
function FoundOpen({ status }: { status: WiFiLockStatus }) {
  const act = useLockAction();
  const mode = useRemoteMode();
  const { guard, can } = useGate();
  const [why, setWhy] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);
  const [failed, setFailed] = useState<unknown>(null);
  const reclose = () =>
    guard(
      'wifi_lock',
      async () => {
        const req: WiFiLockCloseRequest = { visitor_aps: status.visitor_aps, visitors_closed: status.visitors_closed };
        setWhy(null);
        setFailed(null);
        setChecking(true);
        try {
          const p = await api.wifiLockPreview(req);
          const check = reserveCheck(p, { viaRelay: false, hasRelay: !!mode.household });
          if (!check.ok) {
            setWhy(check.why);
            return;
          }
          const yes = await confirm({
            title: t('lock.confirmTitle'),
            message: reserveConfirmBody(p.devices.length, p.networks ?? [], p.closed_aps, status.aps),
            confirmLabel: t('lock.confirmYes'),
            icon: 'home-lock',
          });
          if (yes) act.mutate({ kind: 'reserve', req });
        } catch (e) {
          setFailed(e);
        } finally {
          setChecking(false);
        }
      },
      t('lock.reclose'),
    );
  return (
    <View style={styles.actions} testID="lock-found-open-block">
      <Text variant="titleSmall" testID="lock-found-open">
        {t('lock.foundOpen')}
      </Text>
      <Muted variant="bodySmall">{t('lock.foundOpenLine')}</Muted>
      {can('wifi_lock') ? (
        <Button
          mode="contained"
          icon="home-lock"
          onPress={reclose}
          loading={checking || act.isPending}
          disabled={checking || act.isPending}
          testID="lock-reclose"
        >
          {t('lock.reclose')}
        </Button>
      ) : (
        <LockedButton label={t('lock.reclose')} onPress={reclose} testID="lock-reclose" />
      )}
      {why ? (
        <Text variant="bodySmall" testID="lock-reclose-why">
          {why}
        </Text>
      ) : null}
      <ActionError error={failed ?? act.error} />
    </View>
  );
}

/**
 * The panel at the bottom of the screen: the box's state, and what can be
 * done from it. away: through the relay, read-only (#145).
 */
function LockPanel({
  status,
  view,
  away,
  onClose,
}: {
  status: WiFiLockStatus;
  view: LockView;
  away: { asOf: string | null; now: number } | null;
  onClose: () => void;
}) {
  const { colors } = useTheme();
  return (
    <Portal>
      <Modal
        visible
        onDismiss={onClose}
        style={styles.modal}
        contentContainerStyle={[styles.sheet, { backgroundColor: colors.elevation.level2, borderColor: colors.outlineVariant }]}
        testID="lock-panel"
      >
        <ScrollView contentContainerStyle={styles.body} testID="lock-panel-scroll">
          <Text variant="titleMedium" testID="lock-panel-state">
            {view.title}
          </Text>
          <Text variant="bodyMedium">{view.line}</Text>
          {view.state === 'closed' ? <NetworkStates status={status} testID="lock-panel-networks" /> : null}
          {away ? <ReadOnly asOf={away.asOf} now={away.now} testID="lock-panel" /> : null}
          {!away && view.state === 'closed' ? <Reserved onClose={onClose} /> : null}
          {!away && view.state === 'window' ? <AddWindow status={status} /> : null}
          {!away && (view.state === 'open' || view.state === 'busy') ? <Open status={status} view={view} onClose={onClose} /> : null}
          <PanelLinks away={!!away} onClose={onClose} />
          <Muted variant="bodySmall" testID="lock-cable">
            {t('lock.cable')}
          </Muted>
          <Button mode="text" onPress={onClose} style={styles.end} testID="lock-panel-cancel">
            {t('common.cancel')}
          </Button>
        </ScrollView>
      </Modal>
    </Portal>
  );
}

/**
 * A screen of the panel's, closed first (a Paper Portal is drawn above every
 * screen); left, it opens the panel again (then=panel, #146).
 */
function fromPanelTo(pathname: '/house-devices' | '/wifi-visitors', onClose: () => void) {
  onClose();
  router.push({ pathname, params: { then: 'panel' } });
}

/**
 * Always in the panel (#146): « Appareils de la maison », where a device is
 * taken out of the house (the one way once the review is done), and
 * « Réseaux des visiteurs » (no more at the bottom of the Wi-Fi tab).
 * Through the relay they stay, off: both are changed at home only, nothing
 * is written through it.
 */
function PanelLinks({ away, onClose }: { away: boolean; onClose: () => void }) {
  const { colors } = useTheme();
  const off = away ? { color: colors.onSurfaceDisabled } : undefined;
  const links = [
    { to: '/house-devices', title: t('lock.houseTitle'), hint: t('lock.houseHint'), icon: 'home-account', testID: 'lock-panel-house' },
    { to: '/wifi-visitors', title: t('lock.visitorsTitle'), hint: t('lock.visitorsSettingsHint'), icon: 'account-group-outline', testID: 'lock-panel-visitors' },
  ] as const;
  return (
    <View testID="lock-panel-links">
      {links.map((l) => (
        <List.Item
          key={l.to}
          title={l.title}
          description={l.hint}
          descriptionNumberOfLines={3}
          titleStyle={off}
          descriptionStyle={off}
          left={(p) => <List.Icon {...p} icon={l.icon} color={off?.color ?? p.color} />}
          right={(p) => <List.Icon {...p} icon="chevron-right" color={off?.color ?? p.color} />}
          onPress={away ? undefined : () => fromPanelTo(l.to, onClose)}
          disabled={away}
          accessibilityRole="button"
          accessibilityState={{ disabled: away }}
          testID={l.testID}
        />
      ))}
    </View>
  );
}

/** Reserved: reopen (free, even with a lapsed pass), or let one device in for 5 minutes (Max). */
function Reserved({ onClose }: { onClose: () => void }) {
  const act = useLockAction();
  const { guard, can } = useGate();
  const add = () => guard('wifi_lock', () => act.mutate({ kind: 'window', action: 'open' }), t('lock.add'));
  return (
    <View style={styles.actions}>
      <Button
        mode="contained"
        icon="lock-open-variant-outline"
        onPress={() => act.mutate({ kind: 'reopen' }, { onSuccess: onClose })}
        loading={act.isPending && act.variables?.kind === 'reopen'}
        disabled={act.isPending}
        testID="lock-reopen"
      >
        {t('lock.reopen')}
      </Button>
      {can('wifi_lock') ? (
        <Button
          mode="outlined"
          icon="account-plus"
          onPress={add}
          loading={act.isPending && act.variables?.kind === 'window'}
          disabled={act.isPending}
          testID="lock-add"
        >
          {t('lock.add')}
        </Button>
      ) : (
        <LockedButton label={t('lock.add')} onPress={add} testID="lock-add" />
      )}
      <ActionError error={act.error} />
    </View>
  );
}

/** The household's Wi-Fi network, for the visitor's QR code. */
function homeNetwork(status: WiFiLockStatus, devices: Device[] | undefined): string {
  const mine = devices?.find((d) => d.Mark === 'Self')?.SSID;
  if (mine) return mine;
  const ap = status.aps.find((a) => status.household_aps.includes(a.id)) ?? status.aps[0];
  return ap?.name ?? '';
}

/** The add window (D4, R12): the countdown, « Encore 5 min », « Refermer maintenant », a QR code. */
function AddWindow({ status }: { status: WiFiLockStatus }) {
  const act = useLockAction();
  const { guard, can } = useGate();
  const { data: devices } = useDevices();
  const now = useNow(15_000);
  const [password, setPassword] = useState('');
  const name = homeNetwork(status, devices);
  const extend = () => guard('wifi_lock', () => act.mutate({ kind: 'window', action: 'extend' }), t('lock.extend'));
  return (
    <View style={styles.actions}>
      <Text variant="headlineSmall" testID="lock-countdown">
        {t('lock.state.window', { n: minutesLeft(status, now) })}
      </Text>
      {can('wifi_lock') ? (
        <Button
          mode="contained"
          icon="timer-plus-outline"
          onPress={extend}
          disabled={act.isPending || !status.window.can_extend}
          loading={act.isPending && act.variables?.kind === 'window' && act.variables.action === 'extend'}
          testID="lock-extend"
        >
          {t('lock.extend')}
        </Button>
      ) : (
        <LockedButton label={t('lock.extend')} onPress={extend} testID="lock-extend" />
      )}
      <Button
        mode="outlined"
        icon="home-lock"
        onPress={() => act.mutate({ kind: 'window', action: 'close' })}
        disabled={act.isPending}
        loading={act.isPending && act.variables?.kind === 'window' && act.variables.action === 'close'}
        testID="lock-close-now"
      >
        {t('lock.closeNow')}
      </Button>
      <ActionError error={act.error} />
      {name ? (
        <View style={styles.qr} testID="lock-qr-block">
          <Text variant="titleSmall">{t('lock.qrTitle')}</Text>
          <Muted variant="bodySmall">{t('lock.qrHint')}</Muted>
          {/* Typed here, drawn on screen only: never kept nor sent (#123). */}
          <PasswordInput label={t('lock.qrPassword')} value={password} onChangeText={setPassword} testID="lock-qr-password" />
          {password.length >= 8 ? (
            <QrCode value={wifiQrValue({ name, password })} size={200} label={t('lock.qrLabel', { name })} testID="lock-qr" />
          ) : null}
        </View>
      ) : null}
    </View>
  );
}

/** Open: the visitors' question, what reserving will do, and its one button. */
function Open({ status, view, onClose }: { status: WiFiLockStatus; view: LockView; onClose: () => void }) {
  const { data: devices } = useDevices();
  const mode = useRemoteMode();
  const box = useBoxKey();
  const prefs = useLockPrefs();
  const act = useLockAction();
  const { guard, can } = useGate();
  const answers = useMemo(() => prefs.byBox[box]?.visitors ?? {}, [prefs.byBox, box]);
  const candidates = useMemo(() => visitorCandidates(status.aps, devices ?? []), [status.aps, devices]);
  const [visitorsClosed, setVisitorsClosed] = useState(status.visitors_closed);
  // Asked once (D2); « Je ne sais pas » keeps it open and asks again (R9).
  const ask = candidates.filter((c) => !answers[c.name] || answers[c.name] === 'unsure');
  const unanswered = candidates.some((c) => !answers[c.name]);
  const visitorIds = candidates.filter((c) => answers[c.name] === 'yes' || answers[c.name] === 'unsure').flatMap((c) => c.ids);
  const base: WiFiLockCloseRequest = candidates.length
    ? { visitor_aps: visitorIds, visitors_closed: visitorIds.length > 0 && visitorsClosed }
    : {};
  // The networks ticked (#167), for the networks offered (rowsKey): by
  // default the one this phone is on, when it is the house's. A network left
  // out is never sent: the core never writes it.
  const [nets, setNets] = useState<{ key: string; ids: string[] } | null>(null);
  const req: WiFiLockCloseRequest = nets?.ids.length ? { ...base, networks: nets.ids } : base;
  const preview = useReservePreview(req, view.state === 'open');
  // Network by network (#160): each closed network's boxes, checked by
  // default for the devices seen on it; the counter counts them all, the
  // box's table being shared. A core that cannot choose shows the count.
  const rows = preview.data ? networkRows(preview.data, status.aps) : null;
  const rowsKey = preview.data ? preview.data.closed_aps.join(',') : '';
  const [sel, setSel] = useState<{ key: string; sel: Selection } | null>(null);
  if (preview.data && rows && sel?.key !== rowsKey) setSel({ key: rowsKey, sel: defaultSelection(preview.data) });
  const selfSSID = devices?.find((d) => d.Mark === 'Self')?.SSID;
  if (preview.data && rows && devices && nets?.key !== rowsKey)
    setNets({ key: rowsKey, ids: phoneNetworks(preview.data.closed_aps, status.aps, selfSSID) });
  const ticked = rows && nets?.key === rowsKey ? nets.ids : null;
  const chosen = rows && sel?.key === rowsKey && ticked ? onNetworks(sel.sel, ticked) : null;
  const counted = chosen && preview.data ? selectionCount(chosen, preview.data) : null;
  const noNetwork = !!ticked && ticked.length === 0;
  // With lists, the room is the counter's: the preview's « liste pleine »
  // is for the lists it would write by default.
  const check = preview.data
    ? reserveCheck(counted ? { ...preview.data, full: null } : preview.data, { viaRelay: false, hasRelay: !!mode.household })
    : null;
  const approved = (devices ?? []).filter((d) => d.Approved && !d.Mark).length;

  const reserve = () =>
    guard(
      'wifi_lock',
      async () => {
        // The first time (fewer than 2 authorised, D12): who is of the house.
        if (approved < 2 && !prefs.byBox[box]?.reviewed) {
          onClose();
          router.push({ pathname: '/house-devices', params: { then: 'reserve' } });
          return;
        }
        const n = counted?.devices ?? preview.data?.devices.length ?? 0;
        const yes = await confirm({
          title: t('lock.confirmTitle'),
          message: reserveConfirmBody(n, ticked ?? [], preview.data?.closed_aps ?? [], status.aps),
          confirmLabel: t('lock.confirmYes'),
          icon: 'home-lock',
        });
        if (yes) act.mutate({ kind: 'reserve', req: chosen && ticked ? { ...base, networks: ticked, allow: chosen } : req });
      },
      t('lock.reserve'),
    );

  const answer = (c: VisitorCandidate, a: VisitorAnswer) => void prefs.update(box, { visitors: { [c.name]: a } });
  const over = counted?.over ?? 0;
  const off = view.state === 'busy' || !check?.ok || unanswered || act.isPending || over > 0 || noNetwork;

  return (
    <View style={styles.actions}>
      {ask.map((c, i) => (
        <View key={c.name} style={styles.question} testID={`lock-visitors-${i}`}>
          <Text variant="titleSmall">{t('lock.visitorsQuestion')}</Text>
          <Text variant="bodyMedium">{t('lock.visitorsNet', { name: c.name, bands: c.bands, n: c.connected })}</Text>
          <Muted variant="bodySmall">{t('lock.visitorsHint')}</Muted>
          <View style={styles.row}>
            {(['yes', 'no', 'unsure'] as const).map((a) => (
              <Button
                key={a}
                compact
                mode={answers[c.name] === a ? 'contained' : 'outlined'}
                onPress={() => answer(c, a)}
                testID={`lock-visitors-${i}-${a}`}
              >
                {t(a === 'yes' ? 'lock.visitorsYes' : a === 'no' ? 'lock.visitorsNo' : 'lock.visitorsUnsure')}
              </Button>
            ))}
          </View>
        </View>
      ))}
      {visitorIds.length ? (
        <View style={styles.switchRow}>
          <Text variant="bodyMedium" style={styles.grow}>
            {t('lock.visitorsClose')}
          </Text>
          <Switch value={visitorsClosed} onValueChange={setVisitorsClosed} testID="lock-visitors-close" />
        </View>
      ) : null}
      {rows && chosen && ticked && sel && preview.data ? (
        <NetworkLists
          rows={rows}
          sel={sel.sel}
          ticked={ticked}
          devices={devices ?? []}
          onNetwork={(ap) => setNets({ key: rowsKey, ids: toggleNetwork(ticked, ap) })}
          onToggle={(ap, mac) => setSel({ key: rowsKey, sel: toggleSelection(sel.sel, preview.data!, ap, mac) })}
        />
      ) : null}
      {noNetwork ? (
        <Text variant="bodyMedium" testID="lock-networks-none">
          {t('lock.networksNone')}
        </Text>
      ) : null}
      {counted ? (
        <Text variant="bodyMedium" testID="lock-count">
          {counted.text}
        </Text>
      ) : preview.data ? (
        <Text variant="bodyMedium" testID="lock-count">
          {t('lock.count', { n: preview.data.devices.length })}
        </Text>
      ) : null}
      {over > 0 && preview.data ? (
        <Text variant="bodyMedium" testID="lock-slots-over">
          {t('lock.slotsOver', { places: preview.data.slots ?? 0, n: over })}
        </Text>
      ) : null}
      {check?.warnings.map((w) => (
        <Text key={w} variant="bodyMedium" testID="lock-warning">
          {w}
        </Text>
      ))}
      {check?.privateAddress ? (
        <View testID="lock-private">
          <Text variant="bodyMedium">{t('lock.private')}</Text>
          <Fold title={t('lock.privateHow')} icon="help-circle-outline" style={styles.fold} testID="lock-private-how">
            <Text variant="bodySmall">{t('lock.privateHowBody')}</Text>
          </Fold>
        </View>
      ) : null}
      {can('wifi_lock') ? (
        <Button
          mode="contained"
          icon="home-lock"
          onPress={reserve}
          disabled={off}
          loading={act.isPending || preview.isFetching}
          testID="lock-reserve"
        >
          {t('lock.reserve')}
        </Button>
      ) : (
        // R1: the lock and the neutral sentence; it opens nothing.
        <LockedButton label={t('lock.reserve')} onPress={reserve} testID="lock-reserve" />
      )}
      {check && !check.ok && check.why ? (
        <Text variant="bodySmall" testID="lock-reserve-why">
          {check.why}
        </Text>
      ) : null}
      {/* The list is full (#146): the way to the list where devices are taken out. */}
      {check && check.remove !== null ? (
        <View style={styles.actions} testID="lock-full">
          {check.remove > 0 ? (
            <Text variant="bodyMedium" testID="lock-full-remove">
              {t('lock.fullRemove', { n: check.remove })}
            </Text>
          ) : null}
          <Button
            mode="contained-tonal"
            icon="home-account"
            onPress={() => fromPanelTo('/house-devices', onClose)}
            style={styles.start}
            testID="lock-full-choose"
          >
            {t('lock.fullChoose')}
          </Button>
        </View>
      ) : null}
      {unanswered ? (
        <Muted variant="bodySmall" testID="lock-visitors-first">
          {t('lock.visitorsFirst')}
        </Muted>
      ) : null}
      <ActionError error={act.error ?? preview.error} />
      <Muted variant="bodySmall">{t('lock.middle')}</Muted>
      <GoTo to="/auto-reject" icon="account-clock" label={t('lock.middleGo')} testID="lock-middle" />
    </View>
  );
}

/**
 * The reservation's lists, network by network (#160): a box per network of
 * the house, the ones ticked reserved (#167), and under each one ticked a box
 * per device; this phone, the relays and the owner's phones checked and
 * locked (#106, D5). A network unticked shows no device: it is not written.
 */
function NetworkLists({
  rows,
  sel,
  ticked,
  devices,
  onNetwork,
  onToggle,
}: {
  rows: NetworkRows[];
  sel: Selection;
  ticked: string[];
  devices: Device[];
  onNetwork: (ap: string) => void;
  onToggle: (ap: string, mac: string) => void;
}) {
  const { colors } = useTheme();
  const byMac = useMemo(() => {
    const m = new Map<string, Device>();
    for (const d of devices) m.set(d.MAC.toLowerCase(), d);
    return m;
  }, [devices]);
  const nameOf = (mac: string) => {
    const d = byMac.get(mac);
    return d ? (d.Mark === 'Self' ? t('houseDevices.thisPhone') : displayName(d)) : mac;
  };
  return (
    <View style={styles.actions} testID="lock-lists">
      <Text variant="titleSmall">{t('lock.listsTitle')}</Text>
      <Muted variant="bodySmall">{t('lock.networksHint')}</Muted>
      <Muted variant="bodySmall">{t('lock.listsHint')}</Muted>
      {rows.map((n) => {
        const isOn = ticked.includes(n.id);
        const on = (mac: string, locked: boolean) => locked || (sel[n.id] ?? []).includes(mac);
        const count = n.rows.filter((r) => on(r.mac, r.locked)).length;
        return (
          <View
            key={n.id}
            style={[styles.group, { borderColor: colors.outlineVariant, backgroundColor: colors.surfaceVariant }]}
            testID={`lock-list-${n.id}`}
          >
            <TouchableRipple
              onPress={() => onNetwork(n.id)}
              accessibilityRole="checkbox"
              accessibilityState={{ checked: isOn }}
              accessibilityLabel={isOn ? `${n.title}, ${t('lock.netCountLabel', { n: count, m: n.rows.length })}` : `${n.title}, ${t('lock.netOpen')}`}
              style={styles.netHead}
              testID={`lock-net-${n.id}`}
            >
              <View style={styles.line}>
                <View pointerEvents="none" importantForAccessibility="no-hide-descendants">
                  <Checkbox status={isOn ? 'checked' : 'unchecked'} />
                </View>
                <StateBadge icon="wifi" size={32} role={isOn ? 'connected' : undefined} />
                <View style={styles.grow}>
                  <Text variant="titleSmall" style={styles.bold}>
                    {n.title}
                  </Text>
                  <Text variant="bodySmall" style={{ color: colors.onSurfaceVariant }}>
                    {isOn ? t('lock.netCount', { n: count, m: n.rows.length }) : t('lock.netOpen')}
                  </Text>
                </View>
              </View>
            </TouchableRipple>
            {isOn ? (
              <View style={[styles.devices, { borderLeftColor: colors.primary }]} testID={`lock-devices-${n.id}`}>
                {n.rows.map((r) => {
                  const d = byMac.get(r.mac);
                  const kind = d ? deviceIcon(d) : { icon: 'devices', label: '' };
                  const name = nameOf(r.mac);
                  return (
                    <TouchableRipple
                      key={r.mac}
                      onPress={() => onToggle(n.id, r.mac)}
                      disabled={r.locked}
                      accessibilityRole="checkbox"
                      accessibilityState={{ checked: on(r.mac, r.locked), disabled: r.locked }}
                      style={styles.deviceRow}
                      testID={`lock-list-${n.id}-${r.mac}`}
                    >
                      <View style={styles.line}>
                        <View pointerEvents="none" importantForAccessibility="no-hide-descendants">
                          <Checkbox status={on(r.mac, r.locked) ? 'checked' : 'unchecked'} disabled={r.locked} />
                        </View>
                        <StateBadge icon={kind.icon} size={28} accessibilityLabel={kind.label || undefined} testID={`lock-kind-${n.id}-${r.mac}`} />
                        <Text variant="bodyMedium" style={[styles.grow, r.locked ? { color: colors.onSurfaceDisabled } : null]}>
                          {r.locked ? `${name} · ${t('lock.listsAlways')}` : name}
                        </Text>
                      </View>
                    </TouchableRipple>
                  );
                })}
              </View>
            ) : null}
          </View>
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  group: { borderWidth: 1, borderRadius: radius.md, overflow: 'hidden' },
  netHead: { paddingVertical: 8, paddingHorizontal: 8 },
  line: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  bold: { fontFamily: fontFamilies.display.bold },
  devices: { marginLeft: 24, marginBottom: 8, paddingLeft: 8, borderLeftWidth: 3 },
  deviceRow: { paddingVertical: 4, paddingRight: 8 },
  cardWrap: { marginHorizontal: 12, marginTop: 12 },
  content: { gap: 8, paddingTop: 12 },
  head: { flexDirection: 'row', alignItems: 'center', gap: 12 },
  headText: { flex: 1 },
  row: { flexDirection: 'row', gap: 8, flexWrap: 'wrap', alignItems: 'center' },
  modal: { justifyContent: 'flex-end', margin: 0 },
  sheet: { borderTopLeftRadius: radius.lg, borderTopRightRadius: radius.lg, borderWidth: 1, maxHeight: '90%' },
  body: { padding: 16, gap: 12 },
  actions: { gap: 10 },
  question: { gap: 4 },
  switchRow: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  grow: { flex: 1 },
  qr: { gap: 8, alignItems: 'stretch' },
  fold: { paddingHorizontal: 0 },
  end: { alignSelf: 'flex-end' },
  start: { alignSelf: 'flex-start' },
});
