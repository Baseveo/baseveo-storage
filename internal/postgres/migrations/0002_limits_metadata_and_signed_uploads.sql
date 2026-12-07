-- Per-bucket limits (decision 0019). NULL means no limit beyond the service's MAX_FILE_SIZE.
ALTER TABLE storage.buckets
    ADD COLUMN file_size_limit bigint CHECK (file_size_limit > 0),
    ADD COLUMN allowed_mime_types text[],
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

-- What the uploader attached to a file, and how public downloads may be cached.
ALTER TABLE storage.objects
    ADD COLUMN user_metadata jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(user_metadata) = 'object'),
    ADD COLUMN cache_control text NOT NULL DEFAULT 'max-age=3600';

-- Signed uploads keep the signer's identity here, so the upload runs as them and policies
-- decide when the file arrives. Only the service's own user reads this table: no API role has
-- any grant on it, and RLS without a policy shuts it to them twice over.
CREATE TABLE storage.upload_tokens (
    token_hash bytea PRIMARY KEY,
    bucket_id text NOT NULL REFERENCES storage.buckets (id) ON DELETE CASCADE,
    name text NOT NULL,
    upsert boolean NOT NULL,
    role text NOT NULL,
    user_id text NOT NULL,
    user_metadata text NOT NULL,
    app_metadata text NOT NULL,
    expires_at timestamptz NOT NULL
);
ALTER TABLE storage.upload_tokens ENABLE ROW LEVEL SECURITY;

-- Helpers for policies. For 'alice/photos/cat.png': foldername gives {alice,photos}, filename
-- gives cat.png and extension gives png ('' without a dot in the last segment).
CREATE FUNCTION storage.foldername(name text) RETURNS text[]
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN (string_to_array(name, '/'))[:cardinality(string_to_array(name, '/')) - 1];

CREATE FUNCTION storage.filename(name text) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN regexp_replace(name, '^.*/', '');

CREATE FUNCTION storage.extension(name text) RETURNS text
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
    RETURN coalesce(substring(storage.filename(name) FROM '\.([^.]*)$'), '');

GRANT EXECUTE ON FUNCTION storage.foldername(text), storage.filename(text), storage.extension(text)
    TO anon, authenticated, service_role;
