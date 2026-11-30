import MaterialCommunityIcons from '@expo/vector-icons/MaterialCommunityIcons';
import { Redirect, Tabs } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { StyleSheet, View } from 'react-native';

import type { TabName } from '../../features/status';
import { useUsageSampling } from '../../features/usageSampling';
import { VisibleWhileFocused } from '../../features/visible';
import { t } from '../../i18n';
import { useSession } from '../../session/store';
import { HeaderBackground } from '../../ui/HeaderBackground';
import { InboxBell } from '../../ui/InboxBell';
import { BrandTitle } from '../../ui/KerguiLogo';
import { TabStatus } from '../../ui/StatusPill';
import { headerTitleStyle, useChrome } from '../../ui/theme';

export default function TabsLayout() {
  const session = useSession((s) => s.session);
  const bars = useChrome();
  // The open app's consumption sample (#155): one timer for every tab.
  useUsageSampling();
  if (!session) return <Redirect href="/" />;

  return (
    <>
      {/* Status icons that read on the header (#128). */}
      <StatusBar style={bars.statusBar} />
      {/* Top right on every tab (#147): the house's state in a pill (« À la
          maison », « Relais actif · il y a 1 min »…), then the bell, the
          notifications' own screen. */}
      {/* A tab behind another reads nothing (#155): each one knows whether
          it is the one on display. */}
      <Tabs
        screenLayout={({ navigation, children }) => <VisibleWhileFocused navigation={navigation}>{children}</VisibleWhileFocused>}
        screenOptions={({ route }) => ({
          headerRight: () => (
            <View style={styles.right}>
              <TabStatus tab={route.name as TabName} />
              <InboxBell color={bars.onBackground} />
            </View>
          ),
          // Header and tab bar: the site's header, the page's background over a thin
          // line, no more solid green block (#128).
          headerStyle: { backgroundColor: bars.background },
          headerTintColor: bars.onBackground,
          headerTitleStyle,
          headerShadowVisible: false,
          headerBackground: HeaderBackground,
          tabBarStyle: { backgroundColor: bars.background, borderTopColor: bars.border, borderTopWidth: 1 },
          tabBarActiveTintColor: bars.active,
          tabBarInactiveTintColor: bars.inactive,
        })}
      >
      <Tabs.Screen
        name="devices"
        options={{
          title: t('tabs.devices'),
          // The logo beside the first tab's title (#138), read « Kergui ».
          headerTitle: ({ children, tintColor }) => <BrandTitle title={children} color={typeof tintColor === 'string' ? tintColor : undefined} />,
          tabBarButtonTestID: 'tab-devices',
          tabBarIcon: ({ color, size }) => <MaterialCommunityIcons name="devices" color={color as string} size={size} />,
        }}
      />
      <Tabs.Screen
        name="usage"
        options={{
          title: t('tabs.usage'),
          tabBarButtonTestID: 'tab-usage',
          tabBarIcon: ({ color, size }) => <MaterialCommunityIcons name="chart-bar" color={color as string} size={size} />,
        }}
      />
      <Tabs.Screen
        name="wifi"
        options={{
          title: t('tabs.wifi'),
          tabBarButtonTestID: 'tab-wifi',
          tabBarIcon: ({ color, size }) => <MaterialCommunityIcons name="wifi" color={color as string} size={size} />,
        }}
      />
      <Tabs.Screen
        name="settings"
        options={{
          title: t('tabs.settings'),
          tabBarButtonTestID: 'tab-settings',
          tabBarIcon: ({ color, size }) => <MaterialCommunityIcons name="cog-outline" color={color as string} size={size} />,
        }}
      />
      </Tabs>
    </>
  );
}

const styles = StyleSheet.create({
  // The pill shrinks (two lines at most) before it pushes the title away.
  right: { flexDirection: 'row', alignItems: 'center', flexShrink: 1, marginLeft: 8 },
});
