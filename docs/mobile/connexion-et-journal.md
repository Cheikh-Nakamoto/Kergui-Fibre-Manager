# Connexion à la box et journal technique

Écrit pour : le propriétaire du projet et quiconque reprend l'app mobile.

Ce document fait deux choses : il liste ce que l'audit du chemin réseau de
l'app a trouvé, et il explique le journal technique ajouté dans l'app pour
que « ça ne marche pas » devienne quelque chose qu'on peut lire.

## Ce que l'audit a trouvé

Classé par ce que le foyer subit, pas par la taille du correctif.

| # | Problème | Ce que ça donnait sur le téléphone | État |
|---|---|---|---|
| 1 | `reach()` abandonnait la recherche dès que l'essai HTTPS échouait après la poignée de main | Une box qui écoute sur 443 mais ne sert pas ses pages là (ou un port 443 occupé par autre chose) rendait la connexion impossible : le repli HTTP, pourtant écrit, n'était jamais tenté. | corrigé |
| 2 | Aucun délai d'attente n'était passé au client HTTP du routeur (`port.RouterOptions{}`) | Le cœur retombait sur le défaut interne de `httpkit` (15 s) ; rien ne le garantissait, et une box injoignable pouvait tenir l'écran jusqu'à 60 s, le temps d'attente d'une requête. | corrigé : 10 s par aller-retour, 30 s pour une requête complète |
| 3 | Un refus du cœur (status 0) ou un dépassement de délai tombaient dans « Erreur : <texte Go> » | Le foyer lisait une phrase en anglais technique au lieu de savoir quoi faire. | corrigé : deux messages distincts (« rouvrez Kergui », « la box n'a pas répondu à temps ») |
| 4 | React Query interrogeait la box toutes les 30 s, y compris app en arrière-plan | Le Wi-Fi était réveillé pour une liste que personne ne regardait, et au retour la liste pouvait rester vieille. | corrigé : `focusManager` branché sur `AppState` |
| 5 | Le refus du certificat par l'utilisateur était traité comme une panne | Annuler à l'écran « Certificat de la box » faisait apparaître « Box injoignable », comme si l'adresse était fausse. | corrigé : un refus n'est pas une erreur ; depuis #122, « Non » à « C'est bien votre box ? » dit « Connexion annulée. Vérifiez que vous êtes sur le Wi-Fi de votre box. » et n'essaie pas le HTTP |
| 5b | La première connexion posait une question sur un certificat que personne ne peut vérifier (audit H6) | Une fenêtre « Certificat de la box » et une empreinte hexadécimale, « Faire confiance » comme seule issue. | corrigé (#122) : la toute première connexion à l'adresse par défaut (`https://192.168.1.1`) garde le certificat sans question et écrit son empreinte au journal ; une adresse tapée à la main demande « C'est bien votre box ? » ; un certificat différent de celui retenu (`kergui.boxPins`, gardé même après « Oublier cette box ») redemande toujours, jamais en silence |
| 6 | Rien de tout cela ne laissait de trace lisible | Le cœur journalisait vers Logcat (Android) et `os_log` (iOS) : inaccessible au foyer, et perdu dès que l'app se referme. | corrigé : voir le journal, plus bas |

Ce qui reste à faire, et pourquoi ça n'est pas dans ce lot :

- **Savoir si le téléphone est sur le Wi-Fi ou sur la 4G.** L'app dirait
  « vous êtes en données mobiles, la box n'est joignable que sur son Wi-Fi »
  au lieu de « box injoignable ». Cela demande une dépendance de plus
  (`expo-network`) et un choix de formulation ; à traiter avec H3, où l'app
  gagne de toute façon un état « à la maison / à distance ».
- **Réessayer une requête que la box a refusée parce qu'une autre session
  l'occupait** (la box n'accepte qu'une session d'administration). Aujourd'hui
  un 503 est réessayé une fois ; H3 apportera le bail du hub, qui est la vraie
  réponse à ce problème.

## Le journal technique

**Où :** Réglages → Journal technique.

**Ce qu'il montre :** les dernières lignes du cœur, telles que le tableau de
bord de `kergui serve` les affiche déjà — une ligne par appel à l'API avec son
statut et sa durée (`HTTP GET /api/devices -> 200 (120ms)`), les avertissements
des adaptateurs, et les notes de l'app elle-même (l'adresse essayée, un
certificat refusé, un abandon).

