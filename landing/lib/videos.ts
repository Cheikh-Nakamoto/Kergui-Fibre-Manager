// The YouTube Shorts shown in « Kergui en vidéo »: one table, pure helpers.
// A video with no ID is not online yet: it gets no card and no JSON-LD.
// To add a video, add (or uncomment) a line with its ID and upload date.
// No React, no Next: tested with node --test (type stripping only).

export type VideoTab = 'short' | 'tuto';

export type Video = {
  n: string; // '01'
  tab: VideoTab;
  id: string; // '' while the video is not online yet
  short: string; // card title
  title: string; // full title
  uploadDate?: string; // 'YYYY-MM-DD'
};

export const VIDEOS: Video[] = [
  { n: '01', tab: 'short', id: 'eo4JZfOdss4', short: 'Ton invité veut le Wi-Fi', title: "Ton invité n'a pas le Wi-Fi ? 3 étapes, sans technicien", uploadDate: '2026-12-04' },
  { n: '02', tab: 'short', id: 'DeFV-SSudgI', short: 'Ta première connexion', title: 'Kergui : ta première connexion, pas à pas', uploadDate: '2026-12-05' },
  { n: '03', tab: 'short', id: 'Egc-bQMvcpo', short: 'Qui utilise ton Internet ?', title: "Tu paies Internet… mais qui l'utilise ? Kergui et ses formules", uploadDate: '2026-12-05' },
  { n: '04', tab: 'short', id: 'ssmFXKVqO9k', short: 'Un intrus sur ton Wi-Fi ?', title: "Quelqu'un utilise ton Wi-Fi sans te le dire ?", uploadDate: '2026-12-05' },
  { n: '05', tab: 'short', id: 'JxwCYzf0qkU', short: 'Internet lent le soir ?', title: 'Internet lent le soir ? Découvre qui consomme ta connexion', uploadDate: '2026-12-05' },
  { n: '06', tab: 'short', id: '1mTNB64-K-I', short: 'Sois prévenu tout de suite', title: 'Un inconnu se connecte à ton Wi-Fi ? Sois prévenu tout de suite', uploadDate: '2026-12-05' },
  { n: '07', tab: 'short', id: '9_AvZ4ywgR4', short: 'Pas informaticien ?', title: "Pas informaticien ? Kergui, l'app simple pour ton Wi-Fi", uploadDate: '2026-12-05' },
  { n: '08', tab: 'short', id: 'qM2iBA5uFPs', short: 'Réserve ton Wi-Fi', title: 'Tout le quartier a ton mot de passe Wi-Fi ? Réserve-le à ta maison', uploadDate: '2026-12-05' },
  { n: '09', tab: 'tuto', id: 'BeVJb8w_5qE', short: "Kergui, c'est quoi ?", title: "Kergui, c'est quoi ? Ton Wi-Fi depuis ton téléphone (Tuto 0)", uploadDate: '2026-12-05' },
  { n: '10', tab: 'tuto', id: 'Rmn-MwZXgUs', short: 'La page de ta box', title: 'Entrer dans la page de ta box fibre, sans casse-tête (Tuto 0b)', uploadDate: '2026-12-05' },
  { n: '11', tab: 'tuto', id: 'NDYjcV-5hhQ', short: 'Installer Kergui', title: 'Installer Kergui et connecter ta box en 3 étapes (Tuto 1)', uploadDate: '2026-12-05' },
  // Not online yet. To publish one: uncomment it, set its id and uploadDate.
  // { n: '12', tab: 'tuto', id: '', short: 'Qui est sur ton Wi-Fi ?', title: 'Voir qui est sur ton Wi-Fi et nommer tes appareils (Tuto 2)' },
  // { n: '13', tab: 'tuto', id: '', short: 'Bloquer un appareil', title: 'Bloquer un appareil inconnu sur ton Wi-Fi (Tuto 3)' },
  // { n: '14', tab: 'tuto', id: '', short: "L'alerte Kergui", title: "Un inconnu arrive sur ton Wi-Fi : l'alerte Kergui (Tuto 4)" },
  // { n: '15', tab: 'tuto', id: '', short: 'Qui consomme ?', title: "Qui consomme ta connexion ? L'onglet Conso de Kergui (Tuto 6)" },
  // { n: '16', tab: 'tuto', id: '', short: 'Changer le mot de passe', title: 'Changer le mot de passe de ton Wi-Fi depuis ton téléphone (Tuto 7)' },
  // { n: '17', tab: 'tuto', id: '', short: 'Ton compte WhatsApp', title: 'Créer ton compte Kergui avec WhatsApp (Tuto 8)' },
  // { n: '18', tab: 'tuto', id: '', short: 'Max gratuit 7 jours', title: 'Essayer Kergui Max gratuitement pendant 7 jours (Tuto 9)' },
  // { n: '19', tab: 'tuto', id: '', short: 'Changer de téléphone', title: 'Sauvegarde et changement de téléphone (Tuto 12)' },
  // { n: '20', tab: 'tuto', id: '', short: 'Pourquoi Kergui ?', title: 'Pourquoi Kergui ? Reprends la main sur ton Wi-Fi (Tuto 13)' },
];

export const VIDEO_TABS: { key: VideoTab; label: string; playlist: string }[] = [
  { key: 'short', label: 'En 30 secondes', playlist: 'https://www.youtube.com/playlist?list=PLMHPxVBaB3B0' },
  { key: 'tuto', label: 'Tutoriels', playlist: 'https://www.youtube.com/playlist?list=PLaBlXvf25ha0' },
];

export const CHANNEL_URL = 'https://www.youtube.com/channel/UCAb4QEi8YRFjg_QgGQ4XoEQ';

// Without this referrer policy YouTube refuses the embed (« Erreur 153 »).
export const IFRAME_ALLOW = 'autoplay; encrypted-media; picture-in-picture; fullscreen';
export const IFRAME_REFERRER_POLICY = 'strict-origin-when-cross-origin';

const online = (v: Video) => v.id.trim() !== '';

export function visibleVideos(tab: VideoTab, list: Video[] = VIDEOS): Video[] {
  return list.filter((v) => v.tab === tab && online(v));
}

export function embedUrl(id: string): string {
  return `https://www.youtube-nocookie.com/embed/${id}?autoplay=1&playsinline=1&rel=0&modestbranding=1`;
}

export function thumbnailUrl(id: string, kind: 'vertical' | 'hq' = 'hq'): string {
  return `https://i.ytimg.com/vi/${id}/${kind === 'vertical' ? 'oar2' : 'hqdefault'}.jpg`;
}

export function watchUrl(id: string): string {
  return `https://youtube.com/shorts/${id}`;
}

export function videoJsonLd(list: Video[] = VIDEOS): object[] {
  return list.filter(online).map((v) => ({
    '@context': 'https://schema.org',
    '@type': 'VideoObject',
    name: v.title,
    description: `${v.title} — Kergui, ton Wi-Fi depuis ton téléphone.`,
    thumbnailUrl: [thumbnailUrl(v.id, 'hq')],
    uploadDate: v.uploadDate,
    embedUrl: `https://www.youtube-nocookie.com/embed/${v.id}`,
    contentUrl: watchUrl(v.id),
  }));
}
