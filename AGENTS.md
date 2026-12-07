# baseveo-storage

Service Go de Baseveo : fichiers par buckets, contenu sur disque, métadonnées et droits dans Postgres. API et configuration dans `README.md`.

## Commandes

- `make test` : tests unitaires (`go test -race ./...`), sans base de données ni disque
- `make test-integration` : métadonnées sur un vrai Postgres (`BASEVEO_STORAGE_TEST_DATABASE_URL` vers une base jetable, en superutilisateur) et disque dans des dossiers temporaires
- `make lint` : golangci-lint v2, fichiers `integration` compris
- `make check` : lint, tests unitaires et compilation, à lancer avant de rendre une modification
- CI (`.github/workflows/check.yml`, à chaque push sur `main` et pull request) : lint, `make test build`, puis `make test-integration` sur un Postgres 18 jetable
- Release (`.github/workflows/release.yml`, à chaque tag `v*.*.*`) : image amd64 et arm64 poussée sur `ghcr.io/baseveo/baseveo-storage`, voir `baseveo-docs/releasing.md`

## Structure

- `internal/objects` : domaine (noms, erreurs, interfaces `Metadata` et `Files`), `Service` qui garde contenu et métadonnées cohérents, API HTTP ; erreurs détaillées (décision 0016) dans `errors.go`, écrites par `writeFailure`
- `internal/postgres` : `Metadata` sur le schéma `storage`, exécuté en `SET LOCAL ROLE`, migrations embarquées (`migrations/`)
- `internal/disk` : `Files` dans un dossier, sous des UUID générés par le service
- `internal/config` : variables d'environnement

## Règles de sécurité à ne pas casser

- Aucun nom choisi par le client n'atteint le disque : le contenu est rangé sous un UUID généré, et `disk` refuse tout autre identifiant.
- Chaque accès aux métadonnées pour un appelant tourne dans sa propre transaction avec `SET LOCAL ROLE` : la RLS de `storage.objects` décide. Seule la lecture publique s'en passe, et elle filtre sur `buckets.public`.
- Ordre des opérations : écrire le contenu, puis enregistrer la ligne ; supprimer la ligne, puis le contenu. Un refus de Postgres supprime le contenu qui vient d'être écrit.
- Les téléchargements gardent `nosniff` et `Content-Security-Policy: sandbox`.
- Une erreur ne renvoie jamais le `detail` de Postgres : il cite des valeurs de lignes que la RLS peut cacher à l'appelant (`internal/postgres`, `refusal`).

## Conventions

- Imports groupés stdlib, externes, puis `github.com/baseveo`.
- Tests table-driven avec testify, Arrange-Act-Assert ; les tests unitaires utilisent les faux `Metadata` et `Files` de `internal/objects/fixtures_test.go`.
- Une nouvelle migration est un nouveau fichier `NNNN_nom.sql` ; ne jamais modifier une migration déjà livrée.
- Le lanceur de migrations (`migrate`) et l'exécution avec le rôle de l'appelant (`callerrole`) viennent de `github.com/baseveo/baseveo-go`, vendorisé dans `vendor/` : après un nouveau tag de baseveo-go, `go get github.com/baseveo/baseveo-go@<tag> && go mod tidy && go mod vendor`.
- Toutes les routes sauf `GET /healthz` s'enregistrent sur le mux `api`, enveloppé par `gatewayauth` (baseveo-go) : rien d'autre sur le mux racine, sinon la route accepte des en-têtes d'identité de n'importe qui.