**Pourquoi dans le cœur plutôt que dans l'app :** c'est le cœur qui parle à la
box. Un journal tenu côté JavaScript ne verrait ni les sessions perdues, ni les
relectures après écriture, ni la raison exacte d'un refus de la box. Le tampon
circulaire (2 000 lignes, en mémoire) existait déjà dans
`internal/infra/logging` ; `mobilecore` le branche désormais au lieu de ne
journaliser que vers la plateforme.

**Ce qu'il ne contient jamais :** aucun identifiant de la box. Le mot de passe
n'entre pas dans le cœur par le journal et n'en sort nulle part (règle C5 du
projet) ; les notes de l'app sont volontairement limitées à une adresse, un
modèle, un code d'erreur.

**Partager :** un bouton remet les lignes affichées au partage du système
(e-mail, WhatsApp). C'est ce qu'on demandera à un foyer d'envoyer, à la place
d'une capture d'écran de message d'erreur. Depuis #175, la fin du journal
part aussi, nettoyée, avec chaque rapport d'erreur (plus bas).

### Pour le développeur

- `KerguiCore.journal(since, limit)` renvoie le JSON du tampon, oldest first.
  Il répond **avant** `configure()`, ce qui est tout l'intérêt sur l'écran de
  connexion.
- `KerguiCore.note(level, message)` écrit une ligne de l'app dans le même
  tampon. À utiliser pour ce que seule l'app sait ; jamais pour un secret.
- `GET /api/logs?since=&limit=` est désormais dans la liste des routes que
  l'app peut atteindre (`mobilecore.routes`), pour que l'écran puisse aussi y
  accéder comme n'importe quel autre appel.
- Le niveau arrive tel que le logger l'écrit (`INFO`, `WARN`…) : l'app le met
  en minuscules à l'affichage, comme le tableau de bord le fait déjà.

## Rapports d'erreur

Depuis #175 (parent #173, contrat hub #174), l'app n'attend plus qu'un
foyer pense à partager son journal : chaque échec bloquant envoie de
lui-même un rapport au hub (`POST /diagnostics/v1/reports`, voir
[hub-production.md](../hub-production.md#the-apps-error-reports-issue-174)),
sans rien demander, avant tout compte. Le propriétaire lit les groupes dans
le back-office.

### Quand

| Où | Étape | Code |
|---|---|---|
| « Connecter ma box », réseau local refusé (Android 17) | `permission` | `LOCAL_NETWORK_DENIED` |
| aucune adresse ne répond | `reach` | `BOX_UNREACHABLE` |
| une adresse répond sans être une box reconnue | `reach` | `BOX_NOT_RECOGNISED` |
| « Non » à « C'est bien votre box ? » | `tls` | `TLS_REFUSED` |
| identifiant ou mot de passe refusé | `login` | `AUTH_FAILED` |
| nouveau mot de passe refusé (box neuve) | `first_password` | le code du cœur (`PASSWORD_REJECTED`, `WEAK_PASSWORD`…) |
| échec après la connexion (`setupMACFilter`, `connected`) | `setup` | le code du cœur, `HTTP_<statut>` ou `UNKNOWN` |
| tout autre abandon | `reach` ou `login` | idem |
| connectée, à la maison : la box refuse le mot de passe enregistré | `session` | `AUTH_FAILED` |
| connectée, à la maison : 3 lectures de suite sans réponse, téléphone sur Wi-Fi | `session` | `BOX_UNREACHABLE` |
| le cœur ne démarre pas (`bootError`) | `boot` | `BOOT_FAILED` |
| erreur JavaScript fatale (`ErrorUtils`) | `crash_js` | `JS_FATAL` |
| un écran plante en se dessinant (`ErrorBoundary` de `_layout.tsx`) | `crash_js` | `RENDER_ERROR` |

Une seule fois par tentative de connexion. Les échecs de session viennent
des lectures locales déjà faites (`readBox` dans `features/queries.ts`) :
rien n'est lu en plus, et le chemin du relais n'y passe jamais.

### Ce qu'il contient, ce qu'il ne contient jamais

L'étape, le code, la phrase affichée ; version, build et canal (`play`,
`website`, `dev`) ; plateforme, version de l'OS, fabricant, modèle, langue
(`Platform.constants`, `expo-localization`) ; le type de réseau
(`KerguiCore.networkKind`, ajouté au module natif existant : wifi,
cellular, ethernet, other, none ; `unknown` sur iPhone) et l'autorisation
de réseau local ; pour la connexion : adresse par défaut ou tapée, adresses
essayées et ce qu'elles ont fait, http ou https, durée, modèle et
adaptateur reconnus, identifiant réduit à `user`, `admin` ou `autre` ; la
fin du journal (64 Kio) ; la pile d'un plantage. L'identifiant
d'installation est celui de la mise à jour (`kergui.installationId`,
`src/lib/installation.ts`) ; avec un compte, la session licensing part dans
l'en-tête, comme sur `/licensing/v1/*`.

