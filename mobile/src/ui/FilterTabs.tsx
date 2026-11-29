import { StyleSheet, View, type StyleProp, type ViewStyle } from 'react-native';
import { Icon, Text, TouchableRipple, useTheme } from 'react-native-paper';

import { TARGET } from './targets';

// The filter tabs of Appareils (#148), drawn like Paper's segmented buttons
// but with each label whole: Paper holds a label to one line, and at
// 1080 px « Autorisés (5) » and « Bloqués (12) » were cut to « Autorisés … »
// and « Bloqués (1… ». Here a label wraps to a second line when it needs to.

export type FilterTab<V extends string> = { value: V; label: string; icon: string; testID: string };

export function FilterTabs<V extends string>({
  value,
  onValueChange,
  tabs,
  style,
}: {
  value: V;
  onValueChange: (v: V) => void;
  tabs: FilterTab<V>[];
  style?: StyleProp<ViewStyle>;
}) {
  const { colors } = useTheme();
  return (
    <View style={[styles.row, { borderColor: colors.outline }, style]} accessibilityRole="tablist">
      {tabs.map((tab, i) => {
        const on = tab.value === value;
        const ink = on ? colors.onSecondaryContainer : colors.onSurface;
        return (
          <TouchableRipple
            key={tab.value}
            onPress={() => onValueChange(tab.value)}
            accessibilityRole="tab"
            accessibilityLabel={tab.label}
            accessibilityState={{ selected: on }}
            testID={tab.testID}
            style={[
              styles.tab,
              i > 0 ? { borderLeftWidth: 1, borderLeftColor: colors.outline } : null,
              on ? { backgroundColor: colors.secondaryContainer } : null,
            ]}
          >
            <View style={styles.content}>
              <Icon source={tab.icon} size={18} color={ink} />
              <Text
                variant="labelLarge"
                numberOfLines={2}
                style={[styles.label, { color: ink }]}
                maxFontSizeMultiplier={1.5}
                testID={`${tab.testID}-label`}
              >
                {tab.label}
              </Text>
            </View>
          </TouchableRipple>
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', borderWidth: 1, borderRadius: 20, overflow: 'hidden' },
  tab: { flex: 1, minHeight: TARGET, justifyContent: 'center' },
  content: { flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 4, paddingVertical: 6, paddingHorizontal: 6 },
  label: { flexShrink: 1, textAlign: 'center' },
});
