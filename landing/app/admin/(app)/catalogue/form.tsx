'use client';

import { useActionState } from 'react';
import { editCataloguePass, type FormState } from '../../actions';
import { reloadOnStale } from '../../../../lib/fresh';
import { fcfa, tierLabel } from '../../../../lib/format';
import { termLabel } from '../../../../lib/passes';
import type { AdminCatalogue, CataloguePass } from '../../../../lib/hub';

/**
 * The confirmation of an edit: « Passer Max 1 mois de 2 500 F à 100 F ?
 * Les commandes déjà ouvertes gardent l’ancien prix. » Null when nothing
 * changes.
 */
export function confirmText(p: CataloguePass, priceXof: number, days: number, onSale: boolean): string | null {
  const name = `${tierLabel[p.tier] ?? p.tier} ${termLabel[p.term] ?? p.term}`;
  const moves: string[] = [];
  if (priceXof !== p.priceXof) moves.push(`de ${fcfa(p.priceXof)} à ${fcfa(priceXof)}`);
  if (days !== p.days) moves.push(`de ${p.days} à ${days} jours`);
  const steps: string[] = [];
  if (moves.length) steps.push(`Passer ${name} ${moves.join(' et ')}`);
  if (onSale !== p.onSale)
    steps.push(`${onSale ? 'Remettre' : 'Retirer'} ${name} ${onSale ? 'en vente' : 'de la vente'}`);
  if (!steps.length) return null;
  return `${steps.join(', et ')} ? Les commandes déjà ouvertes gardent l’ancien prix et leurs jours.`;
}

/** One pass's price, days and « en vente », with the reason the log keeps. */
export function PassEditForm({ pass, bounds }: { pass: CataloguePass; bounds: AdminCatalogue['bounds'] }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(editCataloguePass), {});
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const f = new FormData(e.currentTarget);
        const ask = confirmText(
          pass,
          Number(String(f.get('priceXof') ?? '').replace(/\s/g, '')),
          Number(f.get('days')),
          f.get('onSale') === 'yes',
        );
        if (!ask) {
          alert('Rien ne change : modifiez le prix, la durée ou « en vente ».');
          e.preventDefault();
        } else if (!confirm(ask)) e.preventDefault();
      }}
    >
      <input type="hidden" name="code" value={pass.code} />
      <label>
        Prix (F CFA)
        <input
          name="priceXof"
          type="number"
          inputMode="numeric"
          min={bounds.minPriceXof}
          max={bounds.maxPriceXof}
          step={1}
          defaultValue={pass.priceXof}
          required
        />
      </label>
      <label>
        Durée (jours)
        <input
          name="days"
          type="number"
          min={bounds.minDays}
          max={bounds.maxDays}
          step={1}
          defaultValue={pass.days}
          required
        />
      </label>
      <label>
        En vente
        <select name="onSale" defaultValue={pass.onSale ? 'yes' : 'no'}>
          <option value="yes">Oui</option>
          <option value="no">Non (n’est plus proposé)</option>
        </select>
      </label>
      <label>
        Motif (enregistré dans le journal)
        <input name="reason" required minLength={3} maxLength={500} placeholder="ex. paiement test à 100 F" />
      </label>
      {state.error ? (
        <p className="bo-error" role="alert">
          {state.error}
        </p>
      ) : state.ok ? (
        <p className="bo-ok">{state.ok}</p>
      ) : null}
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Enregistrement…' : 'Enregistrer'}
        </button>
      </div>
    </form>
  );
}
