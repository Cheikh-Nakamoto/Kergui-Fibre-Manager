import { useEffect, useState, type ReactNode } from 'react';
import { AccessibilityInfo, Animated, StyleSheet, View, type DimensionValue, type StyleProp, type ViewStyle } from 'react-native';
import { useTheme } from 'react-native-paper';

import { t } from '../i18n';
import { radius } from './theme';

// Loading (#135): on a first load, with nothing to show yet, a screen draws
// the grey shape of what is coming instead of an empty screen or a spinner.
// Only then: once data is there, a refresh keeps it on screen (the « tirer
// pour rafraîchir » spinner says it is reading again), never a skeleton over
// it. The screen reader hears one word, « Chargement… », not the blocks.

/**
 * Whether the phone asks for less motion (« Réduire les animations »); null
 * until it has answered, so nothing moves before it is known.
 */
export function useReduceMotion(): boolean | null {
  const [reduce, setReduce] = useState<boolean | null>(null);
  useEffect(() => {
    let live = true;
    AccessibilityInfo.isReduceMotionEnabled().then(
      (on) => live && setReduce(on),
      // Unknown: the still blocks are the safe side.
      () => live && setReduce(true),
    );
    const sub = AccessibilityInfo.addEventListener('reduceMotionChanged', (on: boolean) => setReduce(on));
    return () => {
      live = false;
      sub.remove();
    };
  }, []);
  return reduce;
}

/** A light opacity pulse, on the native thread; none when the phone asks for less motion. */
function usePulse(): Animated.Value {
  const reduce = useReduceMotion();
  const [opacity] = useState(() => new Animated.Value(1));
  useEffect(() => {
    if (reduce !== false) {
      opacity.setValue(1);
      return;
    }
    const pulse = Animated.loop(
      Animated.sequence([
        Animated.timing(opacity, { toValue: 0.5, duration: 800, useNativeDriver: true }),
        Animated.timing(opacity, { toValue: 1, duration: 800, useNativeDriver: true }),
      ]),
    );
    pulse.start();
    return () => {
      pulse.stop();
      opacity.setValue(1);
    };
  }, [reduce, opacity]);
  return opacity;
}

/** The blocks' colour: the theme's well on the paper, a lighter card green in the dark. */
function useBoneColour(): string {
  const { dark, colors } = useTheme();
  return dark ? colors.elevation.level2 : colors.surfaceVariant;
}

type SkeletonProps = { testID: string; children?: ReactNode; style?: StyleProp<ViewStyle> };

/**
 * The skeleton itself: one element for the screen reader, a progress bar
 * read « Chargement… », its blocks hidden from it (Android and iOS) and
 * pulsing together. Without children, a few lines.
 */
export function Skeleton({ testID, children, style }: SkeletonProps) {
  const opacity = usePulse();
  return (
    <View
      testID={testID}
      accessible
      accessibilityRole="progressbar"
      accessibilityLabel={t('common.loading')}
      accessibilityState={{ busy: true }}
      style={[styles.root, style]}
    >
      <Animated.View importantForAccessibility="no-hide-descendants" accessibilityElementsHidden style={{ opacity }}>
        {children ?? <Rows count={4} />}
      </Animated.View>
    </View>
  );
}

type BoneProps = { width?: DimensionValue; height?: number; round?: boolean; style?: StyleProp<ViewStyle> };

/**
 * One grey block: a line of text, a button, a round icon. Without a width,
 * it stretches across its column (margins kept).
 */
export function Bone({ width, height = 12, round = false, style }: BoneProps) {
  const colour = useBoneColour();
  return <View style={[{ width, height, borderRadius: round ? height / 2 : radius.sm, backgroundColor: colour }, style]} />;
}

/** A card's frame (KCard's colours and line), blocks inside. */
function CardFrame({ children }: { children: ReactNode }) {
  const { colors } = useTheme();
  return (
    <View style={[styles.card, { backgroundColor: colors.elevation.level1, borderColor: colors.outlineVariant }]}>{children}</View>
  );
}

// Lines of uneven length read as text, not as a grid.
const WIDTHS: DimensionValue[] = ['62%', '48%', '70%', '55%', '66%', '44%'];

