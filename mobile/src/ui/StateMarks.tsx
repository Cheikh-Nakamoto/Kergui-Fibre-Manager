import type { ReactNode } from 'react';
import { StyleSheet, View, type StyleProp, type ViewStyle } from 'react-native';
import { Chip, Icon, useTheme } from 'react-native-paper';

import { chipSlop } from './targets';
import { radius, useSemantic, type SemanticRole } from './theme';

// The marks of a state (#75): a round coloured badge with its icon, and a
// chip with an icon and a word. Saturated colour on these small areas only;
// the colour is never the only signal.

/**
 * A round badge in the role's colour (the wells' grey when no role: e.g.
 * offline). `accessibilityLabel` is what a screen reader says for it: the
 * state it marks (« Bloqué », « À vérifier », « Mise à jour », #125) on a
 * state badge, the device's type (« Ordinateur », #121) on a type icon.
 * Without one, the badge is decoration beside its words, and is not read.
 */
export function StateBadge({
  role,
  icon,
  size = 40,
  style,
  accessibilityLabel: label,
  testID,
}: {
  role?: SemanticRole;
  icon: string;
  size?: number;
  style?: StyleProp<ViewStyle>;
  accessibilityLabel?: string;
  testID?: string;
}) {
  const tones = useSemantic();
  const theme = useTheme();
  const tone = role ? tones[role] : { color: theme.colors.surfaceVariant, onColor: theme.colors.onSurfaceVariant };
  return (
    <View
      accessible={!!label}
      accessibilityLabel={label}
      accessibilityRole={label ? 'image' : undefined}
      testID={testID}
      style={[styles.badge, { width: size, height: size, borderRadius: size / 2, backgroundColor: tone.color }, style]}
    >
      <Icon source={icon} size={Math.round(size * 0.55)} color={tone.onColor} />
    </View>
  );
}

/**
 * A compact chip in the role's colour, its icon and word in the on-colour.
 * With onPress it is a button (a device's pill opens its choices, #108),
 * grown to the touch target (#125).
 *
 * The icon is drawn here, not by Paper (#138): an MD3 Chip paints its icon
 * in the theme's primary whatever selectedColor says, and in the dark theme
 * primary is the « connected » green, so « Autorisé » showed an empty green
 * space where its icon was.
 */
export function StateChip({
  role,
  icon,
  testID,
  children,
  onPress,
  accessibilityLabel,
}: {
  role: SemanticRole;
  icon: string;
  testID?: string;
  children: ReactNode;
  onPress?: () => void;
  accessibilityLabel?: string;
}) {
  const tone = useSemantic()[role];
  return (
    // The site's small radius (6), not MD3's 8.
    <Chip
      compact
      icon={({ size }) => <Icon source={icon} size={size} color={tone.onColor} />}
      style={{ backgroundColor: tone.color, borderRadius: radius.sm }}
      selectedColor={tone.onColor}
      onPress={onPress}
      hitSlop={onPress ? chipSlop : undefined}
      accessibilityRole={onPress ? 'button' : undefined}
      accessibilityLabel={accessibilityLabel}
      testID={testID}
    >
      {children}
    </Chip>
  );
}

const styles = StyleSheet.create({
  badge: { alignItems: 'center', justifyContent: 'center', alignSelf: 'center' },
});
