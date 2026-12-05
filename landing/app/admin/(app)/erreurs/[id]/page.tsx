import Link from 'next/link';
import { notFound } from 'next/navigation';
import { hub, HubError, type Releases } from '../../../../../lib/hub';
import { dateTime, dayTime } from '../../../../../lib/format';
import {
  channelLabel,
  groupView,
  journalFileName,
  networkLabel,
  osLabel,
  phoneLabel,
  prettyContext,
  type ErrorGroupDetail,
} from '../../../../../lib/error-groups';
import { DetailsForm, Journal, StatusForms } from '../forms';

export const metadata = { title: 'Erreur' };

/** The builds « Versions » has published, newest first, to propose as the fixing build. */
async function publishedBuilds(): Promise<{ build: number; label: string }[]> {
  try {
    const data = await hub<Releases>('/api/v1/admin/releases?platform=android&channel=website');
    return data.releases
      .filter((r) => r.state === 'published')
      .sort((a, b) => b.build - a.build)
      .map((r) => ({ build: r.build, label: `${r.versionName} (build ${r.build})` }));
  } catch {
    // The field still takes any build.
    return [];
  }
}

/**
 * One group: its title and note, its status, and its last 50 reports. A
 * report comes from an anonymous phone: every field of it is shown as text.
 */
export default async function ErrorGroupPage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  let data: ErrorGroupDetail;
  try {
    data = await hub<ErrorGroupDetail>(`/api/v1/admin/diagnostics/groups/${encodeURIComponent(id)}`);
  } catch (e) {
    if (e instanceof HubError && (e.status === 404 || e.status === 400)) notFound();
    throw e;
  }
  const builds = await publishedBuilds();
  const g = data.group;
  const v = groupView(g);

  return (
    <>
      <p>
        <Link href="/admin/erreurs">← Erreurs</Link>
      </p>
      <div className="bo-head">
        <h1>
          {v.title} <span className={`bo-pill ${v.tone}`}>{v.status}</span>
          {v.regression ? (
            <>
              {' '}
              <span className="bo-pill warn">Régression</span>
            </>
          ) : null}
        </h1>
        <p className="bo-muted">
          {v.stage} · <span className="bo-mono">{g.code}</span> · {g.platform}
          {v.regression ? ` · corrigée dans le build ${g.fixedInBuild}, revue depuis` : ''}
        </p>
      </div>

      <section className="bo-stats">
        <div className="bo-stat">
          <span>Téléphones</span>
          <strong>{g.phones}</strong>
        </div>
        <div className={`bo-stat${g.reports24h ? ' warn' : ''}`}>
          <span>Rapports (24 h)</span>
          <strong>{g.reports24h}</strong>
          <small>{g.reports} au total</small>
        </div>
        <div className="bo-stat">
          <span>Builds vus</span>
          <strong>{v.builds}</strong>
        </div>
        <div className="bo-stat">
          <span>Vue</span>
          <strong>{dateTime(g.lastSeen)}</strong>
          <small>la première fois le {dayTime(g.firstSeen)}</small>
        </div>
      </section>

      <section className="bo-card">
        <h2>Statut</h2>
        <p className="bo-muted">
          Corrigée dans un build, l’erreur redevient « Nouveau » si un téléphone la renvoie depuis ce build ou un plus
          récent, et les admins sont prévenus sur WhatsApp. Ignorée, elle ne prévient plus personne.
        </p>
        <StatusForms id={g.id} status={g.status} fixedInBuild={g.fixedInBuild} builds={builds} />
      </section>

      <section className="bo-card">
        <h2>Titre et note</h2>
        <DetailsForm id={g.id} title={g.title} note={g.note} />
      </section>

      <section className="bo-card">
        <h2>
          Derniers rapports <span className="bo-muted">({data.reports.length})</span>
        </h2>
        {data.reports.length === 0 ? (
          <p className="bo-muted">Plus aucun rapport : ils sont effacés au bout de 90 jours. Le groupe garde ses chiffres.</p>
        ) : (
          data.reports.map((r) => (
            <details key={r.id} className="bo-journal bo-report">
              <summary>
                {dateTime(r.occurredAt)} · build {r.app.build} · {channelLabel[r.app.channel] ?? r.app.channel} ·{' '}
                {phoneLabel(r.device)}
              </summary>
              <table className="bo-table">
                <tbody>
                  <tr>
                    <th>Téléphone</th>
                    <td>
                      {phoneLabel(r.device)} · {osLabel(r.device)}
                    </td>
                  </tr>
                  <tr>
                    <th>Réseau</th>
                    <td>{networkLabel(r.context)}</td>
                  </tr>
                  <tr>
                    <th>Langue</th>
                    <td>{r.device.locale || '—'}</td>
                  </tr>
                  <tr>
                    <th>Application</th>
                    <td>
                      {r.app.version} (build {r.app.build}) · {channelLabel[r.app.channel] ?? r.app.channel}
                    </td>
                  </tr>
                  <tr>
                    <th>Message affiché</th>
                    <td className="bo-wrap-text">{r.message || '—'}</td>
                  </tr>
                  <tr>
                    <th>Installation</th>
                    <td className="bo-mono">{r.installationId}</td>
                  </tr>
                  <tr>
                    <th>Compte</th>
                    <td>
                      {r.accountId ? (
                        <Link href={`/admin/support/${encodeURIComponent(r.accountId)}`}>Voir le client</Link>
                      ) : (
                        <span className="bo-muted">pas connecté</span>
                      )}
                    </td>
                  </tr>
                  <tr>
                    <th>Reçu</th>
                    <td>{dayTime(r.createdAt)}</td>
                  </tr>
                </tbody>
              </table>
              <h3>Contexte</h3>
              <pre>{prettyContext(r.context)}</pre>
              <h3>Journal</h3>
              <Journal text={r.journal} fileName={journalFileName(r)} />
            </details>
          ))
        )}
      </section>
    </>
  );
}
