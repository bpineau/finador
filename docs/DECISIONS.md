# Décisions prises en autonomie - à reviewer

Run autonome du 2026-06-09 (nuit). Chaque décision difficile rencontrée pendant
l'implémentation est consignée ici : contexte, options, choix retenu, et comment revenir
dessus si vous préférez autrement.

## D1 - Branche de travail et merge final

**Contexte :** le workflow subagent-driven exige de ne pas implémenter sur `main`.
**Choix :** tout est implémenté sur `feat/finador-v1`. À la complétion du projet (fin de
phase D + revue finale), la branche est mergée dans `main` et taguée `v0.1.0`, pour que
vous vous réveilliez avec un projet fini sur `main`. **Alternative si vous préférez :**
`git reset --hard <sha-avant-merge>` sur main, la branche reste intacte.

## D2 - Modèles des sous-agents

**Choix :** implémenteurs et revue de conformité spec en Sonnet (les tasks du plan
contiennent le code complet : travail mécanique), revue qualité en Opus, revue finale de
chaque phase par le modèle le plus capable. Rationale : coût/vitesse d'un run de nuit sans
sacrifier la qualité aux points de contrôle.

## D3 - Plans des phases B/C/D

**Choix :** écrits par le contrôleur (cette session) juste avant chaque phase, en suivant
les conventions du plan A (TDD, code complet par étape), pour coller au code réellement
produit. L'UI web de la phase D passe par le skill frontend-design comme demandé.

## D4 - Mot de passe en argv de security(1)

**Contexte :** le cache Keychain passe par `/usr/bin/security add-generic-password -w <payload>`
(zéro CGo). Le payload (expiry + mot de passe) transite donc brièvement en argv, visible dans
`ps` pendant quelques millisecondes. La revue sécurité a vérifié que `security` n'offre pas de
lecture stdin non-interactive propre. **Choix :** trade-off assumé pour un outil personnel
mono-utilisateur (la frontière de confiance est déjà la session utilisateur). **Alternative si
refusé :** lib Keychain CGo (casse la contrainte pur-Go), ou pas de cache du tout
(`--no-keychain` existe déjà).

## D5 - Keychain sans demande de consentement

**Contexte :** la spec §4 dit que finador « propose de mémoriser » le mot de passe ; en
pratique l'implémentation mémorise systématiquement sauf `--no-keychain`. Une question
interactive aurait compliqué le scripting et les tests. **Choix :** mémorisation par défaut,
opt-out par flag. **Alternative si refusé :** ajouter une question o/N à la première saisie.

## D6 - Backlog accepté en l'état (revue finale phase A)

Mineurs reportés volontairement, à reprendre si gênants : pas de `asset edit/rm` (la
prévention de doublons rend l'état non-réparable improbable) ; `config set` ne valide pas
les clés ; pas de verrou inter-processus (à revoir en phase D quand `serve` coexistera avec
la CLI) ; fenêtre de crash entre les deux renames du Save (récupérable via .bak/.tmp) ;
`Statement` sur un titre coté accepté (la sémantique sera fixée par la valorisation en
phase B). Ajouts de la revue finale projet : résolution par préfixe non ambigu (le
spec-exemple « add cw8 » exige un --id explicite aujourd'hui) ; validation de
default-account au moment du config set ; dashboard web à dégrader comme chart quand
le FX manque (aujourd'hui : page d'erreur propre, mais le bouton refresh est sur le
dashboard lui-même).

## D7 - Le fichier .fin reste en version 1 avec le cache marché

**Contexte :** la phase B ajoute prices/fx/dividends dans le JSON du Book. Un binaire
phase A qui réécrirait ce fichier perdrait silencieusement ces champs. **Choix :** pas de
bump de version - ces champs sont des caches refetchables (un `finador refresh` les
reconstruit), et toutes les phases sont livrées ensemble. **Alternative si refusé :**
bump l'octet de version à 2 et refuser les versions inconnues.

## D8 - Première estimation/relevé = adoption (flux), pas performance

**Contexte :** la revue finale de phase C a montré qu'un bien estimé pour la première fois
en cours d'historique (ou un compte ajouté par son premier relevé) faisait exploser le TWR
du patrimoine (+4300 %) : la valeur saute sans flux compensateur. **Choix :** le premier
relevé d'un couple (compte, actif) et le premier relevé de cash d'un compte sont traités
comme des apports externes (adoption) dans les séries de performance ; les relevés suivants
mesurent la performance (intérêts d'un livret, revalorisation d'un bien). Conséquence
assumée : pour un compte alimenté par deposits PUIS réconcilié par un premier relevé,
l'écart de première réconciliation est compté comme apport, pas comme performance.
**Alternative si refusé :** documenter le piège et exiger un deposit initial explicite.

## D9 - Web sans authentification, lié à 127.0.0.1

**Contexte :** la spec §8 prévoit un serveur local sans auth web (le déverrouillage
se fait au lancement, dans le terminal). **Choix :** bind par défaut 127.0.0.1:8451,
avertissement très visible pour tout autre bind, aucun cookie/session. Pas de verrou
inter-processus CLI/serve (D6 backlog) : dernière écriture gagnante, sauvegardes
atomiques - acceptable mono-utilisateur. **Alternative si refusé :** basic auth
optionnelle (--auth user:pass) ou socket Unix.

## D11 - Arborescence web en details/summary natifs, portée d'intersection

**Contexte :** la répartition demandait des niveaux dépliables et des niveaux croisés
cliquables (enveloppe ∩ groupe) sans JavaScript. **Choix :** <details>/<summary>
natifs stylés au thème ; nouvelle portée ByAccountGroup (URL canonique
/account/x/group/y - un motif Go ne supporte pas un segment multiple au milieu, pas
de forme réciproque) ; agrégation des groupes au premier segment dans les arbres ;
« liquidités » non cliquable (pas de page propre). **Alternative si refusé :**
arbre toujours déplié, ou page dédiée au cash par enveloppe.

## D10 - Concurrence inter-processus : verrouillage optimiste

**Contexte :** CLI et serve peuvent écrire le même fichier (D9 : dernière écriture
gagnante). Un verrou exclusif dur bloquerait la CLI pendant toute la durée de serve.
**Choix :** verrouillage optimiste - chaque File retient (taille, mtime ns) à
l'ouverture ; Save vérifie sous flock que le disque n'a pas bougé, sinon
ErrConcurrent (« relancez »). serve, après une écriture CLI, refusera ses propres
sauvegardes jusqu'à redémarrage : préférable à l'écrasement silencieux.
**Alternative si refusé :** verrou dur par processus, ou rechargement automatique
du Book dans serve sur détection de changement.
**Remplacé** par D60 (empreinte SHA-256, rechargement dans serve).

## D12 - Interface intégralement en anglais (v0.4)

**Contexte :** demande utilisateur - README, CLI et web en anglais ; seul le contenu
fourni par l'utilisateur (noms de groupes/enveloppes/notes) reste libre. **Choix :**
toutes les chaînes visibles traduites (erreurs comprises) ; formats web anglais
(1,234.56 €, Wednesday 10 June 2026) ; noms de périodes anglais (1d…1y, prev-yr,
inception) - ce sont des ENTRÉES CLI, changement cassant assumé ; --by group|account ;
paramètre web ?by=. Les commentaires de code et docs/DECISIONS.md et docs/design/ restent en français
(pas une surface utilisateur). Le README perd ses sections changelog.

## D14 - Création à la volée, retrait « by asset », donut d'allocation (v0.7)

**Création à la volée web :** un compte inconnu saisi dans le formulaire de transaction
naît EUR / taxe `none` ; un actif inconnu naît `security` avec `ticker = saisie` (mêmes
règles que l'import CSV). Un typo crée donc une entité - assumé, car l'import CSV fait
pareil, et `asset rm` / `tx edit` permettent de corriger. L'ambiguïté (préfixe non
unique) est propagée comme erreur 400 sans création.

**Onglet « by asset » retiré :** redondant avec l'onglet Assets qui affiche une ligne
dense par position. `?by=asset` est normalisé silencieusement vers `group` ; `flatAssets`
et son test sont supprimés comme code mort. Les onglets restants sont `by group` et
`by account`.

**Camembert (donut) d'allocation :** SVG serveur rendu par `chart.Pie` (taille 190 px),
parts = groupes de tête + cash agrégés depuis `portfolio.Breakdown`, triés par montant
décroissant avant l'affectation des couleurs. Palette feutrée `chart.PiePalette` cyclée
(huit teintes papier). Légende HTML à droite : pastille couleur, libellé (lien groupe
quand applicable), pourcentage arrondi, montant. Les couleurs venant d'une palette
constante, `Color` est typé `template.CSS` pour éviter l'échappement html/template.
Sections `property` incluses dans les poids (c'est du poids d'allocation).

## D13 - Sparklines 1W/1M/1Y (pas de « day »)

**Contexte :** la demande était day/week/month, mais le cache ne contient que des
clôtures QUOTIDIENNES (interval=1d) : une sparkline « day » n'aurait qu'un point.
**Choix :** fenêtres 1W (8 points), 1M (31), 1Y (série complète), couleur selon la
dérive de la fenêtre. **Alternative si refusé :** récupérer de l'intraday Yahoo
(interval=15m, non caché, casse --offline) ou élargir le modèle de cache.

## D15 - Format v2 : journal append-only, diff-on-save, cache en sidecar

**Contexte :** stocker le `.fin` dans un dépôt git synchronisé multi-machines (usage
séquentiel). Spec : `specs/2026-06-13-format-append-log-design.md`.
**Choix :** (1) grand-livre = journal append-only chiffré, **texte base64, 1 record/ligne**
(un versement = +297 o, 1 ligne ; historique git ~20× plus petit qu'un blob réécrit) ;
(2) **diff-on-save** plutôt qu'un store event-native - l'API de mutation existante reste
intacte, le store calcule le diff vs l'état persisté et n'ajoute que les records utiles,
ré-émettant les lignes inchangées byte-identiques (churn de code minimal) ;
(3) intégrité par **chaînage AAD + ligne de tête authentifiée** (anti-réordre/suppression/
troncature) ; (4) cache marché sorti vers un **sidecar local chiffré** (`os.UserCacheDir()`),
régénérable, hors git ; (5) **abandon total de FINADOR1, aucune migration** (validé : pas
d'utilisateurs réels). **Alternatives si refusé :** store event-native (plus pur, plus
invasif) ; cache laissé dans le fichier en section figée (portable hors-ligne mais
~1,3-3 Mo de croissance git par refresh commité) ; garder FINADOR1 en parallèle.
**Noté pour plus tard :** fallback Stooq quand Yahoo 429/down (cf. `../portfodor/`).

## D16 - Format v3 : ids random + timestamps, comptes déclaratifs, CLI noun-first, format ouvert, merge

**Contexte :** itération de design (2026-06-13) sur le format v2. Spec :
`specs/2026-06-13-format-v3-identity-cli-merge-design.md`. Pré-release, zéro utilisateur → pas de
migration, bump version fichier 2→3, `demo.fin` régénéré.
**Choix :** (1) **id random trié-par-temps** (`base32(ms‖rand)`, ~22 car.) pour comptes/actifs/
transactions - remplace slug ET `TxID uint64` ; raison clé : merge-safe **et** pas d'algorithme
`Slugify` à réimplémenter pour un portage alternatif (Android) ; noms/alias/tickers = poignées de
résolution, résolution par préfixe. (2) **`ts` par enregistrement** (RFC3339 ns) pour l'ordre et le
futur merge. (3) Enveloppe uniforme `{k,ts,d}`, `LastTxID` supprimé. (4) **Comptes en déclaration
obligatoire** (EnsureAccount strict, rejet web/import), `account rm`, `--alias` au create ; actifs
gardent la création à la volée (Q1). (5) **CLI noun-first** (`account|asset|cash` groupent leurs
verbes ; `add`→`asset buy`, `deposit`→`cash deposit`, etc.) avec **bloc `Example` sur chaque
commande** (usage espacé). (6) **`docs/FORMAT.md`** anglais + vecteurs de test + politique
d'extensibilité (refuser `v` inconnu ; ignorer champ inconnu d'un `k` connu ; rejeter `k` inconnu).
(7) **`finador merge`** : union + LWW par `ts` + prompt de conflit même-instant/même-champ.
**Crypto/framing inchangés vs v2.** **Alternatives écartées :** garder les slugs (couple les
implémentations à Slugify) ; `add` à valeur signée pour vendre (implicite, illisible dans un an) ;
verbes top-level plats (ambigus). **Vente d'un bien :** cash découplé (clôture `asset set 0` à la
vente ; `cash set` sur le compte réel plus tard).

## D17 - Labels libres sur les couples (compte, actif)

**Contexte :** un utilisateur veut taguer une *position* - un couple (compte, actif) précis - avec
un nombre quelconque de labels nominaux libres (« le CW8 de mon PEA » → `retraite`, `core`).
Substrat pour un futur reporting de performance par sous-ensemble (hors scope ici : seulement le
modèle, la gestion CLI, l'affichage web). Pré-release : on **étend v3 sans bump** (deux nouveaux
`k` ajoutés avant le gel du format).
**Choix :** **chaque assignation de label est sa propre entité à id random** (`domain.Label{ID,
Account, Asset, Name}`), pas un set par couple. Nouveaux enregistrements `label` (upsert par `id`)
et `label-del` (tombstone par `id`), enveloppe `{k,ts,d}` habituelle. `account` et `asset` sont
tous deux **requis aujourd'hui** ; vide **réservé** à un futur « wildcard » (tous comptes / tous
actifs) - évolution additive, pas de nouveau `k`. **Raison clé :** quantité arbitraire par couple
(plusieurs entités label) **et** deux machines taguant le même couple **fusionnent en union sans
conflit** (chacune ajoute un id distinct) - les labels passent par la **machinerie générique d'id**
du merge (`classOf`/`isTombstone` seulement, `entityID` lit déjà `d.id`). Gestion CLI noun-first
`label add|rm|list` (groupe `setup`) ; affichage web : chips sur les feuilles de l'arbre « by
account » via `Book.LabelsFor(account, asset)` (lecture seule).
**Alternative écartée :** un **set de noms par couple** (`map[(account,asset)][]string`) - clé
composite, et surtout merge plus délicat (fusion de listes intra-entité au lieu d'une union d'ids
triviale) ; rejeté.

