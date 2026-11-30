import { offerPrice, type Catalogue } from './passes';

// Everything that changes between deployments comes from NEXT_PUBLIC_* at
// build time (Dokploy build args). The defaults keep a local build working.

function url(value: string | undefined, fallback: string): string {
  return (value && value.trim() ? value.trim() : fallback).replace(/\/+$/, '');
}

export const site = {
  name: 'Kergui',
  title: 'Kergui : qui est sur votre Wi-Fi ? Gérez votre box fibre depuis votre téléphone',
  description:
    'Kergui vous montre chaque appareil connecté à votre box fibre, vous alerte sur WhatsApp quand un nouvel appareil se connecte, et vous permet de le bloquer ou de couper Internet en un geste, même à distance.',
  /** The public address of this site, for canonical links and the sitemap. */
  url: url(process.env.NEXT_PUBLIC_SITE_URL, 'https://kergui.sn'),
  /** The customer area (issue #63): sign-in, passes, purchase, the 7-day trial. */
  buyUrl: url(process.env.NEXT_PUBLIC_SITE_URL, 'https://kergui.sn') + '/compte',
  /**
   * Passes can be bought only once the hub's licensing is on (signing key,
   * NabooPay, WhatsApp for the codes). Until NEXT_PUBLIC_BUY_ENABLED=true,
   * the offers are shown without a purchase button or link.
   */
  buyEnabled: process.env.NEXT_PUBLIC_BUY_ENABLED === 'true',
  /** Where to get the app. Empty hides the button. */
  playUrl: process.env.NEXT_PUBLIC_PLAY_URL?.trim() ?? '',
  /**
   * The download button: /telecharger starts the newest APK directly. A
   * NEXT_PUBLIC_APK_URL is used only when it is a file (.apk), never a page
   * to land on.
   */
  apkUrl: process.env.NEXT_PUBLIC_APK_URL?.trim().endsWith('.apk')
    ? process.env.NEXT_PUBLIC_APK_URL.trim()
    : '/telecharger',
  sourceUrl: 'https://github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager',
  locale: 'fr_SN',
} as const;

export type Offer = {
  name: string;
  /** The tier sold; none for Gratuit. Its price is the hub's (lib/catalogue.ts, issue #162). */
  tier?: 'basic' | 'max';
  pitch: string;
  features: string[];
  highlight?: boolean;
};

// The offers of RFC-006. Prices are shown here, on the web, as the hub sells
// them (edited in the back-office, never written here); the Play app itself
// shows none (V1 rule).
export const offers: Offer[] = [
  {
    name: 'Gratuit',
    pitch: 'Pour savoir qui est chez vous.',
    features: [
      'La liste des appareils connectés, en direct',
      'Alerte à chaque appareil à vérifier (notification et WhatsApp)',
      'Autoriser ou renommer vos appareils',
      'La consommation du mois en cours',
    ],
  },
  {
    name: 'Basic',
    tier: 'basic',
    pitch: 'Pour reprendre la main.',
    features: ['Tout le Gratuit', 'Bloquer un appareil en un geste', 'Couper puis rétablir l’accès Wi-Fi'],
  },
  {
    name: 'Max',
    tier: 'max',
    pitch: 'Pour tout gérer, même à distance.',
    highlight: true,
    features: [
      'Tout le Basic',
      'Historique de consommation par appareil',
      'Gérer vos réseaux Wi-Fi : éteindre, renommer, changer le mot de passe',
      'Rejet automatique des appareils non autorisés après 15 minutes',
      'Wi-Fi réservé à la maison : seuls vos appareils entrent',
    ],
  },
];

/** What an offer card says it costs: Gratuit is free, a pass is at the hub's price; null when the hub did not say. */
export function offerCost(o: Offer, cat: Catalogue | null): { priceXof: number; days: number } | null {
  if (!o.tier) return { priceXof: 0, days: 0 };
  return offerPrice(cat?.passes ?? [], o.tier);
}

export const faq: { q: string; a: string }[] = [
  {
    q: 'Quelles box sont compatibles ?',
    a: 'Kergui a été testé sur la box fibre ZTE ZXHN F6600P. Les autres modèles distribués au Sénégal (ZXHN F660, F680, Funbox) et les répéteurs Wi-Fi (extenders) sont en cours de développement : leur compatibilité n’est pas encore stable. Kergui se connecte à l’interface de votre box (192.168.1.1) avec le mot de passe administrateur imprimé sous la box. Il ne remplace pas son logiciel.',
  },
  {
    q: 'Est-ce que Kergui est lié à mon opérateur ?',
    a: 'Non. Kergui est un projet indépendant, sans lien avec votre fournisseur d’accès. Vos réglages restent sur votre box, et vous pouvez arrêter d’utiliser Kergui à tout moment.',
  },
  {
    q: 'Comment fonctionnent les alertes WhatsApp ?',
    a: 'Vous écrivez d’abord au numéro Kergui pour les activer. Ensuite, dès qu’un appareil que vous n’avez pas autorisé rejoint votre Wi-Fi, vous recevez un message. Répondez « 1 » pour le bloquer, « OK » pour l’autoriser, ou STOP pour ne plus rien recevoir.',
  },
  {
    q: 'Que veut dire « Wi-Fi réservé à la maison » ?',
    a: 'Votre box ne laisse entrer que les appareils que vous avez autorisés dans Kergui. Quelqu’un qui connaît le mot de passe, ou qui a scanné un QR code partagé, ne peut plus se connecter. Pour un visiteur, touchez « Ajouter un appareil » : le Wi-Fi s’ouvre 5 minutes, puis se referme tout seul. Vous pouvez toujours rouvrir le Wi-Fi avec le mot de passe, même à la fin d’un pass. Un nouveau téléphone n’est pas encore autorisé : un co-propriétaire l’autorise depuis son téléphone, même loin de la maison, ou un autre téléphone déjà autorisé rouvre le Wi-Fi. Un appareil branché à la box par un câble n’est jamais refusé.',
  },
  {
    q: 'Puis-je gérer ma box quand je ne suis pas à la maison ?',
    a: 'Oui. Un téléphone ou un PC resté à la maison sert de relais : vos actions passent par lui, et lui seul parle à votre box. Le serveur Kergui transmet vos demandes, il ne peut pas en inventer.',
  },
  {
    q: 'Comment payer un pass ?',
    a:
      process.env.NEXT_PUBLIC_BUY_ENABLED === 'true'
        ? 'Les passes se prennent sur notre page web, pour 30 jours, sans abonnement caché. Vous pouvez aussi essayer Max gratuitement pendant 7 jours, une fois par numéro et par box.'
        : 'Les passes arrivent bientôt : ils se prendront sur notre page web, pour 30 jours, sans abonnement caché, avec un essai Max gratuit de 7 jours. En attendant, Kergui est gratuit.',
  },
  {
    q: 'Mes données sont-elles envoyées ailleurs ?',
    a: 'Sans compte, tout reste sur votre téléphone. Avec un compte, le serveur garde la liste de vos appareils pour vous alerter, jamais le mot de passe de votre box en clair : il est chiffré pour vos seuls appareils.',
  },
];