/** List rows: a round icon, a name and a line under it, a state pill on the right. */
function Rows({ count, icon = true, pill = false }: { count: number; icon?: boolean; pill?: boolean }) {
  return (
    <>
      {Array.from({ length: count }, (_, i) => (
        <View key={i} style={styles.row}>
          {icon ? <Bone width={40} height={40} round /> : null}
          <View style={styles.rowText}>
            <Bone width={WIDTHS[i % WIDTHS.length]} height={14} />
            <Bone width="35%" height={10} />
          </View>
          {pill ? <Bone width={64} height={22} round /> : null}
        </View>
      ))}
    </>
  );
}

/** Appareils, and the app's start: the search, the summary and the filters, then devices. */
export function DevicesSkeleton({ testID = 'skeleton-devices' }: { testID?: string }) {
  return (
    <Skeleton testID={testID}>
      <Bone height={52} style={styles.search} />
      <Bone width="55%" height={12} style={styles.summary} />
      <Bone height={40} round style={styles.filter} />
      <Rows count={6} pill />
    </Skeleton>
  );
}

/** Conso: the month's total and its caveat, then devices with their bars. */
export function UsageSkeleton() {
  return (
    <Skeleton testID="skeleton-usage">
      <View style={styles.header}>
        <Bone width="58%" height={18} />
        <Bone width="80%" height={10} />
      </View>
      {Array.from({ length: 5 }, (_, i) => (
        <View key={i} style={styles.usageRow}>
          <View style={styles.usageHead}>
            <Bone width={WIDTHS[i % WIDTHS.length]} height={16} />
            <Bone width={56} height={16} />
          </View>
          <Bone height={6} round />
          <Bone width="40%" height={10} />
        </View>
      ))}
    </Skeleton>
  );
}

/** The reserved Wi-Fi's card: its badge, title and state, a line, its button. */
function LockCardBones() {
  return (
    <CardFrame>
      <View style={styles.cardHead}>
        <Bone width={40} height={40} round />
        <View style={styles.rowText}>
          <Bone width="40%" height={10} />
          <Bone width="62%" height={16} />
        </View>
      </View>
      <Bone width="85%" height={12} />
      <Bone width={120} height={40} round />
    </CardFrame>
  );
}

/** The reserved Wi-Fi's card before its first read (#145): its shape, never nothing. */
export function LockCardSkeleton() {
  return (
    <Skeleton testID="lock-card-skeleton">
      <LockCardBones />
    </Skeleton>
  );
}

/** Wi-Fi: the reserved Wi-Fi's card (#134), then a card per network. */
export function WifiSkeleton() {
  return (
    <Skeleton testID="skeleton-wifi" style={styles.cards}>
      <LockCardBones />
      {[0, 1].map((i) => (
        <CardFrame key={i}>
          <View style={styles.cardHead}>
            <View style={styles.rowText}>
              <Bone width={WIDTHS[i]} height={16} />
              <Bone width="50%" height={10} />
            </View>
            <Bone width={40} height={22} round />
          </View>
          <View style={styles.cardHead}>
            <Bone height={44} style={styles.grow} />
            <Bone width={96} height={40} round />
          </View>
          <Bone width={170} height={12} />
        </CardFrame>
      ))}
    </Skeleton>
  );
}

/** Journal, Foyer, Compte, WhatsApp: a few lines. */
export function LinesSkeleton({ testID, count = 4, icon = true }: { testID: string; count?: number; icon?: boolean }) {
  return (
    <Skeleton testID={testID}>
      <Rows count={count} icon={icon} />
    </Skeleton>
  );
}

const styles = StyleSheet.create({
  root: { alignSelf: 'stretch' },
  search: { marginHorizontal: 12, marginTop: 12, marginBottom: 12, borderRadius: radius.lg },
  summary: { marginHorizontal: 16, marginBottom: 12 },
  filter: { marginHorizontal: 12, marginBottom: 8 },
  row: { flexDirection: 'row', alignItems: 'center', gap: 16, paddingHorizontal: 16, paddingVertical: 12 },
  rowText: { flex: 1, gap: 8 },
  header: { marginHorizontal: 16, marginTop: 4, marginBottom: 12, gap: 8 },
  usageRow: { paddingHorizontal: 16, paddingVertical: 10, gap: 8 },
  usageHead: { flexDirection: 'row', alignItems: 'center', justifyContent: 'space-between', gap: 12 },
  cards: { padding: 12, gap: 12 },
  card: { borderWidth: 1, borderRadius: radius.md, padding: 16, gap: 12 },
  cardHead: { flexDirection: 'row', alignItems: 'center', gap: 12 },
  grow: { flex: 1 },
});
