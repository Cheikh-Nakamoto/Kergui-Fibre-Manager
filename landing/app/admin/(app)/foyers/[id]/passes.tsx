'use client';

import { useActionState, useState } from 'react';
import {
  adjustHouseholdPass,
  grantLifetimePass,
  renewHouseholdPass,
  revokeLifetimePass,
  type FormState,
} from '../../../actions';
import { reloadOnStale } from '../../../../../lib/fresh';
import { dayTime } from '../../../../../lib/format';
import { basicToMaxHours, dakarInput, fromDakarInput, maxToBasicHours } from '../../../../../lib/passes';

// The pass gestures of a household's page (issues #98 and #163). Each asks for
// a reason, which the action log keeps, and the household is told by push.

function Feedback({ state }: { state: FormState }) {
  if (state.error) {
    return (
      <p className="bo-error" role="alert">
        {state.error}
      </p>
    );
  }
  return state.ok ? <p className="bo-ok">{state.ok}</p> : null;
}

function Reason({ placeholder }: { placeholder: string }) {
  return (
    <label>
      Motif (enregistré dans le journal)
      <input name="reason" required minLength={3} maxLength={500} placeholder={placeholder} />
    </label>
  );
}

const OTHER = '__other';

/**
 * Whose pass a correction changes: a household (its page), or an account
 * (the « Passes » page, where a number may have no household yet).
 */
export type Owner = { tenantId: string; accountId?: undefined } | { accountId: string; tenantId?: undefined };

function OwnerFields({ owner }: { owner: Owner }) {
  return owner.accountId ? (
    <input type="hidden" name="accountId" value={owner.accountId} />
  ) : (
    <input type="hidden" name="tenantId" value={owner.tenantId} />
  );
}

/** A box of the account, or a serial typed by hand (a box not bound yet). */
export function BoxField({ boxes }: { boxes: string[] }) {
  const [choice, setChoice] = useState(boxes[0] ?? OTHER);
  return (
    <>
      <label>
        Box
        <select value={choice} onChange={(e) => setChoice(e.target.value)} name={choice === OTHER ? undefined : 'boxId'}>
          {boxes.map((b) => (
            <option key={b} value={b}>
              {b}
            </option>
          ))}
          <option value={OTHER}>Une autre box (numéro de série)</option>
        </select>
      </label>
      {choice === OTHER ? (
        <label>
          Numéro de série
          <input name="boxId" required maxLength={64} pattern="[A-Za-z0-9]+" placeholder="ZTEG1A2B3C4D" className="bo-mono" />
        </label>
      ) : null}
    </>
  );
}

function TierField() {
  return (
    <label>
      Niveau
      <select name="tier" defaultValue="max">
        <option value="basic">Basic</option>
        <option value="max">Max</option>
      </select>
    </label>
  );
}

const tierName = (f: FormData) => (f.get('tier') === 'basic' ? 'Basic' : 'Max');

/**
 * Renews or extends a box's pass by hand: from the current end while it runs,
 * from today otherwise. An amount received counts in the revenue; none, it
 * is a gift at 0 F.
 */
export function RenewForm({ tenantId, boxes, maxDays }: { tenantId: string; boxes: string[]; maxDays: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(renewHouseholdPass), {});
  return (
    <form
      action={action}
      className="bo-form"
      onSubmit={(e) => {
        const f = new FormData(e.currentTarget);
        const amount = String(f.get('amountXof') ?? '').trim();
        const paid = amount && amount !== '0' ? `, ${amount} F reçus` : ', offert';
        const ask = `Renouveler le pass ${tierName(f)} de la box ${f.get('boxId')} de ${f.get('days')} jour(s)${paid} ?`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <input type="hidden" name="tenantId" value={tenantId} />
      <BoxField boxes={boxes} />
      <TierField />
      <label>
        Durée (jours)
        <input name="days" type="number" min={1} max={maxDays} defaultValue={30} required />
      </label>
      <label>
        Montant reçu (F CFA, facultatif)
        <input name="amountXof" type="number" min={0} step={1} inputMode="numeric" placeholder="ex. 2000 ; vide si offert" />
      </label>
      <Reason placeholder="ex. paiement Wave reçu à la main" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Renouveler'}
        </button>
      </div>
    </form>
  );
}

/** Gives a box a pass with no end: a friend, a partner, a tester. */
export function LifetimeForm({ tenantId, boxes }: { tenantId: string; boxes: string[] }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(grantLifetimePass), {});
  return (
    <form
      action={action}
      className="bo-form"
      onSubmit={(e) => {
        const f = new FormData(e.currentTarget);
        const ask = `Accorder un pass ${tierName(f)} à vie sur la box ${f.get('boxId')} ? Il ne s’arrête que si vous le retirez.`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <input type="hidden" name="tenantId" value={tenantId} />
      <BoxField boxes={boxes} />
      <TierField />
      <Reason placeholder="ex. testeur de la bêta, partenaire" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Accorder à vie'}
        </button>
      </div>
    </form>
  );
}

/** Takes a lifetime pass back. */
export function RevokeLifetimeForm({ owner, boxId, tier }: { owner: Owner; boxId: string; tier: string }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(revokeLifetimePass), {});
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const ask = `Retirer le pass ${tier} à vie de la box ${boxId} ? Le pass d’avant revient s’il court encore, sinon la box repasse en Gratuit.`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <OwnerFields owner={owner} />
      <input type="hidden" name="boxId" value={boxId} />
      <Reason placeholder="ex. fin du partenariat" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small danger" disabled={pending}>
          {pending ? 'Envoi…' : 'Retirer le pass à vie'}
        </button>
      </div>
    </form>
  );
}

// --- correcting a running pass (issue #163) ---------------------------------------

type RunningPass = { boxId: string; tier: string; expiresAt: string };
type Rate = { basicXof: number; maxXof: number };

const tierWord = (t: string) => (t === 'basic' ? 'Basic' : t === 'max' ? 'Max' : t);
const NO_PAYMENT = 'Aucun paiement n’est enregistré ni modifié ; le foyer est prévenu par notification.';

function useAdjust() {
  return useActionState<FormState, FormData>(reloadOnStale(adjustHouseholdPass), {});
}

function Hidden({ owner, boxId, gesture }: { owner: Owner; boxId: string; gesture: string }) {
  return (
    <>
      <OwnerFields owner={owner} />
      <input type="hidden" name="boxId" value={boxId} />
      <input type="hidden" name="gesture" value={gesture} />
    </>
  );
}

/** A new end, earlier or later, typed in Dakar's time. A past one is refused: stop the pass instead. */
function EndForm({ owner, pass }: { owner: Owner; pass: RunningPass }) {
  const [state, action, pending] = useAdjust();
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const value = String(new FormData(e.currentTarget).get('expiresAt') ?? '');
        const next = fromDakarInput(value);
        const ask = `Fin du pass ${tierWord(pass.tier)} de la box ${pass.boxId} : ${dayTime(pass.expiresAt)} → ${next ? dayTime(next) : value} ? ${NO_PAYMENT}`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <Hidden owner={owner} boxId={pass.boxId} gesture="end" />
      <h3>Changer la date de fin</h3>
      <label>
        Nouvelle fin (heure de Dakar)
        <input name="expiresAt" type="datetime-local" required defaultValue={dakarInput(pass.expiresAt)} />
      </label>
      <Reason placeholder="ex. erreur de saisie au renouvellement" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Changer la fin'}
        </button>
      </div>
    </form>
  );
}

