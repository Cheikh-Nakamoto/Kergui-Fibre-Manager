import { Linking } from 'react-native';
import { List } from 'react-native-paper';

import { t } from '../i18n';
import { manageAccountUrl } from '../licensing/manageAccount';

/**
 * « Gérer mon compte » (#164): opens the customer area on kergui.click in the
 * browser. Drawn by Réglages and by the Compte screen, only in the website
 * APK and never in the demo (licensing/manageAccount); otherwise nothing.
 */
export function ManageAccountRow({ demo, testID }: { demo: boolean; testID: string }) {
  const url = manageAccountUrl({ demo });
  if (!url) return null;
  return (
    <List.Item
      title={t('account.manage')}
      description={t('account.manageHint')}
      descriptionNumberOfLines={3}
      left={(p) => <List.Icon {...p} icon="account-cog-outline" />}
      right={(p) => <List.Icon {...p} icon="open-in-new" />}
      onPress={() => void Linking.openURL(url).catch(() => undefined)}
      testID={testID}
    />
  );
}
