'use client';

import { useActionState, useState } from 'react';
import { saveErrorGroupDetails, setErrorGroupStatus, type FormState } from '../../actions';
import { reloadOnStale } from '../../../../lib/fresh';
import { MAX_NOTE, MAX_TITLE } from '../../../../lib/error-groups';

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

/** The group's title (empty goes back to « étape · code ») and the team's note. */
export function DetailsForm({ id, title, note }: { id: string; title: string; note: string }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(saveErrorGroupDetails), {});
  return (
    <form action={action} className="bo-form wide">
      <input type="hidden" name="id" value={id} />
      <label>
        Titre
        <input name="title" defaultValue={title} maxLength={MAX_TITLE} placeholder="étape · code" />
      </label>
      <label>
        Note de l’équipe
        <textarea name="note" defaultValue={note} maxLength={MAX_NOTE} rows={3} placeholder="Piste, ticket, téléphone concerné…" />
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

/** One status button: « En cours » or « Ignorer ». */
function StatusButton({ id, op, label, ask }: { id: string; op: 'fixing' | 'ignored'; label: string; ask?: string }) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(setErrorGroupStatus), {});
  return (
    <form
      action={action}
      className="bo-form"
      onSubmit={(e) => {
        if (ask && !confirm(ask)) e.preventDefault();
      }}
    >
      <input type="hidden" name="id" value={id} />
      <input type="hidden" name="op" value={op} />
      <button type="submit" className={`bo-btn small${op === 'ignored' ? ' ghost' : ''}`} disabled={pending}>
        {pending ? 'Envoi…' : label}
      </button>
      <Feedback state={state} />
    </form>
  );
}

/** « Corrigé dans le build … »: the build typed, the published ones proposed. */
function FixedForm({
  id,
  fixedInBuild,
  builds,
}: {
  id: string;
  fixedInBuild: number;
  builds: { build: number; label: string }[];
}) {
  const [state, action, pending] = useActionState<FormState, FormData>(reloadOnStale(setErrorGroupStatus), {});
  const list = `builds-${id}`;
  return (
    <form action={action} className="bo-form compact">
      <input type="hidden" name="id" value={id} />
      <input type="hidden" name="op" value="fixed" />
      <label>
        Corrigé dans le build
        <input
          name="build"
          inputMode="numeric"
          pattern="[0-9]+"
          required
          list={list}
          defaultValue={fixedInBuild || ''}
          placeholder={builds[0] ? String(builds[0].build) : '42'}
        />
        <datalist id={list}>
          {builds.map((b) => (
            <option key={b.build} value={b.build}>
              {b.label}
            </option>
          ))}
        </datalist>
      </label>
      <Feedback state={state} />
      <div className="bo-row">
        <button type="submit" className="bo-btn small" disabled={pending}>
          {pending ? 'Envoi…' : 'Corrigé dans ce build'}
        </button>
      </div>
    </form>
  );
}

/** What an admin decides: « En cours », « Corrigé dans le build … », « Ignorer ». */
export function StatusForms({
  id,
  status,
  fixedInBuild,
  builds,
}: {
  id: string;
  status: string;
  fixedInBuild: number;
  builds: { build: number; label: string }[];
}) {
  return (
    <div className="bo-row">
      {status !== 'fixing' ? <StatusButton id={id} op="fixing" label="En cours" /> : null}
      <FixedForm id={id} fixedInBuild={fixedInBuild} builds={builds} />
      {status !== 'ignored' ? (
        <StatusButton
          id={id}
          op="ignored"
          label="Ignorer"
          ask="Ignorer cette erreur ? Elle reste dans la liste « Ignorés » et ne prévient plus personne, même si elle revient."
        />
      ) : null}
    </div>
  );
}

/** A report's journal: monospace text, to copy or download as a .txt. */
export function Journal({ text, fileName }: { text: string; fileName: string }) {
  const [copied, setCopied] = useState<'' | 'ok' | 'failed'>('');
  if (!text) return <p className="bo-muted">Pas de journal dans ce rapport.</p>;
  return (
    <div className="bo-journal">
      <div className="bo-row">
        <button
          type="button"
          className="bo-btn small ghost"
          onClick={() => {
            navigator.clipboard.writeText(text).then(
              () => setCopied('ok'),
              () => setCopied('failed'),
            );
          }}
        >
          {copied === 'ok' ? 'Copié' : 'Copier'}
        </button>
        <button
          type="button"
          className="bo-btn small ghost"
          onClick={() => {
            const url = URL.createObjectURL(new Blob([text], { type: 'text/plain;charset=utf-8' }));
            const a = document.createElement('a');
            a.href = url;
            a.download = fileName;
            a.click();
            setTimeout(() => URL.revokeObjectURL(url), 1000);
          }}
        >
          Télécharger (.txt)
        </button>
        {copied === 'failed' ? <span className="bo-error">Copie refusée par le navigateur : sélectionnez le texte.</span> : null}
      </div>
      <pre>{text}</pre>
    </div>
  );
}
