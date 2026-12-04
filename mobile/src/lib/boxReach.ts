// « Connecter ma box » found no box (#179). A named error, so that
// errorMessage() words it by what the household can do about it, never as
// « Ça n'a pas marché » with a « Signaler » button that asks for an account
// the household does not have yet. No user text here: i18n/index.ts words it.

/**
 * BOX_UNREACHABLE: no address answered. BOX_NOT_RECOGNISED: one answered
 * without being a box Kergui knows. The report keeps the code as is (#175).
 */
export type BoxNotReachedCode = 'BOX_UNREACHABLE' | 'BOX_NOT_RECOGNISED';

/**
 * No address led to a box. `network` is what carried the phone when it
 * failed (diagnostics/environment.ts networkKind: wifi, cellular, ethernet,
 * other, none, unknown), read then rather than when the screen draws it.
 */
export class BoxNotReached extends Error {
  constructor(
    readonly code: BoxNotReachedCode,
    readonly network: string = 'unknown',
  ) {
    // The journal's and the report's text, never the screen's.
    super(`aucune adresse ne mène à une box (${code}, réseau ${network})`);
    this.name = 'BoxNotReached';
  }
}

