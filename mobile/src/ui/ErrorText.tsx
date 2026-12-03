import { View } from 'react-native';
import { HelperText } from 'react-native-paper';

import type { ReportOutcome } from '../diagnostics/reports';
import { t } from '../i18n';
import { ReportLine } from './ReportLine';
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
  /** The error reported itself (#175): « Rapport envoyé… » or « Rapport prêt… » under it. */
  reported?: ReportOutcome | null;
};

/**
 * The one way a screen shows an error under what failed (#131). When it is
 * « Ça n'a pas marché… signalez-le. » (an error the app cannot name,
 * isUnknownError), the « Signaler un problème » button follows, to the
 * request screen (#119). No screen builds its error in a HelperText of its own.
 * An error that reported itself to the team (#175) says so in a discreet
 * line under it.
 */
export function ErrorText({ message, testID, type = 'error', padding, report = true, reported }: Props) {
  const line = (
    <HelperText type={type} padding={padding} testID={testID}>
      {message}
    </HelperText>
  );
  const ask = report && message === t('error.generic');
  if (!ask && !reported) return line;
  return (
    <View>
      {line}
      <ReportLine outcome={reported} />
      {ask ? <ReportProblem /> : null}
    </View>
  );
}
