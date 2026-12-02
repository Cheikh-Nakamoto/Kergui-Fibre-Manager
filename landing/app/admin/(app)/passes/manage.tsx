'use client';

import { useActionState } from 'react';
import { bindWaitingPasses, cancelWaitingPass, type FormState } from '../../actions';
import { reloadOnStale } from '../../../../lib/fresh';
import { date, fcfa, passEnd, tierLabel } from '../../../../lib/format';
import type { BoxPass, WaitingPass } from '../../../../lib/hub';
import { AdjustPass, BoxField, RevokeLifetimeForm } from '../foyers/[id]/passes';

// The « Passes » page's own corrections (by account, so a number with no
// household yet is covered): a running pass changed or stopped, a lifetime
// pass taken back, and the passes that wait for a box applied to one or
// taken back. Each asks for a reason, which the action log keeps.

type Rate = { basicXof: number; maxXof: number };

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

/** One box's pass, with what can be done to it. */
export function BoxPassRow({ accountId, pass, rate }: { accountId: string; pass: BoxPass; rate?: Rate }) {
  const owner = { accountId };
  const editable = pass.active && !pass.lifetime && pass.channel !== 'play';
  return (
    <div className="bo-pass-row">
      <span className={`bo-pill ${pass.active ? pass.tier : 'off'}`}>{tierLabel[pass.tier] ?? pass.tier}</span>{' '}
      <span className="bo-mono">{pass.boxId}</span>
      {pass.tier !== 'free' ? <small> {passEnd(pass)}</small> : null}
      {editable ? (
        <details className="bo-manage">
          <summary>Modifier ou retirer</summary>
          <AdjustPass owner={owner} pass={{ boxId: pass.boxId, tier: pass.tier, expiresAt: pass.expiresAt }} rate={rate} />
        </details>
      ) : null}
      {pass.active && pass.lifetime ? (
        <details className="bo-manage">
          <summary>Retirer le pass à vie</summary>
          <RevokeLifetimeForm owner={owner} boxId={pass.boxId} tier={tierLabel[pass.tier] ?? pass.tier} />
        </details>
      ) : null}
      {pass.active && pass.channel === 'play' ? <small className="bo-muted"> · Google Play (se corrige dans la Play Console)</small> : null}
    </div>
  );
}

function passName(code: string, catalogue: { code: string; tier: string; days: number }[]): string {
  const p = catalogue.find((c) => c.code === code);
  return p ? `${p.tier === 'max' ? 'Max' : 'Basic'} ${p.days} jours` : code;
}

function CancelWaiting({ accountId, pass, label }: { accountId: string; pass: WaitingPass; label: string }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(cancelWaitingPass), {});
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const paid = pass.amountXof > 0 ? ` ${pass.amountXof} F ont été payés : le remboursement se fait hors du site.` : '';
        if (!confirm(`Retirer le pass ${label} en attente ? Aucune box ne le recevra.${paid}`)) e.preventDefault();
      }}
    >
      <input type="hidden" name="accountId" value={accountId} />
      <input type="hidden" name="paymentId" value={pass.paymentId} />
      <Reason placeholder="ex. pass offert par erreur" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small danger" disabled={pending}>
          {pending ? 'Envoi…' : 'Retirer ce pass'}
        </button>
      </div>
    </form>
  );
}

function BindWaiting({ accountId, boxes, count }: { accountId: string; boxes: string[]; count: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(bindWaitingPasses), {});
  return (
    <form
      action={action}
      className="bo-form compact"
      onSubmit={(e) => {
        const box = new FormData(e.currentTarget).get('boxId');
        if (!confirm(`Appliquer ${count} pass en attente à la box ${box} maintenant ?`)) e.preventDefault();
      }}
    >
      <input type="hidden" name="accountId" value={accountId} />
      <BoxField boxes={boxes} />
      <Reason placeholder="ex. le client n’arrive pas à se connecter dans l’app" />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Appliquer à cette box'}
        </button>
      </div>
    </form>
  );
}

/** The passes that wait for the number's next sign-in on a box. */
export function WaitingPasses({
  accountId,
  waiting,
  boxes,
  catalogue,
}: {
  accountId: string;
  waiting: WaitingPass[];
  boxes: string[];
  catalogue: { code: string; tier: string; days: number }[];
}) {
  if (waiting.length === 0) return null;
  return (
    <div className="bo-waiting">
      {waiting.map((p) => {
        const label = passName(p.passCode, catalogue);
        return (
          <div key={p.paymentId} className="bo-pass-row">
            <span className="bo-pill warn">En attente de box</span> {label}
            <small>
              {' '}
              · {p.provider === 'support' ? 'offert' : fcfa(p.amountXof)}
              {p.creditedAt ? ` le ${date(p.creditedAt)}` : ''}
            </small>
            <details className="bo-manage">
              <summary>Retirer</summary>
              <CancelWaiting accountId={accountId} pass={p} label={label} />
            </details>
          </div>
        );
      })}
      <details className="bo-manage">
        <summary>Appliquer à une box maintenant</summary>
        <BindWaiting accountId={accountId} boxes={boxes} count={waiting.length} />
      </details>
    </div>
  );
}
