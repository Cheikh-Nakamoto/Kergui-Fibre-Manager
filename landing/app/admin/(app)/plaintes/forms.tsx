'use client';

import { useActionState } from 'react';
import {
  answerComplaint,
  closeComplaint,
  deleteOffTopic,
  ignoreOffTopicNumber,
  notForKergui,
  offTopicToComplaint,
  setComplaintAdmins,
  type FormState,
} from '../../actions';
import { reloadOnStale } from '../../../../lib/fresh';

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

/** The answer: push to the customer's phones, WhatsApp if they opted in. */
export function AnswerForm({ id, max }: { id: string; max: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(answerComplaint), {});
  return (
    <form
      action={action}
      className="bo-form wide"
      onSubmit={(e) => {
        if (!confirm('Envoyer cette réponse au client ?')) e.preventDefault();
      }}
    >
      <input type="hidden" name="id" value={id} />
      <label>
        Réponse au client
        <textarea name="message" required maxLength={max} rows={5} placeholder="Bonjour, …" />
      </label>
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Répondre'}
        </button>
      </div>
    </form>
  );
}

/** Closes the complaint; the action log keeps who did. */
export function CloseForm({ id, number }: { id: string; number: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(closeComplaint), {});
  return (
    <form
      action={action}
      className="bo-form"
      onSubmit={(e) => {
        if (!confirm(`Clore la plainte n° ${number} ? Le client ne pourra plus y répondre.`)) e.preventDefault();
      }}
    >
      <input type="hidden" name="id" value={id} />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small ghost" disabled={pending}>
          {pending ? 'Clôture…' : 'Clore la plainte'}
        </button>
      </div>
    </form>
  );
}

/** The admins' WhatsApp numbers: one per line, any form the sign-in accepts. */
export function AdminsForm({ numbers, max }: { numbers: string[]; max: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(setComplaintAdmins), {});
  return (
    <form action={action} className="bo-form">
      <label>
        Numéros WhatsApp des admins (un par ligne, {max} au plus)
        <textarea name="numbers" rows={4} defaultValue={numbers.join('\n')} placeholder={'77 000 00 00\n+221 78 000 00 00'} />
      </label>
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Enregistrement…' : 'Enregistrer'}
        </button>
      </div>
    </form>
  );
}

/** One button of a message « Hors Kergui », after a confirmation. */
function OffTopicButton({
  id,
  run,
  label,
  pendingLabel,
  ask,
  ghost,
}: {
  id: string;
  run: (s: FormState, f: FormData) => Promise<FormState>;
  label: string;
  pendingLabel: string;
  ask: string;
  ghost?: boolean;
}) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(run), {});
  return (
    <form
      action={action}
      className="bo-offtopic-action"
      onSubmit={(e) => {
        if (!confirm(ask)) e.preventDefault();
      }}
    >
      <input type="hidden" name="id" value={id} />
      <button type="submit" className={`bo-btn small${ghost ? ' ghost' : ''}`} disabled={pending}>
        {pending ? pendingLabel : label}
      </button>
      <Feedback state={state} />
    </form>
  );
}

/** A message « Hors Kergui » (#166): make it a complaint, ignore its number, or delete it. Each is logged. */
export function OffTopicActions({ id, ignored }: { id: string; ignored?: boolean }) {
  return (
    <div className="bo-row">
      <OffTopicButton
        id={id}
        run={offTopicToComplaint}
        label="C’est une plainte"
        pendingLabel="Ouverture…"
        ask="Ouvrir une plainte avec ce message ? Le client ne reçoit pas d’accusé : vous lui répondrez depuis la plainte. Ses prochains messages seront des plaintes."
      />
      {ignored ? null : (
        <OffTopicButton
          id={id}
          run={ignoreOffTopicNumber}
          label="Ignorer ce numéro"
          pendingLabel="…"
          ask="Ignorer ce numéro ? Ses prochains messages iront directement dans « Hors Kergui », sans réponse."
          ghost
        />
      )}
      <OffTopicButton
        id={id}
        run={deleteOffTopic}
        label="Supprimer"
        pendingLabel="Suppression…"
        ask="Supprimer ce message ?"
        ghost
      />
    </div>
  );
}

/** « Pas pour Kergui » on the complaint of a number without an account: out of the complaints, nothing sent to the sender. */
export function NotKerguiForm({ id, number }: { id: string; number: number }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(notForKergui), {});
  return (
    <form
      action={action}
      className="bo-form"
      onSubmit={(e) => {
        if (!confirm(`Ranger la plainte n° ${number} dans « Hors Kergui » ? Elle quitte les plaintes ; l’expéditeur ne reçoit rien.`))
          e.preventDefault();
      }}
    >
      <input type="hidden" name="id" value={id} />
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small ghost" disabled={pending}>
          {pending ? 'Rangement…' : 'Pas pour Kergui'}
        </button>
      </div>
    </form>
  );
}
