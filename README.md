# baseveo-storage

Stockage de fichiers par buckets. Le contenu est sur disque ; les métadonnées sont dans Postgres, où les droits et les politiques de sécurité au niveau des lignes (RLS) décident qui lit, écrit ou supprime chaque fichier.

Fait partie de Baseveo, une plateforme backend-as-a-service open source. Vue d'ensemble des services : `baseveo-docs/architecture.md`. Choix de conception : `baseveo-docs/decisions/0006-stockage.md` et `0019-stockage-complet.md`.

## API

Le gateway publie le service sous `/storage/v1` et retire ce préfixe. Il fournit l'identité de l'appelant dans `X-Baseveo-Role` et `X-Baseveo-User-Id` ; sans elle, le service répond 401, sauf pour la lecture publique.

| Méthode | Effet | Succès |
| --- | --- | --- |
| `POST /bucket` | crée un bucket, corps `{"id": "avatars", "public": false, "file_size_limit": null, "allowed_mime_types": null}` | 201 |
| `GET /bucket` | liste les buckets | 200 |
| `GET /bucket/{bucket}` | lit un bucket | 200 |
| `PUT /bucket/{bucket}` | change `public`, `file_size_limit` ou `allowed_mime_types` ; un champ absent reste, `null` retire la limite | 200 |
| `DELETE /bucket/{bucket}` | supprime un bucket vide | 204 |
| `POST /bucket/{bucket}/empty` | supprime les fichiers que l'appelant peut supprimer, par lots de 1000 | 200 et `{"deleted"}` |
| `POST /object/{bucket}/{nom}` | envoie un fichier (corps brut, type dans `Content-Type`) ; `X-Upsert: true` pour remplacer ; `Cache-Control` et `X-Metadata` facultatifs | 201, 200 si remplacé |
| `GET /object/{bucket}/{nom}` | télécharge un fichier (accepte `Range`, `If-None-Match`, `HEAD`, `?download`) | 200 |
| `DELETE /object/{bucket}/{nom}` | supprime un fichier | 200 |
| `DELETE /object/{bucket}` | supprime jusqu'à 1000 fichiers, corps `{"names": [...]}` ; rend ceux supprimés | 200 |
| `GET /info/{bucket}/{nom}` | décrit un fichier sans le télécharger | 200 |
| `GET /list/{bucket}?prefix=&limit=&offset=` | liste les fichiers par nom ; `limit` 100 par défaut, 1000 au plus | 200 |
| `POST /move` | renomme ou déplace, corps `{"bucket", "from", "to", "to_bucket"}` (`to_bucket` vaut `bucket` par défaut) | 200 |
| `POST /copy` | copie, même corps ; la copie a son propre contenu | 201 |
| `POST /sign/{bucket}/{nom}` | crée une URL signée de lecture, corps `{"expires_in": 3600}` (secondes, 7 jours au plus) | 200 et `{"signed_url"}` |
| `POST /sign/{bucket}` | en signe jusqu'à 1000, corps `{"names", "expires_in"}` | 200 et `[{"name", "signed_url"}]`, ou `{"name", "error"}` pour un fichier refusé |
| `GET /sign/{bucket}/{nom}?token=` | télécharge par une URL signée, sans clé ni identité | 200 |
| `POST /upload/sign/{bucket}/{nom}` | crée une URL signée d'envoi, corps facultatif `{"upsert": false}` | 200 et `{"signed_url", "token"}` |
| `PUT /upload/sign/{bucket}/{nom}?token=` | envoie par une URL signée, sans clé ni identité | 201, 200 si remplacé |
| `GET /public/{bucket}/{nom}` | télécharge un fichier d'un bucket public, sans clé ni identité | 200 |

Un fichier est décrit par `{"bucket", "name", "size", "content_type", "cache_control", "user_metadata", "created_at", "updated_at"}`.

Un nom de fichier est un chemin comme `alice/photo.png` : au plus 1024 octets, sans segment vide, `.` ou `..`, sans caractère de contrôle. Un ID de bucket fait 1 à 63 caractères parmi `a-z`, `0-9`, `-` et `_`.

Les téléchargements portent `X-Content-Type-Options: nosniff` et `Content-Security-Policy: sandbox`, pour qu'un HTML ou un SVG envoyé ne puisse pas exécuter de script sur l'origine de l'API. Leur `ETag` change à chaque envoi. `?download` ajoute `Content-Disposition: attachment`, avec le nom donné (`?download=facture.pdf`) ou le dernier segment du chemin.

Les fichiers publics sont servis avec le `Cache-Control` donné à l'envoi, `max-age=3600` par défaut : un fichier remplacé peut rester en cache aussi longtemps. Les autres téléchargements, signés compris, portent `private, no-cache`.

### Métadonnées d'un fichier

L'en-tête `X-Metadata` d'un envoi attache un objet JSON au fichier, au plus 4 Kio (`invalid_metadata`, `metadata_too_large`). Les caractères hors ASCII s'y écrivent en `\uXXXX`. L'objet est rendu dans `user_metadata`, et les politiques le lisent dans la colonne du même nom.

