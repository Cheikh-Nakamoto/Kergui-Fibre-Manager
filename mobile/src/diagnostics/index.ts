import { File, Paths } from 'expo-file-system';

import { journalText } from '../features/complaints';
import { config } from '../licensing/config';
import { hub } from '../licensing/hub';
import { installationId } from '../lib/installation';
import { useSession } from '../session/store';
import { appInfo, deviceInfo, networkKind, permissions } from './environment';
import { createDiagnostics, type ErrorUtilsLike, type Failure } from './reports';
import { createSessionWatch } from './session';

// The app's error reports (#175), wired to the app: the hub of this build
// (none in CI and Maestro: nothing is collected), the demo (nothing either),
// the queue's file in the app's own folder, the licensing session when an
// account is signed in. The rules are in reports.ts.

export type { Failure, ReportedGroup, ReportOutcome, ReportStage } from './reports';
export { REPORT_ONCE_EVERY_MS, REPORT_QUEUE_MAX } from './reports';

/** The queue, the switch, the recent reports and the hub's groups (#177). */
export const REPORTS_FILE = 'kergui-error-reports.json';

const file = () => new File(Paths.document, REPORTS_FILE);

const diagnostics = createDiagnostics({
  now: () => Date.now(),
  storage: {
    read: () => {
      const f = file();
      return f.exists ? f.textSync() : null;
    },
    write: (text) => {
      const f = file();
      if (!f.exists) f.create();
      f.writeSync(text);
    },
  },
  send: (body) => hub.sendErrorReport(body),
  installationId,
  blocked: () => !config.hubUrl || useSession.getState().session?.mode === 'demo',
  environment: () => ({ app: appInfo(), device: deviceInfo() }),
  network: networkKind,
  extras: permissions,
  journal: journalText,
});

/**
 * Reports a blocking failure: cleaned, queued, then sent. Resolves to what
 * the line under the error says: sent, queued (no Internet), or null when
 * nothing was collected (no hub, the demo, the switch off, refused).
 */
export const reportFailure = (f: Failure) => diagnostics.report(f);

/** The same, on disk before this returns: for a crash, sent at the next launch if the app dies. */
export const reportCrash = (f: Failure) => diagnostics.crash(f);

/** Sends what waits: at launch and on return to the front. */
export const flushReports = () => diagnostics.flush();

/** « Envoyer les rapports d'erreur » (Réglages), on by default. */
export const reportsEnabled = () => diagnostics.enabled();

/** Off empties the queue: nothing is collected nor kept any more. */
export const setReportsEnabled = (on: boolean) => diagnostics.setEnabled(on);

/** The hub's groups of the reports this phone sent, with their dates (#177). */
export const reportedGroups = () => diagnostics.groups();

/** The fatal JavaScript errors, queued before React Native's own handler runs. */
export function installCrashHandler() {
  diagnostics.installCrashHandler((globalThis as { ErrorUtils?: ErrorUtilsLike }).ErrorUtils);
}

/** The local reads of the box, at home: a session that broke (features/queries.ts). */
export const sessionWatch = createSessionWatch({ report: reportFailure, network: networkKind });
