import { Stack } from 'expo-router';
import { ScrollView } from 'react-native';
import { List } from 'react-native-paper';

import { t } from '../i18n';
import { useSession } from '../session/store';
import { HubBackup } from '../ui/HubBackup';
import { ImportBackup } from '../ui/ImportBackup';
import { fontStyles } from '../ui/theme';

// « Paramètres de sauvegarde » (#138): its own screen, opened from Réglages
// like « Compte ». The household's copy on the Kergui server (send it now,
// download it), then the .zip to export or import, which needs the box:
// at home only, never in the demo.
export default function BackupScreen() {
  const mode = useSession((s) => s.session?.mode);
  return (
    <>
      <Stack.Screen options={{ headerShown: true, title: t('settings.backupTitle') }} />
      <ScrollView contentContainerStyle={{ padding: 8 }} testID="backup-screen">
        <List.Section titleStyle={fontStyles.display} title={t('hubBackup.section')}>
          <HubBackup />
        </List.Section>
        {mode === 'router' ? (
          <List.Section titleStyle={fontStyles.display} title={t('backup.section')}>
            <ImportBackup />
          </List.Section>
        ) : null}
      </ScrollView>
    </>
  );
}
