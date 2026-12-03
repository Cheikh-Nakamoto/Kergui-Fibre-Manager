import { ChakraPetch_500Medium } from '@expo-google-fonts/chakra-petch/500Medium';
import { ChakraPetch_600SemiBold } from '@expo-google-fonts/chakra-petch/600SemiBold';
import { ChakraPetch_700Bold } from '@expo-google-fonts/chakra-petch/700Bold';
import { Inter_400Regular } from '@expo-google-fonts/inter/400Regular';
import { Inter_500Medium } from '@expo-google-fonts/inter/500Medium';
import { Inter_600SemiBold } from '@expo-google-fonts/inter/600SemiBold';
import { Inter_700Bold } from '@expo-google-fonts/inter/700Bold';
import { JetBrainsMono_500Medium } from '@expo-google-fonts/jetbrains-mono/500Medium';
import { JetBrainsMono_600SemiBold } from '@expo-google-fonts/jetbrains-mono/600SemiBold';
import { focusManager, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useFonts } from 'expo-font';
import { Stack, ThemeProvider } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { useEffect, useMemo } from 'react';
import { AppState, useColorScheme, View } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { SafeAreaView } from 'react-native-safe-area-context';

import { alertsEnabled, resumeWatch } from '../alerts/alerts';
import { pushToken } from '../alerts/push';
import { useInboxFeed } from '../alerts/inboxFeed';
import { queryRetry } from '../features/retry';
import { useAlertTaps } from '../alerts/taps';
import { flushReports, installCrashHandler } from '../diagnostics';
import { askLocalNetwork } from '../lib/localNetwork';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';
import { ConfirmHost } from '../ui/ConfirmHost';
import { headerTitleStyle, themes } from '../ui/theme';
import { UpdateHost } from '../ui/UpdateHost';
import { HeaderBackground } from '../ui/HeaderBackground';
import { KerguiLogo } from '../ui/KerguiLogo';
import { DevicesSkeleton } from '../ui/Skeleton';
import { useSelfUpdate } from '../update/useSelfUpdate';

// A fatal JavaScript error reports itself (#175), written to disk before
// React Native's own handler closes the app: the next launch sends it.
installCrashHandler();

// A screen that crashed while drawing shows « Kergui a rencontré un
// problème · Relancer », and reports itself the same way (#175).
export { CrashScreen as ErrorBoundary } from '../ui/CrashScreen';

const queryClient = new QueryClient({
  defaultOptions: {
    // Only what may answer a moment later is tried again, 1 s, 2 s, 4 s,
    // then every 8 s, a few times (#136); 401 / 501 will answer the same.
    queries: { ...queryRetry },
  },
});