### Limites d'un bucket

`file_size_limit` (octets) et `allowed_mime_types` (`image/png`, ou `image/*` pour tous les sous-types d'`image`) s'appliquent aux envois directs ou signés, aux déplacements et aux copies. La taille ne dépasse jamais `MAX_FILE_SIZE`. Un fichier trop grand répond 413 `file_too_large` avec la limite du bucket ; un type refusé répond 400 `invalid_input` (`content_type_not_allowed`), avec les types acceptés dans `expected`. Les paramètres comme `charset` ne comptent pas.

### URL signées

Une URL signée est rendue relative à la racine de l'API : la préfixer par `<URL du projet>/storage/v1`. Le gateway laisse passer sans clé `GET` sous `/storage/v1/sign` et `PUT` sous `/storage/v1/upload/sign`.

- **Lecture** : créer l'URL demande de voir le fichier, avec son rôle et ses politiques. L'URL vise le contenu exact : elle répond 404 dès que le fichier est remplacé ou supprimé. Elle est signée par une clé dérivée de `GATEWAY_SECRET` : changer ce secret invalide toutes les URL, et c'est le seul moyen d'en révoquer une avant son expiration.
- **Envoi** : l'URL vaut 2 heures et sert une fois, même si l'envoi est refusé. L'envoi s'exécute avec l'identité de celui qui l'a créée (rôle, ID, métadonnées du jeton) : les politiques décident à l'arrivée du fichier, en voyant sa taille et son type. Le service garde cette identité dans `storage.upload_tokens`, haché et hors de portée des rôles de l'API.

Un jeton faux, expiré, déjà utilisé ou fait pour un autre fichier répond 400 `invalid_signature`.

### Erreurs

Format de la décision 0016 : `{"error", "message"}`, plus des champs facultatifs qui n'apparaissent que s'ils ont une valeur : `reason` (cas précis), `parameter` (segment du chemin, paramètre d'URL, en-tête ou champ du corps en cause, ou `body`), `position` (caractère du corps JSON où la lecture a échoué, à partir de 1), `expected` (valeurs acceptées) et, pour un refus de Postgres, `code` (SQLSTATE), `hint`, `table`, `column` et `constraint`. Le `detail` de Postgres n'est pas renvoyé : il cite des valeurs de lignes que la RLS peut cacher.

| `error` | Statut | `reason` |
| --- | --- | --- |
| `missing_identity` | 401 | |
| `invalid_input` | 400 | `invalid_bucket_id`, `invalid_object_name`, `invalid_content_type`, `content_type_not_allowed`, `invalid_mime_type`, `invalid_metadata`, `metadata_too_large`, `invalid_cache_control`, `invalid_integer`, `out_of_range`, `invalid_json`, `unknown_field`, `invalid_field_type`, `check_violation` ; `body_too_large` (413) |
| `invalid_signature` | 400 | aucune ; `parameter` vaut `token` |
| `permission_denied` | 403 | `insufficient_privilege` (droit ou politique RLS) |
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

Un dossier par utilisateur, nommé par son ID, et des images seulement, avec les fonctions `storage.foldername(name)` (les dossiers, en `text[]`), `storage.filename(name)` (le dernier segment) et `storage.extension(name)` (après le dernier point, `''` sans point) :

```sql
CREATE POLICY own_folder_images ON storage.objects FOR INSERT TO authenticated
    WITH CHECK (bucket_id = 'photos'
        AND (storage.foldername(name))[1] = baseveo.user_id()::text
        AND storage.extension(name) IN ('png', 'jpg', 'webp'));
```

Remplacer un fichier (`X-Upsert: true`) demande aussi le droit `UPDATE` sur sa ligne. Déplacer demande `UPDATE`, avec un `WITH CHECK` qui accepte la destination ; copier demande `SELECT` sur la source et `INSERT` sur la destination. Vider un bucket et supprimer en lot ne touchent que les fichiers que l'appelant peut supprimer.

## Configuration

| Variable | Défaut | Rôle |
| --- | --- | --- |
| `DATABASE_URL` | obligatoire | Connexion en superutilisateur au premier démarrage, qui crée les rôles |
| `GATEWAY_SECRET` | obligatoire | Secret propre au service, que le gateway envoie dans `X-Baseveo-Gateway-Secret` ; 32 octets au moins. Sans lui, toute route sauf `/healthz` répond 401 |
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

- Compatibilité S3 (signatures AWS, multipart), envoi en plusieurs parties (TUS), transformations d'images.
- Nettoyage des jetons d'envoi expirés dans `storage.upload_tokens`.
- Nettoyage des fichiers orphelins : un fichier écrit puis refusé est supprimé aussitôt, mais un arrêt brutal entre l'écriture et l'enregistrement peut en laisser un sur disque.
- Stockage objet distant (S3, R2) à la place du disque local, qui limite le service à une instance.

## Licence

Apache-2.0, voir `LICENSE`. Contributions signées avec `git commit -s` (DCO), voir `baseveo-docs/CONTRIBUTING.md`.
