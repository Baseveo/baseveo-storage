# baseveo-storage

Stockage de fichiers par buckets. Le contenu est sur disque ; les métadonnées sont dans Postgres, où les droits et les politiques de sécurité au niveau des lignes (RLS) décident qui lit, écrit ou supprime chaque fichier.

Fait partie de Baseveo, une plateforme backend-as-a-service open source. Vue d'ensemble des services : `baseveo-docs/architecture.md`. Choix de conception : `baseveo-docs/decisions/0006-stockage.md`.

## API

Le gateway publie le service sous `/storage/v1` et retire ce préfixe. Il fournit l'identité de l'appelant dans `X-Baseveo-Role` et `X-Baseveo-User-Id` ; sans elle, le service répond 401, sauf pour la lecture publique.

| Méthode | Effet | Succès |
| --- | --- | --- |
| `POST /bucket` | crée un bucket, corps `{"id": "avatars", "public": false}` | 201 |
| `GET /bucket` | liste les buckets | 200 |
| `DELETE /bucket/{bucket}` | supprime un bucket vide | 204 |
| `POST /object/{bucket}/{nom}` | envoie un fichier (corps brut, type dans `Content-Type`) ; `X-Upsert: true` pour remplacer | 201, 200 si remplacé |
| `GET /object/{bucket}/{nom}` | télécharge un fichier (accepte `Range`) | 200 |
| `DELETE /object/{bucket}/{nom}` | supprime un fichier | 200 |
| `GET /list/{bucket}?prefix=&limit=&offset=` | liste les fichiers par nom ; `limit` 100 par défaut, 1000 au plus | 200 |
| `GET /public/{bucket}/{nom}` | télécharge un fichier d'un bucket public, sans clé ni identité | 200 |
| `POST /sign/{bucket}/{nom}` | crée une URL signée, corps `{"expires_in": 3600}` (secondes, de 1 à 604800) ; réponse `{"signed_path", "expires_at"}` | 200 |
| `GET /signed/{bucket}/{nom}?token=` | télécharge un fichier par son URL signée, sans clé ni identité (accepte `Range`) | 200 |

Un nom de fichier est un chemin comme `alice/photo.png` : au plus 1024 octets, sans segment vide, `.` ou `..`, sans caractère de contrôle. Un ID de bucket fait 1 à 63 caractères parmi `a-z`, `0-9`, `-` et `_`.

### URL signées

Une URL signée sert un fichier, même d'un bucket privé, à qui la présente, jusqu'à son expiration : pour un lien envoyé par email ou une balise `<img>`, qui ne peuvent pas porter de jeton. Elle n'est créée que si l'appelant peut lire le fichier à ce moment-là (`GET` sur sa ligne, donc la RLS). Ensuite, elle reste valable jusqu'à `expires_at` même si les politiques changent ; elle cesse de servir le fichier s'il est supprimé, et sert la nouvelle version s'il est remplacé.

`signed_path` est relatif à l'API de storage : l'URL publique est `<projet>/storage/v1` suivi de `signed_path`. Le jeton (`token`) est l'expiration, en secondes Unix, puis un HMAC-SHA256 du bucket, du nom et de cette expiration. La clé est dérivée de `GATEWAY_SECRET` par HKDF : changer ce secret annule toutes les URL signées. Le téléchargement porte en plus `Referrer-Policy: no-referrer`, pour qu'une page ouverte depuis le fichier n'apprenne pas l'URL.

Les téléchargements portent `X-Content-Type-Options: nosniff` et `Content-Security-Policy: sandbox`, pour qu'un HTML ou un SVG envoyé ne puisse pas exécuter de script sur l'origine de l'API. Les fichiers publics sont servis avec `Cache-Control: public, max-age=3600` : un fichier remplacé peut rester en cache une heure.

### Erreurs

