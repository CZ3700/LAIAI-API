-- Build a list of reads once. For cross-version checks the five legacy
-- projections retain the original column names on both sides of 0014.
\set ON_ERROR_STOP on
WITH legacy (rel, renamed) AS (VALUES
    ('users', 'users'), ('invocations', 'logs'),
    ('invocations_archive', 'logs_archive'), ('invocation_contents', 'invocation_contents'),
    ('usage_daily_stats', 'usage_daily_stats')),
sources AS (
    SELECT c.relname, l.renamed, c.relkind, string_agg(quote_ident(a.attname), ',' ORDER BY a.attnum) AS cols
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
    LEFT JOIN legacy l ON l.rel = c.relname
    WHERE n.nspname = 'public' AND c.relkind IN ('r', 'S')
      AND (:'mode' = 'full' OR l.rel IS NOT NULL)
    GROUP BY c.relname, l.renamed, c.relkind
)
SELECT CASE relkind
    WHEN 'S' THEN format('SELECT %L, last_value, is_called FROM public.%I;', 'seq:' || relname, relname)
    ELSE format($sql$SELECT %L, count(*), encode(sha256(coalesce(string_agg(d, ''::bytea ORDER BY d), ''::bytea)), 'hex')
                     FROM (SELECT sha256(convert_to(to_jsonb(t)::text, 'UTF8')) d
                           FROM (SELECT %s FROM ONLY public.%I) t) h;$sql$,
                'rel:' || relname, cols, CASE WHEN :'mode' = 'head' THEN renamed ELSE relname END)
END
FROM sources ORDER BY relname COLLATE "C";