/** Basic ↔ Max: the end kept, or the time left converted at the catalogue's ratio. */
function TierForm({ owner, pass, rate }: { owner: Owner; pass: RunningPass; rate?: Rate }) {
  const [state, action, pending] = useAdjust();
  const to = pass.tier === 'max' ? 'basic' : 'max';
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const convert = new FormData(e.currentTarget).get('convert') === 'on';
        let end = `fin inchangée (${dayTime(pass.expiresAt)})`;
        if (convert) {
          const hours = rate
            ? to === 'max'
              ? basicToMaxHours(pass.expiresAt, rate)
              : maxToBasicHours(pass.expiresAt, rate)
            : 0;
          const next = hours > 0 ? `environ ${dayTime(new Date(Date.now() + hours * 3_600_000).toISOString())}` : 'recalculée';
          end = `temps restant converti, fin ${dayTime(pass.expiresAt)} → ${next}`;
        }
        const ask = `Pass de la box ${pass.boxId} : ${tierWord(pass.tier)} → ${tierWord(to)}, ${end} ? ${NO_PAYMENT}`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <Hidden owner={owner} boxId={pass.boxId} gesture="tier" />
      <input type="hidden" name="tier" value={to} />
      <h3>Passer en {tierWord(to)}</h3>
      <fieldset className="bo-choices">
        <label>
          <input type="checkbox" name="convert" />
          Convertir le temps restant
        </label>
        <small className="bo-muted">
          {rate && rate.basicXof > 0 && rate.maxXof > 0
            ? `Au rapport des prix « 1 mois » (Basic ${rate.basicXof} F, Max ${rate.maxXof} F), comme un achat Max par-dessus un Basic. Sinon la date de fin reste la même.`
            : 'Au rapport des prix « 1 mois » du catalogue. Sinon la date de fin reste la même.'}
        </small>
      </fieldset>
      <Reason placeholder="ex. pass attribué au mauvais niveau" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : `Passer en ${tierWord(to)}`}
        </button>
      </div>
    </form>
  );
}

/** Ends the pass now: the box is Free. A lifetime pass keeps its own « Retirer ». */
function StopForm({ owner, pass }: { owner: Owner; pass: RunningPass }) {
  const [state, action, pending] = useAdjust();
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const ask = `Arrêter maintenant le pass ${tierWord(pass.tier)} de la box ${pass.boxId} (fin prévue ${dayTime(pass.expiresAt)}) ? La box repasse en Gratuit. ${NO_PAYMENT}`;
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <Hidden owner={owner} boxId={pass.boxId} gesture="stop" />
      <h3>Arrêter le pass</h3>
      <p className="bo-muted">La box repasse en Gratuit tout de suite. Un remboursement se fait hors du site.</p>
      <Reason placeholder="ex. remboursé, pass donné par erreur" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small danger" disabled={pending}>
          {pending ? 'Envoi…' : 'Arrêter le pass'}
        </button>
      </div>
    </form>
  );
}

/** The three corrections of one box's running pass. */
export function AdjustPass({ owner, pass, rate }: { owner: Owner; pass: RunningPass; rate?: Rate }) {
  return (
    <div className="bo-adjust">
      <EndForm owner={owner} pass={pass} />
      <TierForm owner={owner} pass={pass} rate={rate} />
      <StopForm owner={owner} pass={pass} />
    </div>
  );
}
