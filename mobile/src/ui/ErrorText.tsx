import { View } from 'react-native';
import { HelperText } from 'react-native-paper';

import { t } from '../i18n';
import { ReportProblem } from './ReportProblem';

type Props = {
  /** The sentence, already in words (errorMessage, hubErrorMessage, a screen's own). */
  message: string;
  testID?: string;
  /** « info » for what is not a failure (the hub out of reach, the cache kept). */
  type?: 'error' | 'info';
  padding?: 'none' | 'normal';
  /** False only on the request screen itself: the button would open it again. */
  report?: boolean;
};

/**
 * The one way a screen shows an error under what failed (#131). When it is
 * « Ça n'a pas marché… signalez-le. » (an error the app cannot name,
 * isUnknownError), the « Signaler un problème » button follows, to the
 * request screen (#119). No screen builds its error in a HelperText of its own.
 */
export function ErrorText({ message, testID, type = 'error', padding, report = true }: Props) {
  const line = (
    <HelperText type={type} padding={padding} testID={testID}>
      {message}
    </HelperText>
  );
  if (!report || message !== t('error.generic')) return line;
  return (
    <View>
      {line}
      <ReportProblem />
    </View>
  );
}
