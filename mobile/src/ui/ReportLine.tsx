import { HelperText } from 'react-native-paper';

import type { ReportOutcome } from '../diagnostics/reports';
import { t } from '../i18n';

type Props = {
  /** What became of the error's report (#175); nothing is said without one. */
  outcome: ReportOutcome | null | undefined;
  testID?: string;
};

/**
 * The discreet line under an error that reported itself (#175): sent to the
 * team, or ready to go once Internet is back. Absent when nothing was
 * collected: no hub, the demo, the switch off.
 */
export function ReportLine({ outcome, testID = 'report-line' }: Props) {
  if (!outcome) return null;
  return (
    <HelperText type="info" padding="none" testID={testID}>
      {t(outcome === 'sent' ? 'error.reportSent' : 'error.reportQueued')}
    </HelperText>
  );
}
