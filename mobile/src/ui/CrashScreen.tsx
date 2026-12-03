import type { ErrorBoundaryProps } from 'expo-router';
import { useEffect, useState } from 'react';
import { StyleSheet, useColorScheme, View } from 'react-native';
import { Button, PaperProvider, Text } from 'react-native-paper';

import { reportCrash, type ReportOutcome } from '../diagnostics';
import { t } from '../i18n';
import { ReportLine } from './ReportLine';
import { paperTheme } from './theme';

/**
 * What the app shows when a screen crashed while drawing (#175): the root
 * layout's ErrorBoundary (src/app/_layout.tsx). It replaces the layout, its
 * providers included, so it brings its own theme. The crash reports itself
 * (crash_js, RENDER_ERROR, with its stack), on disk first; « Relancer »
 * draws the app again.
 */
export function CrashScreen({ error, retry }: ErrorBoundaryProps) {
  const scheme = useColorScheme();
  const paper = paperTheme(scheme);
  const [reported, setReported] = useState<ReportOutcome | null>(null);

  useEffect(() => {
    let live = true;
    reportCrash({ stage: 'crash_js', code: 'RENDER_ERROR', message: t('crash.title'), error })
      .then((o) => {
        if (live) setReported(o);
      })
      .catch(() => undefined);
    return () => {
      live = false;
    };
  }, [error]);

  return (
    <PaperProvider theme={paper}>
      <View style={[styles.root, { backgroundColor: paper.colors.background }]} testID="crash-screen">
        <Text variant="titleLarge" accessibilityRole="header" style={styles.title}>
          {t('crash.title')}
        </Text>
        <ReportLine outcome={reported} testID="crash-report-line" />
        <Button mode="contained" icon="restart" onPress={() => void retry()} testID="crash-retry">
          {t('crash.retry')}
        </Button>
      </View>
    </PaperProvider>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, justifyContent: 'center', padding: 24, gap: 16 },
  title: { textAlign: 'center' },
});