## D18 - Données dans un dépôt privé GitHub (modèle remote optionnel)

**Contexte :** l'usage réel visé (data `.fin` dans un repo privé GitHub, multi-machines). Spec :
`specs/2026-06-13-github-remote-data-design.md`. Design approuvé en brainstorming.
**Choix :** (1) deux modes - `local` (défaut/fallback) et `github` (opt-in) ; précédence
`--db`/`FINADOR_DB` > conf. (2) Localisation en **conf externe** `~/.config/finador/config.json`
(**JSON stdlib, pas de dépendance YAML**) - externe car nécessaire avant de déchiffrer le fichier.
(3) Auth = **fine-grained PAT** scopé au seul repo (*Contents R/W*), au **Keychain** (`keyring`
étendu `GetSecret/PutSecret` longue durée), override `GITHUB_TOKEN`. (4) Transport = **API Contents
GitHub** HTTPS pur (pas de `git`/clone), `GET`(contenu+`sha`)/`PUT`(contenu+msg+`sha`) → chaque push
= un commit (historique + petits deltas append-log) ; interface `Backend` comme seam. (5) Sync :
**lecture** pull si copie > 1h (configurable), **écriture** pull-avant + push-après, `finador sync`
force. (6) **Conflit** distant → re-fetch + **`merge`** (le paiement des ids random + `ts`) → re-push.
(7) **Hors-ligne souple** : écriture locale + `dirty` + push différé. (8) Cache marché **reste
local**, seul le grand-livre chiffré voyage ; `store` **inchangé** (copie de travail locale).
**Alternatives écartées :** `git` shellé / go-git (lourd pour un seul petit fichier - Contents API
suffit) ; YAML pour la conf (dépendance, surdimensionné pour 3 clés) ; hors-ligne strict (refus -
moins souple, et `merge` couvre la divergence).

## D19 - Données de marché multi-sources (fallback type portfodor)

**Contexte :** finador ne cote que via Yahoo ; les fonds atypiques par ISIN (LU0131510165,
LU1111111111…) y sont absents. Spec : `specs/2026-06-13-multi-source-market-data-design.md`. Run
autonome. Étude de `../portfodor/pkg/marketdata` + test de faisabilité live.
**Choix :** (1) le fetch passe une **`Ref{Symbol, ISIN}`** ; interface `Provider` (Daily +
`ErrNotCovered`) ; un `Multi` (impl. `Source`) chaîne **Yahoo → FT → Morningstar** et renvoie le
1er succès. (2) **Financial Times = provider clé** des fonds FR/LU (search `searchsecurities`→xid,
puis POST `chartapi/series`→NAV quotidien EUR) - **vérifié live** sur les 2 fonds cibles. (3)
**Morningstar via Boursorama** = fallback défensif (Boursorama `recherche/ajax`→id `0P…`, puis
`tools.morningstar.fr/.../timeseries_price`) ; non vérifiable d'ici (endpoint NAV renvoie `[]`) mais
porté best-effort. (4) **Yahoo reste primaire** pour les tickers ; `Resolve` (asset add) inchangé.
(5) **Zéro dépendance** : portfodor est 100 % stdlib (regex pour le HTML) - finador aussi. (6) Cache
sidecar **inchangé** (les séries y vivent déjà) ; pas de cache de résolution (re-search à chaque
refresh, acceptable). `Refresh` « never fails hard » préservé (fallback périmé naturel).
**Hors scope (documenté) :** le **FCPE Halcyon `990000000000`** (code AMF FCPE/PEE) n'est coté par aucun
provider (portfodor non plus) → `asset set` manuel ; Stooq (ticker-only) ; pin de catalogue xid.

## D20 - Fraîcheur CLI : des cours < 1h, pas d'affichage de fraîcheur

**Contexte :** la CLI ne rafraîchissait les cours qu'une fois par jour (`Refresh` saute toute
série déjà fetchée aujourd'hui) : un `perf` à 18h affichait le cours du matin sans le dire.
Retour utilisateur : « je veux des données fraîches (< 1h), pas ergoter sur la fraîcheur »
(la sensation Yahoo Finance / Finary : le chiffre du jour est du jour).
**Choix :** (1) `MarketData.SpotAt` (timestamp complet, sidecar chiffré uniquement, jamais le
ledger) ; `SpotRefresh` le tamponne, y compris sur échec (une panne ne transforme pas chaque
commande en retry-marteau, on réessaie à l'heure suivante). (2) `ensureFresh` = fetch quotidien
habituel + passe spot si `SpotAt` > 1h ; `finador refresh` spotte toujours. (3) La passe spot est
**batchée** : pofo `LatestBatch` (un appel Yahoo v7/quote multi-symboles, cookie+crumb, fallback
par instrument FT/Morningstar/closes) derrière la capacité optionnelle `market.BatchSource`.
(4) Marché fermé : le spot = dernier cours de séance (ce que Yahoo affiche) → « 1d » veut dire
« maintenant ». (5) Un instrument non couvert en spot est **silencieux** (son close quotidien
fait foi) ; seuls les vrais échecs warnent.
**Écarté :** afficher l'âge des cours (ergotage, l'utilisateur veut du frais, pas des excuses) ;
spot à chaque commande sans garde (throttling Yahoo pour zéro information nouvelle).

## D21 - Tableau perf : masquer les fenêtres qui ne mesurent rien de plus

