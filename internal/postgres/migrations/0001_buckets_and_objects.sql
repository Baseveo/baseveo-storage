-- Buckets group objects. Only the service role may create or delete them: anon and
-- authenticated can only read them.
CREATE TABLE storage.buckets (
    id text PRIMARY KEY CHECK (id ~ '^[a-z0-9][a-z0-9_-]{0,62}$'),
    public boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- One row per stored file. The contents live on disk under file_id, which changes on every
-- upload so a replaced file can be removed once the new row is committed.
CREATE TABLE storage.objects (
    bucket_id text NOT NULL REFERENCES storage.buckets (id),
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 1024),
    owner uuid DEFAULT baseveo.user_id(),
    file_id uuid NOT NULL UNIQUE,
    size bigint NOT NULL CHECK (size >= 0),
    content_type text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (bucket_id, name)
);

GRANT USAGE ON SCHEMA storage TO anon, authenticated, service_role;
GRANT SELECT ON storage.buckets TO anon, authenticated;
GRANT SELECT, INSERT, UPDATE, DELETE ON storage.buckets, storage.objects TO service_role;
GRANT SELECT, INSERT, UPDATE, DELETE ON storage.objects TO anon, authenticated;

-- No policy yet: with RLS on, anon and authenticated reach no object until the project adds
-- policies, for example one folder per user in an avatars bucket:
--   CREATE POLICY own_avatar ON storage.objects FOR ALL TO authenticated
--       USING (bucket_id = 'avatars' AND owner = baseveo.user_id())
--       WITH CHECK (bucket_id = 'avatars' AND owner = baseveo.user_id());
ALTER TABLE storage.objects ENABLE ROW LEVEL SECURITY;
