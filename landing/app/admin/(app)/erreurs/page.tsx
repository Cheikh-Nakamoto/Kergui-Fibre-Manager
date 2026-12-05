import Link from 'next/link';
import { hub } from '../../../../lib/hub';
import { ago, dateTime } from '../../../../lib/format';
import { errorFilter, errorFilters, groupView, type ErrorGroups } from '../../../../lib/error-groups';

export const metadata = { title: 'Erreurs' };

/** The app's error reports, grouped by platform, stage and code; last seen first. */
export default async function ErrorsPage({ searchParams }: { searchParams: Promise<{ status?: string }> }) {
  const { status } = await searchParams;
  const filter = errorFilter(status);
  const data = await hub<ErrorGroups>(`/api/v1/admin/diagnostics/groups${filter.query ? `?status=${filter.query}` : ''}`);
  const label = errorFilters.find((f) => f.value === filter.value)?.label ?? '';

  return (
    <>
      <div className="bo-head">
        <h1>Erreurs de l’application</h1>
        <p className="bo-muted">
          Chaque échec qui empêche un foyer d’utiliser sa box (connexion, démarrage, plantage) arrive ici tout seul, avec
          le journal de l’app, sans compte et sans mot de passe. Les rapports sont rangés par étape et par code ; ils sont
          gardés 90 jours. Un nouveau groupe, ou une erreur revenue après correction, prévient les admins sur WhatsApp
          (les numéros de la page « Plaintes »), au plus une fois par jour et par groupe.
        </p>
      </div>

      <nav className="bo-row" aria-label="Statut">
        {errorFilters.map((f) => (
          <Link
            key={f.value}
            href={f.value === 'new' ? '/admin/erreurs' : `/admin/erreurs?status=${f.value}`}
            className={`bo-btn small${f.value === filter.value ? '' : ' ghost'}`}
            aria-current={f.value === filter.value ? 'page' : undefined}
          >
            {f.label}
          </Link>
        ))}
      </nav>

      <section className="bo-card flush">
        <h2 className="bo-pad">
          {label} <span className="bo-muted">({data.groups.length})</span>
        </h2>
        {data.groups.length === 0 ? (
          <p className="bo-pad bo-muted">
            Aucune erreur dans « {label} ».{' '}
            {filter.value !== 'all' ? <Link href="/admin/erreurs?status=all">Voir toutes les erreurs</Link> : null}
          </p>
        ) : (
          <div className="bo-table-wrap">
            <table className="bo-table">
              <thead>
                <tr>
                  <th>Erreur</th>
                  <th>Téléphones</th>
                  <th>Rapports (24 h / total)</th>
                  <th>Builds vus</th>
                  <th>Dernière fois</th>
                  <th>Statut</th>
                </tr>
              </thead>
              <tbody>
                {data.groups.map((g) => {
                  const v = groupView(g);
                  return (
                    <tr key={g.id}>
                      <td className="bo-wrap-text">
                        <Link href={`/admin/erreurs/${g.id}`}>{v.title}</Link>
                        <br />
                        <small>
                          {v.stage} · <span className="bo-mono">{v.code}</span>
                          {g.platform !== 'android' ? ` · ${g.platform}` : ''}
                        </small>
                      </td>
                      <td>{g.phones}</td>
                      <td>
                        {g.reports24h} / {g.reports}
                      </td>
                      <td className="bo-mono">{v.builds}</td>
                      <td title={dateTime(g.lastSeen)}>{ago(g.lastSeen)}</td>
                      <td>
                        <span className={`bo-pill ${v.tone}`}>{v.status}</span>
                        {v.regression ? (
                          <>
                            <br />
                            <span className="bo-pill warn" title={`Corrigée dans le build ${g.fixedInBuild}, revue depuis`}>
                              Régression
                            </span>
                          </>
                        ) : null}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}