Le nettoyage (`src/diagnostics/scrub.ts`, mêmes motifs que
`internal/hub/diagnostics/scrub.go`) a lieu **avant** la mise en file : le
mot de passe tapé (et le nouveau, pour une box neuve) est retiré partout,
tel quel, échappé en JSON ou encodé en URL ; une MAC garde ses 3 premiers
octets (`AA:BB:CC:xx:xx:xx`) ; un numéro de téléphone devient `+221••••67` ;
`password=`, `token=`, `"pwd": "…"`, `Bearer …` sont masqués.

### La file, les doublons, l'interrupteur

- Un fichier dans le dossier de l'app (`kergui-error-reports.json`,
  `expo-file-system`, `Paths.document`) : 10 rapports au plus, le plus
  ancien jeté au-delà. Vidée après chaque rapport, au lancement et au
  retour au premier plan (`_layout.tsx`). Un 400 ou un 429
  `REPORT_RATE_LIMITED` retire le rapport ; pas d'Internet, un 5xx ou le
  429 du limiteur par adresse le gardent.
- Un plantage est écrit sur disque, synchrone, avant le gestionnaire
  précédent de React Native : s'il tue l'app, le lancement suivant l'envoie.
- Une même étape et un même code partent au plus une fois par heure.
- Rien n'est collecté ni gardé sans hub (`config.hubUrl` vide : CI,
  Maestro), en démo, ou interrupteur coupé. Réglages › « Envoyer les
  rapports d'erreur », activé par défaut ; le couper vide la file.
- Sous l'erreur, une ligne discrète : « Rapport envoyé à l'équipe
  Kergui. » ou « Rapport prêt : il partira dès qu'Internet revient. »
  (`ui/ReportLine.tsx`, prop `reported` d'`ErrorText`) : sur « Connecter ma
  box », le nouveau mot de passe, l'accueil (moteur arrêté) et l'écran de
  plantage. Jamais en démo.

### Pour le développeur

- `src/diagnostics/index.ts` : `reportFailure({ stage, code, message,
  error?, context?, secrets? })` résout `'sent'`, `'queued'` ou `null` (rien
  collecté) ; `reportCrash` (même chose, écrit sur disque avant de rendre
  la main) ; `flushReports()` ; `reportsEnabled()` / `setReportsEnabled(on)` ;
  `installCrashHandler()` ; `sessionWatch` (les lectures locales).
- `reportedGroups()` rend les groupes que le hub a renvoyés, `{ group, id,
  stage, code, build, at }` (le build qui a rencontré l'erreur, la date de
  l'envoi), les plus anciens d'abord (50 au plus), gardés dans le même
  fichier, même interrupteur coupé : c'est ce que #177 (« corrigé dans cette
  mise à jour ») comparera aux groupes que le hub dit corrigés.
- Les règles sont dans `reports.ts` (`createDiagnostics`, le monde passé en
  paramètre) ; tests : `diagnostics.test.ts`, `diagnosticsScrub.test.ts`,
  `diagnosticsSession.test.ts`, `errorReports.test.tsx` (« Connecter ma
  box », hub simulé), `crashReports.test.tsx` ; Maestro :
  `.maestro/error-reports-steps.yaml`.
