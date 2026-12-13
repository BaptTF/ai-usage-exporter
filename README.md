# ai-usage-exporter

Exportateur Prometheus multi-abonnements IA. Il interroge périodiquement les
quotas et consommations de plusieurs fournisseurs, conserve le dernier état
valide, et expose le tout sur `/metrics`.

- **Pas d'UI**, **pas de Prometheus entrant** : uniquement du pull HTTP.
- **Polling en arrière-plan dès le démarrage**, providers collectés en parallèle.
- **Snapshots concurrent-safe** : un scrape lit toujours un état complet.
- **Panne isolée** : un provider en erreur ne bloque ni `/metrics`, ni `/readyz`,
  ni les autres providers ; les dernières données valides restent exposées.
- **Secrets jamais exposés** : aucune clé, aucun message d'erreur dans les
  labels ou les réponses HTTP. Les erreurs journalisées sont expurgées.

Image : `ghcr.io/bapttf/ai-usage-exporter`.

## Fournisseurs

| Provider | Credential | Données |
|---|---|---|
| `opencode` | `OPENCODE_GO_API_KEY_<SUFFIXE>` (une par abonnement) | quotas monthly / weekly / rolling 5h |
| `cursor` | `CURSOR_API_KEY_<SUFFIXE>` ou `CURSOR_REFRESH_TOKEN[_<SUFFIXE>]` | quota monthly, Grok Bot weekly, dépenses incluses/on-demand, prix du plan |
| `devin` | `DEVIN_API_KEY_<suffixe>` | quotas daily / weekly, consommation ACU par produit |
| `antigravity` | `ANTIGRAVITY_USAGE_FILE` | quotas hebdomadaires et 5 h par groupe de modèles, relevés par la CLI Google |

Chaque credential OpenCode et Cursor est un provider indépendant : auth, plan,
quotas, dépenses, prix et état de collecte séparés. Une clé en échec ne masque
jamais les autres.

Chaque fournisseur est optionnel. Un démarrage sans **aucun** fournisseur
configuré est refusé.

## Démarrage rapide

```sh
OPENCODE_GO_API_KEY_B="sk-..." \
OPENCODE_GO_API_KEY_R="sk-..." \
CURSOR_API_KEY_R_PERSONAL="crsr_..." \
CURSOR_API_KEY_B_PERSONAL="crsr_..." \
CURSOR_API_KEY_B_STUDENT="crsr_..." \
DEVIN_API_KEY_R="cog_..." \
DEVIN_ORG_ID="org-..." \
PORT=8080 POLL_INTERVAL=5m REQUEST_TIMEOUT=15s \
./ai-usage-exporter
```

Les suffixes deviennent les labels : `OPENCODE_GO_API_KEY_B` →
`subscription="b"`, `CURSOR_API_KEY_B_STUDENT` → `subscription="b_student"`.

```sh
curl -fsS localhost:8080/healthz   # {"status":"ok"}
curl -fsS localhost:8080/readyz    # {"status":"ready"}
curl -fsS localhost:8080/metrics
```

Avec Docker :

```sh
docker run --rm -p 8080:8080 \
  -e OPENCODE_GO_API_KEY_B="sk-..." \
  ghcr.io/bapttf/ai-usage-exporter:latest
```

## Configuration

Toute la configuration passe par l'environnement. Une valeur invalide fait
échouer le démarrage avec un message qui nomme la variable, jamais sa valeur.