export default function RootLayout() {
  const scheme = useColorScheme();
  const { paper, navigation, chrome } = useMemo(() => themes(scheme), [scheme]);
  const { ready, boot, session } = useSession();
  // The Kergui account and the cached entitlement token, both from
  // SecureStore. The free tier needs neither: the app opens without them.
  const accountReady = useAccount((s) => s.ready);
  useEffect(() => {
    void useAccount.getState().load();
    void useEntitlement.getState().load();
  }, []);
  // The site's three families (#128): Inter for the text, Chakra Petch for
  // the titles, JetBrains Mono for MAC, IP and codes. Per-weight imports:
  // only these files are bundled, not every weight. A font that fails to
  // load falls back to the system font rather than blocking the app.
  const [fontsLoaded, fontError] = useFonts({
    Inter_400Regular,
    Inter_500Medium,
    Inter_600SemiBold,
    Inter_700Bold,
    ChakraPetch_500Medium,
    ChakraPetch_600SemiBold,
    ChakraPetch_700Bold,
    JetBrainsMono_500Medium,
    JetBrainsMono_600SemiBold,
  });

  useEffect(() => {
    void boot();
  }, [boot]);

  // The Android watch survives the app being closed; this restarts it after
  // an update from a build that did not have it, or a new box.
  useEffect(() => {
    if (ready && session?.mode === 'router') void resumeWatch();
  }, [ready, session]);

  // A phone that moved to Android 17 after connecting never sees the
  // connection screen again: ask here, or the box looks gone everywhere.
  useEffect(() => {
    if (ready && session?.mode === 'router') void askLocalNetwork();
  }, [ready, session?.mode]);

  // Which box is this (its serial number binds a Pro pass), then what it is
  // entitled to. Once per box connection, then on every return to the app:
  // the token is refreshed whenever the hub can be reached.
  useEffect(() => {
    if (!ready || !accountReady || session?.mode !== 'router') return;
    void useEntitlement
      .getState()
      .identify()
      .then(() => useEntitlement.getState().refresh({ force: true }));
    const sub = AppState.addEventListener('change', (state) => {
      if (state === 'active') void useEntitlement.getState().refresh();
    });
    return () => sub.remove();
  }, [ready, accountReady, session]);

  // The error reports waiting for Internet (#175) go at launch and on every
  // return to the front; the demo and a build without a hub send nothing.
  useEffect(() => {
    if (!ready) return;
    void flushReports();
    const sub = AppState.addEventListener('change', (state) => {
      if (state === 'active') void flushReports();
    });
    return () => sub.remove();
  }, [ready]);

  // React Query knows nothing about an app leaving the screen: on a phone it
  // kept polling the box every 30 s in the background, waking the Wi-Fi radio
  // for a list nobody was looking at. Telling it when the app is in front
  // also makes it refetch on return, which is when the list is stale.
  useEffect(() => {
    focusManager.setFocused(AppState.currentState === 'active');
    const sub = AppState.addEventListener('change', (state) => focusManager.setFocused(state === 'active'));
    return () => sub.remove();
  }, []);

  // The hub pushes new devices to this phone with the app closed (#49):
  // its token is registered once signed in with the alerts on, at every
  // launch (a token can change; registering is idempotent).
  const signedIn = useAccount((s) => !!s.account);
  useEffect(() => {
    if (!accountReady || !signedIn) return;
    void alertsEnabled().then((on) => (on ? pushToken.sync() : undefined));
  }, [accountReady, signedIn]);

  const loading = !ready || !accountReady || (!fontsLoaded && !fontError);
  // Tapping an alert — this phone's or the hub's push — opens the device.
  useAlertTaps(!loading);
  // Every alert is also kept in the notifications screen (the bell).
  useInboxFeed();
  // The website APK keeps itself up to date (#74); the Play build never does.
  useSelfUpdate(!loading);
  return (
    // Queries outside Paper (#108): a Paper Portal (the Wi-Fi panel, the
    // confirmations) draws at the PaperProvider's level, and must still
    // reach the query client — inside it, « Gérer » crashed the app.
    <QueryClientProvider client={queryClient}>
      <PaperProvider theme={paper}>
        <ThemeProvider value={navigation}>
          <StatusBar style={chrome.statusBar} />
          {loading ? (
            // The app's start (#135): the device list's shape, where most
            // launches land, in the theme's colours (inside Paper), not a
            // spinner. No text in it: the fonts may not be loaded yet.
            <SafeAreaView edges={['top']} style={{ flex: 1, backgroundColor: paper.colors.background }}>
              {/* The logo above it (#138), in the scheme's colours. */}
              <View style={{ alignItems: 'center', paddingTop: 16 }} testID="start-brand">
                <KerguiLogo size={56} testID="start-logo" />
              </View>
              <DevicesSkeleton testID="skeleton-start" />
            </SafeAreaView>
          ) : (
            <View style={{ flex: 1 }}>
              <Stack
                screenOptions={{
                  headerShown: false,
                  contentStyle: { backgroundColor: paper.colors.background },
                  // Screens that show a header: the site's header (#128).
                  headerStyle: { backgroundColor: chrome.background },
                  headerTintColor: chrome.onBackground,
                  headerTitleStyle,
                  headerShadowVisible: false,
                  headerBackground: HeaderBackground,
                }}
              />
              <UpdateHost />
              {/* Every « Oui, … ? » of the app: one Paper Dialog (#119). */}
              <ConfirmHost />
            </View>
          )}
        </ThemeProvider>
      </PaperProvider>
    </QueryClientProvider>
  );
}
