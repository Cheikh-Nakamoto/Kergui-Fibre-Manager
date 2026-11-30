import { hub, type AdminCatalogue } from '../../../../lib/hub';
import { dateTime, fcfa, tierLabel } from '../../../../lib/format';
import { termLabel } from '../../../../lib/passes';
import { PassEditForm } from './form';

export const metadata = { title: 'Catalogue des passes' };

/**
 * The passes' catalogue (issue #162): the six passes, their price, days and
 * « en vente », edited without a redeploy. The codes, tiers and terms never
 * change. New orders take an edit at once; orders already opened keep theirs.
 */
export default async function CataloguePage() {
  const data = await hub<AdminCatalogue>('/api/v1/admin/catalogue');
  const { basicXof, maxXof } = data.upgradeRate;
  return (
    <>
      <div className="bo-head">
        <h1>Catalogue des passes</h1>
      </div>

      <section className="bo-card">
        <ul className="bo-list">
          <li>
            Un changement vaut pour les <strong>nouvelles commandes</strong>, sur le site et la page d’achat du hub, dès
            l’enregistrement. Une commande déjà ouverte garde son prix et ses jours, même payée après.
          </li>
          <li>
            Un pass retiré de la vente n’est plus proposé ; ceux déjà payés avec lui restent crédités. Au moins un pass
            de chaque niveau reste en vente.
          </li>
          <li>
            Passage de Basic à Max : le temps Basic restant est converti au prorata des prix « 1 mois » actuels (
            {fcfa(basicXof)} / {fcfa(maxXof)}).
          </li>
          <li>Google Play n’est pas concerné : ses prix se règlent dans la Console Google Play.</li>
        </ul>
      </section>

      <section className="bo-card flush">
        <h2 className="bo-pad">Passes</h2>
        <div className="bo-table-wrap">
          <table className="bo-table">
            <thead>
              <tr>
                <th>Pass</th>
                <th>Prix</th>
                <th>Durée</th>
                <th>En vente</th>
                <th>Dernière modification</th>
                <th>Modifier</th>
              </tr>
            </thead>
            <tbody>
              {data.passes.map((p) => (
                <tr key={p.code}>
                  <td>
                    <span className={`bo-pill ${p.tier}`}>{tierLabel[p.tier] ?? p.tier}</span>{' '}
                    {termLabel[p.term] ?? p.term}
                    <br />
                    <small className="bo-mono">{p.code}</small>
                  </td>
                  <td>
                    <strong>{fcfa(p.priceXof)}</strong>
                  </td>
                  <td>{p.days} jours</td>
                  <td>
                    <span className={`bo-pill ${p.onSale ? 'ok' : 'off'}`}>{p.onSale ? 'En vente' : 'Hors vente'}</span>
                  </td>
                  <td>
                    {p.updatedAt ? (
                      <>
                        {dateTime(p.updatedAt)}
                        {p.updatedBy ? (
                          <>
                            <br />
                            <small>{p.updatedBy}</small>
                          </>
                        ) : null}
                      </>
                    ) : (
                      <span className="bo-muted">Jamais</span>
                    )}
                  </td>
                  <td>
                    {data.editable ? (
                      <details>
                        <summary>Modifier</summary>
                        <PassEditForm pass={p} bounds={data.bounds} />
                      </details>
                    ) : (
                      <span className="bo-muted">Passes désactivés sur ce hub</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </>
  );
}
