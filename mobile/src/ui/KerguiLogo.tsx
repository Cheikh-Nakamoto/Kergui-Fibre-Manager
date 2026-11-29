import { Image, StyleSheet, View } from 'react-native';
import { Text, useTheme } from 'react-native-paper';

import { t } from '../i18n';
import { headerTitleStyle } from './theme';

// The Kergui logo in the app (#138), the site's own (landing/public/logo.png
// = assets/logo.png; assets/logo-dark.png in the dark): the welcome screen,
// the app's start, and the title of the Appareils tab. It is read « Kergui »
// and is never a button: nothing happens when it is touched.

/** The logo, in the scheme's colours, read « Kergui ». */
export function KerguiLogo({ size = 28, testID = 'kergui-logo' }: { size?: number; testID?: string }) {
  const theme = useTheme();
  return (
    <Image
      source={theme.dark ? require('../../assets/logo-dark.png') : require('../../assets/logo.png')}
      style={{ width: size, height: size }}
      accessible
      accessibilityRole="image"
      accessibilityLabel={t('brand.name')}
      accessibilityIgnoresInvertColors
      testID={testID}
    />
  );
}

/** A tab's header title with the logo before it (Appareils, #138). */
export function BrandTitle({ title, color }: { title: string; color?: string }) {
  return (
    <View style={styles.row} testID="brand-title">
      <KerguiLogo size={26} testID="brand-title-logo" />
      <Text style={[headerTitleStyle, styles.title, color ? { color } : null]} numberOfLines={1} accessibilityRole="header">
        {title}
      </Text>
    </View>
  );
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  title: { fontSize: 18 },
});
