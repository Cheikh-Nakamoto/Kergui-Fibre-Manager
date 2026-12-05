import { DownloadIcon } from './_components/icons';
import { AccountLink, SiteFooter, SiteHeader } from './_components/chrome';
import { JsonLd } from './_components/download';
import { Motion } from './_components/Motion';
import { Discover, Faq, Features, FinalCta, Hero, Offers, Problems, Steps, Trust } from './_components/sections';
import { Videos } from './_components/videos';

const nav = [
  { href: '#fonctions', label: 'Fonctionnalités' },
  { href: '#etapes', label: 'Comment ça marche' },
  { href: '#offres', label: 'Offres' },
  { href: '#questions', label: 'Questions' },
];

// The page renders per request: its header reads the customer session cookie
// (issue #165, « Se connecter » or the account icon). The offers show the
// hub's prices (issue #162), a read cached for a minute (lib/catalogue.ts,
// CATALOGUE_REVALIDATE) and dropped at once after an edit in « Catalogue ».

export default function Home() {
  return (
    <div data-kroot="" className="k-root">
      <JsonLd />
      <Motion />
      <SiteHeader brandHref="#top" nav={nav} progress>
        <AccountLink />
        <a className="k-btn mono" href="#telecharger">
          <DownloadIcon size={16} width={2.4} />
          <span className="k-btn-label">Télécharger</span>
        </a>
      </SiteHeader>
      <main>
        <Hero />
        <Problems />
        <Discover />
        <Features />
        <Videos />
        <Steps />
        <Offers />
        <Trust />
        <Faq />
        <FinalCta />
      </main>
      <SiteFooter />
    </div>
  );
}
