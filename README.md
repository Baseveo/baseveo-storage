# baseforge-storage

Stockage de fichiers compatible S3, avec contrôle d'accès basé sur les politiques Postgres.

Fait partie de Baseforge, une plateforme backend-as-a-service open source. Vue d'ensemble des services : `baseforge-docs/architecture.md`.

## Lancer

```bash
make build && ./bin/storage
```

Écoute sur le port 8004 par défaut (variable `PORT` pour le changer). Sonde de vie : `GET /healthz`.

## Vérifier

```bash
make check
```

Lance golangci-lint, les tests (avec le détecteur de race) puis la compilation.