| Variable | Défaut | Description |
|---|---:|---|
| `PORT` | `8080` | Port d'écoute HTTP (entier 1–65535). |
| `POLL_INTERVAL` | `5m` | Intervalle entre deux collectes. Première collecte immédiate. Durée Go positive (`30s`, `5m`). |
| `REQUEST_TIMEOUT` | `15s` | Timeout de chaque requête HTTP sortante. Durée Go positive. |
| `OPENCODE_GO_API_KEY_<SUFFIXE>` | — | Une clé OpenCode Go par souscription. Le suffixe devient le label, en minuscules et limité à `[a-z0-9_-]` (64 caractères max) : `_B` → `b`, `_R` → `r`, `_A` → `a`, `_N` → `n`, `_ALICE` → `alice`. La variable nue historique reste acceptée pour compatibilité, mais n'est pas requise. |
| `CURSOR_API_KEY_<SUFFIXE>` | — | Une clé API utilisateur Cursor (`crsr_…`) par souscription, prioritaire sur le refresh. Le suffixe devient le label : `_R_PERSONAL` → `r_personal`, `_B_PERSONAL` → `b_personal`, `_B_STUDENT` → `b_student`. La variable nue `CURSOR_API_KEY` n'est pas découverte : aucun label `default` n'est produit. |
| `CURSOR_REFRESH_TOKEN` | — | Refresh OAuth historique, rattaché uniquement à la subscription `r_personal` (l'ancienne credential de base renommée). Une valeur commençant par `crsr_` est traitée comme une clé API. |
| `CURSOR_REFRESH_TOKEN_<SUFFIXE>` | — | Refresh OAuth pour la subscription correspondante. Le suffixe est normalisé comme pour les clés API. |
| `DEVIN_API_KEY_<suffixe>` | — | Un token Devin (`cog_…`) par souscription. Le suffixe devient le label : `_B` → `b`, `_R` → `r`. La variable nue `DEVIN_API_KEY` reste acceptée comme alias de transition de `r` tant que `DEVIN_API_KEY_R` n'existe pas. |
| `DEVIN_ORG_ID` | — | Organisation Devin partagée (`org-…`). Utilisée quand `/v3/self` ne renvoie pas d'`org_id` pour un PAT. |
| `DEVIN_ORG_ID_<suffixe>` | — | Organisation spécifique à une souscription ; prioritaire sur `DEVIN_ORG_ID`. |
| `DEVIN_RESET_DAY` | `5` | Repli local pour le cycle de facturation Devin. Seules les valeurs 1–28 sont retenues ; hors bornes, retour à `5`. Les bornes `planStart`/`planEnd` de l'API priment quand elles courent. |
| `DEVIN_API_SERVER` | `https://server.codeium.com` | Hôte Connect-RPC des quotas daily/weekly Devin. |
| `ANTIGRAVITY_USAGE_FILE` | — | Chemin absolu du relevé JSON local en lecture seule, un compte personnel par instance. |

`POLL_INTERVAL` remplace l'ancien `CACHE_TTL` du dashboard : c'est la cadence
réelle des appels sortants. Les secrets peuvent provenir de n'importe quel
gestionnaire de secrets. Les valeurs sont `TrimSpace` : un `\n` final de secret
Kubernetes est toléré.

Au démarrage, `ai_usage_collection_success` vaut `0` tant que la première
collecte n'a pas abouti ; `ai_usage_collection_last_success_timestamp_seconds`
n'apparaît qu'après le premier succès.

### Antigravity

Dans un processus distinct, connecter la CLI officielle Google avec `agy`,
puis exécuter [`agy usage --json`](https://antigravity.google/docs/cli/commands/usage/)
toutes les 3 minutes. Publier le résultat par renommage atomique dans un
répertoire dédié. En cas d'échec, publier `{}` au lieu du message d'erreur.
Seul ce répertoire est monté en lecture seule dans l'exporteur, jamais le
profil Google. L'image de l'exporteur ne contient pas la CLI.

Le fichier doit être ordinaire, de 1 Mio maximum et dater de moins de 10 min.
Le dernier succès correspond à sa date de modification, pas à la relecture.
Un relevé absent, périmé ou invalide laisse les dernières mesures intactes et
met `ai_usage_collection_success` à 0.

`subscription="personal"` correspond à un seul compte. `quota="gemini"` et
`quota="claude_gpt"` sont deux réserves indépendantes. Seules les fractions
`1 - remaining_fraction` des fenêtres actives sont exposées. Pas de cumul,
de coût, de projection de rythme ni de date de reset à l'époque Unix.
La sévérité est absolue (70/90 %). Un groupe ou une fenêtre inconnus ne
créent aucun label et signalent une collecte partielle si le reste est lisible.

## Architecture

```
main
 ├─ config.Load()                 validation + découverte des clés
 ├─ collector.Run(ctx, interval)  boucle de polling (goroutine)
 │    └─ providers en parallèle (un par credential OpenCode et Cursor)
 │         └─ snapshot atomique immuable
 └─ server.Run(ctx)               /metrics /healthz /readyz
      └─ metrics.Collector         rend le snapshot complet à chaque scrape
```

- La première collecte démarre immédiatement ; le serveur HTTP démarre sans
  attendre sa fin.
- `elapsed_ratio`, `dry_days` et `severity` sont calculés à l'instant de la
  collecte, pas à chaque scrape. Avec un `POLL_INTERVAL` court, l'écart est
  négligeable ; ne pas les recalculer côté dashboard.
- Un échec conserve les données précédentes de **cette souscription**,
  `ai_usage_collection_success` passe à `0` et
  `ai_usage_collection_last_success_timestamp_seconds` reste inchangé.
- Une dégradation secondaire (Grok Bot Cursor, quotas Devin) laisse les données
  principales fraîches et expose `ai_usage_collection_partial 1`. Les messages
  `PlanError`, `GrokError` et `QuotaError` sont transmis au collector, expurgés
  puis journalisés ; ils ne deviennent jamais des labels ni des métriques.
- `/readyz` ne dépend que du serveur HTTP. Une panne d'API fournisseur ne doit
  jamais empêcher Prometheus de scraper le dernier état valide.
- À l'arrêt (`SIGINT`/`SIGTERM`) : le contexte est annulé, ce qui interrompt
  immédiatement toutes les requêtes sortantes en cours (OpenCode, auth/exchange
  Cursor, PlanInfo, Grok et fallback web, Devin REST/seat). Le collector ne
  démarre plus de nouvelle collecte, même si le ticker est prêt, puis
  `Shutdown` HTTP est borné à 10 s. Un provider qui ignorerait le contexte
  resterait borné par `REQUEST_TIMEOUT` ; les clients fournis ici le respectent
  tous.

## Contrat de métriques

Toutes les métriques sont des **gauges**. Les labels sont bornés : aucune
adresse, aucun message d'erreur, aucune valeur libre issue des APIs.

### Quotas

| Métrique | Labels | Sens |
|---|---|---|
| `ai_usage_quota_used_ratio` | `provider`, `subscription`, `window`, `quota` | Fraction consommée, `0..1`. |
| `ai_usage_quota_disabled` | idem | `1` uniquement pour une limite explicitement désactivée, à la place de toutes ses autres métriques de quota. |
| `ai_usage_quota_reset_timestamp_seconds` | idem | Instant de reset (Unix). Omise si inconnue. |
| `ai_usage_quota_elapsed_ratio` | idem | Fraction de la période écoulée, `0..1`. Omise quand non calculable. |
| `ai_usage_quota_dry_days` | idem | Jours passés au plafond avant le reset au rythme moyen actuel. Omise quand non calculable, toujours absente en rolling. |
| `ai_usage_quota_budget_severity` | idem | `0` green, `1` amber, `2` red. |

Valeurs de `window` : `monthly`, `weekly`, `rolling_5h`, `daily`.
Valeurs de `quota` : `total`, `included`, `api`, `on_demand`, `grok`, `gemini`, `claude_gpt`.

Le calcul de rythme (`elapsed_ratio`, `dry_days`) reprend les règles métier
historiques : monthly commence à l'anniversaire un mois avant le reset, weekly
à reset − 7 jours et daily à reset − 24 heures.

Pour OpenCode monthly/weekly, `severity` reprend aussi `ComputeBudget` : seuils
absolus amber à 80 % et red à 95 %, red au-delà de 3 jours à sec, et plafonnage
à amber d'un red de rythme en early period (< 5 %). Si `ComputeBudget` n'est pas
calculable — reset absent ou illisible — `severity` retombe exactement sur
`AbsoluteLevel` comme le legacy, et `elapsed_ratio`/`dry_days` restent absents.
Pour Cursor et Devin, comme dans le board historique, `severity` vient toujours
de `AbsoluteLevel` (amber ≥ 70 %, red ≥ 90 %) ; le rythme reste seulement
informatif. Le rolling 5h OpenCode utilise ces mêmes seuils absolus et n'a ni
`elapsed_ratio` ni `dry_days`.

### Coûts et consommation

| Métrique | Labels | Sens |
|---|---|---|
| `ai_usage_subscription_monthly_cost_usd` | `provider`, `subscription` | Coût mensuel connu. Aujourd'hui produit pour Cursor quand `price` est un prix mensuel explicite (`$20/mo`, `$20 / month`). Jamais inventé. |
| `ai_usage_spend_usd` | `provider`, `subscription`, `bucket` | Dépense connue en USD. `bucket` ∈ `included`, `on_demand` (Cursor). |
| `ai_usage_spend_limit_usd` | idem | Plafond connu en USD pour le bucket. Omis si la limite est inconnue. |
| `ai_usage_acu_consumed` | `provider`, `subscription`, `product` | ACU Devin consommés sur le cycle. `product` ∈ `all`, `devin`, `cascade`, `terminal`. |
| `ai_usage_acu_limit` | `provider`, `subscription` | Limite ACU absolue **uniquement si réellement connue**. Aucune API actuelle ne l'expose : la série est donc normalement absente. |
| `ai_usage_acu_cycle_start_timestamp_seconds` | `provider`, `subscription` | Début du cycle de facturation ACU réellement interrogé. |
| `ai_usage_acu_cycle_reset_timestamp_seconds` | `provider`, `subscription` | Fin/reset du cycle de facturation ACU réellement interrogé. |

### Santé de collecte

| Métrique | Labels | Sens |
|---|---|---|
| `ai_usage_collection_success` | `provider`, `subscription` | `1` dernier succès, `0` échec (données précédentes conservées). |
| `ai_usage_collection_last_success_timestamp_seconds` | idem | Instant du dernier succès. Omise tant qu'aucun succès n'a eu lieu. |
| `ai_usage_collection_duration_seconds` | idem | Durée de la dernière tentative, en secondes. |
| `ai_usage_collection_partial` | idem | `1` si la collecte principale a réussi mais qu'une source secondaire est dégradée ; `0` sinon (et toujours `0` en échec dur). |

### Mapping par provider

OpenCode, Cursor et Devin exposent une souscription par credential, labellisée
depuis le suffixe de la variable (`b`, `r`, `r_personal`, `b_personal`,
`b_student`). Devin n'émet plus de souscription `default` : `DEVIN_API_KEY_B`
et `DEVIN_API_KEY_R` donnent `subscription="b"` et `"r"`.

| Provider | `window` / `quota` |
|---|---|
| OpenCode | `monthly/total`, `weekly/total`, `rolling_5h/total` |
| Cursor | `monthly/total`, `monthly/included` (barre « Auto » Cursor), `monthly/api`, `monthly/on_demand` si limite connue, `weekly/grok` si allowance |
| Devin | `daily/total`, `weekly/total` ; ACU via `ai_usage_acu_consumed` |

Pour Cursor, `total` est `totalPercentUsed`, `included` est `autoPercentUsed`
(la partie « Auto » du forfait inclus) et `api` est `apiPercentUsed`. La
sémantique du dashboard historique est conservée ; seul le nom de label
`included` remplace « Auto » pour rester dans le contrat borné.

## Exemples PromQL

```promql
# Quotas presque pleins
ai_usage_quota_used_ratio > 0.9

# Budget en warning ou critique
ai_usage_quota_budget_severity >= 1

# Souscriptions dont la dernière collecte a échoué
ai_usage_collection_success == 0

# Dégradations secondaires
ai_usage_collection_partial == 1

# Jours à sec avant reset
ai_usage_quota_dry_days > 3
```

## Sécurité

- Les credentials ne sont envoyés que dans les en-têtes vers leur API.
- Aucun secret, token dérivé ou message d'erreur n'apparaît dans un label,
  `/metrics`, `/healthz`, `/readyz` ou un log de démarrage.
- Les erreurs de collecte sont expurgées avant log : valeurs connues,
  `Bearer …`, JWT et préfixes `sk-`, `crsr_`, `cog_`.
- L'access JWT Cursor reste en mémoire process, séparément pour chaque
  credential. Le refresh OAuth tourné est conservé en mémoire ; s'il est
  renouvelé par l'API, mettre à jour le secret stocké pour survivre à un
  redémarrage. `CURSOR_REFRESH_TOKEN` n'est utilisé que pour `r_personal`.
- Le conteneur tourne en utilisateur non-root (`65532:65532`).

## Développement

```sh
gofmt -w .
go vet ./...
go test -race ./...
go build ./cmd/ai-usage-exporter
```

Le binaire s'appelle `ai-usage-exporter`. Les tests couvrent notamment le
budget historique, les clients HTTP (succès, 401, 429, réponses invalides,
soft-fail Grok/Devin), la découverte et l'isolation des credentials OpenCode et
Cursor multiples, la conservation du dernier snapshot, la parallélisation des
providers, l'expurgation des secrets, les formats Prometheus et les transitions
`/readyz`.

## Docker / CI

Le `Dockerfile` est multi-stage, construit statiquement (`CGO_ENABLED=0`) et
tourne sur une image `scratch` non-root avec les certificats CA. Il épingle Go
`1.26.11` et le digest du builder (correctifs stdlib `net/http`, `crypto/tls`,
`crypto/x509`). La CI exécute `gofmt`, `go vet`, `go test -race`, `go build`,
`govulncheck` et un build multi-architecture sur chaque PR. Sur `main`, elle
publie `linux/amd64` et `linux/arm64` sur GHCR avec les tags `latest` et
`sha-<7 hex>`, une provenance et un SBOM, avec des permissions minimales
(`contents: read`, `packages: write`).

```sh
docker build -t ai-usage-exporter .
docker run --rm -p 8080:8080 -e OPENCODE_GO_API_KEY_B="sk-..." ai-usage-exporter
```

## Limites et points à réconcilier

- **Limite ACU Devin** : l'API publique n'expose pas de plafond ACU absolu.
  `ai_usage_acu_limit` existe dans le contrat mais n'est pas émise sans source
  réelle. Ne pas déduire une limite d'un pourcentage.
- **Quotas Devin Max** : Max masque le quota quotidien (`hideDailyQuota`) et
  n'expose donc que `weekly/total`. Quand le quota hebdomadaire est épuisé,
  `weeklyQuotaRemainingPercent` est omis (zéro en protobuf JSON) mais
  `weeklyQuotaResetAtUnix` reste présent : l'exportateur publie alors 100 %
  consommé au lieu d'omettre la série.
- **Solde on-demand Devin** : `overageBalanceMicros` est parsé par le client
  (`OnDemandBalanceUSD`) mais n'est pas exposé, faute de métrique au contrat.
  À ajouter si le dashboard doit l'afficher.
- **ACU par produit** : `all` vient de `total_acus`; `devin`, `cascade` et
  `terminal` sont sommés depuis `consumption_by_date`. La catégorie `review`
  n'est volontairement pas exposée (cardinalité bornée) mais reste incluse dans
  `all` si l'API la compte.
- **Cohérence Cursor** : les trois barres historiques Total/Auto/API deviennent
  `total`/`included`/`api`. Le prix n'est émis que pour un format mensuel
  explicite ; un prix annuel ou inconnu ne produit aucune série.
- **Sévérité Cursor/Devin** : ces barres conservent l'`AbsoluteLevel` historique.
  `elapsed_ratio` et `dry_days` peuvent être présents en complément, mais ne
  modifient jamais cette sévérité.
- **Rolling 5h OpenCode** : pas d'`elapsed_ratio` ni de `dry_days` par
  construction ; seule la sévérité absolue est publiée.
- **Labels** : les suffixes OpenCode, Cursor et Devin sont normalisés en
  minuscules. Un doublon de label après normalisation (`_B_PERSONAL` et
  `_b_personal`, ou `OPENCODE_GO_API_KEY_MAIN` avec la clé de base historique)
  fait échouer le démarrage : les séries Prometheus dupliquées sont interdites.
  Aucun label Cursor `default` n'est émis ; la variable nue `CURSOR_API_KEY`
  est ignorée. Pour Devin, `DEVIN_API_KEY` nue est seulement un alias de
  transition vers `r`, ignoré dès que `DEVIN_API_KEY_R` existe.
