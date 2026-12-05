import Image from 'next/image';
import Link from 'next/link';
import { hub, type ComplaintCounts } from '../../../lib/hub';
import type { ErrorGroups } from '../../../lib/error-groups';
import { logout } from '../actions';

const nav = [
  { href: '/admin', label: 'Santé' },
  { href: '/admin/support', label: 'Support' },
  { href: '/admin/plaintes', label: 'Plaintes' },
  { href: '/admin/erreurs', label: 'Erreurs' },
  { href: '/admin/foyers', label: 'Foyers' },
  { href: '/admin/passes', label: 'Passes' },
  { href: '/admin/catalogue', label: 'Catalogue' },
  { href: '/admin/paiements', label: 'Paiements' },
  { href: '/admin/messages', label: 'Messages' },
  { href: '/admin/versions', label: 'Versions' },
  { href: '/admin/whatsapp', label: 'WhatsApp' },
  { href: '/admin/journal', label: 'Journal' },
];

export default async function AdminLayout({ children }: { children: React.ReactNode }) {
  // Also the access check: the hub answers 403 to anyone but a platform admin.
  const me = await hub<{ email: string }>('/api/v1/admin/me');
  // The open complaints next to « Plaintes », the new error groups next to
  // « Erreurs » (issue #176); the menu shows without them.
  const [open, fresh] = await Promise.all([
    hub<ComplaintCounts>('/api/v1/admin/complaints/summary')
      .then((c) => c.open)
      .catch(() => 0),
    hub<ErrorGroups>('/api/v1/admin/diagnostics/groups?status=new')
      .then((d) => d.groups.length)
      .catch(() => 0),
  ]);
  const counts: Record<string, { n: number; label: string }> = {
    '/admin/plaintes': { n: open, label: 'ouverte(s)' },
    '/admin/erreurs': { n: fresh, label: 'nouvelle(s)' },
  };
  return (
    <>
      <header className="bo-top">
        <div className="bo-wrap bo-top-inner">
          <Link href="/admin" className="bo-brand">
            <Image src="/logo.png" alt="" width={28} height={28} />
            <span>Kergui</span>
            <small>back-office</small>
          </Link>
          <nav className="bo-nav" aria-label="Back-office">
            {nav.map((n) => (
              <Link key={n.href} href={n.href}>
                {n.label}
                {counts[n.href]?.n ? (
                  <span className="bo-count" aria-label={`${counts[n.href].n} ${counts[n.href].label}`}>
                    {counts[n.href].n}
                  </span>
                ) : null}
              </Link>
            ))}
          </nav>
          <form action={logout} className="bo-me">
            <span title={me.email}>{me.email}</span>
            <button type="submit" className="bo-btn ghost small">
              Déconnexion
            </button>
          </form>
        </div>
      </header>
      <main className="bo-wrap bo-main">{children}</main>
    </>
  );
}