Format de la décision 0016 : `{"error", "message"}`, plus des champs facultatifs qui n'apparaissent que s'ils ont une valeur : `reason` (cas précis), `parameter` (segment du chemin, paramètre d'URL, en-tête ou champ du corps en cause, ou `body`), `position` (caractère du corps JSON où la lecture a échoué, à partir de 1), `expected` (valeurs acceptées) et, pour un refus de Postgres, `code` (SQLSTATE), `hint`, `table`, `column` et `constraint`. Le `detail` de Postgres n'est pas renvoyé : il cite des valeurs de lignes que la RLS peut cacher.

| `error` | Statut | `reason` |
| --- | --- | --- |
| `missing_identity` | 401 | |
| `invalid_input` | 400 | `invalid_bucket_id`, `invalid_object_name`, `invalid_content_type`, `invalid_integer`, `out_of_range`, `invalid_json`, `unknown_field`, `invalid_field_type`, `check_violation`, `missing_token` (URL signée sans `token`) ; `body_too_large` (413) |
| `permission_denied` | 403 | `insufficient_privilege` (droit ou politique RLS) |
| `invalid_signature` | 403 | `invalid_token` (jeton faux, modifié ou fait pour un autre fichier), `token_expired` ; `parameter` vaut `token`. La signature est vérifiée avant l'expiration : un jeton forgé n'obtient jamais `token_expired` |
| `not_found` | 404 | aucune (fichier absent ou invisible pour l'appelant), `unknown_route` |
| `bucket_not_found` | 404 | |
| `method_not_allowed` | 405 | `expected` et l'en-tête `Allow` donnent les méthodes acceptées |
| `already_exists` | 409 | `bucket_exists`, `object_exists` (envoyer `X-Upsert: true` pour remplacer) |
| `bucket_not_empty` | 409 | |
| `file_too_large` | 413 | |

## Donner accès aux fichiers

Le service crée au démarrage les tables `storage.buckets` et `storage.objects`. Seul `service_role` crée et supprime des buckets ; `anon` et `authenticated` peuvent les lister. Sur `storage.objects`, la RLS est active sans politique : personne d'autre que `service_role` n'accède aux fichiers tant que le projet n'en ajoute pas.

`owner` vaut l'ID de l'utilisateur qui a envoyé le fichier. Un dossier par utilisateur dans le bucket `avatars` :

```sql
CREATE POLICY own_avatars ON storage.objects FOR ALL TO authenticated
    USING (bucket_id = 'avatars' AND owner = baseveo.user_id())
    WITH CHECK (bucket_id = 'avatars' AND owner = baseveo.user_id());
```

Lecture par tous les utilisateurs connectés, écriture par leur propriétaire seulement :

```sql
CREATE POLICY read_documents ON storage.objects FOR SELECT TO authenticated USING (bucket_id = 'documents');
CREATE POLICY write_own_documents ON storage.objects FOR INSERT TO authenticated
    WITH CHECK (bucket_id = 'documents' AND owner = baseveo.user_id());
```

Lecture réservée aux abonnés, selon `app_metadata` du jeton, que seul `service_role` écrit (`baseveo.user_metadata()` rend de même l'objet que l'utilisateur écrit, à ne pas utiliser pour décider d'un accès) :

```sql
CREATE POLICY paying_readers ON storage.objects FOR SELECT TO authenticated
    USING (bucket_id = 'reports' AND baseveo.app_metadata()->>'plan' = 'pro');
```

Remplacer un fichier (`X-Upsert: true`) demande aussi le droit `UPDATE` sur sa ligne.

## Configuration

| Variable | Défaut | Rôle |
| --- | --- | --- |
| `DATABASE_URL` | obligatoire | Connexion en superutilisateur au premier démarrage, qui crée les rôles |
| `GATEWAY_SECRET` | obligatoire | Secret propre au service, que le gateway envoie dans `X-Baseveo-Gateway-Secret` ; 32 octets au moins. Sans lui, toute route sauf `/healthz` répond 401. La clé des URL signées en est dérivée |
| `STORAGE_PATH` | `/data` | Dossier du contenu des fichiers |
| `MAX_FILE_SIZE` | `52428800` (50 Mio) | Taille maximum d'un fichier, en octets |
| `STATEMENT_TIMEOUT` | `10s` | Durée maximum d'une requête SQL |
| `PORT` | `8004` | Port d'écoute |

Postgres 18 au minimum : le remplacement d'un fichier lit l'ancien identifiant avec `RETURNING old.file_id`.

## Vérifier

```bash
make check
```

Lance golangci-lint, les tests unitaires (avec le détecteur de race) puis la compilation.

Tests d'intégration : métadonnées sur un Postgres jetable en superutilisateur (ils créent des rôles et suppriment le schéma `storage`), disque dans des dossiers temporaires :

```bash
docker run -d --rm --name baseveo-storage-test-db -e POSTGRES_PASSWORD=test -p 127.0.0.1:55464:5432 postgres:18
BASEVEO_STORAGE_TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55464/postgres?sslmode=disable' make test-integration
docker stop baseveo-storage-test-db
```

## Pas encore fait

- Compatibilité S3 (signatures AWS, multipart), URL signées pour l'envoi d'un fichier, transformations d'images.
- Limites de taille et de types par bucket.
- Nettoyage des fichiers orphelins : un fichier écrit puis refusé est supprimé aussitôt, mais un arrêt brutal entre l'écriture et l'enregistrement peut en laisser un sur disque.
- Stockage objet distant (S3, R2) à la place du disque local, qui limite le service à une instance.

## Licence

Apache-2.0, voir `LICENSE`. Contributions signées avec `git commit -s` (DCO), voir `baseveo-docs/CONTRIBUTING.md`.
