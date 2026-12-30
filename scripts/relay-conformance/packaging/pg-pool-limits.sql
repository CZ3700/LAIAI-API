-- Read only the capacity of a PostgreSQL 16 primary, never connection texts.
\set ON_ERROR_STOP on
BEGIN READ ONLY;
SET LOCAL search_path = pg_catalog;
SET LOCAL statement_timeout = '2s';
SELECT 1 AS supported WHERE current_setting('server_version_num')::int / 10000 = 16
    AND NOT pg_is_in_recovery() AND current_setting('transaction_read_only') = 'on'
\gset
SELECT json_build_object(
    'max_connections', current_setting('max_connections')::int,
    'superuser_reserved_connections', current_setting('superuser_reserved_connections')::int,
    'reserved_connections', current_setting('reserved_connections')::int
);
ROLLBACK;