**Contexte :** un livre plat 11 mois puis actif 1 mois affichait 1m = 3m = ytd = 1y =
+1.96% / +49 227.53 (au bit près) : exact mathématiquement, mais se lit « +1.96% sur un an »
alors que la vraie info est « finador ne mesure que depuis un mois ». Même dégât de confiance
que le XIRR annualisé (retiré, même session).
**Choix :** dans `perf.Report`, une fenêtre ancrée sur aujourd'hui est omise quand son TWR **et**
son gain sont **bit-identiques** à ceux de la fenêtre plus courte déjà retenue (signature d'une
série plate entre les deux bornes). `prev-yr` (autre ancrage) et `inception` ne dédupliquent
jamais ; `tracking since <date>` donne toujours l'étendue réelle. CLI et web, même règle
(le filtre vit dans Report).
**Pourquoi l'égalité bit-à-bit :** faux positif quasi impossible et bénin (on masquerait une
ligne redondante) ; faux négatif impossible (tout vrai mouvement de marché ou de FX change les
flottants, la ligne s'affiche).

## D22 - perf --tree : un TWR par ligne, cash muet

**Contexte :** vue arborescente demandée (enveloppes → positions) avec valeur nette et
rendements 1d/5d/1m/3m par ligne, cohérente avec le `perf` plat et D8.
**Choix :** chaque ligne calcule le TWR de **sa propre série** (`portfolio.Series` sur un scope
réduit : `PairScope` pour une position, `EnvelopeScope` pour un compte, le scope de la commande
pour TOTAL) : flux neutralisés partout, un achat n'est jamais un gain, et chaque cellule est
vérifiable en lançant `finador perf` sur le même sous-scope. Fenêtre antérieure au premier
point de la ligne → tiret (même règle que le tableau plat). Lignes cash et enveloppes
tout-cash → tirets (leur effet, FX compris, appartient à la ligne enveloppe). Coût : une
replay par ligne, négligeable à l'échelle d'un portefeuille personnel.
**Écarté :** la variation de cours pure (à la façon d'un courtier) : pas de neutralisation des
flux, agrégation par enveloppe bancale, FX à refaire ; incohérente avec le reste de finador.

## D23 - Une cote n'entre jamais dans le cache sans vérification d'unité

**Contexte :** incident GTWR/VIZR (2026-07-04) : sur un raté réseau transitoire, la résolution
pofo a servi des cotations jumelles d'autres places (GTWR.L en USD, une ligne EUR pour VIZR) ;
finador warnait sur le mismatch de devise mais mergeait quand même. Un seul point dans la
mauvaise devise fausse valorisation et variations du taux de change (VIZR affiché -12%,
GTWR +15%). Classe du bug : une valeur traverse une frontière avec une unité implicite que
le récepteur suppose au lieu de vérifier.
**Choix :** (1) chaque point d'ingestion du cache marché (daily titres, daily FX, spot titres,
spot FX, ensureDisplayFX) **vérifie la devise déclarée et refuse** le lot en cas de mismatch,
sans tamponner FetchedAt (retry plus tard). (2) Les séries FX exigent USD (pivot). (3) Sur
mismatch d'un titre, retenter **le ticker déclaré en direct** (la ligne autoritaire) avant
d'abandonner : la résolution ISIN privilégie l'historique le plus profond, qui peut vivre sur
une autre place dans une autre devise (GTWR : FT sert la ligne USD de Londres). (4) Le spot
batché est keyé sur les **tickers exacts** (l'API quote Yahoo répond symbole pour symbole,
aucune substitution possible) ; le repli par instrument passe par l'ISIN (FT/Morningstar).
(5) pofo `Quote.Symbol` expose l'instrument réellement servi pour de futurs refus de
substitution. Au passage : `ensureDisplayFX` persistait via `Save()` (ledger, sans effet sur
le cache) au lieu de `SaveCache()` - corrigé.
**Résiduel accepté :** un jumeau dans la même devise à un autre niveau de prix (autre classe
de part, ex. GTWR.MI) passerait le contrôle de devise ; vecteur estimé rare depuis que les
fenêtres courtes se règlent sur la réponse directe du ticker (fix pofo goodFor) et que le spot
est keyé exact. Piste future si besoin : contrôle de continuité (saut aberrant) en avertissement.

## D24 - Devise stricte sur l'historique, conversion tolérée sur le spot

**Date** : 2026-07-04

La garde de devise et le retry twin-listing (D23) sont promus dans pofo, où vit
leur cause (la résolution ISIN privilégie l'historique le plus profond) :
`FetchOptions.NoConvert` restreint la résolution aux lignes cotées dans la
devise attendue (sentinelle `ErrWrongCurrency`), `FetchAny`/`LatestAny`
essaient les identifiants dans l'ordre en préférant une réponse native.
Régime finador : (1) le daily (mergé, persisté) reste **strict** (NoConvert :
des closes convertis d'une jumelle ne se raccordent jamais proprement à un
historique natif, heures de clôture et drift FX intrajournalier obligent).
(2) Le **spot tolère une conversion en dernier recours** au cross du jour :
un point spot est écrasé par le prochain vrai close, aucune couture ne peut
atteindre la série persistée, et une valorisation vivante vaut mieux qu'un
trou d'un jour. (3) `refresh.go` garde une **garde de rejet** (jamais de
merge off-currency) : `Source` est une interface pluggable, l'invariant
appartient à finador - c'est du contrat d'interface, plus de la logique
métier. `Ref` gagne un champ `Currency` pour exprimer ce contrat.

## D25 - `value`/`export --tree` : le compte est un en-tête, pas un sous-total

**Date** : 2026-07-04

**Contexte :** l'ancien rendu (a) repliait toute enveloppe à une seule ligne sur le
nom du compte, masquant l'actif (un CTO ne portant que GTWR n'affichait que
« CTO Meridia »), et pour un fonds collait son ISIN au nom du compte
(« PEA-PME Zephyr (LU1832174962) ») ; (b) portait le total gross/net sur la
ligne du compte **et** sur ses positions indentées, donc les colonnes redoublaient
la même somme pour tout compte mono-ligne. Un saut de ligne parasite suivait aussi
l'en-tête « Holdings in … ».
**Choix :** chaque enveloppe détenant un titre devient un **en-tête nu** (aucun
chiffre) surmontant ses avoirs indentés, qui seuls portent gross/net ; le total par
enveloppe se lit en sommant ses enfants (ou dans le web). Un ISIN appartient à
l'actif, jamais au compte. Seule exception : une enveloppe **tout-cash**, dont
l'unique enfant « cash » ne ferait qu'écho, reste une ligne numérotée unique
(`TreeEnvelope.CashOnly`). Vaut pour `value --tree` et `export --tree`.
**perf --tree distinct (D22 tenu) :** la ligne enveloppe y **garde** valeur nette et
TWR de période, car le rendement d'enveloppe est un nombre agrégé genuine (moyenne
pondérée), pas une redite ; seul le repli mono-ligne / l'ISIN collé sont corrigés
(les titres s'affichent toujours indentés).
**Écarté :** garder les sous-totaux sur la ligne du compte (option « sous-totaux ») ;
lisible mais redonde visiblement la somme des enfants pour les comptes mono-actif,
ce que l'utilisateur voulait éviter.

## D26 - `importHash` officialisé comme external reference (audit du format)

**Date** : 2026-07-11

**Contexte :** l'import futur de relevés de courtiers (Meridia, etc.) exige de
dédupliquer les transactions rejouées (même relevé réimporté, opération à cheval
sur deux relevés). L'audit du format posait la question : faut-il un nouveau
champ « external id » dans le ledger ?
**Choix :** non - `importHash` (déjà présent, optionnel, opaque) EST ce
mécanisme, désormais spécifié (FORMAT.md §4.5) : chaîne choisie par l'écrivain,
dédup globale sur les transactions vivantes, préservée par les éditions (un
edit n'est pas un ré-import - bug corrigé côté Android qui la perdait),
namespacée pour un id courtier (`meridia:8451327`) ou hash de contenu (import
CSV de référence). Aucun bump de version : champ existant, sémantique
inchangée, juste rendue normative.
**Écarté :** un champ `extRef` dédié (redondant avec `importHash`, aurait cassé
la compat) ; une unicité imposée à l'écriture (la dédup est une politique
d'import, pas un invariant du ledger - deux sources peuvent légitimement
produire la même empreinte si l'importeur ne namespace pas, tant pis pour lui).
Un import supprimé puis rejoué **réapparaît** (la dédup ne voit que les
transactions vivantes) : assumé, « supprimer = repartir de zéro ».

## D27 - Titre acheté mais non observé : coût, puis statements « par part » (raffine D8)

**Date** : 2026-07-11

**Contexte :** l'audit des calculs a reproduit une violation de l'invariant
« un achat n'est jamais un gain (ni une perte) » sur la recette documentée du
README (fonds sans ticker : `asset buy` puis `asset set` en prix de repli).
Entre l'achat et la première observation, la position valait 0 : sur un compte
tracké, le cash baissait sans contrepartie (TWR -40 % fantôme permanent sur la
repro) ; sur un compte non tracké, le flux du buy PLUS le flux d'adoption D8 du
premier statement comptaient deux fois le même capital (gain fantôme -4000).
**Choix :** (1) repli de valorisation d'un titre : cours → dernier statement lu
comme une observation de VL et **mis à l'échelle par part** (montant/qty au jour
du statement × qty courante - corrige aussi la survalorisation ×2 après une
vente) → **coût** (une position achetée ne vaut jamais 0 faute d'observation).
(2) Le flux d'adoption du premier statement (D8) ne s'applique qu'aux positions
**sans basis** (vraie déclaration) : pour une position achetée, les buys ont
porté les flux, les statements sont de la performance - comme les statements
suivants l'étaient déjà. `Value()` et `Series()` restent égaux point à point
(testé). D8 reste intact pour les propriétés (re-base = flux à chaque statement)
et les déclarations pures.
**Écarté :** émettre un flux `newDisp - coût` au premier statement (la
croissance de VL depuis l'achat EST de la performance, et les statements
suivants la comptent déjà ainsi) ; étendre le scaling par part aux propriétés
(pas de quantité).

## D28 - TWR : les flux sont bookés en début de journée (base = V_{t-1} + F_t)

**Date** : 2026-07-15

**Contexte :** un compte financé par un petit virement AVANT le gros (100 EUR le
06-10, puis 318000 le 16) affichait un TWR d'account absurde (-119 %) alors que
son unique titre lisait un +3,36 % correct. `pofo/metrics.TWR` chaînait
`r_t = (V_t - F_t)/V_{t-1}` (convention fin de journée) alors que `Flow` est
documenté « booké en début de journée » : le jour du gros dépôt, le mark-to-
market du titre acheté ce jour-là (~-69 sur 318000) était rapporté à la base
pré-flux minuscule (100), produisant un facteur journalier NÉGATIF (-0,69) qui
fait détoner le produit chaîné. **Choix :** base début de journée
`r_t = V_t/(V_{t-1} + F_t)` (le versement gagne ce jour-là, il appartient au
dénominateur). Corrigé dans pofo v0.1.1 (TWR + FlowReturns, test de non-
régression « gros flux sur petite base »), go.mod repointé. Les jours sans flux
sont inchangés (F=0), donc seuls les jours à flux bougent ; deux tests de la
façade qui figeaient les nombres fin-de-journée passent à la nouvelle
convention. **Écarté :** clamp/skip des jours à base faible (masque le symptôme,
laisse la convention fausse) ; Modified Dietz (les flux finador sont déjà datés
au jour, début de journée suffit et reste exact).

## D29 - Le cash est déclaratif : aucune transaction ne le bouge

**Date** : 2026-08-04

**Contexte :** `portfolio.CashTracked` inférait, par compte, si les trades
débitaient un solde de cash - un seul booléen répondant à deux questions sans
rapport (« ce compte affiche-t-il du cash ? » et « un achat le débite-t-il ? »).
Trois dégâts observés sur le ledger réel : un achat sans dépôt en face creusait
un cash négatif sans plancher (`value.go cashValue`), annulant silencieusement
la valeur de la position (ligne `cash -38787` sur le CTO) ; déclarer du cash
aujourd'hui rendait le compte suivi sur TOUT le rejeu (`series.go` calcule
`tracked` une fois par compte, pas par date), donc les achats passés cessaient
d'être des flux et devenaient des ponctions sur un solde parti de zéro ; et
`cash set` ne pouvait pas réparer, seul le PREMIER statement étant une adoption
(D8), si bien que les tentatives de remise à zéro fabriquaient des gains et des
pertes fantômes (-1 539,78 puis +19 971,36 dans le ledger de l'auteur).

**Choix :** le solde de cash d'un compte est ce que déclarent ses records
`deposit`/`withdraw`/`statement` de cash pur, et rien d'autre. Achats, ventes,
dividendes et frais n'y touchent jamais ; tout trade est un flux externe, sur
tous les comptes. Enregistrer un achat et enregistrer le cash qui l'a financé
deviennent deux déclarations indépendantes, dans n'importe quel ordre. Le mode
de défaillance passe d'invisible et catastrophique à visible et proportionné :
oublier le retrait ne casse plus rien le jour de l'achat, il laisse seulement un
solde fantôme qui dilue les rendements suivants jusqu'à ce qu'on le déclare.

**Corollaires :** (1) un frais devenait un no-op complet (son unique effet était
de débiter le cash suivi) - il est désormais un flux externe POSITIF qui
n'achète rien, donc `V/(V+frais) < 1` le lit comme une perte du montant exact,
avec ou sans cash déclaré, et il entre dans la base de coût (traitement fiscal
français correct des frais de courtage). (2) La base fiscale unifie les deux
anciennes règles mutuellement exclusives : `achats - ventes + frais` plus le
cash déclaré, qui figure des deux côtés de `gross - base` et s'annule, si bien
que seule la plus-value latente des positions est taxée. (3) Le prédicat
d'émission des flux passe de `hasCash` à `hasAsset`, le même que l'inclusion
dans la valeur : cela corrige au passage un bug préexistant, sous un scope
compte×groupe (arbres croisés de `perf --tree` et du web) `hasCash` est faux,
donc un achat n'émettait aucun flux et se lisait en gain fantôme. (4) `cash set`
avertit quand le compte a tradé depuis son dernier relevé, là où l'erreur se
commet.

**Aucun changement de format** : `tracked` n'a jamais été une propriété stockée,
seulement une convention de rejeu ; `docs/FORMAT.md` ne la mentionnait nulle
part. Les fichiers existants se décodent à l'identique, seuls les nombres
dérivés changent. Le client Android réimplémentait la même règle
(`Perf.kt`, `Valuator.kt`) et change dans la même fenêtre, sans quoi les deux
clients divergeraient sur le même ledger.

**Écarté :** un flag explicite par compte (`--cash auto|declared`) - il préserve
du code que personne n'utiliserait et ajoute un concept à un outil qui en avait
déjà un de trop ; faire débiter le cash déclaré par les frais (réintroduit un
cas particulier par compte et ne fait rien quand aucun cash n'est déclaré) ;
faire de TOUT statement de cash une adoption pour rendre `cash set` inoffensif
(supprime la capture des intérêts d'un livret, que D8 mesure correctement) ;
passer aux cours ajustés pour restaurer le rendement total maintenant que les
dividendes ne sont plus crédités (invalide tout le cache de cotations et casse
les sources qui ne savent pas ajuster - décision séparée).

**Approximation documentée :** les gains du cash détenu dans une enveloppe
taxée aux plus-values ne sont pas taxés, la base suivant le solde. Négligeable
pour des miettes de courtier, faux pour un solde rémunéré : un fonds euros doit
être modélisé comme un actif, pas comme du cash déclaré.

## D30 - Un cours périmé se dit ; la fraîcheur ne se rationne pas

**Contexte :** DDOG ouvre à -20% le 2026-08-06 à 15h30 ; la CLI comme le client
Android sont restés des heures à ~0%, malgré des `finador refresh` répétés et
des appuis sur le bouton de rafraîchissement. Mesures (marché fermé le soir
même) : Yahoo portait le -20% immédiatement, des deux côtés (`/v7/finance/quote`
en live, et la barre en cours de `/v8/finance/chart?interval=1d` qui porte le
prix live avec la bonne date). La source n'était donc pas en cause : nos deux
clients ne fetchaient pas, ou fetchaient une réponse périmée sans le dire.

Quatre causes cumulées, toutes vérifiées dans le code :

1. **CLI bridée à 1h** (D20) : la passe spot ne tournait que si `SpotAt > 1h`.
   Un `value` affichait en permanence un prix vieux de 0 à 60 minutes.
2. **`serve` gelé pour la journée** : ticker à 15 min, aucun rafraîchissement au
   chargement de page, et surtout la mémoïsation de pofo, clé `(symbole,
   fenêtre-au-jour)`, valable toute la vie du process. Un serveur lancé le matin
   resservait la série du matin jusqu'au soir.
3. **L'ISIN tuait le prix live** : `Ref.ids()` met l'ISIN avant le ticker et
   `LatestAny` gardait le **premier id qui répond**. Un ISIN n'étant jamais un
   symbole Yahoo, il tombait sur le chemin « dernier close ». Mesuré à la même
   seconde : `["US23804L1035","DDOG"]` → 229.29 `live=false` daté d'un jour ;
   `["DDOG"]` → 229.29 `live=true` daté d'un instant.
4. **Tout échouait en silence** : `Pofo.LatestBatch` jetait les erreurs par ref,
   `SpotRefresh` faisait `continue` sans un mot derrière un batch, et
   `finador refresh` annonçait « N series refreshed » avec 100% de cours d'hier.

Côté Android, aucun chemin de cote live n'existait (uniquement les séries
quotidiennes), et chaque appui refetchait 2 ans par actif, ce qui invite le 429
de Yahoo - suivi d'un repli muet sur FT/Morningstar, donc sur du EOD.

**Choix :**

1. **La fraîcheur prime sur l'ordre des ids, l'autorité tranche le reste**
   (pofo `LatestAny`) : une réponse live gagne immédiatement ; si aucun id n'est
   live, le close du plus autoritaire gagne. L'ordre inverse - « ticker d'abord »
   en aveugle, l'idée initiale - a été **écarté sur mesure** : sur les 184 actifs
   du catalogue portant ISIN + ticker, 181 concordent, mais NTSX résout par
   ticker vers son jumeau UCITS européen (44.01 au lieu de 60.05, même devise,
   donc le garde-fou devise ne l'attrape pas). Ne promouvoir que sur la liveness
   corrige DDOG, DTLA, FOLOW, WPEA et laisse NTSX correct, parce qu'aucun de ses
   deux ids ne répond live : l'autorité tranche.
   **Risque résiduel assumé** : si l'id autoritaire ne sait répondre qu'en close
   et que le ticker déclaré sert une cote live d'un AUTRE instrument dans la même
   devise, c'est le mauvais prix qui gagne. Ce n'est pas une régression - le
   chemin batch (`LatestBatchLive`) fait déjà confiance au ticker déclaré tel
   quel - et la parade est la même : un ticker déclaré faux est un bug de saisie,
   pas un cas que la bibliothèque peut deviner.
2. **La mémoïsation pofo expire** (`Client.MemoTTL`, 15 min par défaut) : elle
   existe pour dédupliquer une série dans un même calcul, pas pour la figer.
3. **Fraîcheur non rationnée** : spot si `SpotAt > 30 min` en CLI (au lieu d'1h),
   ticker à 2 min et rafraîchissement au chargement de page pour `serve`. Le
   chargement de page ne déclenche que la passe **spot** (un appel batché,
   détachée du contexte de la requête, plafonnée à 5 s) : la passe quotidienne
   parcourt une chaîne de repli par instrument (Yahoo, puis FT, puis
   Morningstar, chacun avec son timeout), soit des minutes de blocage sous le
   verrou d'écriture un mauvais jour, pour une information qui ne change pas
   dans la journée. Elle reste au ticker. Le bouton refresh du web spotte lui
   aussi désormais (il ne forçait que le fetch quotidien, donc un no-op en
   milieu de journée : le clic ne faisait rien et annonçait « 0 series »).
4. **Le silence est un bug** : `BatchSource` renvoie désormais `BatchQuotes`
   (cotes **et** raisons d'échec) ; un ref que la source n'a pas su servir ET
   sait expliquer warne. Un instrument qu'aucun provider ne couvre reste muet -
   sinon chaque commande crierait.
5. **`SpotSummary.Stale`** : un cours qui n'est pas la cote live du jour est
   quand même mergé (c'est le meilleur prix connu) mais listé comme périmé.
   **Seul `finador refresh` l'affiche** : un marché fermé la nuit rendrait chaque
   commande bavarde. C'est la commande vers laquelle on va quand un chiffre a
   l'air faux, elle doit répondre « est-ce que ce prix est actuel ? ».
6. **Android : une passe de cotes live batchée** (`Yahoo.quotes`, v7 +
   cookie/crumb, renouvelé une fois sur **401/403 seulement** - renouveler sur
   429 enverrait trois requêtes de plus à un hôte qui throttle déjà), le
   provider vit toute la session (la paire cookie+crumb coûte deux requêtes),
   et fetch quotidien **incrémental** dès que la série atteint déjà le plancher.
   Pas de remontée d'erreur dans l'UI (choix utilisateur explicite) : le client
   doit être frais, pas bavard.
7. **Une cote sans horodatage n'est pas une cote** : Yahoo omet
   `regularMarketTime` sur certaines lignes halted/OTC tout en servant un prix.
   Datée à l'epoch Unix, elle insérait un point de 1970 dans la série
   persistée - que rien ne retire jamais, qui étire tous les graphiques sur 56
   ans et qui fait croire à tout test « ai-je déjà back-fillé ? » que oui.
   Rejetée dans pofo (batch et spot), dans Android, et défensivement dans
   `SpotRefresh` (une `Source` tierce ne doit pas pouvoir empoisonner le cache).

**Écarté :** afficher l'âge des cours dans chaque sortie CLI (D20 le refusait
déjà, et ça reste de l'ergotage) ; remonter warnings et périmés dans l'UI
Android ; un TTL sur le cache disque de pofo (finador n'en a pas - le sidecar
chiffré est son cache).

## D30 - Chemins XDG partout, migration par rename

Les répertoires macOS (`~/Library/…`) contredisaient une doc qui annonçait déjà
`~/.config/finador/config.json`. `internal/paths` résout désormais les trois
répertoires (config, cache, données) en XDG sur toutes les plateformes, et le
ledger par défaut passe de `~/.finador.fin` à
`~/.local/share/finador/finador.fin`. `FINADOR_CONFIG_DIR`, `FINADOR_CACHE_DIR`
et `FINADOR_DATA_DIR` désignent uniformément le répertoire de finador lui-même
(avant, `FINADOR_CACHE_DIR` désignait une base à laquelle on ajoutait
`finador/`), `XDG_*_HOME` désigne la base.

`Migrate` est appelé une fois depuis `main`, jamais depuis `cli.New()` : un
binaire de test ne déplace donc jamais les vraies données du développeur. Il ne
copie jamais - `os.Rename` du répertoire entier, ou rien - pour qu'il ne puisse
pas exister deux ledgers divergents. Si la destination existe déjà, elle gagne
et l'ancien emplacement est laissé intact. Si le rename échoue, l'ancien
emplacement continue d'être lu pour ce run, avec un avertissement : les données
restent toujours joignables. Effet de bord assumé et annoncé : la clé du
trousseau est indexée par chemin, donc le mot de passe est redemandé une fois
après le déplacement.

Corollaire : `--db` affiche enfin le fichier réellement ouvert (la copie de
travail GitHub en mode remote), et `remote adopt` lit explicitement le ledger
local (`localDB`), puisqu'il tourne précisément quand le défaut est la copie de
travail qu'il est en train de semer.

**Écarté :** garder `~/.finador.fin` (l'un des trois chemins serait resté hors
layout) ; migrer par copie (deux ledgers divergents possibles) ; migrer depuis
`cli.New()` (la suite de tests aurait déplacé les données réelles).

## D31 - `--asset` est un filtre de Scope, pas un ScopeKind

`value/perf/chart/export --asset` ajoute `Scope.Only`, jumeau de `Excluded`,
plutôt qu'un sixième `ScopeKind`. Les deux prédicats `hasAsset`/`hasCash` sont
le seul point de filtrage partagé par la valorisation, la série (donc les flux),
les arbres et le web : un champ y suffit pour que le filtre atteigne tout d'un
coup, sans risquer de dissocier valeur et flux (invariant D29). `Only` exclut le
cash - le cash n'est pas un asset - et se compose avec `[scope]` et `--label` au
lieu de les remplacer ; `--exclude` gagne quand les deux nomment le même asset.
`EnvelopeScope` propage `Only` (une ligne d'arbre doit mesurer les mêmes
positions que son scope) ; `PairScope` et `IntersectScope` n'en ont pas besoin,
elles partent de lignes déjà filtrées par `FilterScope`.

**Écarté :** un `ScopeKind` multi-assets (aurait dupliqué la logique dans
`lineLabel`, `EnvelopeScope` et le web) ; remplacer le `[scope]` au lieu de le
croiser (on n'aurait pas pu dire « ce titre, dans cette enveloppe »).

## D32 - Un répertoire vide n'est pas une destination, et un secret n'est acquis qu'une fois accepté

Deux pièges d'une même panne : après la bascule XDG, `finador chart` réclamait un
token GitHub alors que la copie de travail existait toujours.

`paths.move` traitait « la destination existe » comme un succès muet. Or un build
intermédiaire (résolveur XDG livré avant `paths.Migrate`) avait créé un
`~/.cache/finador` vide : la migration suivante l'a vu, s'est tue, et les 1219
quotes et le checkout GitHub sont restés orphelins dans `~/Library/Caches`.
Désormais un répertoire de destination vide est supprimé puis la migration a lieu
(un répertoire vide ne contient pas de données, il ne peut pas gagner contre
elles), et une destination réellement occupée est signalée par un `warning:`
nommant les deux chemins. La politique « la destination gagne » ne change pas -
c'est le silence qui était le bug, des données dans deux endroits étant
indevinables. `clearEmptyDir` ne touche jamais un fichier : un fichier, même
vide, est une donnée.

`githubToken` stockait au trousseau, avec une TTL de cent ans, ce qui venait
d'être tapé au prompt - une frappe parasite s'y était installée et faisait
échouer chaque commande avec un message accusant les scopes du token. Le prompt
implicite vérifie maintenant par `CheckAccess` avant de graver, comme le fait
déjà `remote login` : seul un refus (`ErrRemoteAuth`) empêche la mise en cache,
un échec réseau ou `--offline` ne prouvant rien contre le token.

**Écarté :** faire regagner l'ancien répertoire quand les deux sont pleins
(l'utilisateur tourne déjà sur le nouveau) ; fusionner les deux répertoires
automatiquement (`Migrate` ne copie jamais, invariant D30) ; ne plus mémoriser du
tout un token tapé hors `remote login` (on retomberait sur un prompt à chaque
commande).

## D33 - Un prompt de mot de passe inattendu s'annonce

En mode GitHub, la copie de travail vit *dans* le répertoire de cache : le
déplacer renomme la base, et le trousseau est indexé par chemin. La migration
provoque donc un « Wallet password: » que rien n'expliquait, la note n'étant
imprimée que pour le ledger local. C'est précisément par là qu'un secret se
perd : un prompt qu'on ne comprend pas, on y répond avec la mauvaise chose.
`Migrate` émet désormais la note dès qu'un chemin de base a changé - ledger
déplacé *ou* répertoire de cache déplacé - et une seule fois, en un seul endroit
(`migrateLedger` renvoie s'il a bougé au lieu d'imprimer lui-même).

**Écarté :** ré-indexer le trousseau sur le nouveau chemin (il faudrait déchiffrer
pour vérifier que le secret déplacé est le bon) ; se taire au motif que le prompt
est légitime (le coût d'un prompt incompris est une saisie à l'aveugle).

## D34 - `--account` nomme une enveloppe, et rien d'autre

Le `[scope]` positionnel résout dans l'ordre groupe, compte, asset : pratique,
mais indécidable quand un nom d'enveloppe ressemble à un groupe (« pee »). Le
nouveau `--account <ref>` de `value/perf/chart/export` ne résout que parmi les
comptes (`Book.Account`, mêmes règles id/alias/nom/préfixe) et échoue plutôt que
de retomber sur un groupe ou un asset : le silence serait pire que l'erreur,
l'utilisateur croirait mesurer son enveloppe.

Ce qui l'accompagne ne peut que le *restreindre*, jamais le concurrencer : un
`[scope]` de groupe donne l'intersection (`IntersectScope`, `ByAccountGroup`,
donc sans le cash de l'enveloppe, invariant du croisement web), `--label` donne
l'intersection elle aussi (`EnvelopeScope` sur un scope `ByLabel` filtre déjà
les paires du compte, il ne restait que le libellé à écrire), `--asset` et
`--exclude` se composent comme partout ailleurs (D31). Un second compte ou un
asset en positionnel est un conflit : deux formes de scope, pas une portée.

Un seul compte par appel, pas de liste : la valeur ou la TWR de deux enveloppes
mélangées est déjà ce que rend le scope global filtré, et la règle de fiscalité
exacte par enveloppe (`Kind == All || ByAccount`) ne saurait pas quoi faire d'un
`ByAccounts`.

**Écarté :** faire de `--account` un raccourci qui retombe sur `ParseScope`
(rendrait le drapeau inutile) ; refuser `--account` avec `--label` (l'intersection
existait déjà, la refuser aurait été une incohérence avec le cas groupe) ; une
liste `--account a,b` (aucun `ScopeKind` ne la porte).


## D35 - Relevés Interactive Brokers : la commission dans le prix, pas à côté

*2026-09-10.*

Un relevé d'activité IBKR donne pour chaque ordre le produit (`Proceeds`) et la
commission (`Comm/Fee`) sur la même ligne. Deux traductions possibles : une
ligne `fee` séparée, ou la commission fondue dans le montant de la transaction.
C'est la seconde qui est retenue - un achat coûte produit **plus** commission,
une vente rapporte produit **moins** commission.

La raison est le prix de revient. `portfolio.positionBasis` rejoue les `buy` et
les `sell` d'un couple (compte, asset) et ne regarde aucune ligne `fee` : une
commission sortie du montant disparaîtrait de la base d'une position, donc la
plus-value latente - et l'impôt calculé dessus - serait surestimée d'autant.
Fondue, elle est juste dans les deux chemins qui comptent, `positionBasis` et
`accountBasis`, et elle reste lisible : la note de la transaction dit combien de
commission le montant contient. C'est aussi la convention de la colonne `Basis`
d'IBKR elle-même.

La retenue à la source (`Withholding Tax`) suit la règle inverse et devient bien
une ligne `fee` sur le titre taxé : elle n'entre dans le prix de revient
d'aucune position, et le dividende brut plus sa taxe se lisent mieux séparés.

**importHash** : `ibkr:<Trade ID>` quand le relevé porte l'identifiant d'IBKR
(les exports Flex), sinon `ibkr:` plus les 8 premiers octets du SHA-256 de
`date|section|symbole|quantité|montant|devise`. Le préfixe est ce qu'exige le
§4.5 du format : le balayage anti-doublon est global, deux courtiers ne doivent
jamais pouvoir se croiser. Les valeurs signées du relevé (quantité, montant)
entrent telles quelles dans l'empreinte, un achat et une vente de même taille le
même jour se distinguant alors par le signe.

**Limite assumée**, la même que celle de l'import CSV de référence : deux lignes
réellement distinctes mais identiques sur ces six champs s'empreignent pareil,
et la seconde est lue comme un doublon. L'empreinte ne porte pas non plus le
compte : rejouer dans deux enveloppes un relevé aux lignes identiques n'importe
que la première. Le remède existe déjà côté IBKR (exporter en Flex, qui donne le
`Trade ID`), et le coût d'une empreinte plus large serait de casser
l'idempotence dès que le libellé d'une ligne change.

**Écarté :** émettre la commission en `fee` séparé (fausse la base par position,
cf. supra) ; importer les sections `Fees` et `Interest` en `fee` sans asset (le
moteur de séries ignore un `fee` sans titre, `walker.pair` renvoyant nil : ce
serait de l'argent à moitié comptabilisé, pire que pas du tout - elles sont donc
comptées et nommées dans le compte rendu) ; deviner un format de date non ISO
(`01/15/2026` lu à l'américaine ou à l'européenne, c'est un mois d'écart en
silence) ; créer d'office les titres inconnus (une devise ou un groupe faux se
propagerait partout - l'import échoue en les listant, `--create-missing` reste
pour qui l'assume).

## D36 - Séances étendues : sur option, à l'écran, jamais dans le cache

*2026-09-10.*

pofo sait depuis `v0.2.70` rendre le dernier échange d'une séance de pré-ouverture
ou d'après-clôture (`Quote.Session` = `pre` / `post`) quand il est postérieur au
dernier prix de la séance normale. Reste à décider ce que finador en fait.

**Sur option, jamais par défaut.** Un prix hors séance se traite sur un carnet
mince : l'écart entre l'achat et la vente y est large, quelques titres suffisent
à le déplacer, et il ne vaut pas le cours d'ouverture du lendemain. Il répond
pourtant à une vraie question, « où en est mon portefeuille ce soir », que la
clôture de 17h30 n'adresse pas. D'où `finador value --extended`, et la clé
`extended-hours` pour qui veut en faire son défaut.

**Jamais persisté.** C'est l'invariant du lot, et il est tenu à l'endroit unique
où l'écriture a lieu : `market.SpotRefreshExtended` renvoie l'échange hors séance
dans `Quotes` et ne le fusionne dans aucune série de prix, donc rien ne peut
atteindre le cache chiffré, ni le grand livre (qui n'a de toute façon jamais
porté de cours). La valorisation le reçoit comme un `portfolio.PriceOverride`,
le même mécanisme jetable que `--what-if` - « nothing is ever persisted » est
déjà écrit sur `ValueOption`. Deux raisons de refuser la fusion plutôt qu'une
seule : la finesse du prix, et son horodatage, qui appartient à une séance que la
série quotidienne ne modélise pas (un échange d'après-clôture à New York tombe
déjà le lendemain civil à Paris).

**Toujours étiqueté.** Un chiffre hors séance qui se ferait passer pour une
clôture serait pire que pas de chiffre du tout : chaque instrument concerné est
nommé avec sa séance et son instant en heure locale (`≈ AAPL: post 22:31 CEST,
231.40 USD (off-hours print, not a close)`), et l'en-tête porte `(extended
hours)`. Mais seulement quand un prix hors séance est réellement dans le total :
une option qui n'a rien changé ne doit pas prétendre le contraire. Un *nowcast*
ne revendique aucune séance (pofo laisse `Session` vide) et garde sa mention
d'estimation, inchangée.

**Écarté :** l'étendre à `perf`, `chart` et `serve` (une série de performance
mélangeant clôtures et échanges hors séance mesurerait le carnet du soir, pas le
portefeuille ; le serveur rafraîchit tout seul toutes les deux minutes et
n'aurait aucun moyen de dire à l'utilisateur ce qu'il regarde) ; le rendre
compatible avec `--tree`, que `portfolio.Breakdown` construit sans surcharge de
prix (l'option explicite est refusée, la clé de configuration ignorée là) ;
persister l'échange hors séance en le datant du jour suivant (ce serait inventer
une clôture qui n'a pas eu lieu). Le client Android reste à parité facultative :
il ne lit que des cours déjà écrits, et rien ne l'est ici.

## D37 - Un relevé qui recouvre des lignes saisies à la main

*2026-09-10.*

Le §4.5 du format dit deux choses qui, ensemble, font le problème : la règle
anti-doublon compare des empreintes (`importHash`), et « hand-entered
transactions simply omit the field ». Un relevé IBKR qui couvre des mois déjà
saisis à la main ne voit donc rien à dédoublonner : chaque achat déjà tapé est
importé une seconde fois. Trois réponses, complémentaires, plutôt qu'une.

**`--since AAAA-MM-JJ`**, le plus grossier et le plus sûr : les lignes
antérieures sont ignorées et comptées à part (`before --since`). Le filtre
s'applique avant toute autre règle, donc une vieille ligne ne fait plus échouer
un import sur un titre que le livre ne déclare plus, et elle n'est comptée
qu'une fois, comme hors période.

**Le garde-fou, actif par défaut.** Une ligne du relevé qu'une transaction
manuelle décrit déjà n'est pas importée, et le compte rendu nomme cette
transaction (`matches manual entry <id>`). L'appariement est volontairement
étroit : même compte, même nature, même jour, même titre (aucun des deux côtés
pour du cash pur), montant à **0.5 %** près de celui des deux qui est le plus
grand, et quantité **exactement** égale pour un achat ou une vente. Le 0.5 %
n'est pas un confort : c'est la place d'une commission fondue dans le montant
(2 euros sur 9007, soit 0.02 %) ou d'un arrondi au centime, jamais celle d'un
autre ordre. La quantité, elle, est le seul champ sur lequel un humain et un
courtier tombent d'accord au chiffre près. Une transaction qui porte déjà une
**autre** empreinte n'est jamais un appariement : c'est un autre évènement qui
se ressemble, et la ligne s'importe normalement.

**`--reconcile`**, la vraie sortie : au lieu de sauter la ligne, la transaction
manuelle l'**adopte**, c'est-à-dire prend son empreinte et rien d'autre - date,
quantité, montant et note restent ce que l'utilisateur a tapé. C'est la lecture
inverse du piège déjà connu (« un edit n'est pas un ré-import ») : puisqu'un
`tx-edit` doit transporter l'`importHash`, une transaction peut aussi en
acquérir un. Le `tx-edit` produit ne diffère que par ce champ, le store diffant
le JSON du record. Le relevé devient idempotent pour de bon, au lieu d'être
contourné tous les mois.

**Deux candidats pour une ligne** ne sont pas arbitrés : rien n'est importé,
rien n'est adopté, les deux identifiants sont nommés (`ambiguous: …`). Seul
l'utilisateur sait laquelle est laquelle, et une CLI non interactive n'a pas le
droit de choisir à sa place. D'où aussi `--dry-run`, qui lit tout le fichier,
dit exactement ce que ferait le vrai passage et n'écrit rien : c'est la question
que le programme ne posera pas.

Le garde-fou vit dans `portfolio` (`ManualMatches`, `Adopt`), pas dans `ibkr` :
il ne dépend d'aucun courtier, et Saxo arrive.

**Écarté :** demander confirmation ligne à ligne (la CLI ne pose pas de
question, et un relevé annuel en poserait cent) ; élargir l'appariement (une
fenêtre de quelques jours, un montant à 2 %) - le coût d'un faux positif est
une ligne d'argent qui disparaît en silence, celui d'un faux négatif un doublon
visible dans `tx list`, l'asymétrie tranche ; réécrire la transaction manuelle
avec les chiffres du relevé (l'utilisateur a vérifié les siens ; un montant qui
change tout seul est pire qu'un doublon qui se voit) ; supprimer la ligne
manuelle et importer celle du relevé à la place (elle perdrait son id, donc ses
libellés et son ancienneté dans le merge) ; faire du garde-fou une option du
format (rien n'est ajouté au fichier : le §4.5 autorise déjà tout ceci, une
empreinte étant opaque et choisie par l'écrivain).

## D38 - Une estimation se montre, ne se stocke jamais

*2026-09-17.*

pofo sait estimer le cours d'un fonds valorisé une fois par jour et publié en
retard (un FCPE d'épargne salariale) : sa dernière valeur liquidative publiée,
portée par les variations d'un proxy coté (`Quote.Source == "nowcast"`, mappé
sur `market.Quote.Estimated`). finador fusionnait ce nombre dans la série de
prix et le chiffrait dans le cache, où il survivait à la journée : un jour que
le fonds ne publie jamais (fonds hebdomadaire, jour férié) gardait pour
toujours une estimation lue ensuite comme une clôture par `perf`, `chart` et
`value`, et rendue après redémarrage sous la légende « close of <date> ». La
règle de pofo était pourtant écrite : une estimation n'est ni mise en cache ni
expédiée (`WithoutEstimates`).

**Jamais fusionnée, jamais persistée.** C'est le même invariant que D36, tenu
aux deux seuls endroits qui écrivent : `spotRefresh` refuse la fusion de toute
cote `Quote.DisplayOnly()` (un échange hors séance, désormais aussi une
estimation) et la sert dans `Quotes` ; `toDailyData` fait passer chaque série
du téléchargement quotidien par `WithoutEstimates`, car la queue nowcast arrive
aussi par là. Rien d'autre n'écrit un cours.

**Elle valorise quand même aujourd'hui.** Une estimation est le nombre le plus
frais qui existe pour ce fonds : la refuser, ce serait afficher une VL d'il y a
une semaine. Elle arrive donc comme `portfolio.PriceOverride`, le mécanisme
jetable de `--what-if` et des séances étendues, dans `value` et dans les trois
valorisations du serveur web. L'override porte sa propre phrase
(`PriceOverride.Note`, prioritaire sur `Kind`), parce que celui qui la fabrique
est le seul à savoir de quoi il s'agit : `≈ ERES_DATADOG: estimate at
2026-09-17 18:04 CEST, 71.15 EUR (carried by a proxy, no published price yet)`.
Contrairement à D36, aucune option ne la commande : il n'y a rien à arbitrer,
et l'en-tête `(extended hours)` reste réservé aux échanges hors séance.

**Conséquence assumée :** une estimation ne vit que le temps du processus. Une
commande qui ne redemande pas de cote (la dernière passe spot a moins de 30
minutes, `spotMaxAge`) affiche donc le dernier prix publié et le date, et deux
`value` successifs peuvent différer du saut proxy-VL. C'est le prix de
l'honnêteté du cache ; le serveur web, lui, garde ses cotes en mémoire et reste
continu.

**Écarté :** l'auto-réparation des caches qui contiennent déjà une estimation.
Un `domain.PricePoint` ne porte aucune marque : après coup, rien ne distingue
une estimation d'une clôture. La seule règle candidate (à chaque
rafraîchissement, supprimer les points postérieurs au dernier point publié par
la source) supprimerait de vraies clôtures dès qu'une source répond tronquée ou
qu'une VL arrive par la passe spot avant le téléchargement quotidien - détruire
une donnée réelle est pire que garder une estimation. Le remède est donc manuel
et documenté dans le README : supprimer le cache de cotes
(`rm ~/.cache/finador/*.cache`, le grand livre n'a jamais porté de cours) puis
`finador refresh`. Écarté aussi : persister les cotes de la dernière passe
hors des séries pour lisser la continuité en CLI (ce serait remettre
l'estimation dans le fichier chiffré par une autre porte). Le client Android
reste à parité facultative : il ne lit que des cours déjà écrits, et une
estimation ne s'écrit plus - à lui de refaire le même choix s'il appelle un
jour une passe spot (montrer l'estimation étiquetée, ne jamais l'écrire).

## D39 - Dans une journée, le relevé passe en dernier

**Contexte :** un relevé (`Statement`) déclare un TOTAL à une date - la valeur
entière d'un couple (compte, titre), le cash entier d'une enveloppe. `Value()`
le lit ainsi, à la granularité du JOUR : la mise à l'échelle par part divise par
`Quantity(..., tx.Date)` (la quantité en fin de journée du relevé) et l'ancre de
cash (`cashValue`) prime sur tout flux daté au plus tard le jour de l'ancre.
`Series()`, lui, rejouait le grand livre dans l'ordre brut `(date, id)`. Les
deux lectures ne divergent que lorsque deux enregistrements partagent un jour -
et l'ordre des `id` est l'ordre de SAISIE, pas celui des événements.

**Le bug, mesuré :** un dépôt de 500 saisi APRÈS un relevé de cash de 12 000 du
même jour comptait deux fois (`Series` 12 500 contre `Value` 12 000) ; un achat
saisi après un relevé de titre du même jour mettait ce relevé à l'échelle sur la
position entière (1 100 déclarés devenaient 2 200). L'invariant « `Value()` et
`Series()` coïncident point à point » tombait, et la valeur affichée par le
graphique n'était pas celle de `value`.

**Choix :** le moteur applique d'abord tout ce qui bouge une position ou
un solde, puis les relevés du jour. Le relevé lit donc les mouvements de sa
journée au lieu d'être écrasé par eux, exactement comme `Value()` le lit déjà.
La règle est PAR JOUR : un relevé du 5 n'écrase jamais un dépôt du 10.

**Pourquoi corriger `Series` et non `Value` :** `Value()` est la lecture
documentée (« un relevé déclare le TOTAL à cette date ») et c'est celle que le
client Android reproduit trait pour trait (`Valuator.kt`, `cashValue` /
`positionValue`). Aligner la série évite toute divergence inter-implémentations.

**Bénéfice de bord :** les flux redeviennent cohérents avec la valeur. Le flux
d'adoption du premier relevé de cash (D8) vaut `déclaré − solde courant` : le
dépôt du même jour étant désormais appliqué avant, l'adoption vaut 11 500 et la
somme des flux (500 + 11 500) égale le solde déclaré. Sans cet ordre, 500 de
contribution se seraient lus comme de la performance.

## D40 - Une source qui réécrit son historique fait reconstruire la série

**Contexte :** le rafraîchissement quotidien est incrémental - il repart du
dernier point en cache (`priceFetchFrom`) et fusionne la queue. Or une source
RÉÉCRIT rétroactivement tout son historique lors d'un split d'action, d'une
redénomination de devise ou d'une fusion de classe : après un split 4:1, chaque
clôture servie vaut le quart de celle qui est en cache. La fusion collait alors
l'ancienne échelle devant la nouvelle, et la série gardait une falaise
permanente que la valorisation, le graphique et le TWR lisaient comme une séance
de -75 % qui n'a jamais eu lieu. Rien ne la réparait : `refresh --force` ne
change que la déduplication journalière, pas la profondeur du téléchargement.

**Choix :** le jour de recouvrement sert de canari. Un fetch incrémental part du
dernier point en cache, donc ce jour-là revient toujours ; si la clôture servie
s'écarte de plus de 2 % de celle en cache (`restatedTolerance` : bien au-dessus
d'une correction au centime, bien en dessous du plus petit split, 3:2 = -33 %),
l'historique a été réécrit. La série est alors vidée et reconstruite depuis le
plancher profond (`priceHistoryFloor`), et un avertissement nomme l'événement en
invitant à vérifier les quantités du grand livre - un split déplace aussi la
position, ce que seul un enregistrement du grand livre peut corriger.

**Coût d'un faux positif :** un téléchargement profond de plus et des données
identiques. C'est pourquoi le seuil est bas.

**Non traité, et assumé :** les actions sur titres elles-mêmes. L'import IBKR
compte et nomme la section `Corporate Actions` sans la mapper (D35) ; un split
reste donc à saisir à la main dans le grand livre. L'avertissement de D40 est le
signal qui dit quand.

## D41 - La série rejoue les quantités comme `Holdings`, pas comme une base de coût

**Contexte :** `replay.go` accumule la quantité SIGNÉE et ne l'écrête qu'à la
lecture (« oversell = erreur de saisie : jamais de position négative »).
`valuer.positionBasis` fait autre chose, et c'est correct : un coût moyen ne
descend pas sous zéro, donc une vente au-delà de ce que la base connaît la
laisse intacte - la base a son propre compteur de quantité. Le `walker` de
`Series()` n'avait qu'un seul compteur pour les deux rôles, écrêté à chaque
vente comme une base de coût.

**Le bug, mesuré :** un aller-retour intrajournalier saisi vente d'abord (la
vente porte l'`id` le plus bas parce qu'elle a été tapée en premier) faisait
disparaître la vente, et l'achat était valorisé seul - 9 titres là où
`Holdings`, donc `Value()`, en lit 1. Le graphique montrait alors une position
multipliée par le volume de l'aller-retour.

**Choix :** `pairState` porte deux compteurs, `qty` (signé, sémantique
`Holdings`, écrêté à la lecture) et `basisQty` (celui que `basis` adosse,
sémantique `positionBasis`). Chacun rejoue comme son homologue dans `Value()`.

**Au passage :** une transaction `Buy`/`Sell` sans titre - une ligne CSV dont la
colonne `asset` est vide, ou un titre supprimé depuis - était ignorée par le
`walker` alors que `accountBasis` la compte. L'impôt latent de l'enveloppe se
séparait donc entre les deux moteurs. Elle alimente désormais `flowBasis` et est
scopée comme l'argent de l'enveloppe, exactement comme un frais sans titre.

**Comment on le tient :** `TestFuzzValueSeriesEndpoint` balaie 20 000 grands
livres tirés au hasard - plusieurs enregistrements le même jour, devises,
enveloppes, règles fiscales, propriétés, titres sans cours - et exige l'égalité
point final `Value()` / `Series()` sur les portées « tout », « groupe » et
« enveloppe ». Les tests nommés fixent les conventions ; celui-ci fixe l'ACCORD,
et c'est lui qui pourrit en silence. Une seconde d'exécution : il reste dans le
gate.

## D42 - L'identifiant est monotone dans un processus, et l'ordre du relevé fait loi

**Contexte :** `domain.NewID` compose 6 octets de millisecondes Unix et 8 octets
aléatoires (FORMAT.md 4.2), et le rejeu lit le grand livre dans l'ordre
`(date, id)`. Une milliseconde est une éternité pour une machine : un import de
relevé frappe des centaines d'enregistrements dans le même tic, donc leur ordre
relatif était TIRÉ AU SORT - puis gelé dans le fichier, où plus rien ne le
corrige.

**Le bug, mesuré :** un relevé portant un aller-retour du même jour (achat de 20
à 100, vente de 10 à 150) donnait un impôt latent de 0 EUR sur 91 imports et de
157 EUR sur 109, sur 200 imports identiques du même fichier. Lu dans l'ordre du
relevé, la base de coût moyenne de ce qui reste vaut 1000 et le gain 500 ;
vente d'abord, la vente ne rencontre aucune position, ne déplace rien, et la
base reste à 2000 - la ligne se lit alors en moins-value et l'impôt tombe à
zéro. Les deux lectures sont cohérentes ; une seule est fidèle.

**Choix :** le générateur devient monotone dans le processus, à la manière d'un
ULID. Tant que l'horloge n'a pas dépassé la milliseconde du dernier id (ou
qu'elle recule, ce que fait une correction NTP), on réutilise cette milliseconde
et on INCRÉMENTE de un la partie aléatoire ; un débordement passe à la
milliseconde suivante avec une queue neuve. Verrou autour de la lecture-écriture
du dernier id : la génération est sûre en concurrence.

**Ce qui ne change pas :** la longueur, l'alphabet, le préfixe temporel, le
format sur disque. Les grands livres existants restent valides, la règle de tri
est inchangée, et seul le TEXTE de la spec bouge. La garantie est LOCALE à un
processus : aucun lecteur n'a le droit de s'y fier, l'id reste opaque, comparé
octet à octet. Deux appareils s'entrelacent comme avant.

**Ordre du relevé = ordre du fichier :** l'unique générateur suffit à condition
que tout passe par lui dans l'ordre de lecture. C'est déjà le cas des imports
(`portfolio.AddImported` → `Book.Add`), des formulaires web et des commandes.
`export --script` faisait exception : il triait par DATE seule, donc rejouait
les records d'un même jour dans l'ordre du fichier plutôt que dans l'ordre du
moteur. Il émet désormais `portfolio.Sorted`, l'ordre `(date, id)` lui-même.

**Prix payé, assumé :** deux enregistrements créés coup sur coup ne diffèrent
plus que par leur DERNIER caractère. Le préfixe court à la git (`finador tx
06gbpq...`) ne distingue donc plus deux lignes d'un même import ; il reste une
commodité pour des ids éloignés, et une ambiguïté est signalée, jamais tranchée.
L'ordre du grand livre valait ce prix : un impôt faux ne se voit pas, un préfixe
ambigu se voit tout de suite.

**Comment on le tient :** `TestNewIDMonotonic` (10 000 ids d'affilée, strictement
croissants et uniques), `TestNewIDConcurrent`, `TestNewIDBackwardsClock`,
`TestImportOrderIsTheStatementOrder` (200 imports du même relevé, 157.00 EUR à
chaque fois) et `TestWriteScriptEmitsReplayOrder`. Le client Android porte le
même algorithme et les mêmes tests ; `make crossimpl` garde la frontière.

## D43 - Toute devise d'un enregistrement a besoin d'un taux, et un taux manquant se nomme

**Contexte :** `market.neededCurrencies` ne collectait que les devises des
comptes et des titres. Or une devise entre dans le grand livre par une
troisième porte : l'ENREGISTREMENT lui-même. Un frais facturé en JPY, un dépôt
fait en CHF, un dividende payé en USD sur une ligne en euros, un relevé de
solde dans une quatrième devise : aucun de ces montants n'avait de paire de
change téléchargée, donc aucun taux pour le traverser.

**Le bug, mesuré :** sur un grand livre portant un achat de 1000 EUR et un
frais de 10 000 JPY, `finador value` tombait en erreur sur « missing JPY
exchange rate », et le conseil qu'il donnait était faux : `finador refresh` ne
téléchargeait jamais cette paire. `Series()`, de son côté, comptait le montant
à 0 derrière un avertissement générique (« cannot convert JPY - counted as
0 ») : la base de coût de l'enveloppe perdait le frais, donc la plus-value
latente et l'impôt estimé étaient surévalués, sans que rien ne dise quelle
ligne manquait.

**Choix, trois volets :**

1. `neededCurrencies` lit aussi `t.Amount.Currency` de chaque transaction. Les
   relevés et les soldes de cash sont des transactions, donc couverts.
2. Le taux est nécessaire À LA DATE que l'enregistrement porte, pas
   aujourd'hui. `fxFetchFrom` suit désormais la même règle en deux temps que
   `priceFetchFrom` : on descend une fois jusqu'au plancher (`fxHistoryFloor`,
   une semaine avant le plus ancien enregistrement du livre), puis on
   rafraîchit à l'incrémental depuis la dernière clôture. La garde `HistFrom`
   est posée sur la série FX comme sur les séries de prix : un enregistrement
   saisi aujourd'hui mais daté de 2019 rouvre le téléchargement profond, ce que
   l'ancien code ne faisait jamais.
3. L'échec devient nommé. `Value()` REFUSE le total, comme avant, mais en
   nommant l'enregistrement : « fee 10000 JPY on 2026-02-01 (CW8.PA, CTO
   Meridia, tx 06gb...) : missing JPY exchange rate on 2026-02-01 ». C'est la
   maison qui parle : un total ne perd jamais une ligne en silence, exactement
   comme un titre sans cours n'est jamais compté à 0 sans le dire. `Series()`
   garde sa sémantique (une courbe doit rester traçable, donc 0), mais
   l'avertissement nomme lui aussi l'enregistrement, sa devise et sa date, une
   fois par (enregistrement, paire) et jamais une fois par jour de la boucle.

**Ce qu'on n'a pas fait :** faire échouer `Series()`. Une courbe qui refuse de
s'afficher parce qu'un frais de 2019 n'a pas de taux serait une régression
pire que le trou qu'elle signale ; l'avertissement, lui, est désormais
actionnable.

**Côté Android, une divergence assumée.** Le client Kotlin collecte les mêmes
devises et descend au même plancher FX, mais son `Valuator` ne REFUSE pas le
total : un écran de téléphone doit s'afficher. Il compte le montant à 0, comme
ici `Series()`, et nomme chaque enregistrement fautif dans
`Valuation.taxNote`. Son `Perf` reste muet volontairement : il lit le même
grand livre, donc la note affichée à côté de la courbe nomme déjà ce qu'il n'a
pas su convertir. Un seul canal, pas un par vue.

## D44 - Une portée rétrécie n'est plus une enveloppe entière

**Contexte :** `--exclude` et `--asset` sont des filtres jetables posés sur une
portée existante (`Scope.Excluded` / `Scope.Only`). Ils étaient appliqués par
`hasAsset`, donc à la VALEUR, mais `accountBasis` (dans `Value`) et
`flowBasis` (dans `Series`) voyaient toujours toutes les transactions de
l'enveloppe. Or l'impôt latent d'une enveloppe vaut
`max(0, valeur − base de versements)` : c'est une propriété de l'ENVELOPPE
ENTIÈRE, pas d'une position.

**Le bug, mesuré :** un CTO à 31,4 %, deux titres achetés 1000 EUR chacun et
valant 2000 chacun. Portefeuille entier : brut 4000, impôt 628 (2000 de
plus-value). `value --exclude gtwr` : brut 2000, mais base toujours 2000, donc
`max(0, 2000 − 2000) = 0` et l'impôt total affiché tombait à 0,00 EUR là où la
position gardée en porte 314. Le sens est toujours le même : retirer une
position enlève de la valeur et rien de la base, donc l'impôt est SOUS-évalué,
et le net surévalué d'autant.

**Choix :** la règle exacte d'enveloppe ne s'applique qu'aux portées qui
contiennent des enveloppes entières (`Scope.wholeEnvelopes` : `All` ou
`ByAccount`, et aucun filtre jetable posé). Une portée rétrécie retombe sur la
règle PAR POSITION, celle qu'une portée de groupe ou de titre utilise déjà, et
le dit : « estimated tax is per position: --asset/--exclude narrows the
envelope, whose latent tax is a property of the whole envelope ».

**Pourquoi pas « on n'affiche rien » :** une portée de titre est déjà une
enveloppe partielle et affiche depuis toujours l'approximation par position.
Masquer le chiffre sur `--asset cw8` et l'afficher sur la portée `cw8` aurait
été deux réponses différentes à la même question. La cohérence a gagné, la note
porte l'honnêteté.

**Où c'est appliqué :** `Value()` et `Series().valueAt` ensemble, donc le CLI et
le web par construction ; `scope.html` affiche désormais `TaxNote` comme le
tableau de bord le faisait déjà. `TestFuzzValueSeriesEndpoint` balaie en plus
les portées rétrécies, puisqu'elles empruntent un autre chemin fiscal.

## D45 - Une route qui connaît le genre de sa référence ne passe pas par le parseur libre

**Contexte :** `portfolio.ParseScope` répond à une référence LIBRE (l'argument
positionnel de `value`/`perf`/`chart`) et essaie les tiers dans l'ordre
groupe, compte, titre. C'est le bon ordre pour un humain qui tape un mot.
Mais quatre appelants lui passaient un identifiant dont ils connaissaient déjà
le genre : la page `/assets` (`ParseScope(b, string(asset.ID))`, une ligne par
titre) et les routes `/asset/{ref}`, `/account/{ref}`, `/group/{ref...}`.

**Le bug :** l'import CSV forge l'identifiant en slugifiant la référence
(`portfolio.ImportCSV`), donc un titre peut porter l'id `bonds` à côté d'un
groupe `bonds`. Le tier groupe répondant en premier, la ligne de ce titre
affichait la valeur de TOUT le groupe (2000 EUR sur une ligne qui en vaut
1000), et `/asset/bonds` rendait le groupe.

**Choix :** deux constructeurs typés, `portfolio.AssetScope(asset)` et
`portfolio.GroupScope(path)`, à côté de `AccountScope` qui existait déjà ;
chaque route résout dans son propre espace de noms (`Book.Asset`,
`Book.Account`, l'existence du groupe) et un 404 nomme le genre attendu.
`ParseScope` reste ce qu'il est, pour ce qu'il est : l'argument libre du CLI.

**La règle qui en sort :** un appelant qui TIENT l'entité, ou qui sait de quel
genre est la référence qu'il a reçue, ne repasse jamais par un parseur qui
devine. `Book.Asset`/`Book.Account` sont sûrs pour un id (le tier id est exact
et premier, et `CheckAssetRefs` interdit la collision) ; `ParseScope` ne l'est
pas.

## D46 - Un total flottant se somme dans un ordre trié, jamais dans l'ordre d'une map

**Contexte :** l'addition flottante n'est pas associative. Trois boucles
sommaient des `float64` en parcourant une map, donc dans l'ordre aléatoire que
Go tire à chaque exécution : l'impôt exact par enveloppe dans `Value`
(`perAccount`), et dans `Series.valueAt` les soldes de cash (`w.accounts`) puis
l'impôt par enveloppe (`perAccount`).

**Le bug, mesuré :** sur un livre à une grosse enveloppe (10 000 000 000,13 EUR)
et quatre-vingts minuscules (0,0000005 EUR chacune), deux exécutions de
`Value()` rendaient 2 000 000 000,0260012 et 2 000 000 000,0260067 d'impôt. Les
petites valeurs sont sous l'ULP de la grande : sommées après elle, elles
disparaissent ; sommées avant, elles comptent.

**Choix :** les trois boucles itèrent `slices.Sorted(maps.Keys(...))`. Le coût
est un tri de quelques dizaines de clés par point de série ; le bénéfice est
une sortie stable octet à octet, sans laquelle un golden, un diff de deux
exécutions et la comparaison inter-implémentations avec le client Android ne
veulent rien dire.

**Comment on le tient :** `TestValueTotalsAreRunStable` et
`TestSeriesPointsAreRunStable` rejouent la même valorisation 500 et 200 fois et
exigent l'égalité BIT À BIT. Vérifié en retirant le tri : les deux tombent.

**Côté Android :** les maps du client Kotlin sont des `LinkedHashMap`, donc son
ordre était déjà stable d'une exécution à l'autre ; mais c'était l'ordre du
grand livre, pas l'ordre trié. `Valuer` trie désormais lui aussi les
identifiants de compte avant de sommer, faute de quoi les deux
implémentations auraient pu diverger sur les derniers chiffres du même total.

## D47 - Le canari de restatement nomme le split, et le grand livre n'a pas d'enregistrement pour le dire

**Contexte :** D40 a posé le canari : quand une source réécrit son historique,
la série est reconstruite et un avertissement le dit. D35 a laissé la section
`Corporate Actions` de l'import IBKR comptée, jamais mappée. Entre les deux, il
restait le trou : après un split 4:1 non saisi, le prix servi est le bon et la
QUANTITÉ du grand livre ne l'est pas, donc la position se lit au quart de la
réalité, et l'avertissement disait seulement « check the ledger quantities ».

**Choix 1, le canari devient actionnable.** `restated` renvoie maintenant le
FACTEUR mesuré (clôture en cache divisée par clôture re-servie) et la date du
recouvrement. `splitRatioFor` confronte ce facteur aux ratios usuels (2:1, 3:1,
4:1, 5:1, ..., 3:2, 5:4, et leurs inverses) à 1 % près, et ne nomme rien quand
rien ne correspond : une redénomination monétaire (le franc à 6,55957) ou une
correction de cours large ne devient pas un split imaginaire. Quand un ratio
sort, `Summary.Actions` porte les commandes exactes, prêtes à coller :

```
warning: ZBF: history restated by the source on 2026-05-18 ...
warning: ZBF: the factor is 4, a 4:1 split - the ledger still holds the pre-split quantities of ZBF; restate them with:
to record it in the ledger:
    finador tx edit 06gb... --qty 40   # buy 40 of ZBF on 2026-05-15, was 10
```

**Pourquoi `tx edit` et pas un aller-retour vente/achat.** La source a réécrit
TOUT son historique : chaque clôture de chaque jour est désormais à la nouvelle
échelle. La correction fidèle est donc de réécrire toutes les quantités de la
même façon, ce que `tx edit --qty` fait en laissant les MONTANTS intacts (la
base de coût moyenne ne bouge pas, le prix unitaire implicite est divisé par N,
comme la série). Un aller-retour vente-puis-achat au même jour, lui, émettrait
deux flux externes valorisés au prix de marché des titres échangés
(`series.go`, le flux d'un trade vaut la valeur de marché), donc un apport
fantôme de (N-1) x quantité x cours dans le TWR. Et l'édition porte
l'`importHash` inchangé (piège documenté dans AGENTS.md), donc un rejeu du
relevé ne duplique rien.

**Côté Android :** `Quotes.splitRatioFor` porte la même table de ratios et la
même tolérance, et l'avertissement liste les quantités que chaque transaction
antérieure au split doit prendre. Il est émis AVANT la phrase de D40, parce que
le client n'affiche qu'un message à la fois. Le client n'a pas d'import de
relevé, donc rien à faire du volet ci-dessous.

**Choix 2, l'import IBKR nomme chaque action sur titre.** `Result` porte
`CorporateActions []CorporateAction` (ligne, date de rapport, symbole,
quantité, description du courtier), remplies en plus du compteur `Ignored`, et
`finador import` les imprime une par ligne. Une action sur titre n'est pas un
montant non mappé de plus : elle DÉPLACE UNE POSITION, et seule une correction
à la main peut suivre. `--since` les écarte comme toute autre ligne.

**Proposition, non implémentée : un enregistrement `split`.** Le grand livre
n'a AUCUN moyen natif de restater une quantité. Les sept genres de transaction
(buy, sell, dividend, fee, deposit, withdraw, statement) déclarent des
montants ; `statement` déclare une VALEUR totale, jamais un nombre de titres.
La correction par `tx edit` ci-dessus est saine tant que la source de prix
réécrit son historique, ce qu'elle fait presque toujours ; elle ne l'est PAS
pour une source qui ne l'ajuste pas, où les jours d'avant le split doivent
garder l'ancienne quantité. La forme minimale serait :

- `k: "tx"`, `kind: "split"`, `date` = date de détachement, `account`, `asset`,
  `qty` = le ratio nouvelles/anciennes actions (décimal positif : 4 pour un
  4:1, 0.1 pour un regroupement 1:10), `amount` absent.
- Rejeu : à cette date, `qty *= ratio` ; la base de coût est INCHANGÉE ; aucun
  flux externe n'est émis (rien n'entre ni ne sort de la poche) ; `stmtQty`
  (la quantité qu'un relevé par titre met à l'échelle) suit le même facteur.

**Pourquoi ça s'arrête ici :** FORMAT.md section 8 règle 3 dit qu'un nouveau
`k` impose un bump de version et qu'un `k` inconnu est une erreur dure. Le cas
présent est plus subtil et la spec ne le tranche pas : ce n'est pas un nouveau
`k` mais une nouvelle VALEUR du champ `kind` d'un `k: "tx"` existant. Or
`TxKind.UnmarshalText` refuse un nom inconnu, donc un lecteur plus ancien
REJETTE le fichier entier, ce qui est exactement ce que la règle 3 protège.
Conclusion : un nouveau genre de transaction relève de la règle 3, pas de la
règle 2, et demande un bump de version (ou l'exception explicite « v3
pré-figée »), plus une implémentation simultanée dans le client Android sous
peine de rendre le grand livre illisible sur le téléphone. Cela ne se décide
pas dans une passe de correction de bugs : la proposition est ici, rien n'est
embarqué, et le texte de FORMAT.md section 8 gagnera à dire explicitement que
`kind` suit la règle 3 le jour où la question sera tranchée.

## D48 - L'estimation d'un fonds en retard se calcule à la lecture, depuis des cotes brutes en cache

*2026-10-03. Révise D38.*

**Le symptôme :** sur le même grand livre, `finador value` affichait un total
net nettement inférieur à celui du client Android. Les deux moteurs fiscaux sont identiques ;
l'écart venait des deux FCPE (VL publiée à J+2). Android les prolonge par leur
proxy coté (DDOG, URTH) depuis la dernière VL ; la CLI ne le faisait que si la
commande avait elle-même fait la passe spot (D38 : l'estimation ne vit que le
temps du processus). Dans les 30 minutes suivant n'importe quelle passe, en
`--offline`, en `--tree`, dans `perf` et `chart`, la CLI retombait sur la VL de
l'avant-veille : un chiffre juste, mais en retard, et dont la valeur dépendait
de l'heure à laquelle on lançait la commande.

**La règle retenue :** le cache garde les données SOURCES, les calculs se font
à la lecture. Le sidecar porte, par fonds en retard, les cotes brutes de son
proxy (`MarketData.Proxies` : symbole, devise, clôtures ajustées des
distributions, et pour un fonds valorisé à l'ouverture le facteur
ouverture/clôture de chaque séance). `portfolio.Prices` en dérive à chaque
lecture la série « publiée + jours estimés » : VL × P(d) / P(ancre), P étant la
clôture du proxy convertie dans la devise du fonds à sa propre date, l'ancre
étant la clôture du jour de la VL, ou son ouverture (`OnOpen`) quand elle
existe. `Value`, `Breakdown` et `Series` lisent tous par là : ils restent
d'accord point à point, et la CLI retombe au centime sur le chiffre Android
(vérifié sur le grand livre du symptôme).

**Ce qui ne change pas de D38 :** une estimation n'entre jamais dans
`Market.Prices` ni dans aucun fichier ; elle s'affiche toujours étiquetée
(`≈ ERES_DATADOG: estimate for 2026-10-02, … (NAV of 2026-09-30 carried by
DDOG, no published price yet)`), et la VL publiée la remplace dès qu'un
rafraîchissement l'apporte, sans rien à purger.

**Ce qui change :** `perf`, `chart` et `perf --tree` lisent aussi
l'estimation (choix explicite de l'utilisateur, à l'inverse de D38) : un FCPE
ne reste plus à +0,00 % sur « 1d » pendant deux jours, et chaque sortie nomme
l'estimation qu'elle a mesurée. `perf.CloseAnchor` compte les séances des
proxies, sans quoi un livre ne détenant qu'un fonds en retard s'arrêterait à sa
VL. La passe spot cote le proxy, plus le fonds lui-même ; le mécanisme
d'override par processus (`estimatedPrices` côté CLI, `estimatePrices` côté
web) disparaît.

**pofo :** `marketdata.NowcastProxyOf` (proxy, devise et ancre lus dans le
catalogue, sans réseau) et `Client.OpenFactors` sont exportés pour qu'un
consommateur calcule lui-même l'estimation depuis ses propres caches.

**Écarté :** mettre en cache l'estimation calculée par la passe spot (un
résultat de calcul dans le cache : exactement ce que la règle interdit, et un
chiffre figé à l'heure de la passe) ; refaire la passe spot à chaque commande
(lent, exposé au throttling, et rien en `--offline`) ; fusionner la queue
nowcast de pofo dans la série (le bug d'origine de D38).

## D49 - Le drawdown se mesure sur la croissance neutre des flux, pas sur la valeur

*2026-10-21.*

**Le symptôme :** `perf` (et la page web) calculait le drawdown maximal sur la
VALEUR du périmètre, flux compris. Or chaque vente est un flux sortant (D29) :
vendre la moitié d'une ligne restée stable affichait un drawdown de -50 %, et
retirer tout le cash d'un compte, un drawdown de -100 %. `metrics.Report` de
pofo fait la même chose (son `MaxDrawdown` lit les valeurs brutes).

**La règle retenue :** `perf.growth` chaîne les facteurs journaliers du TWR en
un indice qui part de 1, et `perf.MaxDrawdown(points, flows)` comme
`perf.Report` mesurent le drawdown sur cet indice (depuis D50, `Report` donne
l'indice entier à pofo). Entre deux flux,
l'indice est la valeur multipliée par une échelle constante (pas un produit
courant), si bien qu'une série sans flux garde exactement les rapports de ses
valeurs et qu'un retour exact au pic reste exact.

**pofo :** le même correctif a sa place dans `metrics.Report` ; une fois tagué,
la façade pourra reprendre le drawdown de pofo. **Android** doit porter le
même changement pour que les deux clients affichent le même drawdown.

## D50 - Un flux sortant quitte le périmètre à la clôture (raffine D28)

*2026-10-21.*

**Le symptôme :** acheter une ligne à 100, la voir monter à 110, la vendre en
entier à la clôture de 105 affichait un TWR de -100 %, pour toujours, sur
l'actif comme sur l'enveloppe : le gain (+50) était juste, le pourcentage
absurde. D28 booke tous les flux en début de journée, `r = V_t/(V_{t-1} + F_t)`.
Or une vente est valorisée au cours de CLÔTURE du jour (`Series` : le flux est la
valeur de marché des titres à la date de l'opération) ; retranchée de la clôture
de la veille, elle laisse pour base la perte du jour et pour valeur 0, soit un
facteur nul qui annule tout le chaînage. Une vente partielle un jour de baisse
diluait de même le rendement du jour.

**La règle retenue :** les flux d'un jour sont nettés, et le solde se booke selon
son sens. Entrant : début de journée, comme D28 (il gagne ce jour-là, et un gros
apport n'est jamais rapporté à une base minuscule). Sortant : fin de journée,
`r = (V_t - F_t)/V_{t-1}` : les titres ont gagné la journée avant de partir. Un
jour sans base positive reste plat et ne compte pas comme rendement, comme avant.
`perf.growth` porte la règle sous forme d'indice ; `TWR`, `DailyReturns` et
`Report` mesurent cet indice avec pofo (fenêtres, risque, CAGR, drawdown D49),
et les GAINS restent calculés sur les valeurs et les vrais flux.

**Écarté :** valoriser la vente à la clôture de la veille (le pourcentage serait
juste à l'ouverture près, mais le gain en monnaie perdrait le mouvement du
jour) ; décaler la sortie au lendemain (la série et `Value()` ne seraient plus
d'accord le jour de la vente). **pofo :** la même convention a sa place dans
`metrics.TWR`/`FlowReturns`/`Report`. **Android** doit porter la règle pour
garder les mêmes chiffres que la CLI.

## D51 - Le canari de restatement lit une clôture réglée, pas le dernier point (raffine D40)

*2026-10-21.*

**Le symptôme :** le dernier point d'une série de cours n'est souvent pas une
clôture : la passe spot y range le cours vif de la séance sous la date du jour,
et le rafraîchissement du lendemain partait de ce point. Une valeur qui avait
bougé de plus de 2 % après la passe faisait comparer un cours de 10 h à une
clôture : « history restated (split or redenomination) - check the ledger
quantities », puis une reconstruction sur dix ans.

**La règle retenue :** le rafraîchissement incrémental part du point AVANT le
dernier (`priceFetchFrom`), si bien que la première date partagée, celle que lit
`restated`, est une clôture réglée ; le dernier point est réécrit comme avant.
Le faux `Source` des tests ne sert plus rien d'antérieur à `from`, comme une
vraie source.

## D52 - L'historique d'un périmètre commence à sa première détention

*2026-10-21.*

**Les symptômes :** (1) la série d'un périmètre commence au premier
enregistrement du LIVRE ; une ligne achetée il y a deux mois dans un grand livre
ouvert il y a trois ans affichait « tracking since » à la date d'ouverture, et
un CAGR (qui n'avait pas lieu d'être) annualisant deux mois sur trois ans. (2) un
coût passé un jour où le périmètre ne détient rien (une retenue à la source
régularisée, une commission postée après la vente de la ligne) donnait un
facteur 0/frais, soit -100 %, qui annulait le TWR de la ligne et du compte.

**La règle retenue :** `perf.Held` coupe les points qui précèdent la première
valeur non nulle ; `Report` et `perf --tree` mesurent à partir de là (fenêtres,
« tracking since », annualisation). Dans `perf.growth`, un jour sans rien de
détenu ni avant ni après est un jour mort : pas de rendement, l'indice reste
plat, et l'argent figure toujours dans le GAIN.

## D53 - Les dividendes automatiques : détenteurs de la veille, enveloppe par enveloppe

*2026-10-21.*

**Les symptômes :** (1) `Series` payait le coupon d'une date de détachement sur
la quantité APRÈS les opérations du jour : un titre acheté ce jour-là (sans son
coupon) en touchait un, gain fantôme dans le TWR, et un titre vendu ce jour-là
(qui le garde) le perdait. (2) un seul dividende saisi (ou importé d'un relevé
de courtier) pour un actif coupait les dividendes automatiques de cet actif dans
TOUTES les enveloppes : le même fonds détenu ailleurs voyait chaque détachement
comme une baisse de cours sans revenu en face.

**La règle retenue :** les coupons du jour passent avant les opérations du jour
(quantité de la clôture de la veille), et un dividende manuel ne remplace les
automatiques que pour son couple (compte, actif). **Android** (`Perf.kt`,
`manualDividendAssets`) doit porter les deux règles.

## D54 - La convention de flux est celle de pofo ; finador n'a plus d'indice à lui

*2026-10-21.*

**Le contexte :** D49, D50 et D52 vivaient dans `perf.growth`, un indice local
que finador donnait à pofo avec, pour chaque jour mort, un faux flux de
`-index[t-1]` qui annulait la base sous l'ancienne règle de pofo (tout flux en
début de journée). pofo v0.2.88 porte les mêmes règles nativement
(`metrics.FlowIndex`, `TWR`, `FlowReturns`, `Report` : flux du jour nettés,
entrant en début de journée, sortant à la clôture, jour sans rien de détenu ni
avant ni après hors rendement, drawdown sur l'indice). Sous la nouvelle règle,
le faux flux négatif sortait à la clôture : chaque jour mort aurait lu environ
+100 %.

**La règle retenue :** `perf.growth` et `perf.gain` sont supprimés ; `TWR`,
`DailyReturns`, `MaxDrawdown` et `Report` passent à pofo les valeurs brutes et
les vrais flux, et les gains de `Report` sont ceux de pofo (base = dernière
clôture au plus tard au début de la fenêtre, flux strictement après). Les tests
de D49, D50, D52 et D53 passent sans changement de chiffres : aucune
divergence entre pofo et finador. Seul écart de règle relevé : pofo rattache
un flux au premier point à sa date ou après, finador le cherchait au jour
exact ; la série de finador est quotidienne, calendaire, donc c'est sans effet.

**Les fenêtres :** `perf.PeriodRange` lit `metrics.StandardWindows` : un mois
avant le 31 mars est le 28 (29) février, comme EDATE, et non plus le 3 mars
de `AddDate` (l'« accepted quirk » d'avant). `2d`, `3d`, `5d` restent des jours
calendaires ; les plages de graphique `1m`/`3m`/`1y` de la page web suivent le
même calendrier. **Android** doit porter la même borne.

## D55 - Le cache passe en FINCACHE3 : un correctif de données force la reconstruction

*2026-10-21.*

**Le symptôme :** pofo v0.2.88 date les cours croisés Yahoo sur la séance dont
ils portent la clôture (avant : décalés d'une séance chaque jour d'hiver et
chaque vendredi d'été, depuis 2010-08), et ne prend plus une vraie séance à
-90 % pour un changement d'unité. Mais le rafraîchissement incrémental ne
réécrit qu'à partir du dernier point, et rien ne détecte qu'un historique FX
a changé (le canari de D47/D51 ne garde que les cours des titres) : les points
mal datés resteraient en cache pour toujours.

**La règle retenue :** le magic du sidecar est sa version. `cacheMagic` passe
de `FINCACHE2` à `FINCACHE3` ; un sidecar sous un autre magic est ignoré comme
s'il manquait (`loadCache`), et la première commande en ligne (ou
`finador refresh`) reconstruit chaque série depuis son plancher. Le cache se
régénère par construction (invariant), la seule perte est une première
exécution plus lente. FORMAT.md §7 l'écrit. **Écarté :** un détecteur de
réécriture sur les séries FX (un canari de plus, pour une correction unique) ;
un drapeau de version dans le JSON (le magic, déjà authentifié comme AAD, fait
ce travail). **Android** a son propre sidecar, local à l'appareil, et son
propre client Yahoo qui date les croisés en UTC : il doit porter la datation
de pofo (`crossSessionDay`) puis monter son propre magic.

## D56 - La fusion et la compaction gardent les tombstones et les `ts` d'origine

*2026-11-05.*

**Le symptôme :** quand une suppression gagnait une fusion, §6.5 disait de
ne rien émettre pour l'entité. Le fichier fusionné oubliait donc la
suppression, et la fusion suivante avec une copie restée ancienne (un
téléphone qui n'a pas tiré) ressuscitait la transaction. `compact` faisait
pire : tombstones jetés, et chaque enregistrement re-daté à l'instant de la
compaction, si bien qu'un vieux contenu compacté battait une correction plus
récente faite sur l'autre copie.

**La règle retenue :** la fusion émet chaque gagnant, tombstone compris, avec
son `ts` d'origine ; `compact` garde le dernier enregistrement de chaque
entité (celui où s'arrête le replay), tombstone compris, avec son `ts`.
Coût : une ligne par entité supprimée, pour toujours. Les deux lecteurs
replient déjà un tombstone sans création préalable comme un no-op, donc aucun
changement de version du format. **Écarté :** purger les tombstones après un
délai (aucune copie ne garantit avoir tiré entre-temps). **Android** porte la
même règle dans `Merge.kt` (il n'a pas de compaction).

Même lot, la synchro GitHub (`remote/sync.go`) note dans son état le sha256
des octets connus du distant (`synced`) : une copie qui en diffère contient
des changements locaux même si `dirty` dit le contraire (sauvegarde coupée
avant son push, ou survenue pendant un push), et un pull ne l'écrase jamais.

## D57 - Synchro GitHub : aucune version d'API figée, lecture par blob au-delà de 1 Mo

*2026-11-25.*

**Le symptôme :** le client GitHub envoyait `X-GitHub-Api-Version: 2022-11-28`.
GitHub annonce la fin du support de cette version au 10 mars 2028, et une
requête qui nomme une version retirée reçoit `410 Gone` : chaque `sync`
aurait échoué ce jour-là, et un APK Android installé ne se recompile pas.
Par ailleurs, au-delà de 1 Mo, le type par défaut n'est plus servi par
Contents : un ledger devenu gros n'aurait plus été lisible, avec une erreur
lue comme un refus de token.

**La règle retenue :** aucun en-tête de version. Une requête sans version
passe à la plus ancienne version encore supportée quand GitHub en retire une
(page « API versions » de la doc GitHub). Contents est lu avec
`application/vnd.github.object+json`, qui au-delà de 1 Mo renvoie
`encoding: "none"` et un contenu vide ; les octets viennent alors de
`git/blobs/<sha>`, du SHA exact que Contents a listé, pour qu'un push
concurrent ne puisse pas associer d'autres octets à cette version. Un blob
introuvable est une erreur, jamais `ErrRemoteMissing` (qui autoriserait la
création d'un ledger à côté du vrai). Chemin et branche sont échappés.
**Écarté :** figer `2026-03-10`, qui recule l'échéance sans la supprimer.
**Accepté :** une requête sans version peut changer de comportement quand
GitHub retire une version ; Contents, métadonnées du dépôt et blobs se
revérifient à ce moment-là. **Android** fait de même dans `GitHubBackend.kt`.

## D58 - Un bien acheté dans le ledger vaut son coût jusqu'à sa première estimation

*2026-12-05.*

**Le symptôme :** un bien saisi par `asset buy` (100) puis estimé par
`asset set` (150) dans une enveloppe `gains:20%` affichait 0 d'impôt latent :
la base était la première estimation (150), et l'achat comptait en plus dans
la base de l'enveloppe. Avant l'estimation, le bien valait 0 et la série lisait
l'achat comme une perte de 100 %.

**La règle retenue :** si un achat payé (montant positif) précède ou accompagne
la première estimation, les achats et ventes jusqu'à cette date forment la base
du bien, et le bien vaut ce coût tant qu'aucune estimation n'existe (avec une
note « valued at acquisition cost »). Sans achat payé, la première estimation
reste l'acquisition (D8). `Value()` (`propertyBasis`) et `Series()`
(`paidOpening`) appliquent la même règle ; la base de l'enveloppe ne compte
plus deux fois le même bien. Chaque estimation reste un flux externe pour le
TWR.
**Accepté :** un achat ou des travaux saisis APRÈS la première estimation ne
modifient pas la base du bien (comme avant).

## D59 - Import IBKR : références exactes, ISIN cohérent

*2026-12-05.*

**Le symptôme :** le symbole IBKR passait par la résolution interactive, dont
le dernier palier accepte un préfixe unique : `V` (non déclaré) devenait `VT`
et l'achat était booké sur le mauvais titre, sans erreur.

**La règle retenue :** un import résout le symbole par `Book.AssetExact`
(ID, ticker, ISIN, alias, nom, sans préfixe). L'ISIN de la ligne, ou celui de
la section « Financial Instrument Information », doit concorder avec celui du
livre ; deux ISIN pour un même symbole, ou un actif qui n'est pas un titre,
arrêtent l'import. Les actifs créés par `--create-missing` et les lignes CSV
ne sont publiés qu'une fois tout le relevé validé.
**Accepté :** un symbole tapé à la main garde la résolution par préfixe ; seul
ce qui vient d'une source externe est exact.

## D60 - Concurrence par empreinte du contenu ; copie de travail par branche

*2026-12-05.*

**Le symptôme :** l'empreinte (taille, mtime) de D10 ne voit pas deux
écritures de même taille dans la même granularité d'horloge ; `serve` refusait
ses sauvegardes jusqu'au redémarrage après une écriture CLI ; un pull pouvait
écraser une sauvegarde locale arrivée pendant le téléchargement ; deux branches
du même fichier partageaient une seule copie de travail.

**La règle retenue :** chaque `File` retient le SHA-256 des octets lus ou
écrits ; sous le verrou (`internal/filelock`), Save, reseal et Create
comparent les octets présents (un fichier absent ou remplacé est un conflit,
une création exige l'absence). Une sauvegarde sans changement n'écrit rien.
`serve` recharge le ledger authentifié (`ReloadIfChanged`, même clé, sans
garder le mot de passe) après un conflit ou un push. La synchro prend un
verrou d'état par opération et le verrou du ledger pour installer les octets
tirés ; une copie changée entre-temps n'est jamais écrasée. Le chemin de la
copie dépend de la branche ; une copie antérieure garde son chemin (et sa clé
Keychain), liée une fois à sa branche par un fichier `.branch`. Les cotes du
cache sont jetées à l'ouverture quand l'instrument d'un actif a changé ailleurs.
**Remplace** le choix de D10 sur l'empreinte et le refus jusqu'au redémarrage.

## D61 - Un bien immobilier clôturé à 0 n'apporte aucune base fiscale à son enveloppe

*2026-12-06.*

**Le symptôme :** clôturer un bien vendu par `asset set <bien> 0` (la recette du
README) dans une enveloppe `gains:N%` laissait sa base d'acquisition dans
`accountBasis` : son estimation initiale (`opening`, bien adopté) ou ses
achats/ventes/frais (bien acheté, D58). Sur une enveloppe à 36,2 % portant un
bien vendu (base 280 kEUR, clôturé à 0) et un second bien en plus-value de
100 kEUR, la base fantôme absorbait entièrement le gain et l'impôt latent total
tombait à 0 au lieu de 36 200 EUR.

**La règle retenue :** un bien (`Property`) dont la dernière estimation à la
date vaut 0 est clôturé et n'apporte aucune base à son enveloppe, ni `opening`
ni ses achats, ventes ou frais. `Value()` (`accountBasis`) et `Series()`
(`pairState.flowBasis` séparé de `accountState.flowBasis`) appliquent la même
règle, ainsi que le client Android (`Valuator.kt`). Les deux fuzz d'accord
(`TestFuzzValueSeriesEndpoint`, `EndpointFuzzTest`) génèrent désormais aussi des
relevés à 0 pour tenir l'égalité point final.

**Accepté :** aucun traitement spécial pour une réouverture après un relevé à 0
(un nouveau relevé non nul sur le même bien réactive simplement sa base dans les
deux moteurs ; en pratique un autre bien est un autre actif).
