# baseforge-storage

Service Go de Baseforge. Rôle : Stockage de fichiers compatible S3, avec contrôle d'accès basé sur les politiques Postgres.

## Commandes

- `make test` : tests unitaires (`go test -race ./...`)
- `make lint` : golangci-lint v2, configuration dans `.golangci.yml`
- `make check` : lint, tests et compilation, à lancer avant de rendre une modification

## Conventions

- Point d'entrée dans `cmd/storage/`, code métier dans `internal/<domaine>/` (un paquet par domaine, pas par type de fichier).
- Imports groupés stdlib, externes, puis `github.com/marcforlacroix`.
- Tests table-driven avec testify, Arrange-Act-Assert, sans base de données ni réseau.
- Port par défaut 8004 ; le gateway (`baseforge-gateway`) est le seul point d'entrée public.
- Aucun code n'est partagé entre services pour l'instant : on extrait une bibliothèque commune à la troisième duplication.
