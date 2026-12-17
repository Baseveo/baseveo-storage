-- Projects write their own policies on storage.objects, and CREATE POLICY needs the table's
-- owner. The service migrates as its own user (baseveo_platform in baseveo-infra), so hand the
-- table to the owner of the database, who runs the project's migrations and Studio. A DDL
-- guard installed by the server refuses every other change from that owner. The new owner
-- needs CREATE on the schema only for the time of the change.
DO $$
DECLARE
    project_owner name := (
        SELECT role.rolname FROM pg_database AS database
        JOIN pg_roles AS role ON role.oid = database.datdba
        WHERE database.datname = current_database());
BEGIN
    IF (SELECT relowner FROM pg_class WHERE oid = 'storage.objects'::regclass)
       <> (SELECT oid FROM pg_roles WHERE rolname = project_owner) THEN
        EXECUTE format('GRANT CREATE ON SCHEMA storage TO %I', project_owner);
        EXECUTE format('ALTER TABLE storage.objects OWNER TO %I', project_owner);
        EXECUTE format('REVOKE CREATE ON SCHEMA storage FROM %I', project_owner);
    END IF;
END
$$;
